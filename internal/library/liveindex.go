package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"hifihub/server/internal/media"

	"github.com/google/uuid"
)

// On-demand single-track indexing for live cloud folders. A Baidu Netdisk
// source answers its folder tree live even when no scan ever completed; when
// the listener picks an audio file (or a few folders) that the index has not
// catalogued yet, this path probes just those files, writes or reuses their
// tracks rows, invalidates the browse caches and returns real track IDs so the
// existing queue / playlist / playback pipeline can take over.
//
// Only Baidu Netdisk is in scope: WebDAV keeps its inert live rows. Every
// track is described and committed on its own, so one unreadable file does not
// sink the rest of the selection; the caller receives per-item errors plus a
// failed counter and can still queue whatever succeeded.
const (
	liveIndexMaxPaths       = 200
	liveIndexMaxFolders     = 50
	liveIndexMaxFiles       = 200
	liveIndexMaxWalkDirs    = 200
	liveIndexMaxWalkEntries = 20000
	liveIndexMaxDepth       = 16
	liveIndexListWindow     = 1000
)

// liveIndexFileTimeout bounds ONE candidate file's Stat + describeRemote, the two
// calls that touch the network per file. On-demand indexing is user-facing: a
// listener tapped play and is waiting, so a single file that stalls on a dead dlink
// or a never-draining socket must fail on its own (a per-item error) rather than
// hold the batch — and the per-source scan lock — hostage. 2 minutes is generous for
// a stat + a 64 KiB head probe + Range tag reads, and it dominates the materialise
// timeout (remoteMaterializeTimeout) that describeRemote may nest inside it, so an
// Ogg/MP4 that must still be downloaded is capped here too. A variable so tests can
// shrink it and drive the timeout path without a two-minute wait.
var liveIndexFileTimeout = 2 * time.Minute

// ErrLiveIndexUnsupported marks a source kind that cannot index live entries
// on demand. The API layer maps it to 400 live_index_unsupported.
var ErrLiveIndexUnsupported = errors.New("仅百度网盘支持按需入库音频")

// LiveIndexItem reports one selected file (or a directory that could not be
// listed). Value stays mount-relative like the live browse items so the
// console can match it back to its selection tokens.
type LiveIndexItem struct {
	Value   string `json:"value"`
	Name    string `json:"name,omitempty"`
	TrackID string `json:"track_id,omitempty"`
	Track   *Track `json:"track,omitempty"`
	Error   string `json:"error,omitempty"`
}

// LiveIndexReply lists every indexed or reused track in selection order.
// Truncated means a folder selection hit a walk/size cap before every audio
// file was collected; Failed counts unreadable files and folders.
type LiveIndexReply struct {
	SourceID  string          `json:"source_id"`
	Items     []LiveIndexItem `json:"items"`
	TrackIDs  []string        `json:"track_ids"`
	Failed    int             `json:"failed"`
	Truncated bool            `json:"truncated,omitempty"`
}

type liveIndexCandidate struct {
	full  string // account-relative path stored as tracks.rel_path
	view  string // mount-relative path used by the live console
	entry RemoteEntry
	stat  bool
}

type liveIndexWalkDir struct {
	full  string
	view  string
	depth int
}

func liveItemView(prefix, full string) (string, bool) {
	full = strings.Trim(strings.ReplaceAll(full, "\\", "/"), "/")
	if prefix == "" {
		return full, full != ""
	}
	if full == prefix {
		return "", true
	}
	if !strings.HasPrefix(full, prefix+"/") {
		return "", false
	}
	return strings.TrimPrefix(full, prefix+"/"), true
}

func liveDirectChild(dir, full string) bool {
	if dir == "" {
		return full != "" && !strings.Contains(full, "/")
	}
	return strings.HasPrefix(full, dir+"/") && !strings.Contains(strings.TrimPrefix(full, dir+"/"), "/")
}

// rememberLiveMetadataTrack appends one resolved track to the album-grouping
// peer list without touching the directory hints: the hints stay at the
// snapshot the resolver was built from, so a batch evaluates every selected
// file against the same catalog state instead of drifting with selection order.
func rememberLiveMetadataTrack(r *metadataPathResolver, tr Track) {
	r.live = append(r.live, tr)
}

