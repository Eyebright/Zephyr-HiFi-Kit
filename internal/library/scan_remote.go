package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/media"

	"github.com/google/uuid"
)

// maxRemoteTagFetch caps how much of one file this scan will download just to read
// its tags. Ogg and MP4 store their tags through a path-based reader (audiometa), so a
// remote Vorbis or ALAC file has to be materialised to be described at all. Downloading
// a 2 GB concert recording per album would turn a scan into a backup job, so anything
// above this limit is indexed from its file name instead, and the row keeps a zero
// duration rather than a wrong one.
const maxRemoteTagFetch = 64 << 20

const (
	// remoteMaterializeTimeout bounds the whole download-for-tags of ONE file.
	// The 2026-12 hang held the per-source scan lock forever because nothing
	// bounded this copy; 5 minutes leaves headroom over a 64 MiB cap at a
	// sustained ~250 KiB/s (a slow but live link finishes), while a dead or
	// lying source fails the file instead of the scan. It is far below the
	// scratch janitor's stale-file threshold, so a live temp file can never be
	// collected mid-copy.
	remoteMaterializeTimeout = 5 * time.Minute
	// remoteMaterializeChunk is one window of the bounded copy. Large enough
	// that a 64 MiB cap costs ~128 Range requests instead of thousands, small
	// enough that a ctx cancellation lands within one chunk.
	remoteMaterializeChunk = 512 << 10
)

// remoteClientFor builds the client one cloud scan talks through. It exists as a
// seam: tests hand in a fake client to drive the walk's failure paths without a
// live share; production always constructs the mounted source's own client.
var remoteClientFor = func(s *Service, m Mount) (RemoteClient, error) { return s.mountedCloudClient(m) }

// ErrScanFailureRate means the walk stopped itself because too large a share of
// the cloud source's audio files could not be read. The cause sits on the source
// (an expired authorization, upstream risk control), not on the files, and a walk
// that keeps going over hundreds of thousands of entries only burns quota and
// hours. The auto scanner recognises this sentinel and delays that one source's
// next attempt instead of re-running the same hopeless walk on every tick.
var ErrScanFailureRate = errors.New("网盘扫描读取失败率过高，已中止本轮")

const (
	// remoteFailSamples is how many describe attempts the breaker watches
	// before it is allowed to judge: a handful of unreadable files in an
	// otherwise healthy folder is a normal scan result, not an outage.
	remoteFailSamples = 50
	// remoteFailPercent is the share of watched attempts that must have
	// failed for the round to be aborted. 90 leaves room for a source that is
	// mostly fine yet carries one broken folder of unreadable files.
	remoteFailPercent = 90
)

