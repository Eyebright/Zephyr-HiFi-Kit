// Package library is the Roon-like music-server core: it registers SMB/CIFS
// media-library mounts, identifies every audio file by header (pure Go), and
// exposes the scanned track catalog for ZAT push playback. Mounting delegates to
// internal/mount (kernel mount.cifs); identification delegates to internal/media.
//
// Passwords are stored like node secrets (server-side only) and are never
// serialized to API clients: Mount.Password carries json:"-".
package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/coverart"
	"hifihub/server/internal/lrclib"
	"hifihub/server/internal/media"
	"hifihub/server/internal/mount"
	"hifihub/server/internal/mqa"
	"hifihub/server/internal/secretbox"
	"hifihub/server/internal/store"
)

// Source status values. Stored as "mounted"/"unmounted" for backward
// compatibility; the Go constants use the source-model names (online/offline).
const (
	StatusOffline  = "unmounted"
	StatusOnline   = "mounted"
	StatusError    = "error"
	StatusArchived = "archived"
	// Legacy aliases — remove after all callers migrate.
	StatusUnmounted = StatusOffline
	StatusMounted   = StatusOnline
)

// Source is one registered music source (local folder, SMB share, WebDAV or
// cloud drive). Password is write-only (json:"-").
type Source struct {
	Kind            string `json:"kind"`
	ID              string `json:"id"`
	Host            string `json:"host"`
	Share           string `json:"share"`
	Target          string `json:"target"`
	RootPath        string `json:"root_path"`
	VolumeUUID      string `json:"volume_uuid,omitempty"`
	Username        string `json:"username"`
	Password        string `json:"-"`
	Domain          string `json:"domain"`
	Version         string `json:"version"`
	TextEncoding    string `json:"text_encoding"`
	Writable        bool   `json:"writable"`
	AutoScan        int    `json:"auto_scan"`
	ScanIntervalMin int    `json:"scan_interval_min"`
	// IgnoreDirs lists directories this source must not index, newline-separated and
	// relative to its root. See internal/library/ignore.go for the matching rules.
	IgnoreDirs    string `json:"ignore_dirs"`
	BaseURL       string `json:"base_url,omitempty"`
	RemotePath    string `json:"remote_path,omitempty"`
	TLSMode       string `json:"tls_mode,omitempty"`
	CertPin       string `json:"cert_pin,omitempty"`
	CredCipher    string `json:"-"`
	HasCredential bool   `json:"has_credential,omitempty"`
	Status        string `json:"status"`
	Detail        string `json:"detail"`
	CreatedAt     int64  `json:"created_at"`
	MountedAt     int64  `json:"mounted_at"`
	LastScan      int64  `json:"last_scan"`
	LastSeenAt    int64  `json:"last_seen_at"`
	Label         string `json:"label"`
	Removable     bool   `json:"removable,omitempty"`
	// External marks an SMB row that lives on a system-managed (fstab/automount)
	// kernel mount the service neither creates nor releases; computed on every
	// read in GetMount/ListMounts, never stored.
	External   bool       `json:"external,omitempty"`
	ScanResult ScanResult `json:"scan_result"`
	Reused     bool       `json:"reused,omitempty"`
}

// Mount is the legacy name for Source; kept as an alias so callers that have
// not yet migrated keep compiling.
type Mount = Source

type ScanResult struct {
	Count        int `json:"count"`
	Added        int `json:"added"`
	Updated      int `json:"updated"`
	Unchanged    int `json:"unchanged"`
	Removed      int `json:"removed"`
	CoversFilled int `json:"covers_filled"`
	TagsRepaired int `json:"tags_repaired"`
	// Deferred counts files the walk could not describe this round: still being
	// copied, locked by the copier, or changed after it was read. They keep their
	// existing index row and are retried by the next scan, so an in-flight copy no
	// longer aborts the whole walk. omitempty keeps stored scan_result JSON stable.
	Deferred int `json:"deferred,omitempty"`
	// Skipped counts files the walk saw but deliberately did not index: a remote
	// source is full of .jpg, .log and .nfo next to the music, and a user who added
	// a whole drive needs to see that those were ignored rather than lost. Local
	// sources never set it, so omitempty keeps stored scan_result JSON stable.
	Skipped int `json:"skipped,omitempty"`
	// Ignored counts the index rows this scan dropped because their directory is on the
	// source's exclusion list. They are deliberately kept out of Removed: that number is
	// the walk's verdict about files no longer on disk, and conflating the two would turn
	// "you excluded 265 folders' worth of music" into "you deleted 265 files". omitempty
	// keeps stored scan_result JSON stable for every source that never lists a directory.
	Ignored int `json:"ignored,omitempty"`
}

// AddSourceRequest is the client-supplied source configuration.
type AddSourceRequest struct {
	Kind            string `json:"kind"`
	Path            string `json:"path"`
	Host            string `json:"host"`
	Share           string `json:"share"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	Domain          string `json:"domain"`
	Version         string `json:"version"`
	TextEncoding    string `json:"text_encoding"`
	Writable        bool   `json:"writable"`
	BaseURL         string `json:"base_url"`
	RemotePath      string `json:"remote_path"`
	TLSMode         string `json:"tls_mode"`
	CertPin         string `json:"cert_pin"`
	AutoScan        *int   `json:"auto_scan,omitempty"`
	ScanIntervalMin *int   `json:"scan_interval_min,omitempty"`
	// IgnoreDirs is a pointer for the same reason the two scan numbers are: an omitted
	// field on a PATCH means "leave the stored list alone", which a plain string cannot
	// say once clearing the list is itself a change.
	IgnoreDirs *string `json:"ignore_dirs,omitempty"`
}

// AddMountRequest is the legacy name for AddSourceRequest.
type AddMountRequest = AddSourceRequest

// Track is one identified audio file in a mounted library.
type Track struct {
	ID          string `json:"id"`
	SourceID    string `json:"source_id"`
	Path        string `json:"path"`
	RelPath     string `json:"rel_path"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	Genre       string `json:"genre"`
	AlbumArtist string `json:"album_artist"`
	Compilation bool   `json:"compilation"`
	// AlbumGroupArtist/AlbumGroupKind are derived per release, not read from a
	// file: the album view groups on them so a multi-artist release stays one
	// card. Kind carries why, so the UI can localize the various-artist label.
	AlbumGroupArtist string `json:"album_group_artist"`
	AlbumGroupKind   string `json:"album_group_kind"`
	Composer         string `json:"composer"`
	Year             int    `json:"year"`
	DiscNumber       int    `json:"disc_number"`
	TrackNumber      int    `json:"track_number"`
	AddedAt          int64  `json:"added_at"`
	Codec            string `json:"codec"`
	Container        string `json:"container"`
	Rate             int    `json:"rate"`
	Channels         int    `json:"channels"`
	Bits             int    `json:"bits"`
	BitRate          int    `json:"bit_rate,omitempty"`
	TotalSamples     uint64 `json:"total_samples"`
	DurationMS       int    `json:"duration_ms"`
	Decodable        bool   `json:"decodable"`
	// Convertible is the format half of "can this play": no native decoder in this
	// build, but ffmpeg can turn it into PCM. Decodable is the derived answer, so it
	// also needs ffmpeg to be installed, which is why the two are stored apart and
	// reconciled at boot by SyncConvertibleDecodable. Internal, like MQAChecked.
	Convertible bool   `json:"-"`
	MQA         bool   `json:"mqa"`
	MQAChecked  bool   `json:"-"`
	CueStart    uint64 `json:"cue_start,omitempty"`
	CueEnd      uint64 `json:"cue_end,omitempty"`
	Size        int64  `json:"size"`
	MtimeNS     int64  `json:"mtime_ns"`
	ScannedAt   int64  `json:"scanned_at"`
	CoverHash   string `json:"cover_hash"`
	// DupOf is the id of the un-stamped twin when this row is a timestamped
	// duplicate of it (see internal/library/copies.go). It rides on the wire only
	// for the rows that carry one, so the console can badge a copy it shows after
	// the album page asks for copies.
	DupOf string `json:"dup_of,omitempty"`
}

// AlbumGroupArtistKey is the release-level grouping key the album view uses
// (albumArtistSQL). Playback history snapshots it so a compilation played
// track-by-track stays one "recently listened" card.
func AlbumGroupArtistKey(t Track) string {
	if t.AlbumGroupArtist != "" {
		return t.AlbumGroupArtist
	}
	if t.AlbumArtist != "" {
		return t.AlbumArtist
	}
	return t.Artist
}

func (t Track) rawBitRate() int {
	if t.Rate <= 0 || t.Channels <= 0 {
		return 0
	}
	if t.Codec == "dsd" {
		return t.Rate * t.Channels
	}
	if strings.HasPrefix(t.Codec, "pcm") && t.Bits > 0 {
		return t.Rate * t.Channels * t.Bits
	}
	return 0
}

func (t Track) EffectiveBitRate() int {
	if raw := t.rawBitRate(); raw > 0 {
		return raw
	}
	bitRate := t.BitRate
	if bitRate <= 0 && t.Size > 0 && t.DurationMS > 0 {
		bitRate = int(t.Size * 8000 / int64(t.DurationMS))
	}
	if t.CueEnd > t.CueStart && t.TotalSamples > 0 && bitRate > 0 {
		segment := t.CueEnd - t.CueStart
		if segment < t.TotalSamples {
			bitRate = int(uint64(bitRate) * segment / t.TotalSamples)
		}
	}
	return bitRate
}

