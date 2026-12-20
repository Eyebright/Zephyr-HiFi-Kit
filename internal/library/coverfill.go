package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"math/rand"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/coverart"
	"hifihub/server/internal/media"
	"hifihub/server/internal/textnorm"
)

// Filling a missing album cover is the one place the server goes looking for content it was
// not given. The rules that make that acceptable are all in this file: ask the open databases
// politely, only write a picture the library can be shown to be right about, keep every
// request outside a transaction so a slow mirror cannot stall playback, and remember a
// "nothing there" answer long enough that a bare library does not re-ask every day.
//
// The levels run in order of certainty, and each one that succeeds ends the attempt:
//
//	L1  the picture inside the audio file, re-read (an older scan may have skipped it)
//	L2  a sidecar image in the album folder or its multi-disc parent
//	L3  Cover Art Archive for the release the MusicBrainz tag names
//	L3b Cover Art Archive for the release group — the art every pressing of it shares
//	L4  MusicBrainz search by album and artist name, then back to L3 with what it found
//
// Deezer would be L5. It is off by default and deliberately unimplemented here: its terms of
// service and its behaviour for third-party clients are unverified, and an unverified source
// of album art has no business being a default.

// The locked specification (docs/album-cover-autofill-plan.md §10.1).
const (
	// coverMaxEdge is the longest side an ingested original may have. It is a ceiling, not a
	// target: a 500px picture is filed at 500px, because upscaling to meet a number adds bytes
	// and not detail. It is not a served variant — CoverSizes stays 96/256/384/640.
	coverMaxEdge = 1000
	// coverMinEdge is the smallest long side worth filing. A 64px embedded icon is a tagger's
	// placeholder, not an album.
	coverMinEdge = 300
	// coverDefaultBatch caps the albums one pass attempts and coverPassWallClock caps how long
	// it may run, so the first fill of a large library spreads over several passes instead of
	// holding an outbound slot for an hour.
	coverDefaultBatch        = 200
	coverPassWallClock       = 20 * time.Minute
	coverDefaultPassInterval = 15 * time.Minute
	// coverDefaultMinScore is the confidence at which a picture may be written without a
	// person looking at it. 50-69 is the manual-review band the candidate queue (P1) will
	// surface; until then a picture below the bar is recorded and left alone.
	coverDefaultMinScore = 70
	// coverMaxEnqueue bounds one enumeration; a library with more albums missing art than this
	// is served over several scans.
	coverMaxEnqueue = 20000
	// A confirmed "the open databases have nothing" answer stands for a month, and a request
	// that never got an answer is retried on the backoff below. Same yardstick as the lyric
	// cache, same reason: these services gain entries over weeks, not minutes.
	coverMissRetry   = 30 * 24 * time.Hour
	coverBackoffUnit = 6 * time.Hour
	coverBackoffMax  = 7 * 24 * time.Hour
	// coverFlatVariance is the grey spread below which a picture counts as one flat colour.
	coverFlatVariance = 3
	// coverSearchTryReleases caps how many search hits are worth a picture request: the first
	// two are where a name match lives, and the rest of a page would triple the outbound cost
	// for a picture nobody will accept.
	coverSearchTryReleases = 2
)

// Job states. queued/waiting rows are the backlog; resolved is a finished album; manual is "we
// asked and nothing qualified"; pending is "we could not ask"; disabled is the online levels
// having been switched off after the album was queued.
const (
	coverStateQueued   = "queued"
	coverStateRunning  = "running"
	coverStateResolved = "resolved"
	coverStateManual   = "manual"
	coverStatePending  = "pending"
	coverStateDisabled = "disabled"
)

// Where a filled cover came from, recorded per picture hash in cover_provenance and reported
// to the console, so an operator can tell "the file had it" from "a stranger's upload matched
// the name".
const (
	coverSourceTag        = "tag"
	coverSourceSidecar    = "sidecar"
	coverSourceCAARelease = "caa-release"
	coverSourceCAAGroup   = "caa-release-group"
	// coverSourceDeezer names the level that is off by default.
	coverSourceDeezer = "deezer"
)

// How much a picture is trusted, which is a question of how we got the identifier it is filed
// under — not of how the picture looks.
const (
	// coverAuthorityTagged: the user's own MusicBrainz tag named this release, so the picture
	// arrives through a chain the listener built.
	coverAuthorityTagged = 10
	// coverAuthorityCAA: MusicBrainz matched the release by name and the archive served its
	// cover.
	coverAuthorityCAA = 5
	// coverAuthorityGroup: the picture belongs to the release group, i.e. to every pressing,
	// including ones this copy is not.
	coverAuthorityGroup = 0
	// coverAuthorityDeezer would be the unverified last resort. Reserved, unused, off.
	coverAuthorityDeezer = -10
)

// albumArtistBareSQL is albumArtistSQL without the tracks alias, for the UPDATE that files one
// picture across every copy of an album. The two must agree: browse cards group albums by one
// expression and the fill writes covers by the other.
const albumArtistBareSQL = `COALESCE(NULLIF(album_group_artist,''),COALESCE(NULLIF(album_artist,''),artist))`

// CoverOptions is the configuration of the fill worker. The zero value fills nothing: Online
// and AutoFill both default false, and only cmd/hifihub-server turns them on from the
// documented environment defaults.
type CoverOptions struct {
	// Online is the master switch for every level that sends a request. Off, the worker still
	// runs the two local levels and asks nothing of anyone.
	Online bool
	// AutoFill is the switch that lets a finished scan queue the albums it left without art.
	AutoFill bool
	// Deezer is the unverified last resort. Off by default and unimplemented: the option
	// exists so that turning it on stays an explicit operator decision.
	Deezer bool
	// MBBase and CAABase point at a private mirror; empty means the public services.
	MBBase  string
	CAABase string
	// UserAgent identifies this server to both services. MusicBrainz asks for an application
	// name with a contact address and treats a generic one as anonymous.
	UserAgent string
	// Gap overrides the pacing interval of both clients. Each client raises it to the floor its
	// own service documents, so this can only ever make us slower.
	Gap time.Duration
	// Timeout bounds one request; the pass as a whole is bounded by coverPassWallClock.
	Timeout      time.Duration
	Batch        int
	PassInterval time.Duration
	// MinScore is the confidence at which a picture may be written unreviewed.
	MinScore int
	// HTTPClient is for tests only.
	HTTPClient *http.Client
}

func (o CoverOptions) normalized() CoverOptions {
	if o.PassInterval <= 0 {
		o.PassInterval = coverDefaultPassInterval
	}
	if o.Batch <= 0 {
		o.Batch = coverDefaultBatch
	}
	if o.MinScore <= 0 {
		o.MinScore = coverDefaultMinScore
	}
	if o.UserAgent == "" {
		o.UserAgent = "ZephyrMusic"
	}
	return o
}

