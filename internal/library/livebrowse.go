package library

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// Live folder browsing decouples the "文件夹" view from the scan pipeline: a
// cloud source answers one directory level on demand, straight from
// RemoteClient.List, so an operator can walk a source whose scan never
// finished (or never succeeded) instead of staring at an empty aggregate.
//
// Three rules shape the layer. The listing is cheap but not free — one network
// call per level — so pages are cached for a short TTL and concurrent
// identical requests coalesce onto one compute, the same flights pattern
// Browse uses. Freshness beats completeness here: a 45-second window is the
// price of not hammering the upstream when a page is clicked twice. And the
// answer only claims to show what is in the directory right now; which files
// are playable remains a question for the index, joined per path below.

const (
	// liveBrowseDefaultLimit bounds one raw listing window; the console asks for
	// its page size (24-ish), and 200 is the ceiling a hand-picked request may
	// pull so a scripted client cannot stream a whole tree through it.
	liveBrowseDefaultLimit = 200
	liveBrowseMaxLimit     = 1000
	// liveBrowseTTL is short by design: folder browsing is interactive, and a
	// stale answer here misleads the next click within a minute, not a day.
	liveBrowseTTL = 45 * time.Second
	// liveBrowseCacheMax caps the retained windows (one per directory page, not
	// per entry), so even a crawl of a huge tree cannot grow the process.
	liveBrowseCacheMax = 256
	// liveComputeTimeout bounds one detached compute; the request context may
	// cancel while shared waiters still want the answer, so the work runs
	// WithoutCancel and this is its only deadline.
	liveComputeTimeout = 40 * time.Second
	// liveTrackChunk keeps each rel_path IN (...) join under SQLite's sane
	// variable budget; a page is far below it, the chunk is the guard rail.
	liveTrackChunk = 500
)

// ErrLiveBrowseUnsupported marks a source kind that has no on-demand listing
// (local folders and SMB reads are served by the index and the disk walk).
// The API layer maps it to 400 live_browse_unsupported.
var ErrLiveBrowseUnsupported = errors.New("该音乐源不支持实时目录浏览")

// LiveBrowsePage is one directory level as the cloud sees it, shaped like
// BrowsePage so the console renders it through the same rows. Total is -1:
// a live level is not counted, only capped — HasMore says whether raw entries
// follow the window and NextOffset is where the next page starts.
type LiveBrowsePage struct {
	Category   string       `json:"category"`
	SourceID   string       `json:"source_id"`
	Directory  string       `json:"directory"`
	Offset     int          `json:"offset"`
	NextOffset int          `json:"next_offset"`
	PageSize   int          `json:"page_size"`
	Total      int          `json:"total"`
	HasMore    bool         `json:"has_more"`
	Live       bool         `json:"live"`
	SourceKind string       `json:"source_kind,omitempty"`
	Items      []BrowseItem `json:"items"`
}

// liveBrowseKey identifies one window; the limit participates because it
// changes both the answer and NextOffset.
type liveBrowseKey struct {
	sourceID string
	dir      string
	offset   int
	limit    int
}

// liveFlight is one shared compute: waiters read page/err after wg.Wait, which
// the leader orders before Done, mirroring browseFlight. done and at are guarded
// by Service.liveMu; page and err by the wait group's happens-before edge.
type liveFlight struct {
	wg   sync.WaitGroup
	page LiveBrowsePage
	err  error
	done bool
	at   time.Time
}