// Service manages mounts and the scanned track catalog.
type Service struct {
	sourceMu   sync.Mutex // serialize source lifecycle changes
	metadataMu sync.Mutex // serialize metadata organization apply (backup/restore)
	artistMu   sync.Mutex // serialize artist-index rebuilds
	keyMu      sync.Mutex // serialize track-key/stats rebuilds
	// scheduler manages per-source scan locks and concurrent progress tracking.
	// It replaces the old single-slot scan model with parallel per-source scans.
	scheduler *scanScheduler
	db        *sql.DB
	// rdb is the read-only connection pool from store (falls back to db when the
	// store could not open one). Hot reads — browse pages, the live-directory
	// track join, GetTrack/GetMount on the play path — go through reader() so a
	// whole-library aggregation can no longer park a play request behind the
	// single write connection. Everything that writes stays on db.
	rdb       *sql.DB
	mounts    mount.Backend
	mountRoot string
	art       *coverStore
	// Remote WebDAV sources: where their credentials are sealed, where their
	// scratch files live, and how many parallel requests one server may see.
	// boxMu guards the lazily created key ring, so an instance that never gets a
	// WebDAV source never writes a key file.
	secretsDir        string
	webdavDir         string
	webdavConcurrency int
	boxMu             sync.Mutex
	credBox           *secretbox.Box
	// scratchJanitorOnce makes StartScratchJanitor idempotent per Service: the
	// server wires the sweeper once at boot, so a second call (a test, a future
	// embedder) cannot start a duplicate janitor over the same scratch dirs.
	scratchJanitorOnce sync.Once
	// keepCoverBlob mirrors new art into the legacy covers.data column while an
	// older database still has it, so a failed offload migration stays revertible.
	keepCoverBlob bool
	// The periodic incremental scan is configured by the process environment only:
	// autoScanEnv is the startup default and the kill switch, and each music source
	// carries its own switch and interval on its mount row. The settings card that
	// used to store a global override in server_state is gone; autoScanMu guards the
	// in-memory copy and the in-flight pass' abort function, and autoScanWake lets a
	// saved per-source change take effect without restarting the server.
	autoScanMu    sync.Mutex
	autoScanEnv   AutoScanOptions
	autoScanWake  chan struct{}
	autoScanAbort context.CancelFunc
	// Lyrics are read from the source mount and, when the operator opts in, asked of
	// LRCLIB. lyricsMu guards the settings and the lazily built client; the client
	// itself serialises its own requests, so a server process never has two lookups in
	// flight. See internal/library/lyrics.go for the level order and the caching rules.
	lyricsMu     sync.Mutex
	lyrics       LyricsOptions
	lyricsClient *lrclib.Client
	// Album art the library does not have is asked of the open databases, on the same
	// terms: coverMu guards the settings and the lazily built clients, each client
	// serialises its own requests, and CoverFillLoop runs one pass at a time so no
	// album is looked up twice at once. See internal/library/coverfill.go for the
	// level order, the scoring bar and the queue's states.
	coverMu   sync.Mutex
	cover     CoverOptions
	coverMB   *coverart.MusicBrainz
	coverCAA  *coverart.Archive
	coverWake chan struct{}
	// coverPass is the live (or last finished) cover fill pass, kept in memory only.
	coverPassMu sync.Mutex
	coverPass   CoverFillPass
	// allowedRoots restricts which server-side directories may be added as
	// local music sources. An empty list means any absolute path is accepted.
	allowedRoots []string
	// libraryGen counts the writes that change what a browse page contains (the
	// materialized keys and counters, favorites, backfilled covers). The console's
	// short-lived response cache keys on it, so a mutation invalidates every cached
	// page in one atomic step instead of needing a per-endpoint purge. The counter
	// is mirrored into server_state by BumpLibraryGeneration so a restarted server
	// resumes from the same number and can still trust the durable browse_cache.
	libraryGen atomic.Int64
	// genWake nudges the single persistence goroutine to mirror the current
	// libraryGen into server_state (lazily started, see persistGenerationAsync).
	// Depth 1: a pending nudge already means "flush the latest", so a bump never blocks.
	genWake      chan struct{}
	genPersistMu sync.Mutex
	// browseFlights coalesces concurrent identical cold browse requests: the first
	// caller computes, the rest wait on it and share the page, so clicking through
	// a folder view cannot stack N whole-library aggregation passes onto the single
	// database connection. Guarded by browseMu.
	browseMu      sync.Mutex
	browseFlights map[string]*browseFlight
	// statsGen counts the writes that only change play-derived numbers — a recorded
	// play moves the badges and the plays sort, nothing else. It is deliberately not
	// libraryGen: a play must not empty the live directory windows and the durable
	// folder snapshots, because that is what turned every playback into the next
	// directory click paying a cold whole-library pass. The console's response cache
	// keys on it, so badges update on the next request, while a stale snapshot is
	// served until one background refresh per key lands (see browse_cache.go).
	// In-memory only: after a restart nothing was cached in the first place.
	statsGen atomic.Int64
	// refreshing guards the single background snapshot refresh per browse key, so a
	// burst of plays cannot stack recomputations of the same folder page.
	refreshMu  sync.Mutex
	refreshing map[string]bool
	// liveCache holds the short-TTL directory windows and in-flight coalescing of
	// LiveBrowse (folder browsing straight off the cloud source, decoupled from
	// the scan). Guarded by liveMu; cleared wholesale when the library generation
	// bumps, because a scan commit is exactly when a page's track join goes stale.
	liveMu    sync.Mutex
	liveCache map[liveBrowseKey]*liveFlight
	// watchStarter is notified when local/removable sources come online or go
	// offline, so the file system watcher can start/stop monitoring them.
	// It is nil when no watch manager is configured (e.g., tests).
	watchStarter WatchStarter
}

// WatchStarter is the interface the library uses to notify the file system
// watcher about source lifecycle changes. The watch.Manager implements this.
type WatchStarter interface {
	StartWatch(sourceID, rootPath string) error
	StopWatch(sourceID string) error
}

// ScanProgress is the live counter of the single running (or last finished)
// scan. It lives in memory only: a restart drops it along with the scan.
type ScanProgress struct {
	SourceID      string `json:"source_id"`
	Running       bool   `json:"running"`
	Phase         string `json:"phase"` // starting|walking|writing|done|error
	Walked        int    `json:"walked"`
	TotalEstimate int    `json:"total_estimate"`
	Added         int    `json:"added"`
	Updated       int    `json:"updated"`
	Unchanged     int    `json:"unchanged"`
	Removed       int    `json:"removed"`
	CoversFilled  int    `json:"covers_filled"`
	Deferred      int    `json:"deferred"`
	// FileError is the first concrete per-file read failure of the running (or last)
	// scan, formatted "path: detail". A walk that defers thousands of files used to
	// report only a count, which left the operator with no way to see why without
	// shell access; one sample is enough to name the cause.
	FileError  string `json:"file_error"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Error      string `json:"error"`
}

// MarkScanStarted claims the per-source scan slot; false means a scan is already
// running for this source. Multiple sources can scan in parallel.
func (s *Service) MarkScanStarted(id string) bool {
	if !s.scheduler.lockSource(id) {
		return false
	}
	s.scheduler.setProgress(id, &ScanProgress{SourceID: id, Running: true, Phase: "starting", StartedAt: time.Now().Unix()})
	return true
}

// FinishScan releases the per-source scan lock. It should be called when a scan
// that was started with MarkScanStarted completes, whether successfully or not.
func (s *Service) FinishScan(id string) {
	s.scheduler.unlockSource(id)
}

// ScanProgress returns a copy of the live scan counters for one source.
// For backward compatibility, if id is empty, it returns the first running scan.
func (s *Service) ScanProgress() ScanProgress {
	return s.ScanProgressFor("")
}

// ScanProgressFor returns a copy of the live scan counters for the given source.
// If id is empty, it returns the first running scan found, or the most recent
// completed scan if none are running.
func (s *Service) ScanProgressFor(id string) ScanProgress {
	if id == "" {
		// Backward compatibility: return first running or most recent
		all := s.scheduler.allProgress()
		for _, p := range all {
			if p.Running {
				return p
			}
		}
		// Return most recent by StartedAt
		var latest ScanProgress
		for _, p := range all {
			if p.StartedAt > latest.StartedAt {
				latest = p
			}
		}
		return latest
	}
	return s.scheduler.getProgress(id)
}

// AllScanProgress returns a snapshot of all scan progress, keyed by source ID.
func (s *Service) AllScanProgress() map[string]ScanProgress {
	return s.scheduler.allProgress()
}

// CancelScan aborts a running scan for the given source.
func (s *Service) CancelScan(id string) bool {
	return s.scheduler.cancelScan(id)
}

// InterruptedScan reports the persisted walk cursor of a scan that did not
// finish (process restart), so the next boot can resume where it stopped.
func (s *Service) InterruptedScan() (mountID, rel string, ok bool) {
	err := s.db.QueryRow(`SELECT value FROM server_state WHERE key='scan_cursor_mount'`).Scan(&mountID)
	if err != nil || mountID == "" {
		return "", "", false
	}
	if err := s.db.QueryRow(`SELECT value FROM server_state WHERE key='scan_cursor_rel'`).Scan(&rel); err != nil {
		return "", "", false
	}
	return mountID, rel, true
}

func (s *Service) saveScanCursor(mountID, rel string) {
	_, _ = s.db.Exec(`INSERT INTO server_state(key,value) VALUES('scan_cursor_mount',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, mountID)
	_, _ = s.db.Exec(`INSERT INTO server_state(key,value) VALUES('scan_cursor_rel',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, rel)
}

func (s *Service) clearScanCursor() {
	_, _ = s.db.Exec(`DELETE FROM server_state WHERE key IN ('scan_cursor_mount','scan_cursor_rel')`)
}

// SetAllowedRoots configures which server-side directories may be added as
// local music sources. An empty slice means any absolute path is accepted.
func (s *Service) SetAllowedRoots(roots []string) {
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	s.allowedRoots = append([]string(nil), roots...)
}

// AllowedRoots returns a copy of the configured allowed roots.
func (s *Service) AllowedRoots() []string {
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	return append([]string(nil), s.allowedRoots...)
}

const settingsAllowedRootsKey = "settings.allowed_roots.v1"

// GetStoredAllowedRoots returns the persisted allowed roots and whether a stored
// row exists. A missing row is not an error: the caller keeps the env defaults.
func (s *Service) GetStoredAllowedRoots() ([]string, bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM server_state WHERE key=?`, settingsAllowedRootsKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var roots []string
	if err := json.Unmarshal([]byte(value), &roots); err != nil {
		return nil, false, err
	}
	return roots, true, nil
}

// UpdateStoredAllowedRoots persists the allowed roots list. An empty slice clears
// the row so the environment variable takes over again.
func (s *Service) UpdateStoredAllowedRoots(roots []string) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(roots) == 0 {
		if _, err = tx.Exec(`DELETE FROM server_state WHERE key=?`, settingsAllowedRootsKey); err != nil {
			return err
		}
	} else {
		value, err := json.Marshal(roots)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO server_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, settingsAllowedRootsKey, string(value)); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// Update the in-memory copy so the change takes effect immediately.
	s.SetAllowedRoots(roots)
	return nil
}

// BrowseLocalDirectory validates a path for the directory browser: it must be
// an absolute path that resolves to an existing directory within the allowed
// roots (when configured). The resolved, symlink-free path is returned.
func (s *Service) BrowseLocalDirectory(p string) (string, error) {
	return s.localDirectory(p)
}

func (s *Service) progUpdate(fn func(p *ScanProgress)) {
	// Update all running scans, or the most recent if none are running.
	// This preserves backward compatibility with code that doesn't specify a source.
	all := s.scheduler.allProgress()
	for id, p := range all {
		if p.Running {
			pp := p
			fn(&pp)
			s.scheduler.setProgress(id, &pp)
			return
		}
	}
	// No running scan; update the most recent one
	var latestID string
	var latest ScanProgress
	for id, p := range all {
		if p.StartedAt > latest.StartedAt {
			latest = p
			latestID = id
		}
	}
	if latestID != "" {
		fn(&latest)
		s.scheduler.setProgress(latestID, &latest)
	}
}