// SetCoverOptions installs the configuration and forgets the clients built from the old one, so
// a base URL or a gap change takes effect without restarting the worker. Rows the previous
// settings parked as 'disabled' go back to the queue when the online levels come on.
func (s *Service) SetCoverOptions(o CoverOptions) {
	o = o.normalized()
	s.coverMu.Lock()
	s.cover = o
	s.coverMB, s.coverCAA = nil, nil
	s.coverMu.Unlock()
	if o.Online {
		if res, err := s.db.Exec(`UPDATE album_cover_jobs SET state=?, next_at=0, updated_at=? WHERE state=?`,
			coverStateQueued, time.Now().Unix(), coverStateDisabled); err == nil {
			if revived, _ := res.RowsAffected(); revived > 0 {
				slog.Info("封面在线补全已开启，重新入队此前跳过的专辑", "albums", revived)
			}
		}
	}
	slog.Info("专辑封面自动补全已配置",
		"online", o.Online, "auto_fill", o.AutoFill, "deezer", o.Deezer,
		"min_score", o.MinScore, "batch", o.Batch, "pass_interval", o.PassInterval.String())
	s.WakeCoverFill()
}

func (s *Service) coverOptions() CoverOptions {
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	return s.cover
}

// WakeCoverFill asks the worker to run a pass now instead of at the next interval. It never
// blocks: a pass already waiting is the wake-up this caller wanted anyway.
func (s *Service) WakeCoverFill() {
	select {
	case s.coverWake <- struct{}{}:
	default:
	}
}

// coverClients returns the two outbound clients, built the first time a job actually needs
// them, so an instance whose library is already complete never opens a connection to anyone.
func (s *Service) coverClients() (mb *coverart.MusicBrainz, caa *coverart.Archive, ok bool) {
	s.coverMu.Lock()
	defer s.coverMu.Unlock()
	if !s.cover.Online {
		return nil, nil, false
	}
	if s.coverMB == nil {
		s.coverMB = coverart.NewMusicBrainz(coverart.Options{
			Base: s.cover.MBBase, UserAgent: s.cover.UserAgent,
			Gap: s.cover.Gap, Timeout: s.cover.Timeout, HTTPClient: s.cover.HTTPClient,
		})
	}
	if s.coverCAA == nil {
		s.coverCAA = coverart.NewArchive(coverart.Options{
			Base: s.cover.CAABase, UserAgent: s.cover.UserAgent,
			Gap: s.cover.Gap, Timeout: s.cover.Timeout, HTTPClient: s.cover.HTTPClient,
		})
	}
	return s.coverMB, s.coverCAA, true
}

// coverQueueKey is the queue's identity for an album: the album as the browse cards group it,
// not a path. Two mounts holding the same rip therefore share one job, one picture and one
// outbound lookup, and a directory rename does not re-ask.
func coverQueueKey(artist, album string) string {
	sum := sha256.Sum256([]byte(textnorm.Normalize(artist) + "\x00" + textnorm.Normalize(album)))
	return hex.EncodeToString(sum[:])
}

// coverJob is one album waiting for its cover.
type coverJob struct {
	AlbumKey    string
	SourceID     string
	Directory   string
	Path        string
	Container   string
	Album       string
	Artist      string
	MBID        string
	RGMBID      string
	RecordingID string
	Tracks      int
	Year        int
	Compilation bool
	GroupKind   string
	Attempts    int
}

// coverWant is the album as the library believes it, which is what an online candidate has to
// measure up to.
type coverWant struct {
	album, artist  string
	year, tracks   int
	compilation    bool
	groupKind      string
	tagged         bool
	releaseMBID    string
	releaseGroupID string
}

// various reports that the album is a multi-artist release, where the artist field names the
// series rather than a performer, and agreeing with it proves nothing.
func (w coverWant) various() bool {
	return w.compilation || w.groupKind == AlbumGroupCompilation || w.groupKind == AlbumGroupVarious ||
		textnorm.Same(w.artist, VariousArtists)
}

func (j coverJob) want() coverWant {
	return coverWant{
		album: j.Album, artist: j.Artist, year: j.Year, tracks: j.Tracks,
		compilation: j.Compilation, groupKind: j.GroupKind,
		tagged: j.MBID != "" || j.RGMBID != "", releaseMBID: j.MBID, releaseGroupID: j.RGMBID,
	}
}

// EnqueueCoverJobs puts every album the library holds no picture for into the queue. A scan
// calls it when it finishes; nothing about a scan's result depends on it, so a failure is
// logged by the caller and the scan still reports success.
//
// Rows already in the queue are left exactly as they are: an album that was resolved, or a
// candidate a person confirmed, must not be reset by the next scan finding the same gap.
func (s *Service) EnqueueCoverJobs(ctx context.Context) (int, error) {
	if !s.coverOptions().AutoFill {
		return 0, nil
	}
	return s.enqueueCoverJobs(ctx)
}

// enqueueCoverJobs fills the queue from the albums the library has no picture for. The scan
// hand-off refuses to do it while AutoFill is off; an operator pressing the maintenance button
// has already made that decision, so that path calls this directly.
func (s *Service) enqueueCoverJobs(ctx context.Context) (int, error) {
	jobs, err := s.albumsMissingCover(ctx)
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	added := 0
	for _, j := range jobs {
		res, err := s.db.ExecContext(ctx, `INSERT INTO album_cover_jobs(
				album_key,source_id,directory,album,album_artist,mbid,rgmbid,state,next_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(album_key) DO NOTHING`,
			j.AlbumKey, j.SourceID, j.Directory, j.Album, j.Artist, j.MBID, j.RGMBID,
			coverStateQueued, now, now)
		if err != nil {
			return added, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			added++
		}
	}
	if added > 0 {
		slog.Info("已加入封面补全队列", "albums", added)
		s.WakeCoverFill()
	}
	return added, nil
}