// scanRemoteChanges indexes one WebDAV folder.
//
// It shares nothing with the local/SMB walk except the commit rules, because the two
// differ in every cheap assumption the local walk makes: there is no inode to compare,
// no directory to stat twice for safety, no sidecar cover to read, and a listing that
// failed halfway means "unknown", never "gone". What is reused on purpose is the identity
// table (so a re-added source keeps added_at), the album grouping pass, and the batched
// commits, so a long walk over a slow uplink still leaves the library usable.
//
// Covers, CUE sheets, MQA detection and DSD-over-HTTP are out of scope for a remote
// source: they all need either a local file or a full download, and the alternative is a
// scan that silently produces a half-described library. Files in those formats are counted
// in ScanResult.Skipped and reported to the user as such.
// scanRemoteChanges runs with s.metadataMu held by scanChanges, which is the only
// caller: the lock spans the whole walk for every source kind, so a remote scan and a
// local scan cannot overlap and fight over the single database connection.
func (s *Service) scanRemoteChanges(ctx context.Context, m Mount, full bool) (ScanResult, error) {
	result := ScanResult{}
	if err := ctx.Err(); err != nil {
		return ScanResult{}, err
	}
	id := m.ID
	client, err := remoteClientFor(s, m)
	if err != nil {
		return ScanResult{}, err
	}
	defer client.Close()

	byPath, err := s.scanIdentities(ctx, id)
	if err != nil {
		return ScanResult{}, err
	}
	previous, err := s.ListTracks(id)
	if err != nil {
		return ScanResult{}, err
	}
	remaining := make(map[string]Track, len(previous))
	for _, t := range previous {
		remaining[t.RelPath] = t
	}
	// ign carries mounts.ignore_dirs. A remote walk has no directory to refuse, so the
	// list is applied per listed file inside the callback, and the rows it leaves behind in
	// remaining are filed as excluded by the classification pass near the commit.
	ign := parseIgnoreDirs(m.IgnoreDirs)
	excluded := map[string]Track{}
	s.progUpdateFor(id, func(p *ScanProgress) {
		p.SourceID, p.Running, p.Phase = id, true, "walking"
		p.TotalEstimate, p.StartedAt = len(previous), time.Now().Unix()
		p.Walked, p.Added, p.Updated, p.Unchanged, p.Removed, p.CoversFilled, p.Deferred, p.Error, p.FileError = 0, 0, 0, 0, 0, 0, 0, "", ""
	})
	now := time.Now().Unix()
	root := s.remoteDir(id)
	changed := []Track{}
	batch := []Track{}

	// flush commits what the walk has described so far in its own short transaction.
	// The database is a single connection, so a walk that holds it open across
	// thousands of range requests would freeze every other handler.
	flush := func(rows []Track) error {
		if len(rows) == 0 {
			return nil
		}
		s.sourceMu.Lock()
		defer s.sourceMu.Unlock()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, t := range rows {
			if err := s.upsertTrack(ctx, tx, t); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	// deferFile keeps the existing row: a folder that timed out this round is not a
	// folder whose files were deleted. The first failure of the walk is kept verbatim
	// and published once — to the log and to the live progress — because thousands of
	// silent defers otherwise read as a scan that is merely slow, while the answer to
	// "why" sits in nobody's reach. Later failures only move the counter; the cause of
	// one broken share is the same file after file.
	var firstFileErr error
	deferFile := func(rel string, cause error) {
		delete(remaining, rel)
		result.Deferred++
		if firstFileErr == nil {
			firstFileErr = cause
			detail := rel + ": " + remoteDetail(cause)
			slog.Warn("网盘扫描：音频文件读取失败（本轮首个）", "mount", id, "detail", detail)
			s.progUpdateFor(id, func(p *ScanProgress) { p.Deferred++; p.FileError = detail })
			return
		}
		s.progUpdateFor(id, func(p *ScanProgress) { p.Deferred++ })
	}

	_, walkErr := client.ListTree(ctx, func(e RemoteEntry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, ok := cleanRemotePath(e.Path)
		if !ok {
			// The client already refuses paths outside the folder; a name that
			// still looks like an escape is a server bug and gets dropped rather
			// than written into a path we later join locally.
			result.Skipped++
			return nil
		}
		// The exclusion list is about folders, so it applies both to the directory
		// entries a listing answers with and to the files beneath them. An excluded
		// file is never opened or described, which is the saving a remote source gets
		// from the setting; its folders are still listed, because pruning the walk
		// would mean teaching every remote client the list.
		if !ign.empty() && (e.IsDir && ign.dir(rel) || !e.IsDir && ign.file(rel)) {
			return nil
		}
		ext := strings.ToLower(path.Ext(e.Name))
		if !audioExts[ext] {
			result.Skipped++
			s.progUpdateFor(id, func(p *ScanProgress) { p.Walked++ })
			return nil
		}
		result.Count++
		s.progUpdateFor(id, func(p *ScanProgress) { p.Walked++ })
		old, live := remaining[rel]
		delete(remaining, rel)
		mtime := int64(0)
		if !e.Mtime.IsZero() {
			mtime = e.Mtime.UnixNano()
		}
		if !full && live && mtime != 0 && old.MtimeNS == mtime && old.Size == e.Size {
			result.Unchanged++
			return nil
		}
		trackPath := filepath.Join(root, filepath.FromSlash(rel))
		pr, tags, err := s.describeRemote(ctx, client, root, rel, e, m.TextEncoding)
		if err != nil {
			if ctx.Err() != nil {
				// The walk is on its way out already: this file is not a failure
				// sample, and the breaker must not judge a cancelled scan by it.
				return ctx.Err()
			}
			deferFile(rel, err)
			// The breaker needs a real sample before it judges, then it judges
			// harshly: past remoteFailSamples attempts, if nearly all of them
			// failed there is no point walking the remaining hundred thousand
			// entries of the same broken answer.
			attempts := result.Deferred + result.Added + result.Updated
			if attempts >= remoteFailSamples && result.Deferred*100 >= attempts*remoteFailPercent {
				return fmt.Errorf("%w：%d/%d 个音频文件无法读取", ErrScanFailureRate, result.Deferred, attempts)
			}
			return nil
		}
		base := strings.TrimSuffix(e.Name, path.Ext(e.Name))
		title := base
		if tags.Title != "" {
			title = tags.Title
		}
		title, artist, album, albumArtist := repairTrackText(title, tags.Artist, tags.Album, tags.AlbumArtist, rel)
		oldIdentity, exists := byPath[rel]
		trackID, addedAt := oldIdentity.ID, oldIdentity.AddedAt
		if !exists {
			trackID, addedAt = "trk-"+uuid.NewString(), now
		}
		t := Track{
			ID: trackID, SourceID: id, Path: trackPath, RelPath: rel, AddedAt: addedAt,
			Title: title, Artist: artist, Album: album, Genre: tags.Genre,
			AlbumArtist: albumArtist, Composer: tags.Composer, Year: tags.Year,
			Compilation: tags.Compilation, DiscNumber: tags.DiscNumber, TrackNumber: tags.TrackNumber,
			Codec: pr.Codec, Container: pr.Container, Rate: pr.Rate, Channels: pr.Channels,
			Bits: pr.Bits, BitRate: pr.BitRate, TotalSamples: pr.TotalSamples, DurationMS: pr.DurationMS,
			Decodable: playableAt(pr), Convertible: convertibleOf(pr), Size: e.Size, MtimeNS: mtime, ScannedAt: now,
			// MQA stays unchecked: detecting it needs the first seconds of PCM, which
			// over this link means downloading the track to learn one flag.
		}
		changed = append(changed, t)
		batch = append(batch, t)
		if live {
			result.Updated++
		} else {
			result.Added++
		}
		if len(batch) >= 400 {
			if err := flush(batch); err != nil {
				return err
			}
			batch = batch[:0]
		}
		return nil
	})
	if walkErr != nil {
		if errors.Is(walkErr, ErrScanFailureRate) {
			// The breaker abort is the one walk error the operator wants as an
			// explicit state, not as a detail line on a mostly-successful scan:
			// commit what was described, keep every unseen row (the walk stopped
			// early, so deletions are not on the table this round), and hand the
			// sentinel to the scheduler for its backoff. The mount keeps its
			// mounted status on purpose: an error status would reject the manual
			// 更新扫描 the message just invited, until a full reconnect.
			if len(batch) > 0 {
				if ferr := flush(batch); ferr != nil {
					slog.Warn("网盘熔断中止时提交已读曲目失败", "mount", id, "err", ferr)
				}
			}
			if len(changed) > 0 {
				// Committed rows moved the catalog even though the walk stopped: the
				// durable folder snapshots must not keep answering pre-abort counts.
				// The keys rebuild is deliberately not run here (the round is already
				// over); browse falls back to the UDFs until the next scan, exactly
				// like every other half-finished rebuild window.
				s.BumpLibraryGeneration()
			}
			s.saveBaiduToken(id, client)
			attempts := result.Deferred + result.Added + result.Updated
			msg := fmt.Sprintf("网盘读取失败率过高，扫描已中止：%d/%d 个音频文件无法读取", result.Deferred, attempts)
			if firstFileErr != nil {
				msg += fmt.Sprintf("；首个失败：%s", remoteDetail(firstFileErr))
			}
			msg += "；该源后续定时扫描将自动退避，检查网盘授权/账号状态后可随时手动发起更新扫描"
			slog.Warn("网盘扫描触发失败率熔断", "mount", id, "deferred", result.Deferred, "attempts", attempts)
			s.progUpdateFor(id, func(p *ScanProgress) { p.Error = msg })
			return result, fmt.Errorf("%w：%s", ErrScanFailureRate, msg)
		}
		// A walk that could not even list the mounted folder is a broken source, and
		// the caller must see the real reason: that is what puts "网盘拒绝了账号或密码"
		// on the card instead of a successful scan of nothing.
		if result.Added == 0 && result.Updated == 0 && result.Unchanged == 0 && client.Incomplete() {
			return result, walkErr
		}
		// Partial progress is still progress: what was described is committed below,
		// and the failure is carried out as the scan's detail text.
		s.progUpdateFor(id, func(p *ScanProgress) { p.Error = remoteDetail(walkErr) })
	}
	// A long walk may have triggered a token refresh inside the client; persist the
	// current token so the next scan (or play) does not have to refresh again.
	s.saveBaiduToken(id, client)
	if result.Deferred > 0 && result.Added == 0 && result.Updated == 0 && result.Unchanged == 0 {
		msg := fmt.Sprintf("网盘扫描失败：%d 个音频文件本轮都无法读取", result.Deferred)
		if firstFileErr != nil {
			msg += fmt.Sprintf("；首个失败：%s", remoteDetail(firstFileErr))
		}
		return ScanResult{}, errors.New(msg)
	}
	if len(batch) > 0 {
		if err := flush(batch); err != nil {
			return ScanResult{}, err
		}
	}

	// Rows the exclusion list covers are settled before the certainty rules below, which
	// are about files the walk could not confirm: an excluded folder needs no confirmation,
	// the user named it. Filing them apart keeps Removed meaning "gone from the share" and
	// keeps the empty-source guard judging only the rows the walk genuinely missed.
	if !ign.empty() {
		for rel, t := range remaining {
			if ign.file(rel) {
				excluded[rel] = t
				delete(remaining, rel)
			}
		}
	}
	result.Ignored = len(excluded)

	// Deletions need certainty. A walk that was truncated, or that skipped a folder it
	// could not list, has not seen every file, so everything still unaccounted for is
	// treated as unchanged and kept.
	if client.Incomplete() {
		result.Unchanged += len(remaining)
		remaining = map[string]Track{}
	}
	// What survives the keep-all above is a complete listing with no audio file at
	// all while the index still holds rows: the same not-a-deletion-order guard the
	// local walk applies, because an empty share answers a mount that moved, not a
	// user who deleted their library.
	if len(remaining) > 0 && result.Added == 0 && result.Updated == 0 && result.Unchanged == 0 {
		s.setStatus(id, StatusError, fmt.Sprintf("扫描未发现任何音频文件，已保留 %d 条曲目索引", len(remaining)), 0)
		return ScanResult{}, fmt.Errorf("%w：网盘目录本轮没有发现任何音频文件，但曲库仍有 %d 条曲目，为防误删已全部保留。请确认网盘可访问后重新连接该源再扫描；若确已清空该目录，请移除并重新添加此音乐源", ErrEmptySource, len(remaining))
	}
	result.Removed = len(remaining)
	s.progUpdateFor(id, func(p *ScanProgress) {
		p.Phase = "writing"
		p.Added, p.Updated, p.Removed = result.Added, result.Updated, result.Removed
	})

	resolver := metadataScanResolver(previous, changed, remaining)
	updated := make([]*Track, len(changed))
	for i := range changed {
		resolver.apply(&changed[i])
		updated[i] = &changed[i]
	}
	resolver.groupAlbums(updated)

	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScanResult{}, err
	}
	defer tx.Rollback()
	if err := rememberTrackIdentities(ctx, tx, id); err != nil {
		return ScanResult{}, err
	}
	for _, t := range remaining {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE id=?`, t.ID); err != nil {
			return ScanResult{}, err
		}
	}
	// Same statement as a file that left the share, and the same reach: only the tracks row
	// goes, so favourites, playlist items and play history keep their stored metadata and
	// track_identities keeps the id for the day the list is emptied.
	for _, t := range excluded {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE id=?`, t.ID); err != nil {
			return ScanResult{}, err
		}
	}
	for _, t := range changed {
		if err := s.upsertTrack(ctx, tx, t); err != nil {
			return ScanResult{}, err
		}
	}
	repaired, err := s.repairStoredTags(ctx, tx)
	if err != nil {
		return ScanResult{}, err
	}
	result.TagsRepaired = repaired
	if err := rememberTrackIdentities(ctx, tx, id); err != nil {
		return ScanResult{}, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return ScanResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mounts SET last_scan=?,scan_result=? WHERE id=?`, time.Now().Unix(), string(encoded), id); err != nil {
		return ScanResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ScanResult{}, err
	}
	if len(changed) > 0 || result.Removed > 0 || result.Ignored > 0 || result.TagsRepaired > 0 {
		if err := s.RebuildArtistIndex(ctx); err != nil {
			slog.Warn("rebuild artist index", "err", err)
		}
		if err := s.RebuildTrackKeys(ctx); err != nil {
			slog.Warn("rebuild track keys", "err", err)
		}
	}
	// A remote walk is where a netdisk mirror of the NAS shows up, so the duplicate-folder
	// review list is rebuilt here too, under the same "rows moved" guard the local walk uses.
	if result.Added > 0 || result.Removed > 0 || result.Ignored > 0 {
		if _, err := s.RefreshDupDirs(ctx); err != nil {
			slog.Warn("重复目录复核清单刷新失败", "err", err)
		}
	}
	// Same advisory hand-off as a local scan: a WebDAV source's albums are filled from the
	// user's own files first, which for a remote share means whatever the scan already read,
	// and only then from the online levels.
	if _, err := s.EnqueueCoverJobs(ctx); err != nil {
		slog.Warn("专辑封面补全入队失败", "err", err)
	}
	return result, walkErr
}

// describeRemote reads just enough of one remote file to index it: the head for the
// format, then the metadata block for the tags. A Vorbis or MP4 container needs a real
// path for its tag reader; those are first tried with Range-only container parsing, and
// downloaded only when that cannot yield tags, and only within the size cap.
func (s *Service) describeRemote(ctx context.Context, client RemoteClient, root, rel string, e RemoteEntry, encoding string) (media.ProbeResult, media.Tags, error) {
	obj, err := client.Open(ctx, e.Path)
	if err != nil {
		return media.ProbeResult{}, media.Tags{}, err
	}
	defer obj.Close()
	size := obj.Size()
	if size <= 0 {
		size = e.Size
	}
	pr, err := media.ProbeReader(obj, size)
	if err != nil {
		return media.ProbeResult{}, media.Tags{}, err
	}
	tags, err := media.ReadTagsReader(obj, size, encoding)
	if errors.Is(err, media.ErrLocalFileRequired) {
		// Before downloading the file, try a Range-only parse of the container:
		// MP4 and Ogg carry their tags in moov/ilst or the second Ogg packet, and
		// both are reachable with a handful of positioned reads. Only when that
		// parse fails (unknown mapping, corrupt layout, budget exceeded) does the
		// expensive materialisation path run.
		if rtags, durMS, rerr := media.ReadTagsRange(obj, size, encoding); rerr == nil {
			if durMS > 0 && pr.DurationMS == 0 {
				pr.DurationMS = durMS
				if pr.BitRate == 0 {
					pr.BitRate = int(size * 8000 / int64(durMS))
				}
			}
			return pr, rtags, nil
		}
		return s.describeRemoteMaterialized(ctx, client, root, rel, e, pr, size, encoding)
	}
	if err != nil {
		// A container we can identify but not parse still belongs in the library:
		// the local walk behaves the same way, and the row is rebuilt on the next
		// tag repair pass.
		tags = media.Tags{}
	}
	return pr, tags, nil
}

// describeRemoteMaterialized downloads one file into the source's scratch directory to
// read tags the path-based reader needs, then removes it. The scratch copy is not a
// cache: keeping remote files here would double the disk the library needs.
//
// The copy is bounded three ways, all a reaction to the 2026-12 hang where an
// unbounded io.Copy against a never-EOF remote object grew a temp file past 1 GiB
// and pinned the scan lock forever: a total-duration timeout, a byte ceiling that is
// the smaller of the declared size and maxRemoteTagFetch, and a per-chunk ctx check.
// Every failure, timeout and cancellation path closes and removes the temp file, and
// the byte count actually written is verified against the expected size before the
// file is trusted.
func (s *Service) describeRemoteMaterialized(ctx context.Context, client RemoteClient, root, rel string, e RemoteEntry, pr media.ProbeResult, size int64, encoding string) (media.ProbeResult, media.Tags, error) {
	if size <= 0 || size > maxRemoteTagFetch {
		return pr, media.Tags{}, nil
	}
	// Crash residue (the >1 GiB tags-*.mp4 the 2026-12 hang left behind) is swept
	// by the scratch janitor, which the server starts once at boot; this path only
	// owns the temp file it creates here and removes it on every return below.
	if err := os.MkdirAll(root, 0o755); err != nil {
		return pr, media.Tags{}, err
	}
	tmp, err := os.CreateTemp(root, "tags-*"+filepath.Ext(filepath.FromSlash(rel)))
	if err != nil {
		return pr, media.Tags{}, err
	}
	tmpName := tmp.Name()
	// One defer owns cleanup for EVERY return below, including the ctx timeout and
	// the byte-count mismatch: close is idempotent enough (a second Close on an
	// *os.File returns an error we drop) and Remove is a no-op if the file is gone.
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	defer cleanup()

	// Bound the whole download, independent of whatever deadline the caller set.
	copyCtx, cancel := context.WithTimeout(ctx, remoteMaterializeTimeout)
	defer cancel()

	obj, err := client.Open(copyCtx, e.Path)
	if err != nil {
		return pr, media.Tags{}, err
	}
	defer obj.Close()

	written, err := copyRemoteBounded(copyCtx, tmp, obj, size)
	if err != nil {
		return pr, media.Tags{}, err
	}
	if written != size {
		// The source advertised one length and served another: a truncated body
		// would be read as a corrupt file by audiometa, so treat it as a failure
		// and let the caller fall back to name-derived tags.
		return pr, media.Tags{}, fmt.Errorf("远程文件下载不完整：写入 %d 字节，声明 %d", written, size)
	}
	if err := tmp.Close(); err != nil {
		return pr, media.Tags{}, err
	}
	tags, err := media.ReadTagsWithEncoding(tmpName, encoding)
	if err != nil {
		return pr, media.Tags{}, nil
	}
	// The header probe read a 64 KiB head over the network; the local copy is now
	// authoritative and free, so re-probe it for the fields a partial head can miss.
	if local, perr := media.ProbeFile(tmpName); perr == nil && local.Codec != "unknown" {
		pr = local
	}
	return pr, tags, nil
}

// copyRemoteBounded copies at most limit bytes from obj into dst, checking ctx and
// the byte ceiling on every chunk. It is the explicit-loop replacement for the bare
// io.Copy that hung: a remote object whose Read never advances or never returns EOF
// (the 2026-12 Baidu bug) is stopped by the limit, not trusted to terminate. The
// copy deliberately drives ReadAt at an explicit offset rather than the sequential
// Read, so even an object whose Read cursor is broken cannot spin — the loop's own
// written counter is the only progress it trusts. Returns the number of bytes written.
func copyRemoteBounded(ctx context.Context, dst io.Writer, obj RemoteObject, limit int64) (int64, error) {
	if limit > maxRemoteTagFetch {
		limit = maxRemoteTagFetch
	}
	buf := make([]byte, remoteMaterializeChunk)
	var written int64
	for written < limit {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		want := limit - written
		if want > int64(len(buf)) {
			want = int64(len(buf))
		}
		n, rerr := obj.ReadAt(buf[:want], written)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			written += int64(wn)
			if werr != nil {
				return written, werr
			}
			if wn != n {
				return written, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			return written, nil
		}
		if rerr != nil {
			return written, rerr
		}
		if n == 0 {
			// A positioned read that returns neither bytes nor EOF is the exact
			// shape that spun io.Copy forever; refuse to loop on it.
			return written, io.ErrNoProgress
		}
	}
	return written, nil
}