// LiveBrowse lists one directory level of a cloud source on demand.
// refresh skips the TTL window (but not coalescing) for the console's reload
// button. The call never takes sourceMu: token rotation it triggers is
// persisted asynchronously so a scan's commit phase cannot stall the page.
func (s *Service) LiveBrowse(ctx context.Context, sourceID, dir string, offset, limit int, refresh bool) (LiveBrowsePage, error) {
	dir = strings.Trim(dir, "/")
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = liveBrowseDefaultLimit
	} else if limit > liveBrowseMaxLimit {
		limit = liveBrowseMaxLimit
	}
	key := liveBrowseKey{sourceID: sourceID, dir: dir, offset: offset, limit: limit}

	fresh := &liveFlight{}
	fresh.wg.Add(1)
	s.liveMu.Lock()
	if s.liveCache == nil {
		s.liveCache = map[liveBrowseKey]*liveFlight{}
	}
	if f, ok := s.liveCache[key]; ok {
		// An in-flight window is always joined (a double-clicked reload costs one
		// request, not two); a finished one is served only inside the TTL, unless
		// the caller asked to refresh past it.
		if !f.done || (!refresh && time.Since(f.at) < liveBrowseTTL) {
			s.liveMu.Unlock()
			f.wg.Wait()
			return f.page, f.err
		}
	}
	for len(s.liveCache) >= liveBrowseCacheMax {
		// Evict an in-flight window first (a page nobody can read yet is the
		// cheapest loss), otherwise the finished page that completed longest ago.
		var drop liveBrowseKey
		var dropAt time.Time
		var found bool
		for k, f := range s.liveCache {
			if !f.done {
				drop, found = k, true
				break
			}
			if !found || f.at.Before(dropAt) {
				drop, dropAt, found = k, f.at, true
			}
		}
		if !found {
			break
		}
		delete(s.liveCache, drop)
	}
	s.liveCache[key] = fresh
	s.liveMu.Unlock()

	go func() {
		// Detach from the requesting client: this caller disconnecting must not
		// blank the page for everyone coalesced onto the same walk.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), liveComputeTimeout)
		defer cancel()
		fresh.page, fresh.err = s.liveBrowseCompute(cctx, key)
		s.liveMu.Lock()
		fresh.done, fresh.at = true, time.Now()
		if fresh.err != nil && s.liveCache[key] == fresh {
			// A failure is not worth serving from the TTL: the next caller
			// retries the network instead of re-joining a doomed window.
			delete(s.liveCache, key)
		}
		s.liveMu.Unlock()
		fresh.wg.Done()
	}()
	fresh.wg.Wait()
	return fresh.page, fresh.err
}

// liveBrowseCompute performs one window: build the source's client, page the
// listing, sort folders first, keep audio files, and join indexed tracks by
// exact rel_path so already-scanned entries stay fully rendered and playable.
func (s *Service) liveBrowseCompute(ctx context.Context, key liveBrowseKey) (LiveBrowsePage, error) {
	page := LiveBrowsePage{Category: "folders", SourceID: key.sourceID, Directory: key.dir,
		Offset: key.offset, NextOffset: key.offset, PageSize: key.limit, Total: -1, Live: true, Items: []BrowseItem{}}
	m, err := s.GetMount(key.sourceID)
	if err != nil {
		return page, err
	}
	page.SourceKind = m.Kind
	if m.Kind != kindBaidu && m.Kind != kindWebDAV {
		return page, fmt.Errorf("%w：%s", ErrLiveBrowseUnsupported, m.Kind)
	}
	// A Baidu mount's remote_path is the source's root: the live view resolves
	// from there, so opening a source lands inside the picked collection instead
	// of the account root where courses and software sit beside the music. An
	// empty remote_path still means the whole account, and WebDAV clients are
	// already rooted at their share path. The track join below keeps full
	// account-relative paths on purpose — the scan recorded rel_path against
	// the account root.
	prefix := ""
	if m.Kind == kindBaidu {
		prefix = strings.Trim(strings.ReplaceAll(m.RemotePath, "\\", "/"), "/")
	}
	fullDir, err := liveScopedPath(prefix, key.dir)
	if err != nil {
		return page, err
	}
	client, err := remoteClientFor(s, m)
	if err != nil {
		return page, err
	}
	defer client.Close()
	var before string
	if bc, ok := client.(*baiduClient); ok {
		before = bc.Token().AccessToken
	}

	entries, hasMore, err := liveListWindow(ctx, client, fullDir, key.offset, key.limit)
	if err != nil {
		return page, err
	}
	page.HasMore = hasMore
	page.NextOffset = key.offset + len(entries)

	folders := make([]RemoteEntry, 0, len(entries))
	files := make([]RemoteEntry, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name, ".") {
			continue
		}
		if e.IsDir {
			folders = append(folders, e)
			continue
		}
		ext := strings.ToLower(path.Ext(e.Name))
		if audioExts[ext] || ext == ".cue" {
			files = append(files, e)
		}
	}
	sort.SliceStable(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
	sort.SliceStable(files, func(i, j int) bool { return files[i].Name < files[j].Name })

	rel := func(e RemoteEntry) string { return strings.Trim(strings.ReplaceAll(e.Path, "\\", "/"), "/") }
	// Drill identity rides the frame mount-relative, so the next click and the
	// breadcrumb walk the collection rather than the raw account path.
	unscope := func(p string) string {
		if prefix == "" {
			return p
		}
		return strings.Trim(strings.TrimPrefix(p, prefix), "/")
	}
	byPath := make(map[string]Track, len(files))
	paths := make([]string, 0, len(files))
	for _, e := range files {
		paths = append(paths, rel(e))
	}
	if err := s.tracksByRelPath(key.sourceID, paths, byPath); err != nil {
		return page, err
	}

	for _, e := range folders {
		childRel := rel(e)
		page.Items = append(page.Items, BrowseItem{
			Kind: "folder", Name: e.Name, Value: unscope(childRel), Directory: unscope(childRel),
			SourceID: key.sourceID, SourceKind: m.Kind, MTime: e.Mtime.Unix(),
		})
	}
	for _, e := range files {
		p := rel(e)
		if t, ok := byPath[p]; ok {
			track := t
			page.Items = append(page.Items, BrowseItem{
				Kind: "track", Name: displayName(track.Title, e.Name), Value: track.ID,
				SourceID: key.sourceID, Directory: key.dir, SourceKind: m.Kind, Track: &track,
			})
			continue
		}
		page.Items = append(page.Items, BrowseItem{
			Kind: "file", Name: e.Name, Value: unscope(p), SourceID: key.sourceID,
			Directory: key.dir, SourceKind: m.Kind, Size: e.Size, MTime: e.Mtime.Unix(),
		})
	}
	if bc, ok := client.(*baiduClient); ok {
		if tok := bc.Token(); tok.AccessToken != before {
			s.persistBaiduTokenAsync(key.sourceID, tok)
		}
	}
	return page, nil
}