// albumsMissingCover reads the queue's raw material in one pass over tracks: every album with
// no cover on any of its tracks, plus the facts a candidate is scored against. The
// representative file arrives as "path␁container" because the container ReadEmbeddedCover
// dispatches on belongs to that exact path, and a per-album query would rescan the table once
// per album.
func (s *Service) albumsMissingCover(ctx context.Context) ([]coverJob, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.album, `+albumArtistSQL+` AS album_artist,
		       MIN(t.source_id) AS source_id,
		       MIN(t.path || char(1) || t.container) AS repr,
		       COUNT(*) AS tracks,
		       COUNT(DISTINCT COALESCE(t.disc_number,0)||'/'||COALESCE(t.track_number,0)) AS counted,
		       MAX(t.year) AS year,
		       MAX(t.compilation) AS compilation,
		       MAX(t.album_group_kind) AS kind
		FROM tracks t
		WHERE t.album <> '' AND t.path <> ''
		GROUP BY t.album, `+albumArtistSQL+`
		HAVING COUNT(NULLIF(t.cover_hash,'')) = 0
		ORDER BY tracks DESC, t.album
		LIMIT ?`, coverMaxEnqueue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []coverJob{}
	for rows.Next() {
		var (
			j           coverJob
			repr        string
			counted     int
			compilation int
			kind        string
		)
		if err := rows.Scan(&j.Album, &j.Artist, &j.SourceID, &repr, &j.Tracks, &counted,
			&j.Year, &compilation, &kind); err != nil {
			return jobs, err
		}
		// A multi-disc rip holds the track count of the release, not of the folder, so the
		// distinct disc/track pairs win when they disagree with the row count.
		if counted > j.Tracks {
			j.Tracks = counted
		}
		j.Compilation = compilation != 0
		j.GroupKind = kind
		path, container, _ := strings.Cut(repr, "\x01")
		if container == "" {
			container = strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
		}
		j.Path, j.Container = path, container
		j.Directory = filepath.Dir(path)
		// An album the library could not name is not an album a stranger can identify, and a
		// grouping label is not a title.
		if strings.HasPrefix(j.Album, unidentifiedAlbumPrefix) || strings.HasPrefix(j.Artist, unidentifiedAlbumPrefix) {
			continue
		}
		if textnorm.Normalize(j.Album) == "" || textnorm.Normalize(j.Artist) == "" {
			continue
		}
		j.AlbumKey = coverQueueKey(j.Artist, j.Album)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// fillJobMBIDs reads the identifiers the album's own tags carry. The tracks table has no MBID
// column — the identifiers only ever mattered to the import wizard — and a fill pass is not
// going to add one for data nothing else reads.
func (s *Service) fillJobMBIDs(ctx context.Context, j *coverJob) {
	if j.Path == "" || ctx.Err() != nil {
		return
	}
	if j.MBID != "" && j.RGMBID != "" && j.RecordingID != "" {
		return
	}
	tags, err := media.ReadTags(j.Path)
	if err != nil {
		return
	}
	if j.MBID == "" {
		j.MBID = tags.MusicBrainzAlbumID
	}
	if j.RGMBID == "" {
		j.RGMBID = tags.MusicBrainzReleaseGroupID
	}
	if j.RecordingID == "" {
		j.RecordingID = tags.MusicBrainzRecordingID
	}
}

// CoverFillLoop is the worker: one goroutine, one pass at a time, woken by a finished scan or
// by the interval between passes. Because it never runs concurrently with itself, no album can
// be looked up twice at once and neither service sees more than the pacing allows.
func (s *Service) CoverFillLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		if !waitFor(ctx, s.coverWake, s.coverPassDelay()) {
			return
		}
		if stats := s.runCoverPass(ctx); stats.Processed > 0 {
			slog.Info("封面补全轮次结束", "albums", stats.Processed, "resolved", stats.Resolved,
				"local", stats.Local, "manual", stats.Manual, "pending", stats.Pending,
				"disabled", stats.Disabled)
		}
	}
}

// coverPassDelay spaces the passes. MusicBrainz asks callers not to wake on a fixed schedule,
// so the wait is randomised over the configured interval rather than being exactly it: a
// server that restarts on the hour does not join a crowd.
func (s *Service) coverPassDelay() time.Duration {
	o := s.coverOptions().normalized()
	if s.coverJobsDue() > int64(o.Batch) {
		// The backlog did not fit in one pass, so start again soon — but still not on a
		// metronome.
		return time.Minute + time.Duration(rand.Int63n(int64(4*time.Minute)))
	}
	return o.PassInterval + time.Duration(rand.Int63n(int64(o.PassInterval)))
}

func (s *Service) coverJobsDue() int64 {
	var n int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM album_cover_jobs
		WHERE state IN (?,?) AND reviewed=0 AND next_at<=?`,
		coverStateQueued, coverStatePending, time.Now().Unix()).Scan(&n); err != nil {
		return 0
	}
	return n
}

// coverStats is one pass, counted. The numbers feed the log line and, in P1, the maintenance
// tile.
type coverStats struct {
	Processed, Resolved, Local, Manual, Pending, Disabled int
}

// CoverFillPass is the live counter of the single running (or last finished) cover fill pass.
// It lives in memory only: a restart drops it along with the pass.
type CoverFillPass struct {
	Running    bool  `json:"running"`
	Total      int   `json:"total"`
	Processed  int   `json:"processed"`
	Resolved   int   `json:"resolved"`
	Local      int   `json:"local"`
	Manual     int   `json:"manual"`
	Pending    int   `json:"pending"`
	Disabled   int   `json:"disabled"`
	StartedAt  int64 `json:"started_at"`
	FinishedAt int64 `json:"finished_at"`
}

func (s *Service) storeCoverPass(p CoverFillPass) {
	s.coverPassMu.Lock()
	s.coverPass = p
	s.coverPassMu.Unlock()
}

func (s *Service) coverPassProgress() CoverFillPass {
	s.coverPassMu.Lock()
	defer s.coverPassMu.Unlock()
	return s.coverPass
}

func (s *Service) runCoverPass(ctx context.Context) coverStats {
	var stats coverStats
	progress := CoverFillPass{Running: true, StartedAt: time.Now().Unix()}
	s.storeCoverPass(progress)
	finish := func() {
		progress.Running = false
		progress.FinishedAt = time.Now().Unix()
		s.storeCoverPass(progress)
	}
	o := s.coverOptions().normalized()
	due, err := s.dueCoverJobs(ctx, o.Batch)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("封面补全读取队列失败", "err", err)
		}
		finish()
		return stats
	}
	progress.Total = len(due)
	s.storeCoverPass(progress)
	roots := s.mountRoots(ctx)
	deadline := time.Now().Add(coverPassWallClock)
	for _, job := range due {
		if ctx.Err() != nil || time.Now().After(deadline) {
			break
		}
		claimed, err := s.claimCoverJob(ctx, job.AlbumKey)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("封面补全领取任务失败", "album", job.Album, "err", err)
			}
			continue
		}
		if !claimed {
			continue
		}
		stats.Processed++
		out := s.fillCoverJob(ctx, job, o, roots)
		switch out.state {
		case coverStateResolved:
			stats.Resolved++
			if out.source == coverSourceTag || out.source == coverSourceSidecar {
				stats.Local++
			}
		case coverStateManual:
			stats.Manual++
		case coverStatePending:
			stats.Pending++
		case coverStateDisabled:
			stats.Disabled++
		}
		progress.Processed = stats.Processed
		progress.Resolved = stats.Resolved
		progress.Local = stats.Local
		progress.Manual = stats.Manual
		progress.Pending = stats.Pending
		progress.Disabled = stats.Disabled
		s.storeCoverPass(progress)
	}
	// The fill replaces pictures and abandons ones it fetched but did not file; the orphan
	// sweep is what keeps the second category off the disk. Same routine a scan ends with.
	if stats.Processed > 0 {
		s.pruneCovers()
	}
	finish()
	return stats
}

// mountRoots maps a music source to the directory its files appear under locally. A remote
// source has no such directory while it is idle, so it is absent here and its albums go
// straight to the online levels.
func (s *Service) mountRoots(ctx context.Context) map[string]string {
	rows, err := s.db.QueryContext(ctx, `SELECT id, target FROM mounts`)
	if err != nil {
		return map[string]string{}
	}
	type mountTarget struct{ id, target string }
	targets := []mountTarget{}
	for rows.Next() {
		var t mountTarget
		if err := rows.Scan(&t.id, &t.target); err != nil {
			rows.Close()
			return map[string]string{}
		}
		targets = append(targets, t)
	}
	// Drain the query before resolving anything: the pool keeps one connection,
	// and localDirectory takes sourceMu. Doing both at once deadlocks against any
	// caller that holds sourceMu while waiting for that connection (Mount).
	rows.Close()
	roots := map[string]string{}
	for _, t := range targets {
		if root, err := s.localDirectory(t.target); err == nil {
			roots[t.id] = root
		}
	}
	return roots
}