// progUpdateFor updates progress for a specific source.
func (s *Service) progUpdateFor(id string, fn func(p *ScanProgress)) {
	p := s.scheduler.getProgress(id)
	fn(&p)
	s.scheduler.setProgress(id, &p)
}

// New builds a library service. mountRoot is the parent directory under which
// each share is mounted (one subdirectory per mount id). On Windows shares are
// reached directly over UNC and mountRoot is unused. coversDir holds the
// content-addressed artwork files and defaults to <database dir>/artwork.
func New(s *store.Store, m mount.Backend, mountRoot, coversDir string) *Service {
	if coversDir == "" {
		coversDir = filepath.Join(s.Dir, "artwork")
	}
	keepBlob, err := hasCoverBlobColumn(s.DB)
	if err != nil {
		// Unreadable schema: assume the legacy column is still there. Writing an
		// extra blob is recoverable, losing one is not.
		keepBlob = true
	}
	svc := &Service{db: s.DB, rdb: s.RDB, mounts: m, mountRoot: mountRoot, art: newCoverStore(coversDir),
		keepCoverBlob: keepBlob, autoScanEnv: DefaultAutoScanOptions(), autoScanWake: make(chan struct{}, 1),
		coverWake: make(chan struct{}, 1), scheduler: newScanScheduler(),
		webdavDir: filepath.Join(s.Dir, "webdav"), webdavConcurrency: 4,
		browseFlights: map[string]*browseFlight{}}
	// Resume the invalidation counter from its durable mirror: a restart must not
	// hand gen 1 to snapshots written under gen 7. No row (fresh database, or one
	// from before the mirror existed) starts the count at zero.
	var gen string
	if err := s.DB.QueryRow(`SELECT value FROM server_state WHERE key='library_gen'`).Scan(&gen); err == nil {
		if n, perr := strconv.ParseInt(gen, 10, 64); perr == nil && n > 0 {
			svc.libraryGen.Store(n)
		}
	}
	if svc.rdb == nil {
		svc.rdb = s.DB
	}
	return svc
}

// reader answers with the handle every catalog read should use: the store's
// read-only pool, or the single writer when no pool was opened. Never read
// through it inside an open transaction on db — uncommitted rows of that
// transaction are invisible here, which is exactly why writes and read-your-own
// writes stay on db.
func (s *Service) reader() *sql.DB {
	if s.rdb != nil {
		return s.rdb
	}
	return s.db
}

// SetRemoteSources points the service at the directories a WebDAV source needs
// and at the key ring that seals its credentials.
//
// secretsDir holds master.key, one 32-byte AES-256 key per server instance,
// created on the first WebDAV source that carries a password. It sits beside the
// database on purpose: someone who can copy hifihub.db can usually read that
// directory too, but a database that leaks on its own — a support archive, a
// sync mishap — does not hand over the passwords to the user's cloud drive.
// Passing an empty secretsDir leaves credentials in plaintext, which is what
// every row written before the box existed already is.
//
// scratchDir is where remote sources keep their transient files: nothing needed
// for playback is stored (audio is range-streamed), only the metadata reads an
// Ogg or M4A container forces to be a whole file. concurrency caps simultaneous
// requests to one server so a scan cannot become a flood a NAS answers with 429.
func (s *Service) SetRemoteSources(secretsDir, scratchDir string, concurrency int) *Service {
	s.secretsDir = secretsDir
	if scratchDir != "" {
		s.webdavDir = scratchDir
	}
	if concurrency > 0 {
		s.webdavConcurrency = concurrency
	}
	return s
}

// SetWatchStarter injects the file system watch manager so the library can
// notify it when local/removable sources come online or go offline.
func (s *Service) SetWatchStarter(ws WatchStarter) *Service {
	s.watchStarter = ws
	return s
}

// ScanIncremental triggers an incremental scan for the given source.
// This implements the watch.Scanner interface.
func (s *Service) ScanIncremental(ctx context.Context, sourceID string) error {
	_, err := s.ScanChanges(ctx, sourceID, false)
	return err
}

// ScanFull triggers a full rescan for the given source.
// This implements the watch.Scanner interface.
func (s *Service) ScanFull(ctx context.Context, sourceID string) error {
	_, err := s.ScanChanges(ctx, sourceID, true)
	return err
}

// remoteDir is the per-mount scratch root. A WebDAV source has no kernel mount
// point, so its target column is this directory: it keeps the existing "target is
// where this source's files are" invariant true without ever being read as a
// share, and deleting the source can remove it.
func (s *Service) remoteDir(id string) string {
	return filepath.Join(s.webdavDir, id)
}

// mountable reports whether a source occupies a kernel mount that has to be released
// before the row is archived or deleted. A local folder is a directory and a WebDAV
// source is an HTTP endpoint; neither has anything for mount.cifs to unmount, and
// asking for one would be an error the user cannot fix.
func (s *Service) mountable(m Mount) bool {
	return m.Kind != "local" && m.Kind != kindWebDAV && m.Kind != kindBaidu && !s.usesSystemMount(m)
}

// spec builds the mount.Spec for a stored mount row.
func (m Mount) spec() mount.Spec {
	return mount.Spec{
		Host: m.Host, Share: m.Share, Target: m.Target,
		Username: m.Username, Password: m.Password, Domain: m.Domain,
		Version: m.Version, Writable: m.Writable,
	}
}

// lockLifecycle takes the two locks every mount lifecycle change needs, without
// queueing behind work already in flight. A scan's commit phase and a remote
// probe hold sourceMu for minutes over slow storage; the old blocking locks made
// the console's delete/connect buttons freeze with no feedback (the 服务端卡死
// false alarm on the v1.05 night, 2026-12-22). Callers surface ErrLibraryBusy
// instead, so the operator retries when the library is idle. Callers defer
// sourceMu.Unlock() before defer metadataMu.Unlock(), so LIFO defers release
// them in acquire order.
func (s *Service) lockLifecycle() error {
	if !s.metadataMu.TryLock() {
		return ErrLibraryBusy
	}
	if !s.sourceMu.TryLock() {
		s.metadataMu.Unlock()
		return ErrLibraryBusy
	}
	return nil
}