// IndexLiveTracks indexes selected live entries (explicit audio paths and/or
// folders walked recursively) of one Baidu Netdisk source. Existing rows are
// reused without touching the network, new files are probed and committed one
// track per short transaction, and unreadable items are reported per file.
func (s *Service) IndexLiveTracks(ctx context.Context, sourceID string, paths, directories []string) (LiveIndexReply, error) {
	reply := LiveIndexReply{SourceID: strings.TrimSpace(sourceID), Items: []LiveIndexItem{}, TrackIDs: []string{}}
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if reply.SourceID == "" {
		return reply, RemoteConfigErrorf("按需入库需要 source_id")
	}
	m, err := s.GetMount(reply.SourceID)
	if err != nil {
		return reply, err
	}
	if m.Kind != kindBaidu {
		return reply, fmt.Errorf("%w：%s", ErrLiveIndexUnsupported, m.Kind)
	}
	if len(paths) == 0 && len(directories) == 0 {
		return reply, RemoteConfigErrorf("未选择要入库的音频或文件夹")
	}
	if len(paths) > liveIndexMaxPaths {
		return reply, RemoteConfigErrorf("单次最多选择 %d 个音频文件", liveIndexMaxPaths)
	}
	if len(directories) > liveIndexMaxFolders {
		return reply, RemoteConfigErrorf("单次最多选择 %d 个文件夹", liveIndexMaxFolders)
	}

	prefix := strings.Trim(strings.ReplaceAll(m.RemotePath, "\\", "/"), "/")
	candidates := make([]liveIndexCandidate, 0, len(paths))
	seen := map[string]struct{}{}
	for _, raw := range paths {
		rel, ok := cleanRemotePath(raw)
		if !ok || rel == "" {
			return reply, RemoteConfigErrorf("音频路径无效：%s", raw)
		}
		if strings.HasPrefix(path.Base(rel), ".") {
			return reply, RemoteConfigErrorf("不能入库隐藏文件：%s", raw)
		}
		if !audioExts[strings.ToLower(path.Ext(rel))] {
			return reply, RemoteConfigErrorf("不是可入库的音频文件：%s", raw)
		}
		full, err := liveScopedPath(prefix, rel)
		if err != nil {
			return reply, err
		}
		if _, dup := seen[full]; dup {
			continue
		}
		seen[full] = struct{}{}
		candidates = append(candidates, liveIndexCandidate{full: full, view: rel, stat: true})
	}
	walk := make([]liveIndexWalkDir, 0, len(directories))
	for _, raw := range directories {
		rel, ok := cleanRemotePath(raw)
		if !ok || rel == "" {
			return reply, RemoteConfigErrorf("文件夹路径无效：%s", raw)
		}
		full, err := liveScopedPath(prefix, rel)
		if err != nil {
			return reply, err
		}
		walk = append(walk, liveIndexWalkDir{full: full, view: rel})
	}

	// The scan scheduler's per-source slot serializes this with scans and other
	// on-demand batches of the same source, so a scan's identity snapshot and
	// final commit can never race a freshly inserted tracks row. It touches no
	// progress state, so the scan card does not flicker while a batch runs.
	if !s.scheduler.lockSource(reply.SourceID) {
		return reply, fmt.Errorf("%w：该音乐源正在扫描或批量入库，请稍后再试", ErrLibraryBusy)
	}
	defer s.scheduler.unlockSource(reply.SourceID)

	client, err := remoteClientFor(s, m)
	if err != nil {
		return reply, err
	}
	defer client.Close()
	if bc, ok := client.(*baiduClient); ok {
		before := bc.Token().AccessToken
		defer func() {
			if tok := bc.Token(); tok.AccessToken != before {
				s.persistBaiduTokenAsync(reply.SourceID, tok)
			}
		}()
	}

	previous, err := s.ListTracks(reply.SourceID)
	if err != nil {
		return reply, err
	}
	byPath := make(map[string]Track, len(previous))
	for _, t := range previous {
		byPath[t.RelPath] = t
	}
	identities, err := s.scanIdentities(ctx, reply.SourceID)
	if err != nil {
		return reply, err
	}
	resolver := newMetadataPathResolver(previous)
	root := s.remoteDir(reply.SourceID)
	now := time.Now().Unix()
	truncated := false

	// Collect the audio files inside selected folders in a deterministic order:
	// files of a folder first (sorted by name), then its subfolders breadth
	// first. Listing failures stay per folder so the remaining selections can
	// still be indexed.
	walkedEntries := 0
	for head := 0; head < len(walk); head++ {
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		cur := walk[head]
		var entries []RemoteEntry
		offset := 0
		var listErr error
		for {
			if walkedEntries >= liveIndexMaxWalkEntries {
				truncated = true
				break
			}
			win, hasMore, err := liveListWindow(ctx, client, cur.full, offset, liveIndexListWindow)
			if err != nil {
				listErr = err
				break
			}
			if len(win) == 0 {
				break
			}
			entries = append(entries, win...)
			walkedEntries += len(win)
			offset += len(win)
			if !hasMore {
				break
			}
		}
		if listErr != nil {
			if ctx.Err() != nil {
				return reply, ctx.Err()
			}
			reply.Failed++
			reply.Items = append(reply.Items, LiveIndexItem{
				Value: cur.view, Name: path.Base(cur.view), Error: remoteDetail(listErr),
			})
			if truncated {
				break
			}
			continue
		}
		folders := make([]RemoteEntry, 0)
		files := make([]RemoteEntry, 0)
		for _, e := range entries {
			full, ok := cleanRemotePath(e.Path)
			if !ok || !liveDirectChild(cur.full, full) {
				continue
			}
			name := path.Base(full)
			if strings.HasPrefix(name, ".") {
				continue
			}
			view, ok := liveItemView(prefix, full)
			if !ok || view == "" {
				continue
			}
			norm := RemoteEntry{Path: full, Name: name, IsDir: e.IsDir, Size: e.Size, Mtime: e.Mtime}
			if e.IsDir {
				folders = append(folders, norm)
				continue
			}
			if !audioExts[strings.ToLower(path.Ext(name))] {
				continue
			}
			files = append(files, norm)
		}
		sort.SliceStable(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
		sort.SliceStable(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		for _, e := range files {
			if len(candidates) >= liveIndexMaxFiles {
				truncated = true
				break
			}
			if _, dup := seen[e.Path]; dup {
				continue
			}
			seen[e.Path] = struct{}{}
			view, _ := liveItemView(prefix, e.Path)
			candidates = append(candidates, liveIndexCandidate{full: e.Path, view: view, entry: e})
		}
		if truncated {
			break
		}
		if cur.depth >= liveIndexMaxDepth {
			if len(folders) > 0 {
				truncated = true
				break
			}
			continue
		}
		for _, e := range folders {
			if len(walk) >= liveIndexMaxWalkDirs {
				truncated = true
				break
			}
			view, ok := liveItemView(prefix, e.Path)
			if !ok || view == "" {
				continue
			}
			walk = append(walk, liveIndexWalkDir{full: e.Path, view: view, depth: cur.depth + 1})
		}
		if truncated {
			break
		}
	}
	reply.Truncated = truncated

	wrote := 0
	defer func() {
		if wrote == 0 {
			return
		}
		s.BumpLibraryGeneration()
		if err := s.RebuildArtistIndex(context.Background()); err != nil {
			slog.Warn("按需入库后重建歌手索引失败", "err", err)
		}
		if err := s.RebuildTrackKeys(context.Background()); err != nil {
			slog.Warn("按需入库后重建曲目键失败", "err", err)
		}
	}()

	appendTrack := func(view string, t Track) {
		copyTrack := t
		reply.Items = append(reply.Items, LiveIndexItem{
			Value: view, Name: path.Base(t.RelPath), TrackID: copyTrack.ID, Track: &copyTrack,
		})
		reply.TrackIDs = append(reply.TrackIDs, copyTrack.ID)
	}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		if existing, ok := byPath[c.full]; ok {
			appendTrack(c.view, existing)
			continue
		}
		pr, tags, entry, isDir, err := s.describeLiveCandidate(ctx, client, root, c, m.TextEncoding)
		if isDir {
			reply.Failed++
			reply.Items = append(reply.Items, LiveIndexItem{
				Value: c.view, Name: path.Base(c.full), Error: "该路径是文件夹",
			})
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return reply, ctx.Err()
			}
			reply.Failed++
			reply.Items = append(reply.Items, LiveIndexItem{
				Value: c.view, Name: path.Base(c.full), Error: remoteDetail(err),
			})
			continue
		}
		base := strings.TrimSuffix(path.Base(c.full), path.Ext(c.full))
		title := base
		if tags.Title != "" {
			title = tags.Title
		}
		title, artist, album, albumArtist := repairTrackText(title, tags.Artist, tags.Album, tags.AlbumArtist, c.full)
		oldIdentity, exists := identities[c.full]
		trackID, addedAt := oldIdentity.ID, oldIdentity.AddedAt
		if !exists {
			trackID, addedAt = "trk-"+uuid.NewString(), now
		}
		mtime := int64(0)
		if !entry.Mtime.IsZero() {
			mtime = entry.Mtime.UnixNano()
		}
		t := Track{
			ID: trackID, SourceID: reply.SourceID, Path: filepath.Join(root, filepath.FromSlash(c.full)),
			RelPath: c.full, AddedAt: addedAt, Title: title, Artist: artist, Album: album,
			Genre: tags.Genre, AlbumArtist: albumArtist, Composer: tags.Composer, Year: tags.Year,
			Compilation: tags.Compilation, DiscNumber: tags.DiscNumber, TrackNumber: tags.TrackNumber,
			Codec: pr.Codec, Container: pr.Container, Rate: pr.Rate, Channels: pr.Channels,
			Bits: pr.Bits, BitRate: pr.BitRate, TotalSamples: pr.TotalSamples, DurationMS: pr.DurationMS,
			Decodable: playableAt(pr), Convertible: convertibleOf(pr), Size: entry.Size, MtimeNS: mtime, ScannedAt: now,
		}
		resolver.apply(&t)
		resolver.groupAlbums([]*Track{&t})
		rememberLiveMetadataTrack(resolver, t)

		stored, err := s.commitLiveIndexTrack(ctx, &t)
		if err != nil {
			return reply, err
		}
		if stored.ID == t.ID {
			wrote++
		}
		byPath[stored.RelPath] = stored
		identities[stored.RelPath] = backupTrackIdentity{ID: stored.ID, SourceID: stored.SourceID, RelPath: stored.RelPath, AddedAt: stored.AddedAt}
		appendTrack(c.view, stored)
	}
	return reply, nil
}