func (s *Service) dueCoverJobs(ctx context.Context, limit int) ([]coverJob, error) {
	if limit <= 0 {
		limit = coverDefaultBatch
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT album_key, source_id, directory, album, album_artist, mbid, rgmbid, attempts
		FROM album_cover_jobs
		WHERE reviewed=0 AND next_at<=? AND state IN (?,?,?)
		ORDER BY next_at, updated_at
		LIMIT ?`, time.Now().Unix(), coverStateQueued, coverStateManual, coverStatePending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []coverJob{}
	for rows.Next() {
		var j coverJob
		if err := rows.Scan(&j.AlbumKey, &j.SourceID, &j.Directory, &j.Album, &j.Artist,
			&j.MBID, &j.RGMBID, &j.Attempts); err != nil {
			return jobs, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// claimCoverJob is the single-worker guarantee expressed in the database rather than in memory,
// so a manual retry from the console cannot run alongside this loop.
func (s *Service) claimCoverJob(ctx context.Context, albumKey string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE album_cover_jobs
		SET state=?, attempts=attempts+1, updated_at=?
		WHERE album_key=? AND state<>? AND reviewed=0`,
		coverStateRunning, time.Now().Unix(), albumKey, coverStateRunning)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// coverOutcome is what one album's attempt concluded, as written to the queue row.
type coverOutcome struct {
	state, source, sourceID, coverHash, err string
	score                                   int
	breakdown                               map[string]int
	nextAt                                  int64
	mbid, rgmbid                            string
	// best keeps the strongest rejected candidate so P1 can show a person what the server
	// decided was not good enough.
	best *coverDraft
}

// coverDraft is a fetched, validated and scored picture that has not been filed yet.
type coverDraft struct {
	data      []byte
	mime      string
	source    string
	sourceID  string
	sourceURL string
	license   string
	width     int
	height    int
	mbid      string
	rgmbid    string
	approved  bool
	score     int
	breakdown map[string]int
}

// coverFacts are the numbers an online candidate is scored against, read fresh for the album the
// queue row names. They live in tracks, not in the job: a queue row is written once and can
// outlive the rip it was made from, and §3.2's track-count and year tests are only worth
// anything if they compare what the library holds now.
type coverFacts struct {
	tracks, year int
	compilation  bool
	groupKind    string
	path         string
	container    string
}

// albumCoverFacts answers one album's facts, including its representative file so L1 can
// re-read the embedded picture the scan that indexed it may have skipped.
func (s *Service) albumCoverFacts(ctx context.Context, album, artist string) (coverFacts, bool) {
	var (
		f           coverFacts
		counted     int
		compilation int
		repr        string
		kind        string
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(DISTINCT COALESCE(disc_number,0)||'/'||COALESCE(track_number,0)),
		       COALESCE(MAX(year),0), COALESCE(MAX(compilation),0), COALESCE(MAX(album_group_kind),''),
		       MIN(path || char(1) || container)
		FROM tracks WHERE album=? AND `+albumArtistBareSQL+`=?`, album, artist).
		Scan(&f.tracks, &counted, &f.year, &compilation, &kind, &repr)
	if err != nil || f.tracks == 0 {
		return coverFacts{}, false
	}
	if counted > f.tracks {
		// A multi-disc rip holds the release's count rather than the folder's.
		f.tracks = counted
	}
	f.compilation = compilation != 0
	f.groupKind = kind
	path, container, _ := strings.Cut(repr, "\x01")
	if container == "" {
		container = strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	}
	f.path, f.container = path, container
	return f, true
}

// fillCoverJob runs the chain for one album and writes the row that says what happened. Nothing
// in here holds a transaction across a network read.
func (s *Service) fillCoverJob(ctx context.Context, job coverJob, o CoverOptions, roots map[string]string) coverOutcome {
	out := coverOutcome{}
	// settle writes what the attempt concluded. It reads `job` when called, so the facts filled
	// in below reach the row.
	settle := func() coverOutcome {
		if err := s.finishCoverJob(ctx, job, out); err != nil {
			slog.Warn("封面补全写作业状态失败", "album", job.Album, "err", err)
		}
		return out
	}
	facts, present := s.albumCoverFacts(ctx, job.Album, job.Artist)
	if !present {
		// The rip is gone: the source was removed or the files deleted since the scan queued
		// it. Asking the open databases for a picture nothing references would only cost a
		// request, and the row ages out with the queue's own TTL.
		out.state, out.err = coverStateManual, "曲库已无该专辑的曲目"
		out.nextAt = time.Now().Add(coverMissRetry).Unix()
		return settle()
	}
	job.Path, job.Container = facts.path, facts.container
	job.Directory = filepath.Dir(job.Path)
	job.Tracks, job.Year = facts.tracks, facts.year
	job.Compilation, job.GroupKind = facts.compilation, facts.groupKind
	s.fillJobMBIDs(ctx, &job)
	want := job.want()
	out.mbid, out.rgmbid = job.MBID, job.RGMBID
	pending := func(err error) coverOutcome {
		out.state, out.err = coverStatePending, err.Error()
		out.nextAt = time.Now().Add(coverBackoff(job.Attempts)).Unix()
		return settle()
	}
	root := roots[job.SourceID]
	// L1 and L2 are the user's own files: tried first, they cost nothing, and their bytes are
	// filed unchanged so the hash matches what a scan would have produced.
	if c, source, ok := s.localAlbumCover(job, root); ok {
		hash, err := s.fileLocalCover(ctx, job, c, source)
		if err != nil {
			return pending(err)
		}
		out.state, out.source, out.coverHash = coverStateResolved, source, hash
		out.score = 100
		out.breakdown = map[string]int{"local": 100}
		return settle()
	}
	mb, caa, online := s.coverClients()
	if !online {
		// The local levels came up empty and the operator has not let us ask. That is a
		// configuration answer, not a conclusion about the album.
		out.state, out.err = coverStateDisabled, "在线补全已关闭"
		return settle()
	}
	// accept files a candidate that reached the bar and reports whether the attempt is over.
	accept := func(d *coverDraft) (bool, coverOutcome) {
		if d == nil {
			return false, out
		}
		if d.score < o.MinScore {
			out.keep(d)
			return false, out
		}
		hash, err := s.fileOnlineCover(ctx, job, d)
		if err != nil {
			return true, pending(err)
		}
		out.state, out.source, out.sourceID, out.coverHash = coverStateResolved, d.source, d.sourceID, hash
		out.score, out.breakdown = d.score, d.breakdown
		if d.mbid != "" {
			out.mbid = d.mbid
		}
		if d.rgmbid != "" {
			out.rgmbid = d.rgmbid
		}
		return true, settle()
	}
	ask := func(d *coverDraft, err error) (bool, coverOutcome) {
		if err != nil {
			if isCoverRetryable(err) {
				return true, pending(err)
			}
			return false, out // a refused or unreadable picture is simply not a candidate
		}
		return accept(d)
	}
	// L3: the release the tag names, and the release group it belongs to. One MusicBrainz
	// lookup serves both: it yields the metadata the candidate is scored against and the group
	// identifier, which cannot be derived from the release identifier.
	var rel coverart.Release
	haveRelease := false
	if want.releaseMBID != "" {
		if r, err := mb.GetRelease(ctx, want.releaseMBID); err == nil {
			rel, haveRelease = r, true
			if out.rgmbid == "" {
				out.rgmbid = r.ReleaseGroupID()
			}
		} else if isCoverRetryable(err) {
			return pending(err)
		}
		d, err := s.caaCandidate(ctx, caa, coverSourceCAARelease, want.releaseMBID, want, rel, haveRelease, coverAuthorityTagged)
		if done, res := ask(d, err); done {
			return res
		}
		// L3b: the art every pressing of this album shares.
		if out.rgmbid != "" && out.rgmbid != want.releaseMBID {
			d, err := s.caaCandidate(ctx, caa, coverSourceCAAGroup, out.rgmbid, want, rel, haveRelease, coverAuthorityTagged)
			if done, res := ask(d, err); done {
				return res
			}
		}
	}
	// L4: nothing tagged answered, so ask MusicBrainz which release this is. A recording
	// identifier is an exact link between the file and the releases it appears on; a name search
	// is a guess the release metadata then has to survive.
	if want.releaseMBID == "" || out.best == nil {
		releases, err := s.searchReleases(ctx, mb, job, want)
		if err != nil && isCoverRetryable(err) {
			return pending(err)
		}
		tried := 0
		for _, r := range releases {
			if ctx.Err() != nil {
				return pending(ctx.Err())
			}
			// A release whose own metadata cannot survive the name gates will not be rescued by
			// its picture, so do not spend a request finding that out.
			if !coverNameGates(want, r) {
				continue
			}
			if tried >= coverSearchTryReleases {
				break
			}
			tried++
			d, err := s.caaCandidate(ctx, caa, coverSourceCAARelease, r.ID, want, r, true, coverAuthorityCAA)
			if done, res := ask(d, err); done {
				return res
			}
			if d == nil && r.ReleaseGroupID() != "" {
				d, err = s.caaCandidate(ctx, caa, coverSourceCAAGroup, r.ReleaseGroupID(), want, r, true, coverAuthorityGroup)
				if done, res := ask(d, err); done {
					return res
				}
			}
		}
	}
	// L5 would be Deezer. s.cover.Deezer is false by default and the level is unimplemented, so
	// an album that reaches here is reported as unresolved rather than quietly matched against a
	// service nobody verified.
	out.state = coverStateManual
	out.nextAt = time.Now().Add(coverMissRetry).Unix()
	if out.best != nil {
		out.score = out.best.score
		out.breakdown = out.best.breakdown
		if out.best.mbid != "" {
			out.mbid = out.best.mbid
		}
		if out.best.rgmbid != "" {
			out.rgmbid = out.best.rgmbid
		}
		out.err = fmt.Sprintf("最高置信度 %d 低于写入阈值 %d", out.best.score, o.MinScore)
	} else {
		out.err = "在线源没有该专辑的封面"
	}
	return settle()
}

// searchReleases is L4's front half: an exact browse by recording when the tags carry one,
// otherwise the name search. The recording identifier goes through the browse endpoint because a
// free-text `recording:"<uuid>"` query is tokenised by Lucene and returns unrelated releases at
// full score.
func (s *Service) searchReleases(ctx context.Context, mb *coverart.MusicBrainz, job coverJob, want coverWant) ([]coverart.Release, error) {
	if job.RecordingID != "" {
		rels, err := mb.ReleasesForRecording(ctx, job.RecordingID)
		if err == nil && len(rels) > 0 {
			return rels, nil
		}
		if err != nil && isCoverRetryable(err) {
			return nil, err
		}
	}
	return mb.SearchReleases(ctx, coverart.AlbumQuery{Album: want.album, Artist: want.artist})
}

// localAlbumCover re-reads the file's embedded picture and, failing that, the album folder's
// sidecar. Both are the user's own artwork and neither needs a second opinion beyond being
// large enough to be worth showing.
func (s *Service) localAlbumCover(job coverJob, root string) (media.Cover, string, bool) {
	if job.Path != "" {
		if c, err := media.ReadEmbeddedCover(job.Path, job.Container); err == nil && coverUsable(c.MIME, c.Data) {
			return c, coverSourceTag, true
		}
	}
	if job.Directory != "" {
		if c, err := sidecarCover(job.Directory, root); err == nil && coverUsable(c.MIME, c.Data) {
			return c, coverSourceSidecar, true
		}
	}
	return media.Cover{}, "", false
}

// caaCandidate fetches one archive picture, ingests it and scores it. authority is how much the
// chain that led to `id` is worth; haveRelease says whether MusicBrainz metadata exists to judge
// the picture against.
func (s *Service) caaCandidate(ctx context.Context, caa *coverart.Archive, source, id string,
	want coverWant, rel coverart.Release, haveRelease bool, authority int) (*coverDraft, error) {
	var (
		art coverart.Art
		err error
	)
	if source == coverSourceCAAGroup {
		art, err = caa.ReleaseGroupArt(ctx, id)
	} else {
		art, err = caa.ReleaseArt(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	data, mime, width, height, ierr := ingestCoverImage(art.Data, art.MIME)
	if ierr != nil {
		// An unusable picture is a miss for this album, not a failure of the attempt: the next
		// level may still have one.
		slog.Debug("封面候选被丢弃", "album", want.album, "source", source, "err", ierr)
		return nil, nil
	}
	score, breakdown, gates := coverScore(want, rel, authority, art.Approved, haveRelease)
	if !gates {
		slog.Debug("封面候选未通过硬性条件", "album", want.album, "source", source, "score", score)
		return nil, nil
	}
	draft := &coverDraft{
		data: data, mime: mime, source: source, sourceID: id, sourceURL: art.URL,
		license: "Cover Art Archive（用户上传，许可见原页面）",
		width:   width, height: height,
		approved: art.Approved, score: score, breakdown: breakdown,
	}
	if haveRelease {
		draft.mbid = rel.ID
		draft.rgmbid = rel.ReleaseGroupID()
	}
	if draft.mbid == "" {
		draft.mbid = want.releaseMBID
	}
	if draft.rgmbid == "" {
		draft.rgmbid = want.releaseGroupID
	}
	if source == coverSourceCAAGroup {
		draft.rgmbid = id
	}
	return draft, nil
}

// ingestCoverImage validates a picture fetched from an open database and normalises it to the
// library specification: long edge at most coverMaxEdge, never upscaled, JPEG q86 with
// transparency kept as PNG. That is renderCoverVariant's documented behaviour, so the ingest
// path and the served-thumbnail path cannot disagree about what a pixel looks like.
func ingestCoverImage(src []byte, mime string) (data []byte, outMIME string, width, height int, err error) {
	if !media.ValidCoverData(mime, src) {
		return nil, "", 0, 0, errors.New("封面数据不是可入库的图片")
	}
	if coverIsFlat(src) {
		return nil, "", 0, 0, errors.New("封面是纯色占位图")
	}
	v, err := renderCoverVariant(src, coverMaxEdge)
	if err != nil {
		return nil, "", 0, 0, err
	}
	if longEdge(v.width, v.height) < coverMinEdge {
		return nil, "", 0, 0, fmt.Errorf("封面长边 %d 小于 %d", longEdge(v.width, v.height), coverMinEdge)
	}
	return v.data, v.mime, v.width, v.height, nil
}

// longEdge is the number the size gates compare against.
func longEdge(width, height int) int {
	if width > height {
		return width
	}
	return height
}

// coverUsable accepts a picture from the user's own files: a real image with a long edge of at
// least the smallest size worth filing. Flat placeholders are rejected here too — a blank
// embedded icon is a tagger artefact, and filing it would make an album look finished.
func coverUsable(mime string, data []byte) bool {
	if !media.ValidCoverData(mime, data) {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return false
	}
	if longEdge(cfg.Width, cfg.Height) < coverMinEdge {
		return false
	}
	return !coverIsFlat(data)
}

// coverIsFlat reports that a picture has no detail to show: every sample of an 8×8 grid sits
// within a hair of the mean grey. Blank placeholder art is common in ripped files and is never a
// cover worth filing.
func coverIsFlat(data []byte) bool {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	b := img.Bounds()
	if b.Dx() < 8 || b.Dy() < 8 {
		return true
	}
	var values [64]float64
	n := 0
	var mean float64
	for gy := 0; gy < 8; gy++ {
		for gx := 0; gx < 8; gx++ {
			r, g, bl, _ := img.At(b.Min.X+(gx*b.Dx())/8, b.Min.Y+(gy*b.Dy())/8).RGBA()
			v := (0.299*float64(r) + 0.587*float64(g) + 0.114*float64(bl)) / 257
			values[n] = v
			n++
			mean += v
		}
	}
	if n == 0 {
		return true
	}
	mean /= float64(n)
	var spread float64
	for i := 0; i < n; i++ {
		d := values[i] - mean
		spread += d * d
	}
	return spread/float64(n) <= coverFlatVariance
}

// fileLocalCover stores the user's own bytes unchanged, so the hash a fill produces is the hash a
// scan of the same file would have produced. Idempotency falls out of the content address:
// coverStore.put keeps an existing file of the same length.
func (s *Service) fileLocalCover(ctx context.Context, job coverJob, c media.Cover, source string) (string, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil {
		return "", err
	}
	note := "专辑目录 sidecar 图片"
	if source == coverSourceTag {
		note = "音频文件内嵌封面"
	}
	return s.commitCoverImage(ctx, job, c.Data, c.MIME, cfg.Width, cfg.Height, source, job.Path, "", note)
}

// fileOnlineCover stores a normalised picture and its provenance, then points every trackless
// copy of the album at it.
func (s *Service) fileOnlineCover(ctx context.Context, job coverJob, d *coverDraft) (string, error) {
	return s.commitCoverImage(ctx, job, d.data, d.mime, d.width, d.height, d.source, d.sourceID, d.sourceURL, d.license)
}

// commitCoverImage writes the bytes first and only then opens the transaction: on the single
// pooled SQLite connection a picture must never be held across a database lock, and a covers row
// must never name a file that was not written.
func (s *Service) commitCoverImage(ctx context.Context, job coverJob, data []byte, mime string,
	width, height int, source, sourceID, sourceURL, license string) (string, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := s.art.PutOriginal(hash, data); err != nil {
		return "", err
	}
	now := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	query, args := s.coverInsert(hash, mime, data, now.Unix())
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO cover_provenance(
			hash,source,source_id,source_url,width,height,bytes,license_note,fetched_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		hash, source, sourceID, sourceURL, width, height, len(data), license, now.Unix()); err != nil {
		return "", err
	}
	// Only tracks with no picture are touched: an album that already has art is a different
	// question as far as this job is concerned, and an operator's choice outranks a guess.
	res, err := tx.ExecContext(ctx, `UPDATE tracks SET cover_hash=?
		WHERE album=? AND `+albumArtistBareSQL+`=? AND cover_hash=''`,
		hash, job.Album, job.Artist)
	if err != nil {
		return "", err
	}
	filled, err := res.RowsAffected()
	if err != nil {
		return "", err
	}
	if filled == 0 {
		// Something else filed the album while we worked. The picture stays on disk — the orphan
		// sweep will take it if nothing ever references it.
		slog.Debug("封面补全未更新任何曲目", "album", job.Album, "hash", hash[:8])
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if filled > 0 {
		// Grid pages cached a minute ago still show the bare cover for this album.
		s.BumpLibraryGeneration()
	}
	return hash, nil
}

// finishCoverJob records what happened. reviewed=0 in the guard is the whole point: a person's
// decision is never overwritten by the next pass.
func (s *Service) finishCoverJob(ctx context.Context, job coverJob, out coverOutcome) error {
	breakdown := []byte("{}")
	if out.breakdown != nil {
		if b, err := json.Marshal(out.breakdown); err == nil {
			breakdown = b
		}
	}
	candidates, err := json.Marshal(out.candidates(job))
	if err != nil {
		candidates = []byte("[]")
	}
	fetched := int64(0)
	if out.state == coverStateResolved {
		fetched = time.Now().Unix()
	}
	_, err = s.db.ExecContext(ctx, `UPDATE album_cover_jobs SET
			state=?, source=?, cover_source_id=?, cover_hash=?, score=?, score_breakdown=?, candidates=?,
			last_error=?, next_at=?, mbid=?, rgmbid=?, fetched_at=?, updated_at=?
		WHERE album_key=? AND reviewed=0`,
		out.state, out.source, out.sourceID, out.coverHash, out.score, string(breakdown), string(candidates),
		out.err, out.nextAt, out.mbid, out.rgmbid, fetched, time.Now().Unix(), job.AlbumKey)
	return err
}

// keep remembers a picture that was good enough to fetch and not good enough to file.
func (o *coverOutcome) keep(d *coverDraft) {
	if o.best == nil || d.score > o.best.score {
		better := *d
		o.best = &better
	}
}

// candidates renders the review trail for the queue row: metadata only, never picture bytes,
// because the row is read by the console long after the pass that wrote it has let go of them.
func (o coverOutcome) candidates(job coverJob) []map[string]any {
	if o.best == nil {
		return []map[string]any{}
	}
	d := o.best
	return []map[string]any{{
		"score": d.score, "source": d.source, "source_id": d.sourceID, "url": d.sourceURL,
		"width": d.width, "height": d.height, "mime": d.mime, "approved": d.approved,
		"mbid": d.mbid, "rgmbid": d.rgmbid, "breakdown": d.breakdown,
		"directory": job.Directory, "album": job.Album, "artist": job.Artist,
	}}
}

// isCoverRetryable reports that a service was unreachable, unresponsive, or pushed us back. A
// rate limit is never an answer about the album: the job goes back to the queue with a delay
// instead of being downgraded to "no cover", which would let one busy hour cost a library its
// future chances of being filled.
func isCoverRetryable(err error) bool {
	return errors.Is(err, coverart.ErrRateLimited) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, http.ErrHandlerTimeout)
}

// coverBackoff doubles the wait per attempt, capped, so a library the services cannot answer for
// asks them about once a week rather than once a pass.
func coverBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := coverBackoffUnit
	for i := 1; i < attempts && d < coverBackoffMax; i++ {
		d *= 2
	}
	if d > coverBackoffMax {
		d = coverBackoffMax
	}
	return d
}

// coverScore applies the plan's §3.2 yardstick: hard gates decide whether a picture may be
// considered at all, weights decide whether it may be written unreviewed. Every component that
// moved the number is returned, because "why did the server pick this" is the first question an
// operator asks and a bare total answers none of it.
func coverScore(want coverWant, rel coverart.Release, authority int, approved, haveRelease bool) (score int, breakdown map[string]int, ok bool) {
	breakdown = map[string]int{"authority": authority}
	if approved {
		breakdown["approved"] = 5
	}
	// Titles. A tagged release is the listener's own statement of what the album is, so its
	// name agreeing is a bonus rather than a requirement; an untagged one has to earn it.
	title, titleOK := 0, false
	switch {
	case !haveRelease:
		if want.tagged {
			title, titleOK = 40, true
		}
	case textnorm.Same(want.album, rel.Title):
		title, titleOK = 40, true
	case textnorm.Fuzzy(want.album, rel.Title):
		title, titleOK = 25, true
	case coverContains(want.album, rel.Title) || coverContains(rel.Title, want.album):
		title, titleOK = 20, true
	case want.tagged:
		title, titleOK = 40, true
	}
	if !titleOK {
		return title, breakdown, false
	}
	breakdown["title"] = title
	// Artists. A various-artists grouping is labelled by the series, not by a performer, so
	// matching it would be matching a placeholder.
	if !want.various() {
		artist, artistOK := 0, false
		switch {
		case !haveRelease:
			if want.tagged {
				artist, artistOK = 25, true
			}
		case textnorm.Same(want.artist, rel.Artist()):
			artist, artistOK = 25, true
		case textnorm.SamePinyin(want.artist, rel.Artist()):
			artist, artistOK = 25, true
		case textnorm.Contains(rel.Artist(), want.artist) || textnorm.Contains(want.artist, rel.Artist()):
			artist, artistOK = 15, true
		case want.tagged:
			artist, artistOK = 25, true
		}
		if !artistOK {
			return title, breakdown, false
		}
		breakdown["artist"] = artist
	}
	// Year.
	if haveRelease && want.year > 0 && rel.Year() > 0 {
		switch diff := absInt(want.year - rel.Year()); {
		case diff <= 1:
			breakdown["year"] = 15
		case diff <= 3:
			breakdown["year"] = 5
		default:
			breakdown["year"] = -20
		}
	}
	// Track count, which catches the single whose artwork was filed under a same-titled album.
	if haveRelease && rel.TotalTracks() > 0 && want.tracks > 0 {
		switch diff := absInt(want.tracks - rel.TotalTracks()); {
		case diff == 0:
			breakdown["tracks"] = 15
		case diff <= 2:
			breakdown["tracks"] = 8
		case diff > 4:
			breakdown["tracks"] = -25
		}
		// An album of more than a handful of tracks is not a single, and a single's artwork is
		// not the album's cover.
		if want.tracks > 3 {
			switch strings.ToLower(rel.PrimaryType()) {
			case "", "album", "soundtrack", "compilation":
			default:
				return score, breakdown, false
			}
		}
	}
	for _, v := range breakdown {
		score += v
	}
	if score > 100 {
		score = 100
	}
	if score < 0 {
		score = 0
	}
	return score, breakdown, true
}

// coverNameGates is the cheap half of coverScore: does this release's own metadata survive the
// title and artist gates, before any picture is requested for it.
func coverNameGates(want coverWant, rel coverart.Release) bool {
	if !(textnorm.Same(want.album, rel.Title) || textnorm.Fuzzy(want.album, rel.Title) ||
		coverContains(want.album, rel.Title) || coverContains(rel.Title, want.album)) {
		return false
	}
	if want.various() {
		return true
	}
	return textnorm.Same(want.artist, rel.Artist()) || textnorm.SamePinyin(want.artist, rel.Artist()) ||
		textnorm.Contains(rel.Artist(), want.artist) || textnorm.Contains(want.artist, rel.Artist())
}

// coverContains compares two names once each side's decorations are gone, and refuses to call a
// two-character string "contained" in anything: "AB" is inside a thousand titles and names none
// of them.
func coverContains(list, want string) bool {
	if !textnorm.Contains(list, want) {
		return false
	}
	return len([]rune(textnorm.Normalize(want))) >= 4
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ---------------------------------------------------------------------------
// The maintenance entry points: ask the queues now, report what they hold, and take back
// the pictures the open databases supplied. All three are operator actions, so none of them
// waits for AutoFill.
// ---------------------------------------------------------------------------

// CoverFillCounts is the queue as the maintenance page sees it. The JSON names are what the
// console renders, so they stay readable rather than Go-idiomatic.
type CoverFillCounts struct {
	Online   bool `json:"online"`
	AutoFill bool `json:"auto_fill"`
	Deezer   bool `json:"deezer"`
	// MinScore is the bar an automatic write has to clear, so a page full of "manual" rows can
	// be read as "nothing reached {n}" instead of "the service has nothing".
	MinScore int   `json:"min_score"`
	Batch    int   `json:"batch"`
	Missing  int64 `json:"albums_missing"`
	Queued   int64 `json:"queued"`
	Running  int64 `json:"running"`
	Pending  int64 `json:"pending"`
	Manual   int64 `json:"manual"`
	Resolved int64 `json:"resolved"`
	Disabled int64 `json:"disabled"`
	Reviewed int64 `json:"reviewed"`
	// OnlineCovers counts the albums currently showing a picture that came from an open
	// database. It is the number the rollback is about to touch.
	OnlineCovers int64 `json:"online_covers"`
	// Pass reports the live (or last finished) cover fill pass so the console can draw
	// progress and decide whether to keep polling.
	Pass CoverFillPass `json:"pass"`
}

// onlineCoverSources are the pictures somebody else uploaded. A sidecar or an embedded frame is
// the listener's own file, so rolling back must never clear it.
var onlineCoverSources = []string{coverSourceCAARelease, coverSourceCAAGroup, coverSourceDeezer}

// onlineCoverArgs hands the source list to database/sql, which wants each placeholder as its own
// argument.
func onlineCoverArgs() []any {
	out := make([]any, 0, len(onlineCoverSources))
	for _, source := range onlineCoverSources {
		out = append(out, source)
	}
	return out
}

// onlineCoverAlbumSQL lists the albums showing a picture the fill took from an open database,
// with the album's own grouping artist so the queue key can be recomputed in Go.
const onlineCoverAlbumSQL = `
	SELECT t.album, ` + albumArtistBareSQL + `, t.cover_hash
	FROM tracks t JOIN cover_provenance p ON p.hash = t.cover_hash
	WHERE t.cover_hash <> '' AND p.source IN (?,?,?)
	GROUP BY 1, 2, 3`

// CoverFillCounts reads the whole queue in one statement, the way the other maintenance numbers
// do. It never asks the services anything, so it is safe to poll.
func (s *Service) CoverFillCounts(ctx context.Context) (CoverFillCounts, error) {
	o := s.coverOptions()
	out := CoverFillCounts{Online: o.Online, AutoFill: o.AutoFill, Deezer: o.Deezer,
		MinScore: o.MinScore, Batch: o.Batch, Pass: s.coverPassProgress()}
	err := s.db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM (SELECT 1 FROM tracks t WHERE t.album<>'' AND t.path<>''
				GROUP BY t.album, `+albumArtistSQL+` HAVING COUNT(NULLIF(t.cover_hash,''))=0)),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE state=?),
			(SELECT COUNT(*) FROM album_cover_jobs WHERE reviewed<>0),
			(SELECT COUNT(*) FROM (`+onlineCoverAlbumSQL+`))`,
		append([]any{coverStateQueued, coverStateRunning, coverStatePending,
			coverStateManual, coverStateResolved, coverStateDisabled}, onlineCoverArgs()...)...).
		Scan(&out.Missing, &out.Queued, &out.Running, &out.Pending, &out.Manual,
			&out.Resolved, &out.Disabled, &out.Reviewed, &out.OnlineCovers)
	if err != nil {
		return out, err
	}
	return out, nil
}

// coverResetTarget is one album whose shown picture came from an open database.
type coverResetTarget struct {
	album, artist, hash, key string
}

// CoverResetReport is the rollback's own accounting: how many albums stop showing a borrowed
// picture, how many distinct pictures that leaves unreferenced, and how many albums a person
// had approved and therefore keeps.
type CoverResetReport struct {
	Albums int64 `json:"albums"`
	Images int64 `json:"images"`
	Kept   int64 `json:"kept"`
	// Applied says whether this report came from the preview or from the write, so the console
	// can phrase the same numbers as "will clear" and "cleared".
	Applied bool `json:"applied"`
}

// coverResetTargets collects the affected albums and drops the ones a person has approved. The
// queue key is a hash of normalised names, so it has to be recomputed here rather than joined in
// SQL; the reviewed flag is read in chunks because the connection holds one statement at a time.
func (s *Service) coverResetTargets(ctx context.Context) ([]coverResetTarget, int64, error) {
	rows, err := s.db.QueryContext(ctx, onlineCoverAlbumSQL, onlineCoverArgs()...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	found := []coverResetTarget{}
	for rows.Next() {
		var t coverResetTarget
		if err := rows.Scan(&t.album, &t.artist, &t.hash); err != nil {
			return nil, 0, err
		}
		t.key = coverQueueKey(t.artist, t.album)
		found = append(found, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	kept := int64(0)
	approved := map[string]bool{}
	for start := 0; start < len(found); start += 500 {
		end := start + 500
		if end > len(found) {
			end = len(found)
		}
		placeholders := make([]string, 0, end-start)
		args := make([]any, 0, end-start)
		for _, t := range found[start:end] {
			placeholders = append(placeholders, "?")
			args = append(args, t.key)
		}
		reviewed, err := s.db.QueryContext(ctx, `SELECT album_key FROM album_cover_jobs
			WHERE reviewed<>0 AND album_key IN (`+strings.Join(placeholders, ",")+`)`, args...)
		if err != nil {
			return nil, 0, err
		}
		for reviewed.Next() {
			var key string
			if err := reviewed.Scan(&key); err != nil {
				reviewed.Close()
				return nil, 0, err
			}
			approved[key] = true
		}
		if err := reviewed.Err(); err != nil {
			reviewed.Close()
			return nil, 0, err
		}
		reviewed.Close()
	}
	targets := make([]coverResetTarget, 0, len(found))
	seen := map[string]bool{}
	for _, t := range found {
		if approved[t.key] {
			kept++
			continue
		}
		// One album can be filed under two hashes if a copy of it predates the fill; clearing the
		// album once is enough, and the extra hash is counted so the sweep knows what to expect.
		if seen[t.key] {
			continue
		}
		seen[t.key] = true
		targets = append(targets, t)
	}
	return targets, kept, nil
}

// PreviewCoverFillReset answers "how much would this take back" without writing anything.
func (s *Service) PreviewCoverFillReset(ctx context.Context) (CoverResetReport, error) {
	targets, kept, err := s.coverResetTargets(ctx)
	if err != nil {
		return CoverResetReport{}, err
	}
	return coverResetReport(targets, kept, false), nil
}

// ResetCoverFill takes the borrowed pictures out of the library: the albums go back to showing no
// art, their queue rows are held off for a miss's worth of time so the next pass does not simply
// fetch them again, and the orphan sweep reclaims the files. A scan that finds a picture in the
// listener's own files still wins, because that path never consults the queue.
//
// It holds the source lock for the same reason the other library rewrites do: a scan writing
// cover_hash while this clears it would leave an album whose art nobody can explain.
func (s *Service) ResetCoverFill(ctx context.Context) (CoverResetReport, error) {
	if !s.sourceMu.TryLock() {
		return CoverResetReport{}, ErrLibraryBusy
	}
	defer s.sourceMu.Unlock()
	targets, kept, err := s.coverResetTargets(ctx)
	if err != nil {
		return CoverResetReport{}, err
	}
	report := coverResetReport(targets, kept, true)
	if len(targets) == 0 {
		return report, nil
	}
	now := time.Now()
	// The rolled-back album is a deliberate "not this picture", so it waits as long as a confirmed
	// miss would. Anything shorter and the next pass undoes the operator's decision on its own.
	retryAt := now.Add(coverMissRetry).Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	for _, t := range targets {
		if _, err := tx.ExecContext(ctx, `UPDATE tracks SET cover_hash=''
			WHERE album=? AND `+albumArtistBareSQL+`=? AND cover_hash=?`,
			t.album, t.artist, t.hash); err != nil {
			return report, err
		}
		res, err := tx.ExecContext(ctx, `UPDATE album_cover_jobs SET
				state=?, source='', cover_source_id='', cover_hash='', fetched_at=0,
				last_error=?, next_at=?, updated_at=?
			WHERE album_key=? AND reviewed=0`,
			coverStateManual, "已由管理员回滚在线补来的封面", retryAt, now.Unix(), t.key)
		if err != nil {
			return report, err
		}
		done, err := res.RowsAffected()
		if err != nil {
			return report, err
		}
		if done > 0 {
			continue
		}
		// The album was filled before the queue existed, or its row was swept with the library.
		// File one so the console still shows why this album is bare.
		if _, err := tx.ExecContext(ctx, `INSERT INTO album_cover_jobs(
				album_key,album,album_artist,state,last_error,next_at,updated_at)
			VALUES(?,?,?,?,?,?,?) ON CONFLICT(album_key) DO NOTHING`,
			t.key, t.album, t.artist, coverStateManual, "已由管理员回滚在线补来的封面", retryAt, now.Unix()); err != nil {
			return report, err
		}
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	// The pictures are files, so the sweep that deletes them has to run after the references are
	// really gone. Without this the rolled-back art sits on disk until the next scan.
	s.pruneCovers()
	// Whatever the grids cached was painted with the rolled-back covers.
	s.BumpLibraryGeneration()
	return report, nil
}

func coverResetReport(targets []coverResetTarget, kept int64, applied bool) CoverResetReport {
	hashes := map[string]bool{}
	for _, t := range targets {
		hashes[t.hash] = true
	}
	return CoverResetReport{Albums: int64(len(targets)), Images: int64(len(hashes)), Kept: kept, Applied: applied}
}

// TriggerCoverFill is the maintenance page's retry: queue every album the library has no picture
// for, then wake the worker so the pass starts now rather than at the next interval. The request
// does not wait for the pass — a large library is paced by two public services, and an operator
// watching the counts get moving is the honest answer.
func (s *Service) TriggerCoverFill(ctx context.Context) (CoverFillTrigger, error) {
	added, err := s.enqueueCoverJobs(ctx)
	out := CoverFillTrigger{Enqueued: added}
	if err != nil {
		return out, err
	}
	s.WakeCoverFill()
	out.Status, err = s.CoverFillCounts(ctx)
	return out, err
}

// CoverFillTrigger is what a manual retry reports.
type CoverFillTrigger struct {
	Enqueued int             `json:"enqueued"`
	Status   CoverFillCounts `json:"status"`
}