// AddMount validates and registers a share (unmounted). On Linux the local mount
// point is mountRoot/<id>; path.Join keeps Linux-style forward slashes on every
// host. On Windows there is no kernel mount: the target is the UNC share itself,
// read directly through the system SMB client.
func (s *Service) AddMount(req AddMountRequest) (Mount, error) {
	if err := s.lockLifecycle(); err != nil {
		return Mount{}, err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	id := "mnt-" + uuid.NewString()
	m, err := s.configuredMount(id, req)
	if err != nil {
		return Mount{}, err
	}
	existing, err := s.ListMounts()
	if err != nil {
		return Mount{}, err
	}
	for _, old := range existing {
		if !sameSource(old, m) {
			continue
		}
		if old.Status == StatusArchived {
			// A re-added source keeps the scan settings it was archived with unless
			// this request mentions them: an add request that says nothing about
			// scheduling must not silently reset a tuned source to "follow".
			if req.AutoScan == nil {
				m.AutoScan = old.AutoScan
			}
			if req.ScanIntervalMin == nil {
				m.ScanIntervalMin = old.ScanIntervalMin
			}
			if req.IgnoreDirs == nil {
				m.IgnoreDirs = old.IgnoreDirs
			}
			password, cipher := m.Password, m.CredCipher
			if req.Password != "" && (m.Kind == kindBaidu || m.Kind == kindWebDAV) {
				// configuredMount sealed the credential against the freshly generated
				// id, but the row that keeps it is old.ID and the ciphertext is bound
				// to the mount id via AAD. Reseal so the archived row stays readable.
				password, cipher, err = s.sealCredential(old.ID, req.Password)
				if err != nil {
					return Mount{}, err
				}
			}
			_, err = s.db.Exec(`UPDATE mounts SET status=?,detail='',username=?,password=?,domain=?,version=?,text_encoding=?,writable=?,auto_scan=?,scan_interval_min=?,ignore_dirs=?,base_url=?,remote_path=?,tls_mode=?,cert_pin=?,cred_cipher=? WHERE id=?`,
				StatusUnmounted, m.Username, password, m.Domain, m.Version, m.TextEncoding, boolInt(m.Writable), m.AutoScan, m.ScanIntervalMin, m.IgnoreDirs,
				m.BaseURL, m.RemotePath, m.TLSMode, m.CertPin, cipher, old.ID)
			if err != nil {
				return Mount{}, err
			}
			old, err = s.GetMount(old.ID)
			if err != nil {
				return Mount{}, err
			}
			s.SeedSourceCount(old.ID)
		} else if req.Password != "" && (old.Kind == kindBaidu || old.Kind == kindWebDAV) {
			// Re-adding the same cloud folder with fresh credentials (typically a
			// reauthorised Baidu token or a rotated WebDAV password) must replace the
			// stored secret bound to this row's id and let the next Mount re-probe.
			password, cipher, serr := s.sealCredential(old.ID, req.Password)
			if serr != nil {
				return Mount{}, serr
			}
			_, err = s.db.Exec(`UPDATE mounts SET password=?,cred_cipher=?,status=?,detail='' WHERE id=?`,
				password, cipher, StatusUnmounted, old.ID)
			if err != nil {
				return Mount{}, err
			}
			old, err = s.GetMount(old.ID)
			if err != nil {
				return Mount{}, err
			}
		}
		old.Reused = true
		return old, nil
	}
	_, err = s.db.Exec(`INSERT INTO mounts
		(id,host,share,target,username,password,domain,version,text_encoding,writable,status,detail,created_at,mounted_at,kind,auto_scan,scan_interval_min,ignore_dirs,base_url,remote_path,tls_mode,cert_pin,cred_cipher)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, m.Host, m.Share, m.Target, m.Username, m.Password, m.Domain, m.Version, m.TextEncoding,
		boolInt(m.Writable), StatusUnmounted, "", time.Now().Unix(), 0, m.Kind, m.AutoScan, m.ScanIntervalMin, m.IgnoreDirs,
		m.BaseURL, m.RemotePath, m.TLSMode, m.CertPin, m.CredCipher)
	if err != nil {
		return Mount{}, err
	}
	// The source list and the folders card are cached together, so the new row's count
	// has to be there before either page is painted again.
	s.SeedSourceCount(id)
	return s.GetMount(id)
}

const sourceCols = `id,host,share,target,username,password,domain,version,text_encoding,writable,status,detail,created_at,mounted_at,kind,last_scan,scan_result,auto_scan,scan_interval_min,ignore_dirs,base_url,remote_path,tls_mode,cert_pin,cred_cipher,root_path,volume_uuid,last_seen_at,label,removable`

// mountCols is the legacy name for sourceCols.
const mountCols = sourceCols

func scanSource(row interface{ Scan(...any) error }) (Source, error) {
	var m Source
	var writable int
	var result string
	var removable int
	err := row.Scan(&m.ID, &m.Host, &m.Share, &m.Target, &m.Username, &m.Password, &m.Domain,
		&m.Version, &m.TextEncoding, &writable, &m.Status, &m.Detail, &m.CreatedAt, &m.MountedAt, &m.Kind, &m.LastScan, &result,
		&m.AutoScan, &m.ScanIntervalMin, &m.IgnoreDirs, &m.BaseURL, &m.RemotePath, &m.TLSMode, &m.CertPin, &m.CredCipher,
		&m.RootPath, &m.VolumeUUID, &m.LastSeenAt, &m.Label, &removable)
	if err != nil {
		return m, err
	}
	m.Writable = writable == 1
	m.Removable = removable == 1
	m.HasCredential = m.Password != ""
	err = json.Unmarshal([]byte(result), &m.ScanResult)
	return m, err
}

// scanMount is the legacy name for scanSource.
var scanMount = scanSource

// GetMount returns one mount (password included for internal use; the API layer
// re-marshals Mount which drops it).
func (s *Service) GetMount(id string) (Mount, error) {
	row := s.reader().QueryRow(`SELECT `+mountCols+` FROM mounts WHERE id=?`, id)
	m, err := scanMount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return m, catalog.ErrNotFound
	}
	m.External = s.usesSystemMount(m)
	return m, err
}

// ListMounts returns all mounts ordered by creation time.
func (s *Service) ListMounts() ([]Mount, error) {
	rows, err := s.db.Query(`SELECT ` + mountCols + ` FROM mounts ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mount{}
	for rows.Next() {
		m, err := scanMount(rows)
		if err != nil {
			return nil, err
		}
		m.External = s.usesSystemMount(m)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Service) ArchiveMount(ctx context.Context, id string) (Mount, error) {
	if err := s.lockLifecycle(); err != nil {
		return Mount{}, err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	m, err := s.GetMount(id)
	if err != nil {
		return Mount{}, err
	}
	if s.mountable(m) && m.Status == StatusMounted {
		if err := s.mounts.Unmount(ctx, m.Target); err != nil {
			return Mount{}, err
		}
	}
	_, err = s.db.ExecContext(ctx, `UPDATE mounts SET status=?,detail='',mounted_at=0,username='',password='',domain='' WHERE id=?`, StatusArchived, id)
	if err != nil {
		return Mount{}, err
	}
	return s.GetMount(id)
}

func (s *Service) DeleteMount(ctx context.Context, id string) error {
	if err := s.lockLifecycle(); err != nil {
		return err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	m, err := s.GetMount(id)
	if err != nil {
		return err
	}
	// The walk has to die with the source. It only inspects its context between
	// entries, so deleting the row alone leaves a scan indexing a source that no
	// longer exists, plus a progress card that keeps reporting Running=true under
	// an id nothing can cancel any more (scheduler.cleanupSource). Same order the
	// volume-disappeared path uses: stop the scan and the watcher, then erase.
	s.scheduler.cleanupSource(id)
	if s.watchStarter != nil {
		if err := s.watchStarter.StopWatch(id); err != nil {
			slog.Warn("停止文件监听失败", "source", id, "err", err)
		}
	}
	if s.mountable(m) && m.Status == StatusMounted {
		if err := s.mounts.Unmount(ctx, m.Target); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE source_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mounts WHERE id=?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Drop the scheduling entry as well: an auto-scan pass that still holds this
	// id would otherwise re-arm a scan for a source that is gone, and a resume
	// cursor pointing at it could never be cleared from the console.
	s.NotifyMountScanChange(id, false)
	if cm, _, ok := s.InterruptedScan(); ok && cm == id {
		s.clearScanCursor()
	}
	// The counters and materialized keys describe the catalog that just lost a
	// whole source; without this they would sit stale until the next scan.
	if err := s.RebuildTrackKeys(ctx); err != nil {
		slog.Warn("rebuild track keys", "err", err)
	}
	// The removed source's folders are gone from the index, so every group they belonged to has
	// to leave the review list with them rather than offer an exclusion for a source that no
	// longer exists.
	s.refreshDupDirsAfter(ctx, "移除音乐源")
	s.pruneCovers()
	return nil
}

// Reconnect restores sources whose saved state is mounted, which recovers the
// Windows SMB session after a reboot. Intentionally unmounted or archived
// sources are left alone.
func (s *Service) Reconnect(ctx context.Context) (attempted, restored int, failures []string) {
	ms, err := s.ListMounts()
	if err != nil {
		return 0, 0, []string{err.Error()}
	}
	for _, m := range ms {
		if m.Status != StatusMounted {
			continue
		}
		attempted++
		mounted, err := s.Mount(ctx, m.ID)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		if mounted.Status != StatusMounted {
			failures = append(failures, mounted.Detail)
			continue
		}
		restored++
	}
	return attempted, restored, failures
}

// Mount performs the kernel CIFS mount and records the outcome.
func (s *Service) Mount(ctx context.Context, id string) (Mount, error) {
	if err := s.lockLifecycle(); err != nil {
		return Mount{}, err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Mount{}, err
	}
	m, err := s.GetMount(id)
	if err != nil {
		return m, err
	}
	if m.Kind == kindWebDAV {
		// "Mounting" a remote folder is proving we can list it. Nothing kernel-side is
		// created, so the only state worth recording is whether the server answered, and
		// the scratch directory that a metadata read may need later.
		if err := os.MkdirAll(m.Target, 0o700); err != nil {
			s.setStatus(id, StatusError, err.Error(), 0)
			return s.GetMount(id)
		}
		if err := s.probeRemote(ctx, m); err != nil {
			s.setStatus(id, StatusError, remoteDetail(err), 0)
			return s.GetMount(id)
		}
		s.setStatus(id, StatusMounted, "", time.Now().Unix())
		return s.GetMount(id)
	}
	if m.Kind == kindBaidu {
		if err := os.MkdirAll(m.Target, 0o700); err != nil {
			s.setStatus(id, StatusError, err.Error(), 0)
			return s.GetMount(id)
		}
		if err := s.probeBaidu(ctx, m); err != nil {
			s.setStatus(id, StatusError, baiduDetail(err), 0)
			return s.GetMount(id)
		}
		s.setStatus(id, StatusMounted, "", time.Now().Unix())
		return s.GetMount(id)
	}
	if m.Kind == "local" {
		if _, err := s.localDirectoryNoLock(m.Target); err != nil {
			s.setStatus(id, StatusError, err.Error(), 0)
		} else {
			s.setStatus(id, StatusMounted, "", time.Now().Unix())
		}
		return s.GetMount(id)
	}
	// Best-effort: mount.cifs needs this dir and surfaces the real error if absent.
	// UNC targets are remote shares; creating them locally would be wrong.
	if s.usesSystemMount(m) {
		// The share is mounted by the system (an fstab entry or a systemd automount
		// unit). The service neither creates nor releases that mount; it proves the
		// kernel mount table still backs this host+share at this directory and
		// adopts it. mount.cifs would fail here anyway without root.
		ok, err := externalMountMatches(m.Target, m.Host, m.Share)
		if err != nil || !ok {
			s.setStatus(id, StatusError,
				fmt.Sprintf("%s 当前不是 %s 的系统挂载点，请恢复 fstab/automount 后重试", m.Target, normalizeUNC(m.Host, m.Share)), 0)
			return s.GetMount(id)
		}
		s.setStatus(id, StatusMounted, "", time.Now().Unix())
		return s.GetMount(id)
	}
	if !mount.IsUNC(m.Target) {
		_ = os.MkdirAll(m.Target, 0o755)
	}
	if err := s.mounts.Mount(ctx, m.spec()); err != nil {
		s.setStatus(id, StatusError, err.Error(), 0)
		return s.GetMount(id)
	}
	now := time.Now().Unix()
	s.setStatus(id, StatusMounted, "", now)
	return s.GetMount(id)
}

// Unmount releases the share and records the outcome.
func (s *Service) Unmount(ctx context.Context, id string) (Mount, error) {
	if err := s.lockLifecycle(); err != nil {
		return Mount{}, err
	}
	defer s.sourceMu.Unlock()
	defer s.metadataMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Mount{}, err
	}
	m, err := s.GetMount(id)
	if err != nil {
		return m, err
	}
	if m.Kind == "local" || m.Kind == kindWebDAV || m.Kind == kindBaidu || s.usesSystemMount(m) {
		// Nothing kernel-side to release: a remote source only stops being scanned
		// and played, and a system-managed mount belongs to fstab/systemd, not to
		// this service. Unmounting one here would take the share away from the host.
		s.setStatus(id, StatusUnmounted, "", 0)
		return s.GetMount(id)
	}
	if err := s.mounts.Unmount(ctx, m.Target); err != nil {
		s.setStatus(id, StatusError, err.Error(), 0)
		return s.GetMount(id)
	}
	s.setStatus(id, StatusUnmounted, "", 0)
	return s.GetMount(id)
}

func (s *Service) setStatus(id, status, detail string, mountedAt int64) {
	_, _ = s.db.Exec(`UPDATE mounts SET status=?,detail=?,mounted_at=? WHERE id=?`,
		status, detail, mountedAt, id)
}

// audioExts are the file extensions the scanner catalogues. Identification (not
// the extension) decides the codec; the extension only gates which files we probe.
var audioExts = map[string]bool{
	".flac": true, ".wav": true, ".wave": true, ".mp3": true, ".ogg": true, ".oga": true,
	".opus": true, ".m4a": true, ".mp4": true, ".aac": true, ".adts": true, ".dsf": true,
	".dff": true, ".aiff": true, ".aif": true, ".wma": true, ".alac": true,
}

// scanProbe and scanLstat are the two filesystem touchpoints of a walk that a
// test replaces to reproduce a file that moves on while the scan is reading it.
var (
	scanProbe = media.ProbeFile
	scanLstat = os.Lstat
)

func (s *Service) Scan(ctx context.Context, id string) (int, error) {
	result, err := s.ScanChanges(ctx, id, false)
	return result.Count, err
}

// ScanChanges runs a scan with per-source locking. Multiple sources can scan
// in parallel; the same source cannot be scanned twice concurrently.
func (s *Service) ScanChanges(ctx context.Context, id string, full bool) (ScanResult, error) {
	// The per-source lock is acquired by MarkScanStarted; if it fails, another
	// scan is already running for this source.
	if !s.MarkScanStarted(id) {
		return ScanResult{}, fmt.Errorf("source %s is already being scanned", id)
	}
	// Set up cancellation so the scan can be aborted.
	scanCtx, cancel := context.WithCancel(ctx)
	s.scheduler.setCancel(id, cancel)
	defer func() {
		cancel()
		s.scheduler.unlockSource(id)
	}()
	return s.scanChangesLocked(scanCtx, id, full)
}

// ScanChangesForAPI runs a scan assuming the caller has already acquired the
// per-source lock via MarkScanStarted. The caller must call FinishScan when done.
func (s *Service) ScanChangesForAPI(ctx context.Context, id string, full bool) (ScanResult, error) {
	// Set up cancellation so the scan can be aborted.
	scanCtx, cancel := context.WithCancel(ctx)
	s.scheduler.setCancel(id, cancel)
	defer cancel()
	return s.scanChangesLocked(scanCtx, id, full)
}

func (s *Service) scanChangesLocked(ctx context.Context, id string, full bool) (ScanResult, error) {
	res, err := s.scanChanges(ctx, id, full)
	if err != nil {
		// The persisted walk cursor exists to resume a scan the process could not
		// finish. A scan that returned is finished, successful or not: leaving its
		// cursor behind would make the next update pass skip everything before it
		// without checking. Only this source's cursor is touched, so a failed scan
		// of another source cannot discard a real resume point.
		if cm, _, ok := s.InterruptedScan(); ok && cm == id {
			s.clearScanCursor()
		}
	}
	s.progUpdateFor(id, func(p *ScanProgress) {
		p.Running = false
		p.FinishedAt = time.Now().Unix()
		if err != nil {
			p.Phase, p.Error = "error", err.Error()
		} else {
			p.Phase, p.Error = "done", ""
			p.Added, p.Updated, p.Unchanged, p.Removed = res.Added, res.Updated, res.Unchanged, res.Removed
			p.CoversFilled, p.Deferred = res.CoversFilled, res.Deferred
		}
	})
	return res, err
}

// upsertTrack inserts or refreshes one track row inside the given transaction.
func (s *Service) upsertTrack(ctx context.Context, tx *sql.Tx, t Track) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO tracks
		(id,source_id,path,rel_path,title,artist,album,codec,container,rate,channels,bits,bit_rate,
		 total_samples,duration_ms,decodable,convertible,mqa,mqa_checked,size,scanned_at,cover_hash,added_at,genre,
		 album_artist,composer,year,disc_number,track_number,mtime_ns,cue_start,cue_end,
		 compilation,album_group_artist,album_group_kind)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET path=excluded.path,title=excluded.title,artist=excluded.artist,
		album=excluded.album,codec=excluded.codec,container=excluded.container,rate=excluded.rate,
		channels=excluded.channels,bits=excluded.bits,total_samples=excluded.total_samples,
		bit_rate=excluded.bit_rate,duration_ms=excluded.duration_ms,decodable=excluded.decodable,
		convertible=excluded.convertible,mqa=excluded.mqa,
		mqa_checked=excluded.mqa_checked,size=excluded.size,
		scanned_at=excluded.scanned_at,cover_hash=excluded.cover_hash,genre=excluded.genre,
		album_artist=excluded.album_artist,composer=excluded.composer,year=excluded.year,
		disc_number=excluded.disc_number,track_number=excluded.track_number,mtime_ns=excluded.mtime_ns,
		cue_start=excluded.cue_start,cue_end=excluded.cue_end,
		compilation=excluded.compilation,album_group_artist=excluded.album_group_artist,
		album_group_kind=excluded.album_group_kind`,
		t.ID, t.SourceID, t.Path, t.RelPath, t.Title, t.Artist, t.Album, t.Codec, t.Container,
		t.Rate, t.Channels, t.Bits, t.BitRate, t.TotalSamples, t.DurationMS, boolInt(t.Decodable), boolInt(t.Convertible), boolInt(t.MQA), boolInt(t.MQAChecked), t.Size,
		t.ScannedAt, t.CoverHash, t.AddedAt, t.Genre, t.AlbumArtist, t.Composer,
		t.Year, t.DiscNumber, t.TrackNumber, t.MtimeNS, t.CueStart, t.CueEnd,
		boolInt(t.Compilation), t.AlbumGroupArtist, t.AlbumGroupKind)
	return err
}

func (s *Service) scanChanges(ctx context.Context, id string, full bool) (ScanResult, error) {
	result := ScanResult{}
	if err := ctx.Err(); err != nil {
		return ScanResult{}, err
	}
	m, err := s.GetMount(id)
	if err != nil {
		return ScanResult{}, err
	}
	if m.Status != StatusMounted {
		return ScanResult{}, ErrNotMounted
	}
	if m.Kind == kindWebDAV || m.Kind == kindBaidu {
		// A remote folder has no local directory to walk, so the filesystem half of
		// this function cannot apply to it at all. Everything after this point is the
		// local/SMB path.
		return s.scanRemoteChanges(ctx, m, full)
	}
	if m.Kind != "local" {
		if err := s.mounts.Check(ctx, m.Target); err != nil {
			return ScanResult{}, err
		}
	}
	root, err := s.localDirectory(m.Target)
	if err != nil {
		return ScanResult{}, err
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return ScanResult{}, err
	}
	byPath, err := s.scanIdentities(ctx, id)
	if err != nil {
		return ScanResult{}, err
	}
	previous, err := s.ListTracks(id)
	if err != nil {
		return ScanResult{}, err
	}
	remaining := make(map[string]Track, len(previous))
	prevByRel := make(map[string]Track, len(previous))
	for _, t := range previous {
		remaining[t.RelPath] = t
		prevByRel[t.RelPath] = t
	}
	// ign carries mounts.ignore_dirs. A directory on the list is never entered, and the
	// rows it used to hold are reported and dropped as excluded rather than as files the
	// user deleted, which is why they get their own set instead of joining remaining.
	ign := parseIgnoreDirs(m.IgnoreDirs)
	excluded := map[string]Track{}
	s.progUpdateFor(id, func(p *ScanProgress) {
		p.SourceID, p.Running, p.Phase = id, true, "walking"
		p.TotalEstimate, p.StartedAt = len(previous), time.Now().Unix()
		p.Walked, p.Added, p.Updated, p.Unchanged, p.Removed, p.CoversFilled, p.Deferred, p.Error = 0, 0, 0, 0, 0, 0, 0, ""
	})
	now := time.Now().Unix()
	resumeRel := ""
	if full {
		s.clearScanCursor()
	} else if cm, cr, ok := s.InterruptedScan(); ok && cm == id {
		// A resume assumes the index rows before the cursor still exist; with
		// an empty index there is nothing to keep, so rebuild from scratch.
		if len(previous) == 0 {
			s.clearScanCursor()
		} else {
			resumeRel = cr
		}
	}
	walkedSinceSave := 0
	changed := []Track{}
	backfill := []Track{}
	seen := map[string]fs.FileInfo{}
	cueJobs := []cueJob{}
	coverCache := &scanCoverCache{
		files:       map[string]string{},
		albums:      map[coverAlbumKey]string{},
		sidecarMiss: map[string]bool{},
	}
	batchChanged := []Track{}
	batchBackfill := []Track{}
	// Batched commits keep the index visible and restart-safe during long
	// walks; the final pass upserts again with cross-track consistency.
	flushChanged := func(batch []Track) error {
		type resolved struct {
			t    Track
			hash string
			c    media.Cover
		}
		list := make([]resolved, 0, len(batch))
		for _, t := range batch {
			h, c, rerr := s.readCover(ctx, t, root, coverCache)
			if rerr != nil {
				return rerr
			}
			list = append(list, resolved{t, h, c})
		}
		tx, berr := s.db.BeginTx(ctx, nil)
		if berr != nil {
			return berr
		}
		defer tx.Rollback()
		for _, r := range list {
			hash := r.hash
			if hash == "" && len(r.c.Data) > 0 {
				h, cerr := s.commitCover(ctx, tx, r.c, r.t.Path, coverCache, now)
				if cerr != nil {
					return cerr
				}
				hash = h
			}
			r.t.CoverHash = hash
			if ierr := s.upsertTrack(ctx, tx, r.t); ierr != nil {
				return ierr
			}
		}
		return tx.Commit()
	}
	flushBackfill := func(batch []Track) error {
		type resolved struct {
			t    Track
			hash string
			c    media.Cover
		}
		list := make([]resolved, 0, len(batch))
		for _, t := range batch {
			h, c, rerr := s.readCover(ctx, t, root, coverCache)
			if rerr != nil {
				return rerr
			}
			list = append(list, resolved{t, h, c})
		}
		tx, berr := s.db.BeginTx(ctx, nil)
		if berr != nil {
			return berr
		}
		defer tx.Rollback()
		for i := range list {
			r := &list[i]
			if r.hash == "" && len(r.c.Data) > 0 {
				h, cerr := s.commitCover(ctx, tx, r.c, r.t.Path, coverCache, now)
				if cerr != nil {
					return cerr
				}
				r.hash = h
			}
			// Unchanged tracks already carry their finalized album identity.
			coverCache.share(r.t, r.hash)
		}
		filled := 0
		for _, r := range list {
			hash := r.hash
			if hash == "" {
				hash = coverCache.sharedHash(r.t)
			}
			if hash == "" {
				continue
			}
			updated, uerr := tx.ExecContext(ctx, `UPDATE tracks SET cover_hash=? WHERE id=? AND cover_hash=''`, hash, r.t.ID)
			if uerr != nil {
				return uerr
			}
			n, uerr := updated.RowsAffected()
			if uerr != nil {
				return uerr
			}
			filled += int(n)
		}
		if cerr := tx.Commit(); cerr != nil {
			return cerr
		}
		result.CoversFilled += filled
		s.progUpdateFor(id, func(p *ScanProgress) { p.CoversFilled += filled })
		return nil
	}
	// deferFile records a file the walk reached but could not describe this round
	// (still being copied, locked by the copier, or changed while it was read).
	// Its index row survives and the next scan picks it up again, because the
	// stored mtime/size then no longer match. One in-flight copy must not throw
	// away tens of minutes of walking over a NAS.
	deferFile := func(rel string) {
		if rel != "" {
			delete(remaining, rel)
		}
		result.Deferred++
		s.progUpdateFor(id, func(p *ScanProgress) { p.Deferred++ })
	}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !d.IsDir() {
			if !d.Type().IsRegular() {
				return nil
			}
			if ext != ".cue" && !audioExts[ext] {
				return nil
			}
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			return fmt.Errorf("resolve %s: %w", p, err)
		}
		if !withinRoot(root, real) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			// An excluded directory is passed by before anything else about it matters,
			// so its files are never probed over the mount and its rows can never be
			// counted as newly indexed.
			if !ign.empty() {
				if dirRel, derr := filepath.Rel(root, p); derr == nil {
					if ign.dir(filepath.ToSlash(dirRel)) {
						return filepath.SkipDir
					}
				}
			}
			// While resuming, whole directories lexically before the cursor
			// cannot contain unprocessed files: skip them instead of walking
			// every entry over the network mount.
			if resumeRel != "" {
				dirRel, derr := filepath.Rel(root, p)
				if derr == nil {
					dirRel = filepath.ToSlash(dirRel)
					if dirRel != "" && dirRel != "." && !strings.HasPrefix(resumeRel, dirRel+"/") && dirRel+"/" < resumeRel {
						// Keep their index rows: skipped files are unchanged, not
						// removed. Drop them from the removal set and count them.
						n := 0
						for rel := range remaining {
							if strings.HasPrefix(rel, dirRel+"/") {
								delete(remaining, rel)
								n++
							}
						}
						result.Unchanged += n
						s.progUpdateFor(id, func(p *ScanProgress) { p.Walked += n })
						return filepath.SkipDir
					}
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ext == ".cue" {
			info, ierr := d.Info()
			if ierr != nil {
				return fmt.Errorf("stat %s: %w", p, ierr)
			}
			if job, ok := newCueJob(root, p, info, m.TextEncoding); ok {
				cueJobs = append(cueJobs, job)
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if resumeRel != "" {
			if rel <= resumeRel {
				// Already processed before the interruption: keep the index row
				// and move on without re-probing over the network.
				delete(remaining, rel)
				result.Unchanged++
				s.progUpdateFor(id, func(p *ScanProgress) { p.Walked++ })
				return nil
			}
			resumeRel = ""
		}
		info, err := d.Info()
		if err != nil {
			// A stat failure does not mean the file is gone, so it must not drop
			// the row either: retry it on the next scan.
			deferFile(rel)
			s.progUpdateFor(id, func(p *ScanProgress) { p.Walked++ })
			return nil
		}
		walkedSinceSave++
		if walkedSinceSave >= 256 {
			walkedSinceSave = 0
			s.saveScanCursor(id, rel)
		}
		oldTrack, live := remaining[rel]
		delete(remaining, rel)
		seen[p] = info
		result.Count++
		s.progUpdateFor(id, func(p *ScanProgress) { p.Walked++ })
		if !full && live && oldTrack.MtimeNS != 0 && oldTrack.MtimeNS == info.ModTime().UnixNano() && oldTrack.Size == info.Size() {
			result.Unchanged++
			if oldTrack.CoverHash == "" {
				backfill = append(backfill, oldTrack)
				batchBackfill = append(batchBackfill, oldTrack)
				if len(batchBackfill) >= 400 {
					if ferr := flushBackfill(batchBackfill); ferr != nil {
						return ferr
					}
					batchBackfill = batchBackfill[:0]
				}
			}
			return nil
		}
		pr, err := scanProbe(p)
		if err != nil {
			deferFile(rel)
			return nil
		}
		// Tagged MQA is cheap to spot; untagged streams need the first seconds of
		// PCM. Only new/changed files pay for the sample scan, and the result is
		// persisted so later plays never repeat it.
		mqaChecked := pr.MQA
		if !pr.MQA && pr.Codec == "flac" && pr.Channels == 2 && mqaRate(pr.Rate) {
			mqaChecked = true
			if res, derr := mqa.DetectFile(p); derr == nil && res.Detected {
				pr.MQA = true
			}
		}
		tags, err := media.ReadTagsWithEncoding(p, m.TextEncoding)
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			// Same reasoning as the probe: the file is present, it simply cannot
			// be read yet, so the existing row stays and the next round retries.
			deferFile(rel)
			return nil
		}
		old, exists := byPath[rel]
		trackID, addedAt := old.ID, old.AddedAt
		if !exists {
			trackID, addedAt = "trk-"+uuid.NewString(), now
		}
		title := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		if tags.Title != "" {
			title = tags.Title
		}
		// Lossy taggers write '?' for non-ASCII text; recover what the path still
		// carries instead of surfacing question marks in the library.
		title, artist, album, albumArtist := repairTrackText(title, tags.Artist, tags.Album, tags.AlbumArtist, rel)
		changed = append(changed, Track{
			ID: trackID, SourceID: id, Path: p, RelPath: rel, AddedAt: addedAt,
			Title: title, Artist: artist, Album: album, Genre: tags.Genre,
			AlbumArtist: albumArtist, Composer: tags.Composer, Year: tags.Year,
			Compilation: tags.Compilation,
			DiscNumber:  tags.DiscNumber, TrackNumber: tags.TrackNumber,
			Codec: pr.Codec, Container: pr.Container, Rate: pr.Rate, Channels: pr.Channels,
			Bits: pr.Bits, BitRate: pr.BitRate, TotalSamples: pr.TotalSamples, DurationMS: pr.DurationMS,
			Decodable: playableAt(pr), Convertible: convertibleOf(pr), MQA: pr.MQA, MQAChecked: mqaChecked, Size: info.Size(), MtimeNS: info.ModTime().UnixNano(), ScannedAt: now,
		})
		batchChanged = append(batchChanged, changed[len(changed)-1])
		if len(batchChanged) >= 400 {
			if ferr := flushChanged(batchChanged); ferr != nil {
				return ferr
			}
			batchChanged = batchChanged[:0]
		}
		if live {
			result.Updated++
		} else {
			result.Added++
		}
		return nil
	})
	if err != nil {
		return ScanResult{}, err
	}
	if result.Deferred > 0 && result.Added == 0 && result.Updated == 0 && result.Unchanged == 0 {
		// Nothing at all could be written this round: that is a broken source
		// (permissions, offline share), not a file being copied, and the caller
		// must see it as a failure instead of a successful empty scan.
		return ScanResult{}, fmt.Errorf("曲库扫描失败：%d 个音频文件本轮都无法读取", result.Deferred)
	}
	changed, cueStats, err := expandCueJobs(ctx, root, id, cueJobs, changed, remaining, prevByRel, seen, now, full)
	if err != nil {
		return ScanResult{}, err
	}
	result.Added = max(0, result.Added+cueStats.added-cueStats.droppedAdded)
	result.Updated = max(0, result.Updated+cueStats.updated-cueStats.droppedUpdated)
	result.Unchanged += cueStats.unchanged
	backfill = append(backfill, cueStats.needsCover...)
	// The exclusion list is applied to the rows as well as to the walk: a directory that
	// is now skipped still carries the index rows it gained before it was listed, and
	// dropping those is the point of the setting. They are counted apart from Removed so
	// the result reads as "excluded N, deleted M" rather than pretending the user deleted
	// a folder of music, and so the empty-source guard below judges only the rows the walk
	// genuinely could not see on disk.
	if !ign.empty() {
		for rel, t := range remaining {
			if ign.file(rel) {
				excluded[rel] = t
				delete(remaining, rel)
			}
		}
	}
	result.Ignored = len(excluded)
	// A walk that offered no audio file at all while the index still holds rows
	// is not a trusted deletion signal: the host mount may have vanished and left
	// an empty directory in its place, and a full scan runs on the same walk, so
	// it gets the same guard. The rows stay, the source is marked broken so the
	// mount-anomaly alert fires, and the operator reconnects it once the share is
	// back; genuinely emptying a source is done by removing it.
	if len(remaining) > 0 && result.Added == 0 && result.Updated == 0 && result.Unchanged == 0 {
		s.setStatus(id, StatusError, fmt.Sprintf("扫描未发现任何音频文件，已保留 %d 条曲目索引", len(remaining)), 0)
		return ScanResult{}, fmt.Errorf("%w：源目录本轮没有发现任何音频文件，但曲库仍有 %d 条曲目，为防误删已全部保留。请确认 NAS 共享或挂载已恢复后重新连接该源再扫描；若确已清空该目录，请移除并重新添加此音乐源", ErrEmptySource, len(remaining))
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
	// The walk above is read-only over the source; only the commit phase needs
	// exclusivity against mount lifecycle changes, so pushes and mount ops are
	// not blocked for the whole scan.
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	// Resolve all cover art over the network BEFORE opening the transaction:
	// the single-connection pool must not be held hostage by SMB reads.
	type resolvedCover struct {
		hash string
		c    media.Cover
	}
	changedCovers := make([]resolvedCover, len(changed))
	for i, t := range changed {
		h, c, rerr := s.readCover(ctx, t, root, coverCache)
		if rerr != nil {
			return ScanResult{}, rerr
		}
		changedCovers[i] = resolvedCover{h, c}
	}
	backfillCovers := make([]resolvedCover, len(backfill))
	for i, t := range backfill {
		h, c, rerr := s.readCover(ctx, t, root, coverCache)
		if rerr != nil {
			return ScanResult{}, rerr
		}
		backfillCovers[i] = resolvedCover{h, c}
	}
	// Re-verify the source and run the drift pass BEFORE opening the write
	// transaction, never inside it. s.db is the single-writer pool
	// (SetMaxOpenConns(1)): while a transaction holds that connection, every
	// reader that is not on the read-only pool queues behind it, so a CIFS probe
	// or tens of thousands of network lstats inside the transaction stall the
	// whole site for as long as the NAS takes to answer — exactly the incident
	// this ordering prevents. These checks only read the walk's in-memory state
	// (rootInfo, seen) and the filesystem; they touch no DB row, so running them
	// before BeginTx keeps the semantics identical: a failure here means no
	// transaction is opened at all, which is indistinguishable from the old
	// rollback path.
	if m.Kind != "local" {
		if err := s.mounts.Check(ctx, m.Target); err != nil {
			return ScanResult{}, err
		}
	}
	finalRoot, err := os.Stat(root)
	if err != nil {
		return ScanResult{}, err
	}
	if !os.SameFile(rootInfo, finalRoot) {
		return ScanResult{}, fmt.Errorf("扫描期间源目录发生变化，保留已有索引")
	}
	// A file that moved on after the walk read it is recorded as deferred
	// instead of failing the whole scan: what was already written stays valid for
	// the state that was observed, the stored mtime/size no longer match on the
	// next pass, and that pass re-reads it. Acting on the drift here (deleting a
	// row whose Lstat transiently failed) would turn a stalled NAS into mass index
	// loss, so removal is left to the next walk. The source directory itself being
	// replaced above stays fatal: that changes what every stored path points at.
	for p, before := range seen {
		if err := ctx.Err(); err != nil {
			return ScanResult{}, err
		}
		after, err := scanLstat(p)
		if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) ||
			before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			result.Deferred++
			s.progUpdateFor(id, func(pg *ScanProgress) { pg.Deferred++ })
		}
	}
	// From here to Commit the transaction must contain pure DB statements only:
	// every filesystem or network call would keep the single writer connection
	// busy and block the rest of the server for its whole duration.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScanResult{}, err
	}
	defer tx.Rollback()
	if err := rememberTrackIdentities(ctx, tx, id); err != nil {
		return ScanResult{}, err
	}
	// Ignored rows leave by the same statement as rows whose file is gone, and no other:
	// favourites, playlist items and play history carry a track_id with no foreign key by
	// design, so they keep their stored metadata exactly as they do for a deleted file, and
	// track_identities — refreshed just above, before anything is dropped — means emptying
	// the list and rescanning brings the same trk- ids back to the same paths.
	for _, t := range remaining {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE id=?`, t.ID); err != nil {
			return ScanResult{}, err
		}
	}
	for _, t := range excluded {
		if _, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE id=?`, t.ID); err != nil {
			return ScanResult{}, err
		}
	}
	for i := range changed {
		t := &changed[i]
		hash := changedCovers[i].hash
		if hash == "" && len(changedCovers[i].c.Data) > 0 {
			hash, err = s.commitCover(ctx, tx, changedCovers[i].c, t.Path, coverCache, now)
			if err != nil {
				return ScanResult{}, err
			}
		}
		t.CoverHash = hash
		if err := s.upsertTrack(ctx, tx, *t); err != nil {
			return ScanResult{}, err
		}
	}
	for i := range backfillCovers {
		cover := &backfillCovers[i]
		if cover.hash == "" && len(cover.c.Data) > 0 {
			cover.hash, err = s.commitCover(ctx, tx, cover.c, backfill[i].Path, coverCache, now)
			if err != nil {
				return ScanResult{}, err
			}
		}
	}
	// Early batches precede metadata resolution, so rebuild sharing from finalized identities.
	clear(coverCache.albums)
	for _, t := range changed {
		coverCache.share(t, t.CoverHash)
	}
	for i, t := range backfill {
		coverCache.share(t, backfillCovers[i].hash)
	}
	fillCover := func(t Track, hash string) error {
		if hash == "" {
			hash = coverCache.sharedHash(t)
		}
		if hash == "" {
			return nil
		}
		updated, err := tx.ExecContext(ctx, `UPDATE tracks SET cover_hash=? WHERE id=? AND cover_hash=''`, hash, t.ID)
		if err != nil {
			return err
		}
		n, err := updated.RowsAffected()
		if err != nil {
			return err
		}
		result.CoversFilled += int(n)
		s.progUpdateFor(id, func(p *ScanProgress) { p.CoversFilled += int(n) })
		return nil
	}
	for _, t := range changed {
		if t.CoverHash == "" {
			if err := fillCover(t, ""); err != nil {
				return ScanResult{}, err
			}
		}
	}
	for i, t := range backfill {
		if err := fillCover(t, backfillCovers[i].hash); err != nil {
			return ScanResult{}, err
		}
	}
	// Stock tracks written by lossy taggers keep '?'; the fallback only needs
	// stored paths, so no file is reopened here. repairStoredTags stays inside
	// the transaction: it is a pure DB rewrite of the rows this scan just
	// touched, it must see this transaction's uncommitted upserts, and it shares
	// its tx-based signature with the remote scan path. Being DB-only, it never
	// waits on the network, so it cannot reproduce the SMB stall.
	repaired, err := s.repairStoredTags(ctx, tx)
	if err != nil {
		return ScanResult{}, err
	}
	result.TagsRepaired = repaired
	// The source re-check (mounts.Check), the root SameFile verification and the
	// per-file drift lstat pass all ran before BeginTx on purpose; see the
	// comment there. The drift counts are already final in result.Deferred, so
	// the scan_result JSON below still records them exactly as before.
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
	if len(changed) > 0 || len(remaining) > 0 || len(excluded) > 0 || result.CoversFilled > 0 || result.TagsRepaired > 0 {
		if err := s.RebuildArtistIndex(ctx); err != nil {
			slog.Warn("rebuild artist index", "err", err)
		}
		if err := s.RebuildTrackKeys(ctx); err != nil {
			slog.Warn("rebuild track keys", "err", err)
		}
	}
	// The duplicate-folder review list reads the whole index, so it only needs rebuilding when
	// a walk moved rows in or out: a scan that merely re-read tags cannot change which folders
	// mirror each other. A failure here leaves the previous list standing, which is stale at
	// worst and never wrong about a file on disk.
	if result.Added > 0 || result.Removed > 0 || result.Ignored > 0 {
		if _, err := s.RefreshDupDirs(ctx); err != nil {
			slog.Warn("重复目录复核清单刷新失败", "err", err)
		}
	}
	s.pruneCovers()
	s.clearScanCursor()
	// A scan that left albums without art is the moment the fill worker should hear about
	// it. The queue is advisory: a scan's result never depends on it, so a failure here is
	// a warning and the next scan retries.
	if _, err := s.EnqueueCoverJobs(ctx); err != nil {
		slog.Warn("专辑封面补全入队失败", "err", err)
	}
	return result, nil
}

// Live catalog rows take precedence (including legacy added_at=0). Missing rows
// remain in track_identities until their source is explicitly deleted.
const allTrackIdentities = `SELECT id,source_id,rel_path,added_at FROM tracks
	UNION ALL SELECT id,source_id,rel_path,added_at FROM track_identities i
	WHERE NOT EXISTS(SELECT 1 FROM tracks t WHERE t.source_id=i.source_id AND t.rel_path=i.rel_path)`

func (s *Service) scanIdentities(ctx context.Context, mountID string) (map[string]backupTrackIdentity, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,source_id,rel_path,added_at FROM (`+allTrackIdentities+`) WHERE source_id=?`, mountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]backupTrackIdentity{}
	for rows.Next() {
		var v backupTrackIdentity
		if err := rows.Scan(&v.ID, &v.SourceID, &v.RelPath, &v.AddedAt); err != nil {
			return nil, err
		}
		out[v.RelPath] = v
	}
	return out, rows.Err()
}

func rememberTrackIdentities(ctx context.Context, tx *sql.Tx, mountID string) error {
	where := "1=1" // disambiguate SQLite's INSERT SELECT ... ON CONFLICT syntax
	args := []any{}
	if mountID != "" {
		where = "source_id=?"
		args = append(args, mountID)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO track_identities(id,source_id,rel_path,added_at)
		SELECT id,source_id,rel_path,added_at FROM tracks WHERE `+where+`
		ON CONFLICT(source_id,rel_path) DO UPDATE SET id=excluded.id,added_at=excluded.added_at`, args...)
	return err
}

type coverAlbumKey struct {
	dir, album, artist string
}

type scanCoverCache struct {
	files       map[string]string // physical paths, including shared CUE images
	albums      map[coverAlbumKey]string
	sidecarMiss map[string]bool
}

func albumCoverKey(t Track) (coverAlbumKey, bool) {
	artist := t.AlbumArtist
	if artist == "" {
		artist = t.Artist
	}
	if t.Album == "" || strings.HasPrefix(t.Album, unidentifiedAlbumPrefix) || artist == "" {
		return coverAlbumKey{}, false
	}
	return coverAlbumKey{filepath.Dir(t.Path), t.Album, artist}, true
}

// share must only receive finalized metadata and this file's own resolved art.
func (cache *scanCoverCache) share(t Track, hash string) {
	if key, ok := albumCoverKey(t); ok && hash != "" && cache.albums[key] == "" {
		cache.albums[key] = hash
	}
}

func (cache *scanCoverCache) sharedHash(t Track) string {
	if key, ok := albumCoverKey(t); ok {
		return cache.albums[key]
	}
	return ""
}

func (s *Service) legacyCoverHasBytes(hash string) bool {
	if !s.keepCoverBlob {
		return false
	}
	var size int
	if err := s.db.QueryRow(`SELECT length(data) FROM covers WHERE hash=?`, hash).Scan(&size); err != nil {
		return false
	}
	return size > 0
}

// Network reads and legacy blob checks must precede transactions on the single-connection pool.
func (s *Service) readCover(ctx context.Context, t Track, root string, cache *scanCoverCache) (string, media.Cover, error) {
	if err := ctx.Err(); err != nil {
		return "", media.Cover{}, err
	}
	if hash := cache.files[t.Path]; hash != "" {
		// A restored database may refer to missing artwork files.
		if s.art.Exists(hash) || s.legacyCoverHasBytes(hash) {
			return hash, media.Cover{}, nil
		}
		delete(cache.files, t.Path)
	}
	c, err := media.ReadEmbeddedCover(t.Path, t.Container)
	if err == nil {
		return "", c, nil
	}
	if !errors.Is(err, media.ErrNoCover) {
		return "", media.Cover{}, err
	}
	dir := filepath.Dir(t.Path)
	if !cache.sidecarMiss[dir] {
		c, err := sidecarCover(dir, root)
		if err == nil {
			return "", c, nil
		}
		cache.sidecarMiss[dir] = true
	}
	return "", media.Cover{}, nil
}

func (s *Service) commitCover(ctx context.Context, tx *sql.Tx, c media.Cover, path string, cache *scanCoverCache, now int64) (string, error) {
	hash, err := s.coverBytes(ctx, tx, c, now)
	if err != nil {
		return "", err
	}
	cache.files[path] = hash
	return hash, nil
}

// sidecarCover checks the track's folder and, for multi-disc layouts, its
// immediate parent inside the mount root.
func sidecarCover(dir, root string) (media.Cover, error) {
	if c, err := media.ReadSidecarCover(dir); err == nil {
		return c, nil
	}
	if parent := sidecarParent(dir, root); parent != "" {
		return media.ReadSidecarCover(parent)
	}
	return media.Cover{}, media.ErrNoCover
}

// sidecarParent returns dir's immediate parent when it lies strictly inside
// root. filepath.Dir keeps a trailing separator on UNC volume roots, and
// filepath.Rel on Windows never terminates on that form, so strip it first.
func sidecarParent(dir, root string) string {
	parent := strings.TrimRight(filepath.Dir(dir), `\/`)
	if parent == dir || parent == root {
		return ""
	}
	rel, err := filepath.Rel(root, parent)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return parent
}

func (s *Service) coverBytes(ctx context.Context, tx *sql.Tx, c media.Cover, now int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sum := sha256.Sum256(c.Data)
	hash := hex.EncodeToString(sum[:])
	// Bytes land first: if the write fails the batch aborts before the
	// transaction can commit, so a covers row never names a file that was never
	// written. A rolled-back transaction may leave an unreferenced file behind,
	// which the orphan cleanup sweeps.
	if err := s.art.PutOriginal(hash, c.Data); err != nil {
		return "", err
	}
	query, args := s.coverInsert(hash, c.MIME, c.Data, now)
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return "", err
	}
	return hash, nil
}

// pruneCovers drops cached art only when neither tracks nor history reference it.
func (s *Service) pruneCovers() {
	rows, err := s.db.Query(`SELECT hash FROM covers WHERE hash NOT IN (
		SELECT cover_hash FROM tracks WHERE cover_hash <> ''
		UNION SELECT cover_hash FROM play_history WHERE cover_hash <> ''
		UNION SELECT cover_hash FROM favorites WHERE cover_hash <> '')`)
	if err != nil {
		return
	}
	doomed := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err == nil {
			doomed = append(doomed, hash)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	if _, err := s.db.Exec(`DELETE FROM covers WHERE hash NOT IN (
		SELECT cover_hash FROM tracks WHERE cover_hash <> ''
		UNION SELECT cover_hash FROM play_history WHERE cover_hash <> ''
		UNION SELECT cover_hash FROM favorites WHERE cover_hash <> '')`); err != nil {
		return
	}
	s.art.Remove(doomed)
	_, _ = s.db.Exec(`DELETE FROM cover_variants WHERE hash NOT IN (SELECT hash FROM covers)`)
	// Provenance describes a stored picture, so it goes when the picture does. Without this
	// the table would outlive every cover it ever described.
	_, _ = s.db.Exec(`DELETE FROM cover_provenance WHERE hash NOT IN (SELECT hash FROM covers)`)
}

// coverContent is one servable picture: its bytes plus what HTTP needs to make a
// conditional request cheap for immutable, content-addressed art.
type coverContent struct {
	MIME    string
	ModTime time.Time
	Body    io.ReadSeekCloser
}

// OpenCover resolves album art by content hash, streaming from disk. Only while
// a legacy database still holds the blob does it fall back to the row, and a
// blob served that way is written back so later reads skip the database.
func (s *Service) OpenCover(hash string) (coverContent, error) {
	// A hash arrives from a URL, so anything that is not a sha256 digest cannot
	// name a file and must not reach the path builder.
	if !isCoverHash(hash) {
		return coverContent{}, catalog.ErrNotFound
	}
	if f, _, modTime, err := s.art.openOriginal(hash); err == nil {
		return coverContent{MIME: s.coverMIME(hash, f), ModTime: modTime, Body: f}, nil
	} else if !errors.Is(err, fs.ErrNotExist) && !os.IsNotExist(err) {
		return coverContent{}, err
	}
	if !s.keepCoverBlob {
		return coverContent{}, catalog.ErrNotFound
	}
	var mime string
	var data []byte
	err := s.db.QueryRow(`SELECT mime,data FROM covers WHERE hash=?`, hash).Scan(&mime, &data)
	if errors.Is(err, sql.ErrNoRows) || len(data) == 0 {
		return coverContent{}, catalog.ErrNotFound
	}
	if err != nil {
		return coverContent{}, err
	}
	if putErr := s.art.PutOriginal(hash, data); putErr != nil {
		slog.Warn("stage legacy cover on disk", "hash", hash, "err", putErr)
	}
	return coverContent{
		MIME:    mime,
		ModTime: s.coverCreatedAt(hash),
		Body:    blobCover{bytes.NewReader(data)},
	}, nil
}

// blobCover makes a pre-offload row look like an artwork file: ServeContent
// needs to seek, and every caller closes the body.
type blobCover struct{ *bytes.Reader }

func (blobCover) Close() error { return nil }

// GetCover returns cached album art by content hash.
func (s *Service) GetCover(hash string) (string, []byte, error) {
	c, err := s.OpenCover(hash)
	if err != nil {
		return "", nil, err
	}
	defer c.Body.Close()
	data, err := io.ReadAll(c.Body)
	if err != nil {
		return "", nil, err
	}
	return c.MIME, data, nil
}

// coverMIME reads the indexed content type, sniffing the file header when the
// row is gone but the picture survived (artwork restored without its database).
// ReadAt leaves the stream position untouched, so the caller can still serve it.
func (s *Service) coverMIME(hash string, f *os.File) string {
	var mime string
	if err := s.db.QueryRow(`SELECT mime FROM covers WHERE hash=?`, hash).Scan(&mime); err == nil && mime != "" {
		return mime
	}
	head := make([]byte, 512)
	if n, err := f.ReadAt(head, 0); n > 0 && (err == nil || errors.Is(err, io.EOF)) {
		if sniffed := http.DetectContentType(head[:n]); strings.HasPrefix(sniffed, "image/") {
			return sniffed
		}
	}
	return "image/jpeg"
}

// coverCreatedAt best-effort maps an indexed cover's timestamp onto the blob
// served from the legacy column; a zero time simply omits Last-Modified.
func (s *Service) coverCreatedAt(hash string) time.Time {
	var created int64
	if err := s.db.QueryRow(`SELECT created_at FROM covers WHERE hash=?`, hash).Scan(&created); err != nil || created <= 0 {
		return time.Time{}
	}
	return time.Unix(created, 0)
}

const trackCols = `id,source_id,path,rel_path,title,artist,album,codec,container,rate,channels,bits,bit_rate,
	total_samples,duration_ms,decodable,convertible,mqa,mqa_checked,size,scanned_at,cover_hash,added_at,genre,
	album_artist,composer,year,disc_number,track_number,mtime_ns,cue_start,cue_end,
	compilation,album_group_artist,album_group_kind,dup_of`

func scanTrack(row interface{ Scan(...any) error }) (Track, error) {
	var t Track
	var decodable, convertible, mqa, checked, compilation int
	err := row.Scan(&t.ID, &t.SourceID, &t.Path, &t.RelPath, &t.Title, &t.Artist, &t.Album,
		&t.Codec, &t.Container, &t.Rate, &t.Channels, &t.Bits, &t.BitRate, &t.TotalSamples, &t.DurationMS,
		&decodable, &convertible, &mqa, &checked, &t.Size, &t.ScannedAt, &t.CoverHash, &t.AddedAt, &t.Genre,
		&t.AlbumArtist, &t.Composer, &t.Year, &t.DiscNumber, &t.TrackNumber, &t.MtimeNS, &t.CueStart, &t.CueEnd,
		&compilation, &t.AlbumGroupArtist, &t.AlbumGroupKind, &t.DupOf)
	t.Decodable = decodable == 1
	t.Convertible = convertible == 1
	t.MQA = mqa == 1
	t.MQAChecked = checked == 1
	t.Compilation = compilation == 1
	t.BitRate = t.EffectiveBitRate()
	return t, err
}

// ListTracks returns the catalog for a mount (all mounts when id is empty),
// ordered by relative path.
func (s *Service) ListTracks(mountID string) ([]Track, error) {
	q := `SELECT ` + trackCols + ` FROM tracks`
	args := []any{}
	if mountID != "" {
		q += ` WHERE source_id=?`
		args = append(args, mountID)
	}
	q += ` ORDER BY rel_path`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Track{}
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTrack returns one track, including its absolute file path for decoding.
func (s *Service) GetTrack(id string) (Track, error) {
	row := s.reader().QueryRow(`SELECT `+trackCols+` FROM tracks WHERE id=?`, id)
	t, err := scanTrack(row)
	if errors.Is(err, sql.ErrNoRows) {
		return t, catalog.ErrNotFound
	}
	return t, err
}

// MarkDSD refreshes a DSD track's technical metadata after a successful open,
// so tracks scanned by older builds become playable and show real durations.
func (s *Service) MarkDSD(trackID string, rate, channels, bits int, total uint64, durationMS int) error {
	_, err := s.db.Exec(`UPDATE tracks SET rate=?,channels=?,bits=?,bit_rate=?,total_samples=?,duration_ms=?,decodable=1 WHERE id=?`,
		rate, channels, bits, rate*channels, total, durationMS, trackID)
	return err
}

// MarkMQA records a sample-analysis result so later plays skip the scan.
func (s *Service) MarkMQA(trackID string, detected bool) error {
	_, err := s.db.Exec(`UPDATE tracks SET mqa=?, mqa_checked=1 WHERE id=?`, boolInt(detected), trackID)
	return err
}

func mqaRate(rate int) bool {
	switch rate {
	case 44100, 48000, 88200, 96000, 176400, 192000:
		return true
	}
	return false
}

// PlaybackPath derives the path from the current source and relative identity,
// then rechecks filesystem containment. Call immediately before every decoder
// open/reopen; cached Track.Path is not a playback authorization. This guards
// changed symlinks, not concurrent filesystem replacement after this check.
// PlaybackPath is a pure read (track + mount rows and path math); it must not
// take sourceMu, which the scan holds for its whole walk — pushes would queue
// behind a forty-minute scan otherwise.
func (s *Service) PlaybackPath(trackID string) (string, error) {
	return s.playbackPath(trackID)
}

func (s *Service) playbackPath(trackID string) (string, error) {
	t, err := s.GetTrack(trackID)
	if err != nil {
		return "", err
	}
	m, err := s.GetMount(t.SourceID)
	if err != nil {
		return "", err
	}
	if m.Status != StatusMounted {
		return "", ErrNotMounted
	}
	if !backupRelPath(t.RelPath) {
		return "", fmt.Errorf("invalid track relative path")
	}
	audioRel := t.RelPath
	if t.CueEnd > t.CueStart {
		var ok bool
		audioRel, ok = cueAudioRel(t.RelPath)
		if !ok {
			return "", fmt.Errorf("invalid cue track relative path")
		}
	}
	root, err := resolveLocalDir(m.Target)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(audioRel)))
	if err != nil {
		return "", err
	}
	if !withinRoot(root, real) {
		return "", fmt.Errorf("track escapes source directory")
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("track is not a regular file")
	}
	return real, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// intRef backs the tri-state request fields from stored values, so an omitted
// field can mean "keep what is there" instead of "set it to zero".
func intRef(v int) *int { return &v }

// strRef points at a string, for the optional string fields of AddSourceRequest —
// a pointer is how "not supplied" stays distinct from "supplied, and empty".
func strRef(v string) *string { return &v }

// ErrNotMounted is returned when playback/scan needs a live mount.
var ErrNotMounted = fmt.Errorf("共享未挂载")

// ErrEmptySource marks a scan that saw no audio file at all while the source
// still owns index rows — the signature of a lost host mount or an offline NAS
// presenting an empty directory, not of a user emptying their library. Such a
// scan refuses to delete; callers match it with errors.Is.
var ErrEmptySource = errors.New("曲库扫描中止")