// errLiveIndexTimeout is the per-item error a file earns when it exhausts its
// own liveIndexFileTimeout budget while the batch context is still alive. It is
// a distinct message because the fix differs from an upstream refusal: the file
// may well be readable, just not within the on-demand wait.
var errLiveIndexTimeout = errors.New("读取超时，请稍后重试或改用扫描入库")

// describeLiveCandidate runs the two network calls one candidate file needs —
// Stat (only for an explicit path selection, whose size/mtime are unknown) and
// describeRemote — under a per-file timeout so one stalled file cannot hold the
// batch or the per-source scan lock. It reports isDir separately because that is
// not a failure but a wrong-kind selection the caller words on its own.
//
// The parent ctx is checked distinctly from the file budget: a cancelled parent
// is returned verbatim so the caller aborts the whole batch, while a file that
// merely ran out of its own time becomes errLiveIndexTimeout and lets the rest
// of the selection proceed.
func (s *Service) describeLiveCandidate(ctx context.Context, client RemoteClient, root string, c liveIndexCandidate, encoding string) (media.ProbeResult, media.Tags, RemoteEntry, bool, error) {
	entry := c.entry
	fileCtx, cancelFile := context.WithTimeout(ctx, liveIndexFileTimeout)
	defer cancelFile()

	if c.stat {
		entry = RemoteEntry{Path: c.full, Name: path.Base(c.full)}
		st, serr := client.Stat(fileCtx, c.full)
		switch {
		case serr == nil && st.IsDir:
			return media.ProbeResult{}, media.Tags{}, entry, true, nil
		case serr == nil:
			entry.Size, entry.Mtime = st.Size, st.Mtime
		case ctx.Err() != nil:
			// The batch itself is being torn down; not a per-file failure.
			return media.ProbeResult{}, media.Tags{}, entry, false, ctx.Err()
		}
		// A stat error with the parent still alive is not fatal: describeRemote's
		// Open surfaces the real read failure (or succeeds) with the bare entry.
	}
	pr, tags, err := s.describeRemote(fileCtx, client, root, c.full, entry, encoding)
	if err != nil {
		if fileCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			err = errLiveIndexTimeout
		}
		return media.ProbeResult{}, media.Tags{}, entry, false, err
	}
	return pr, tags, entry, false, nil
}

// commitLiveIndexTrack writes one probed track in its own short transaction so
// a long batch never holds the single database connection across network
// probes. The row is re-checked under sourceMu: an already-present row (for
// example written by another handler) is returned untouched instead of
// colliding with the (source_id, rel_path) unique index.
func (s *Service) commitLiveIndexTrack(ctx context.Context, t *Track) (Track, error) {
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Track{}, err
	}
	defer tx.Rollback()
	existing, err := scanTrack(tx.QueryRowContext(ctx, `SELECT `+trackCols+` FROM tracks WHERE source_id=? AND rel_path=?`, t.SourceID, t.RelPath))
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Track{}, err
	}
	if err := s.upsertTrack(ctx, tx, *t); err != nil {
		return Track{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO track_identities(id,source_id,rel_path,added_at) VALUES(?,?,?,?)
		ON CONFLICT(source_id,rel_path) DO UPDATE SET id=excluded.id,added_at=excluded.added_at`,
		t.ID, t.SourceID, t.RelPath, t.AddedAt); err != nil {
		return Track{}, err
	}
	if err := tx.Commit(); err != nil {
		return Track{}, err
	}
	return *t, nil
}