// liveScopedPath resolves a requested live directory inside the source's root.
// path.Join's cleaning can quietly walk a "../" out of the prefix, so the
// result is verified to stay inside it before anything is asked upstream; an
// escape is a config-shaped 400, not an upstream call.
func liveScopedPath(prefix, dir string) (string, error) {
	if prefix == "" {
		return dir, nil
	}
	// Callers historically pass two dialects of the same location: the live view
	// itself walks mount-relative (one click at a time from the source root), while
	// the album page hands over the common prefix of the index rows, which is
	// account-absolute because the scan recorded rel_path against the account root.
	// Re-prefixing the second one yields /music/albums/music/albums — a directory
	// that never exists, which is exactly why "open folder" from an album landed on
	// a blank page. Anything already inside the scope is accepted as-is.
	clean := strings.Trim(strings.ReplaceAll(dir, "\\", "/"), "/")
	if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
		return clean, nil
	}
	joined := strings.TrimPrefix(path.Join("/", prefix, dir), "/")
	if joined != prefix && !strings.HasPrefix(joined, prefix+"/") {
		return "", RemoteConfigErrorf("实时目录超出了音乐源的挂载范围")
	}
	return joined, nil
}

// liveListWindow fetches one raw window. RemotePager sources answer it with a
// single request; others (WebDAV) list the directory and slice, which is the
// exact call the walk already made per directory. A failed fetch is reported
// verbatim: the operator sees the upstream's own reason, not a blank page.
func liveListWindow(ctx context.Context, client RemoteClient, dir string, offset, limit int) ([]RemoteEntry, bool, error) {
	if pg, ok := client.(RemotePager); ok {
		return pg.ListPage(ctx, dir, offset, limit)
	}
	all, err := client.List(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	if offset > len(all) {
		offset = len(all)
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	return all[offset:end], end < len(all), nil
}

// tracksByRelPath loads full Track rows for exact rel_paths of one source,
// chunked so the IN list stays inside SQLite's variable budget.
func (s *Service) tracksByRelPath(sourceID string, paths []string, out map[string]Track) error {
	for start := 0; start < len(paths); start += liveTrackChunk {
		end := min(start+liveTrackChunk, len(paths))
		chunk := paths[start:end]
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, sourceID)
		for _, p := range chunk {
			args = append(args, p)
		}
		rows, err := s.reader().Query(`SELECT `+trackCols+` FROM tracks WHERE source_id=? AND rel_path IN (`+marks+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			t, err := scanTrack(rows)
			if err != nil {
				rows.Close()
				return err
			}
			out[t.RelPath] = t
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// displayName keeps an indexed track's title but falls back to the file name
// for rows the probe could not tag (remote titles are empty by design there).
func displayName(title, fileName string) string {
	if strings.TrimSpace(title) != "" {
		return title
	}
	return fileName
}

// clearLiveCache drops every retained window. BumpLibraryGeneration calls it:
// a catalog write (a scan commit, a metadata change) is exactly the moment a
// live page's track join goes stale, and dropping a ≤256-entry map is cheap
// enough for the hot path.
func (s *Service) clearLiveCache() {
	s.liveMu.Lock()
	if len(s.liveCache) > 0 {
		s.liveCache = map[liveBrowseKey]*liveFlight{}
	}
	s.liveMu.Unlock()
}
