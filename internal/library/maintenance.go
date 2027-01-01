package library

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"hifihub/server/internal/media"
	"hifihub/server/internal/mount"
)

const MaxLibraryBackupBytes = 64 << 20
const maxBackupRecords = 200000
const maxBackupCoverBytes = 32 << 20

var ErrInvalidLibraryBackup = errors.New("invalid library backup")
var ErrLibraryMaintenance = errors.New("library maintenance failed")
var ErrLibraryBusy = errors.New("library scan or source operation in progress")
var ErrInvalidLibraryCleanup = errors.New("invalid cleanup kind or cutoff")

// ErrInvalidLyricsScope rejects a lyric cleanup that names nothing the cache stores.
var ErrInvalidLyricsScope = errors.New("invalid lyrics clear scope")

// These DTOs and SQL column lists are deliberately independent of Mount/Track:
// adding a credential or runtime field to those types cannot leak it in backups.
type backupSource struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	Share     string `json:"share"`
	Target    string `json:"target"`
	Version   string `json:"version"`
	Writable  bool   `json:"writable"`
	Archived  bool   `json:"archived,omitempty"`
	CreatedAt int64  `json:"created_at"`
	// The per-source scan schedule is operator configuration like Writable, so it
	// travels. Pointers keep "this backup predates the feature" (nil, leave the
	// destination row alone) distinct from a stored 0, which means "off".
	AutoScan        *int `json:"auto_scan,omitempty"`
	ScanIntervalMin *int `json:"scan_interval_min,omitempty"`
	// Directory exclusions are the other half of "what this source indexes", so they
	// travel with the source: a restore that lost the list would index the 740 GB archive
	// straight back. nil means the backup predates the column, which must leave the
	// destination row's own list alone.
	IgnoreDirs *string `json:"ignore_dirs,omitempty"`
	// A WebDAV source is identified by server plus folder, so those two travel with it,
	// along with the certificate policy it was reached under. Nothing credential-related
	// is here: username and password stay on the exporting host, which is what makes a
	// restored remote source a source the operator has to finish rather than a silent
	// credential carried across machines.
	BaseURL    string `json:"base_url,omitempty"`
	RemotePath string `json:"remote_path,omitempty"`
	TLSMode    string `json:"tls_mode,omitempty"`
	CertPin    string `json:"cert_pin,omitempty"`
}

type backupTrack struct {
	ID          string `json:"id"`
	SourceID    string `json:"source_id"`
	Path        string `json:"path"`
	RelPath     string `json:"rel_path"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"album_artist"`
	Composer    string `json:"composer"`
	Year        int64  `json:"year"`
	DiscNumber  int64  `json:"disc_number"`
	TrackNumber int64  `json:"track_number"`
	Genre       string `json:"genre"`
	// Album grouping is derived, but it travels in the backup so a restore shows
	// the same album cards without waiting for a rescan.
	Compilation      bool   `json:"compilation,omitempty"`
	AlbumGroupArtist string `json:"album_group_artist,omitempty"`
	AlbumGroupKind   string `json:"album_group_kind,omitempty"`
	AddedAt          int64  `json:"added_at"`
	Codec            string `json:"codec"`
	Container        string `json:"container"`
	Rate             int64  `json:"rate"`
	Channels         int64  `json:"channels"`
	Bits             int64  `json:"bits"`
	BitRate          int64  `json:"bit_rate,omitempty"`
	TotalSamples     int64  `json:"total_samples"`
	CueStart         int64  `json:"cue_start,omitempty"`
	CueEnd           int64  `json:"cue_end,omitempty"`
	DurationMS       int64  `json:"duration_ms"`
	Decodable        bool   `json:"decodable"`
	Convertible      bool   `json:"convertible,omitempty"`
	Size             int64  `json:"size"`
	MtimeNS          int64  `json:"mtime_ns,omitempty"`
	ScannedAt        int64  `json:"scanned_at"`
	CoverHash        string `json:"cover_hash"`
}

func (v backupTrack) audioRelPath() (string, bool) {
	if v.CueEnd > v.CueStart {
		return cueAudioRel(v.RelPath)
	}
	return v.RelPath, true
}

type backupTrackIdentity struct {
	ID       string `json:"id"`
	SourceID string `json:"source_id"`
	RelPath  string `json:"rel_path"`
	AddedAt  int64  `json:"added_at"`
}

// backupCover carries album art metadata. Current exports never carry Data:
// the pictures live in the artwork directory and travel with a whole-directory
// backup. The field remains so pre-0.83 backups still restore.
type backupCover struct {
	Hash      string `json:"hash"`
	MIME      string `json:"mime"`
	Data      []byte `json:"data,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

type backupPlaylist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type backupPlaylistItem struct {
	PlaylistID string `json:"playlist_id"`
	Position   int64  `json:"position"`
	TrackID    string `json:"track_id"`
}

type backupHistory struct {
	ID        string `json:"id"`
	NodeID    string `json:"node_id"`
	TrackID   string `json:"track_id"`
	StartedAt int64  `json:"started_at"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	Genre     string `json:"genre"`
	CoverHash string `json:"cover_hash"`
	Measured  bool   `json:"measured"`
	// GroupArtist travels in the backup so recent-album grouping survives a
	// restore without re-deriving from tracks that may have been retagged since.
	GroupArtist string `json:"group_artist,omitempty"`
}

type backupDaily struct {
	HistoryID    string `json:"history_id"`
	Day          int64  `json:"day"`
	ListenMS     int64  `json:"listen_ms"`
	LastPlayedAt int64  `json:"last_played_at"`
}

type libraryBackup struct {
	SchemaVersion   int                   `json:"schema_version"`
	Sources         []backupSource        `json:"sources"`
	Tracks          []backupTrack         `json:"tracks"`
	TrackIdentities []backupTrackIdentity `json:"track_identities"`
	Covers          []backupCover         `json:"covers"`
	Playlists       []backupPlaylist      `json:"playlists"`
	PlaylistItems   []backupPlaylistItem  `json:"playlist_items"`
	History         []backupHistory       `json:"play_history"`
	Daily           []backupDaily         `json:"listen_daily"`
}

// Only optional, explicitly allowlisted columns are probed. Never SELECT * or
// enumerate arbitrary columns into an export, even on newer database schemas.
func maintenanceColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

func maintenanceOptional(cols map[string]bool, name, fallback string) string {
	if cols[name] {
		return name
	}
	return fallback
}

func backupReadRows(ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		if n > maxBackupRecords {
			return ErrInvalidLibraryBackup
		}
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Account for encoded row sizes while reading, rather than accumulating an
// unbounded catalog and only noticing the size limit at the final marshal.
func appendBackupRecord[T any](rows *[]T, value T, used *int) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return ErrInvalidLibraryBackup
	}
	*used += len(encoded) + 1
	if *used > MaxLibraryBackupBytes {
		return ErrInvalidLibraryBackup
	}
	*rows = append(*rows, value)
	return nil
}

// ExportLibrary takes one consistent database snapshot; no filesystem, mount,
// credential, node, queue, server_state or audit export is performed.
func (s *Service) ExportLibrary(ctx context.Context) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, ErrLibraryMaintenance
	}
	defer tx.Rollback()
	encodedBytes := 1024 // object keys, array delimiters and schema version
	b := libraryBackup{SchemaVersion: 1, Sources: []backupSource{}, Tracks: []backupTrack{}, TrackIdentities: []backupTrackIdentity{}, Covers: []backupCover{},
		Playlists: []backupPlaylist{}, PlaylistItems: []backupPlaylistItem{}, History: []backupHistory{}, Daily: []backupDaily{}}
	mountCols, err := maintenanceColumns(ctx, tx, "mounts")
	if err != nil {
		return nil, ErrLibraryMaintenance
	}
	trackCols, err := maintenanceColumns(ctx, tx, "tracks")
	if err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := backupReadRows(ctx, tx, `SELECT id,`+maintenanceOptional(mountCols, "kind", "'smb'")+`,host,share,target,version,writable,created_at,status='archived',`+
		maintenanceOptional(mountCols, "auto_scan", "NULL")+`,`+maintenanceOptional(mountCols, "scan_interval_min", "NULL")+`,`+maintenanceOptional(mountCols, "ignore_dirs", "NULL")+`,`+
		maintenanceOptional(mountCols, "base_url", "''")+`,`+maintenanceOptional(mountCols, "remote_path", "''")+`,`+
		maintenanceOptional(mountCols, "tls_mode", "''")+`,`+maintenanceOptional(mountCols, "cert_pin", "''")+` FROM mounts ORDER BY id`, func(r *sql.Rows) error {
		var v backupSource
		if err := r.Scan(&v.ID, &v.Kind, &v.Host, &v.Share, &v.Target, &v.Version, &v.Writable, &v.CreatedAt, &v.Archived,
			&v.AutoScan, &v.ScanIntervalMin, &v.IgnoreDirs, &v.BaseURL, &v.RemotePath, &v.TLSMode, &v.CertPin); err != nil {
			return err
		}
		// A migration backfills tls_mode on every row, so the column is not empty for a local
		// folder. Leaving it in the file would add a key to every backup, and an older server
		// refuses a backup with a key it does not know.
		if v.Kind != kindWebDAV {
			v.BaseURL, v.TLSMode, v.CertPin = "", "", ""
		}
		if v.Kind != kindWebDAV && v.Kind != kindBaidu {
			v.RemotePath = ""
		}
		return appendBackupRecord(&b.Sources, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	query := `SELECT id,source_id,path,rel_path,title,artist,album,` + maintenanceOptional(trackCols, "album_artist", "''") + `,` + maintenanceOptional(trackCols, "composer", "''") + `,` + maintenanceOptional(trackCols, "year", "0") + `,` + maintenanceOptional(trackCols, "disc_number", "0") + `,` + maintenanceOptional(trackCols, "track_number", "0") + `,genre,` + maintenanceOptional(trackCols, "compilation", "0") + `,` + maintenanceOptional(trackCols, "album_group_artist", "''") + `,` + maintenanceOptional(trackCols, "album_group_kind", "''") + `,added_at,codec,container,rate,channels,bits,` + maintenanceOptional(trackCols, "bit_rate", "0") + `,total_samples,duration_ms,decodable,size,` + maintenanceOptional(trackCols, "mtime_ns", "0") + `,` + maintenanceOptional(trackCols, "cue_start", "0") + `,` + maintenanceOptional(trackCols, "cue_end", "0") + `,` + maintenanceOptional(trackCols, "convertible", "0") + `,scanned_at,cover_hash FROM tracks ORDER BY id`
	if err := backupReadRows(ctx, tx, query, func(r *sql.Rows) error {
		var v backupTrack
		if err := r.Scan(&v.ID, &v.SourceID, &v.Path, &v.RelPath, &v.Title, &v.Artist, &v.Album, &v.AlbumArtist, &v.Composer, &v.Year, &v.DiscNumber, &v.TrackNumber, &v.Genre, &v.Compilation, &v.AlbumGroupArtist, &v.AlbumGroupKind, &v.AddedAt, &v.Codec, &v.Container, &v.Rate, &v.Channels, &v.Bits, &v.BitRate, &v.TotalSamples, &v.DurationMS, &v.Decodable, &v.Size, &v.MtimeNS, &v.CueStart, &v.CueEnd, &v.Convertible, &v.ScannedAt, &v.CoverHash); err != nil {
			return err
		}
		return appendBackupRecord(&b.Tracks, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := backupReadRows(ctx, tx, `SELECT id,source_id,rel_path,added_at FROM (`+allTrackIdentities+`) ORDER BY id`, func(r *sql.Rows) error {
		var v backupTrackIdentity
		if err := r.Scan(&v.ID, &v.SourceID, &v.RelPath, &v.AddedAt); err != nil {
			return err
		}
		return appendBackupRecord(&b.TrackIdentities, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	// Artwork metadata only: the pictures live in the content-addressed directory
	// and travel with a whole-data-directory backup. Embedding them here was 1.6 GB
	// of base64, which is what made every production export fail the size cap. A
	// restore without those files still shows placeholder art until a rescan
	// re-extracts the embedded covers from the audio files.
	if err := backupReadRows(ctx, tx, `SELECT hash,mime,created_at FROM covers ORDER BY hash`, func(r *sql.Rows) error {
		var v backupCover
		if err := r.Scan(&v.Hash, &v.MIME, &v.CreatedAt); err != nil {
			return err
		}
		return appendBackupRecord(&b.Covers, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := backupReadRows(ctx, tx, `SELECT id,name,created_at,updated_at FROM playlists ORDER BY id`, func(r *sql.Rows) error {
		var v backupPlaylist
		if err := r.Scan(&v.ID, &v.Name, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return err
		}
		return appendBackupRecord(&b.Playlists, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := backupReadRows(ctx, tx, `SELECT playlist_id,position,track_id FROM playlist_items ORDER BY playlist_id,position`, func(r *sql.Rows) error {
		var v backupPlaylistItem
		if err := r.Scan(&v.PlaylistID, &v.Position, &v.TrackID); err != nil {
			return err
		}
		return appendBackupRecord(&b.PlaylistItems, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	historyCols, err := maintenanceColumns(ctx, tx, "play_history")
	if err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := backupReadRows(ctx, tx, `SELECT id,node_id,track_id,started_at,title,artist,`+maintenanceOptional(historyCols, "group_artist", "''")+`,album,genre,cover_hash,measured FROM play_history ORDER BY id`, func(r *sql.Rows) error {
		var v backupHistory
		if err := r.Scan(&v.ID, &v.NodeID, &v.TrackID, &v.StartedAt, &v.Title, &v.Artist, &v.GroupArtist, &v.Album, &v.Genre, &v.CoverHash, &v.Measured); err != nil {
			return err
		}
		return appendBackupRecord(&b.History, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	// Legacy databases can retain daily aggregates after their history row is gone.
	// Those rows are unusable and would make an otherwise valid backup fail validation.
	if err := backupReadRows(ctx, tx, `SELECT d.history_id,d.day,d.listen_ms,d.last_played_at FROM listen_daily d
		JOIN play_history h ON h.id=d.history_id ORDER BY d.history_id,d.day`, func(r *sql.Rows) error {
		var v backupDaily
		if err := r.Scan(&v.HistoryID, &v.Day, &v.ListenMS, &v.LastPlayedAt); err != nil {
			return err
		}
		return appendBackupRecord(&b.Daily, v, &encodedBytes)
	}); err != nil {
		return nil, ErrLibraryMaintenance
	}
	if err := validateLibraryBackup(&b); err != nil {
		return nil, err
	}
	data, err := json.Marshal(b)
	if err != nil || len(data) > MaxLibraryBackupBytes {
		return nil, ErrInvalidLibraryBackup
	}
	if err := tx.Commit(); err != nil {
		return nil, ErrLibraryMaintenance
	}
	return data, nil
}

func backupText(max int, values ...string) bool {
	for _, v := range values {
		if len(v) > max || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return false
		}
	}
	return true
}

// Backup paths must be unambiguous on both supported platforms. In particular,
// Windows drive/UNC/device/ADS paths must never become relative paths on Linux.
// C1 characters are legal filename data on NTFS and Linux; only ASCII controls
// are rejected so legacy names are preserved without permitting separators.
func backupPathText(v string) bool {
	if !backupText(8192, v) {
		return false
	}
	for _, r := range v {
		if r <= 0x1f || r == 0x7f {
			return false
		}
	}
	return true
}

func backupPathSegment(v string) bool {
	if v == "" || v == "." || v == ".." || strings.ContainsAny(v, `/\:*?"<>|`) || strings.HasSuffix(v, ".") || strings.HasSuffix(v, " ") || !backupPathText(v) {
		return false
	}
	// Windows device names alias devices even when an extension is present.
	base := strings.ToUpper(strings.SplitN(v, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
		return false
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		if strings.ContainsAny(strings.TrimPrefix(strings.TrimPrefix(base, "COM"), "LPT"), "¹²³") {
			return false
		}
	}
	return true
}

func backupSourceID(id string) bool {
	if !backupText(256, id) || !backupPathSegment(id) {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func backupRelPath(p string) bool {
	if p == "." || !fs.ValidPath(p) || !backupPathText(p) {
		return false
	}
	for _, segment := range strings.Split(p, "/") {
		if !backupPathSegment(segment) {
			return false
		}
	}
	return true
}

// No stat or symlink resolution here: portable imports can reference offline
// directories. Playback must resolve and confine the path again before opening.
func backupLocalTarget(p string) bool {
	if !backupPathText(p) || !filepath.IsAbs(p) || filepath.Clean(p) != filepath.FromSlash(p) {
		return false
	}
	if runtime.GOOS == "windows" {
		normal := strings.ReplaceAll(p, `\`, "/")
		if strings.HasPrefix(normal, "//?/") || strings.HasPrefix(normal, "//./") {
			return false
		}
		// Reject alternate data streams and reserved device names below the volume.
		rest := strings.TrimPrefix(filepath.FromSlash(p), filepath.VolumeName(p))
		for _, segment := range strings.Split(strings.TrimLeft(rest, `\`), `\`) {
			if segment != "" && !backupPathSegment(segment) {
				return false
			}
		}
	}
	return true
}

// restoredRemoteNeedsCredentialText is what a restored WebDAV source says about itself.
// A backup never carries a password, so the row arrives mountable in shape but not in
// substance: leaving the detail blank would show an ordinary "not mounted" card and the
// operator would try the same mount that cannot work until they notice there is no
// credential to send.
const restoredRemoteNeedsCredentialText = "导入的网盘源没有凭据（账号与密码都不会写入备份），请在「编辑源」中补全后挂载"

func validateBackupSource(v backupSource) bool {
	if !backupSourceID(v.ID) || !backupText(1024, v.Host, v.Share, v.Version) || !backupPathText(v.Target) || v.CreatedAt < 0 {
		return false
	}
	if v.AutoScan != nil && validateAutoScanFlag(*v.AutoScan) != nil {
		return false
	}
	if v.ScanIntervalMin != nil && validateAutoScanStoredInterval(*v.ScanIntervalMin) != nil {
		return false
	}
	switch v.Kind {
	case "smb":
		// Validate options and host/share without trusting the exported mount point.
		if !backupPathSegment(v.Host) || !backupPathSegment(v.Share) {
			return false
		}
		return (mount.Spec{Host: v.Host, Share: v.Share, Target: "//" + v.Host + "/" + v.Share, Version: v.Version, Writable: v.Writable}).Validate() == nil
	case "local":
		return v.Host == "localhost" && v.Share != "" && backupPathText(v.Share) && !strings.ContainsAny(v.Share, `/\`) && v.Version == "" && backupLocalTarget(v.Target)
	case kindWebDAV:
		// The pair that identifies a remote source is the address and the folder inside it,
		// and both have to survive the round trip as the same canonical text the live
		// add-source path would have stored. Nothing credential-shaped is ever read from a
		// backup, so the destination's own stored credential is the only one a restored
		// source can have.
		if v.Host == "" || v.Version != "" || v.Writable {
			return false
		}
		base, folder, mode, _, err := normalizeRemote(v.BaseURL, v.RemotePath, v.TLSMode, v.CertPin)
		if err != nil || base != v.BaseURL || folder != v.RemotePath {
			return false
		}
		return v.TLSMode == "" || mode == v.TLSMode
	case kindBaidu:
		// A Baidu source is identified by account and folder. The credential (OAuth token)
		// is never in the backup; the restored source needs re-authorisation.
		if v.Host == "" || v.Version != "" || v.Writable {
			return false
		}
		_, ok := cleanRemotePath(v.RemotePath)
		return ok
	default:
		return false
	}
}

func (s *Service) restoredSource(v backupSource) (backupSource, error) {
	if v.Kind == "smb" {
		v.Target = path.Join(s.mountRoot, v.ID)
		if runtime.GOOS == "windows" {
			v.Target = "//" + v.Host + "/" + v.Share
		} else if !backupLocalTarget(s.mountRoot) {
			return v, ErrInvalidLibraryBackup
		}
		if v.Version == "" {
			v.Version = mount.DefaultVersion
		}
		if err := (mount.Spec{Host: v.Host, Share: v.Share, Target: v.Target, Version: v.Version, Writable: v.Writable}).Validate(); err != nil {
			return v, ErrInvalidLibraryBackup
		}
	} else if v.Kind == kindWebDAV {
		// The exported target is a scratch directory on the exporting host, and a remote
		// source needs one on this host too (the metadata read materialises tiny files in
		// it). Recompute it from the destination's own layout and canonicalise the four
		// configuration columns rather than trusting the file's text.
		base, folder, mode, pin, err := normalizeRemote(v.BaseURL, v.RemotePath, v.TLSMode, v.CertPin)
		if err != nil {
			return v, ErrInvalidLibraryBackup
		}
		v.BaseURL, v.RemotePath, v.TLSMode, v.CertPin = base, folder, mode, pin
		v.Target = filepath.Clean(s.remoteDir(v.ID))
		if !backupPathText(v.Target) {
			return v, ErrInvalidLibraryBackup
		}
		v.Version, v.Writable = "", false
	} else if v.Kind == kindBaidu {
		folder, ok := cleanRemotePath(v.RemotePath)
		if !ok {
			return v, ErrInvalidLibraryBackup
		}
		v.RemotePath = folder
		v.Target = filepath.Clean(s.remoteDir(v.ID))
		if !backupPathText(v.Target) {
			return v, ErrInvalidLibraryBackup
		}
		v.BaseURL, v.TLSMode, v.CertPin, v.Version, v.Writable = "", "", "", "", false
	} else {
		v.Target = filepath.Clean(v.Target)
	}
	return v, nil
}

func sameBackupSourceIdentity(old, next backupSource) bool {
	if old.Kind == kindWebDAV && next.Kind == kindWebDAV {
		// For a remote row the target column is a scratch path derived from the id, so
		// comparing it says nothing. The address and folder are the physical source: a
		// same-id row pointing somewhere else must not keep its stored password.
		return strings.EqualFold(old.BaseURL, next.BaseURL) && old.RemotePath == next.RemotePath
	}
	if old.Kind == kindBaidu && next.Kind == kindBaidu {
		return strings.EqualFold(old.Host, next.Host) && old.RemotePath == next.RemotePath
	}
	// Normalize native separators, but never case-fold: case-sensitive Windows
	// directories and Linux shares must not inherit another directory's identity.
	return old.Kind == next.Kind && old.Host == next.Host && old.Share == next.Share && filepath.Clean(old.Target) == filepath.Clean(next.Target)
}

func validateLibraryBackup(b *libraryBackup) error {
	if b.SchemaVersion != 1 || b.Sources == nil || b.Tracks == nil || b.TrackIdentities == nil || b.Covers == nil || b.Playlists == nil || b.PlaylistItems == nil || b.History == nil || b.Daily == nil {
		return ErrInvalidLibraryBackup
	}
	if len(b.Sources)+len(b.Tracks)+len(b.TrackIdentities)+len(b.Covers)+len(b.Playlists)+len(b.PlaylistItems)+len(b.History)+len(b.Daily) > maxBackupRecords {
		return ErrInvalidLibraryBackup
	}
	sources, tracks, covers, playlists, history := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	add := func(set map[string]bool, id string) bool {
		if id == "" || !backupText(256, id) || set[id] {
			return false
		}
		set[id] = true
		return true
	}
	for _, v := range b.Sources {
		if !add(sources, v.ID) || !validateBackupSource(v) {
			return ErrInvalidLibraryBackup
		}
	}
	coverBytes := 0
	for _, v := range b.Covers {
		if !add(covers, v.Hash) || !isCoverHash(v.Hash) || !media.ValidCoverMIME(v.MIME) || v.CreatedAt < 0 {
			return ErrInvalidLibraryBackup
		}
		// Pre-0.83 backups embedded the picture. Keep accepting them so an old
		// export still restores artwork; the import stage writes the bytes to disk.
		if len(v.Data) == 0 {
			continue
		}
		sum := sha256.Sum256(v.Data)
		coverBytes += len(v.Data)
		if hex.EncodeToString(sum[:]) != v.Hash || coverBytes > maxBackupCoverBytes || !media.ValidCoverData(v.MIME, v.Data) {
			return ErrInvalidLibraryBackup
		}
	}
	identities := map[[2]string]backupTrackIdentity{}
	identityIDs := map[string]bool{}
	for _, v := range b.TrackIdentities {
		key := [2]string{v.SourceID, v.RelPath}
		if !add(identityIDs, v.ID) || !sources[v.SourceID] || identities[key].ID != "" || !backupRelPath(v.RelPath) || v.AddedAt < 0 {
			return ErrInvalidLibraryBackup
		}
		identities[key] = v
	}
	paths := map[[2]string]bool{}
	for _, v := range b.Tracks {
		key := [2]string{v.SourceID, v.RelPath}
		_, validAudioRel := v.audioRelPath()
		if !add(tracks, v.ID) || !sources[v.SourceID] || paths[key] || identities[key].ID != v.ID || identities[key].AddedAt != v.AddedAt || !backupPathText(v.Path) || !backupRelPath(v.RelPath) || !validAudioRel || !backupText(4096, v.Title, v.Artist, v.Album, v.AlbumArtist, v.Composer, v.Genre, v.AlbumGroupArtist, v.AlbumGroupKind) || !backupText(128, v.Codec, v.Container) || (v.CoverHash != "" && !covers[v.CoverHash]) || v.Year < 0 || v.Year > 9999 || v.DiscNumber < 0 || v.TrackNumber < 0 || v.Rate < 0 || v.Channels < 0 || v.Bits < 0 || v.TotalSamples < 0 || v.CueStart < 0 || v.CueEnd < v.CueStart || v.DurationMS < 0 || v.Size < 0 || v.AddedAt < 0 || v.ScannedAt < 0 {
			return ErrInvalidLibraryBackup
		}
		paths[key] = true
	}
	for _, v := range b.Playlists {
		if !add(playlists, v.ID) || !backupText(4096, v.Name) || v.Name == "" || v.CreatedAt < 0 || v.UpdatedAt < 0 {
			return ErrInvalidLibraryBackup
		}
	}
	type positionKey struct {
		id  string
		pos int64
	}
	positions := map[positionKey]bool{}
	for _, v := range b.PlaylistItems {
		key := positionKey{v.PlaylistID, v.Position}
		// Track IDs are intentionally soft references, just like history: catalog
		// cleanup preserves playlists and a later scan can recover their tracks.
		if !playlists[v.PlaylistID] || v.TrackID == "" || !backupText(256, v.TrackID) || v.Position < 0 || positions[key] {
			return ErrInvalidLibraryBackup
		}
		positions[key] = true
	}
	for _, v := range b.History {
		if !add(history, v.ID) || v.TrackID == "" || !backupText(256, v.NodeID, v.TrackID) || !backupText(4096, v.Title, v.Artist, v.GroupArtist, v.Album, v.Genre) || (v.CoverHash != "" && !covers[v.CoverHash]) || v.StartedAt < 0 {
			return ErrInvalidLibraryBackup
		}
	}
	days := map[positionKey]bool{}
	for _, v := range b.Daily {
		key := positionKey{v.HistoryID, v.Day}
		if !history[v.HistoryID] || days[key] || v.Day < 0 || v.ListenMS < 0 || v.LastPlayedAt < 0 {
			return ErrInvalidLibraryBackup
		}
		days[key] = true
	}
	return nil
}

// RestoreLibrary only replaces the music-data allowlist, in a single transaction.
// The source mutex excludes scans and source lifecycle operations. Callers must
// quiesce playback for the entire call. It never mounts sources, touches audio
// files, or regenerates historical metadata snapshots.
func (s *Service) RestoreLibrary(ctx context.Context, data []byte) error {
	if len(data) == 0 || len(data) > MaxLibraryBackupBytes {
		return ErrInvalidLibraryBackup
	}
	var b libraryBackup
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil {
		return ErrInvalidLibraryBackup
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return ErrInvalidLibraryBackup
	}
	if err := validateLibraryBackup(&b); err != nil {
		return err
	}
	sourceTargets := map[string]string{}
	for i, source := range b.Sources {
		validated, err := s.restoredSource(source)
		if err != nil {
			return err
		}
		b.Sources[i] = validated
		sourceTargets[source.ID] = validated.Target
	}
	for i := range b.Tracks {
		v := &b.Tracks[i]
		audioRel, ok := v.audioRelPath()
		if !ok {
			return ErrInvalidLibraryBackup
		}
		v.Path = filepath.Join(sourceTargets[v.SourceID], filepath.FromSlash(audioRel))
	}
	if !s.sourceMu.TryLock() {
		return ErrLibraryBusy
	}
	defer s.sourceMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrLibraryMaintenance
	}
	defer tx.Rollback()
	mountCols, err := maintenanceColumns(ctx, tx, "mounts")
	if err != nil {
		return ErrLibraryMaintenance
	}
	trackCols, err := maintenanceColumns(ctx, tx, "tracks")
	if err != nil {
		return ErrLibraryMaintenance
	}
	historyCols, err := maintenanceColumns(ctx, tx, "play_history")
	if err != nil {
		return ErrLibraryMaintenance
	}
	// Refuse even omitted live SMB sources: deleting their rows would orphan a
	// mounted filesystem. The caller must explicitly unmount before importing.
	var mounted bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mounts WHERE `+maintenanceOptional(mountCols, "kind", "'smb'")+`='smb' AND status='mounted')`).Scan(&mounted); err != nil {
		return ErrLibraryMaintenance
	}
	if mounted {
		return ErrLibraryBusy
	}
	oldSources := map[string]backupSource{}
	// Which destinations already hold a credential, by source id. Only the boolean is
	// read: the password column itself never leaves the database, and an import must not
	// tell an operator to re-enter a secret that is still on file.
	knownCredential := map[string]bool{}
	if err := backupReadRows(ctx, tx, `SELECT id,`+maintenanceOptional(mountCols, "kind", "'smb'")+`,host,share,target,version,writable,created_at,`+
		maintenanceOptional(mountCols, "base_url", "''")+`,`+maintenanceOptional(mountCols, "remote_path", "''")+`,`+
		`CASE WHEN COALESCE(password,'')='' THEN 0 ELSE 1 END FROM mounts`, func(r *sql.Rows) error {
		var v backupSource
		var sealed int
		if err := r.Scan(&v.ID, &v.Kind, &v.Host, &v.Share, &v.Target, &v.Version, &v.Writable, &v.CreatedAt, &v.BaseURL, &v.RemotePath, &sealed); err != nil {
			return err
		}
		oldSources[v.ID] = v
		knownCredential[v.ID] = sealed == 1
		return nil
	}); err != nil {
		return ErrLibraryMaintenance
	}
	for _, v := range b.Sources {
		if old, exists := oldSources[v.ID]; exists && (!validateBackupSource(old) || !sameBackupSourceIdentity(old, v)) {
			return ErrInvalidLibraryBackup
		}
	}
	// A remote row cannot be restored onto a schema without its configuration columns:
	// writing the id without an address would leave a source that lists as WebDAV and can
	// never connect. Checked before the first write, like the identity checks above.
	for _, v := range b.Sources {
		if v.Kind == kindWebDAV && !(mountCols["base_url"] && mountCols["remote_path"] && mountCols["tls_mode"] && mountCols["cert_pin"]) {
			return ErrInvalidLibraryBackup
		}
		if v.Kind == kindBaidu && !(mountCols["remote_path"]) {
			return ErrInvalidLibraryBackup
		}
	}
	// All source identity checks happen before the first write, not merely before
	// commit: same-ID credentials may only survive for unchanged physical sources.
	for _, table := range []string{"listen_daily", "play_history", "playlist_items", "playlists", "tracks", "track_identities", "covers"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return ErrLibraryMaintenance
		}
	}
	sourceIDs := map[string]bool{}
	for _, v := range b.Sources {
		sourceIDs[v.ID] = true
		// UPSERT, never REPLACE: preserve same-ID credentials and parent identity.
		status := "unmounted"
		if v.Archived {
			status = "archived"
		}
		cols := `id,host,share,target,version,writable,created_at,status`
		args := []any{v.ID, v.Host, v.Share, v.Target, v.Version, v.Writable, v.CreatedAt, status}
		// Runtime state a restored source must not inherit from the exporting host. The
		// detail column carries an empty string for every restored source except an
		// uncredentialed remote one, handled below, which is why it is written from the row
		// rather than as a constant in the update clause.
		detail := ""
		if (v.Kind == kindWebDAV || v.Kind == kindBaidu) && !knownCredential[v.ID] {
			// The source is restorable but not playable: say so in the card instead of
			// leaving an unmounted row whose reason nobody can see. The badge beside it reads
			// 未保存凭据 from has_credential.
			detail = restoredRemoteNeedsCredentialText
		}
		cols += `,detail`
		args = append(args, detail)
		update := `host=excluded.host,share=excluded.share,target=excluded.target,version=excluded.version,writable=excluded.writable,created_at=excluded.created_at,status=excluded.status,detail=excluded.detail,mounted_at=0`
		// Scan statistics are runtime state, not part of the restored snapshot.
		if mountCols["last_scan"] {
			update += `,last_scan=0`
		}
		if mountCols["scan_result"] {
			update += `,scan_result='{}'`
		}
		if mountCols["kind"] {
			cols += `,kind`
			args = append(args, v.Kind)
			update += `,kind=excluded.kind`
		} else if v.Kind != "smb" {
			return ErrInvalidLibraryBackup
		}
		// A backup that predates per-source scan settings (or a destination without
		// the columns) says nothing, and saying nothing must not quietly reset a
		// source to "follow the global schedule".
		if mountCols["auto_scan"] && v.AutoScan != nil {
			cols += `,auto_scan`
			args = append(args, *v.AutoScan)
			update += `,auto_scan=excluded.auto_scan`
		}
		if mountCols["scan_interval_min"] && v.ScanIntervalMin != nil {
			cols += `,scan_interval_min`
			args = append(args, *v.ScanIntervalMin)
			update += `,scan_interval_min=excluded.scan_interval_min`
		}
		// A backup written by a server that had the column carries the source's own
		// exclusion list; one that did not says nothing. A list the destination cannot
		// parse is refused rather than half-applied, so a restore never silently indexes
		// folders its source was configured to skip.
		if mountCols["ignore_dirs"] && v.IgnoreDirs != nil {
			list, err := NormalizeIgnoreDirs(*v.IgnoreDirs)
			if err != nil {
				return ErrInvalidLibraryBackup
			}
			cols += `,ignore_dirs`
			args = append(args, list)
			update += `,ignore_dirs=excluded.ignore_dirs`
		}
		if v.Kind == kindWebDAV {
			cols += `,base_url,remote_path,tls_mode,cert_pin`
			args = append(args, v.BaseURL, v.RemotePath, v.TLSMode, v.CertPin)
			update += `,base_url=excluded.base_url,remote_path=excluded.remote_path,tls_mode=excluded.tls_mode,cert_pin=excluded.cert_pin`
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mounts (`+cols+`) VALUES (`+backupPlaceholders(len(args))+`) ON CONFLICT(id) DO UPDATE SET `+update, args...); err != nil {
			return ErrLibraryMaintenance
		}
	}
	oldIDs := []string{}
	if err := backupReadRows(ctx, tx, `SELECT id FROM mounts`, func(r *sql.Rows) error {
		var id string
		if err := r.Scan(&id); err != nil {
			return err
		}
		if !sourceIDs[id] {
			oldIDs = append(oldIDs, id)
		}
		return nil
	}); err != nil {
		return ErrLibraryMaintenance
	}
	for _, id := range oldIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM mounts WHERE id=?`, id); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.Covers {
		// A legacy blob-bearing backup restores its pictures onto disk; a metadata-
		// only backup relies on the artwork directory that came with it.
		if len(v.Data) > 0 {
			if err := s.art.PutOriginal(v.Hash, v.Data); err != nil {
				return ErrLibraryMaintenance
			}
		}
		query, args := s.coverInsert(v.Hash, v.MIME, v.Data, v.CreatedAt)
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.TrackIdentities {
		if _, err := tx.ExecContext(ctx, `INSERT INTO track_identities(id,source_id,rel_path,added_at) VALUES(?,?,?,?)`, v.ID, v.SourceID, v.RelPath, v.AddedAt); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.Tracks {
		cols := `id,source_id,path,rel_path,title,artist,album,genre,added_at,codec,container,rate,channels,bits,total_samples,duration_ms,decodable,size,scanned_at,cover_hash`
		args := []any{v.ID, v.SourceID, v.Path, v.RelPath, v.Title, v.Artist, v.Album, v.Genre, v.AddedAt, v.Codec, v.Container, v.Rate, v.Channels, v.Bits, v.TotalSamples, v.DurationMS, v.Decodable, v.Size, v.ScannedAt, v.CoverHash}
		for _, field := range []struct {
			name    string
			value   any
			nonzero bool
		}{
			{"album_artist", v.AlbumArtist, v.AlbumArtist != ""}, {"composer", v.Composer, v.Composer != ""}, {"year", v.Year, v.Year != 0}, {"disc_number", v.DiscNumber, v.DiscNumber != 0}, {"track_number", v.TrackNumber, v.TrackNumber != 0},
			{"compilation", v.Compilation, v.Compilation}, {"album_group_artist", v.AlbumGroupArtist, v.AlbumGroupArtist != ""}, {"album_group_kind", v.AlbumGroupKind, v.AlbumGroupKind != ""},
			{"mtime_ns", v.MtimeNS, v.MtimeNS != 0}, {"cue_start", v.CueStart, v.CueStart != 0}, {"cue_end", v.CueEnd, v.CueEnd != 0},
			{"bit_rate", v.BitRate, v.BitRate != 0}, {"convertible", v.Convertible, v.Convertible},
		} {
			if trackCols[field.name] {
				cols += "," + field.name
				args = append(args, field.value)
			} else if field.nonzero {
				return ErrInvalidLibraryBackup
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO tracks (`+cols+`) VALUES (`+backupPlaceholders(len(args))+`)`, args...); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.Playlists {
		if _, err := tx.ExecContext(ctx, `INSERT INTO playlists(id,name,created_at,updated_at) VALUES(?,?,?,?)`, v.ID, v.Name, v.CreatedAt, v.UpdatedAt); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.PlaylistItems {
		if _, err := tx.ExecContext(ctx, `INSERT INTO playlist_items(playlist_id,position,track_id) VALUES(?,?,?)`, v.PlaylistID, v.Position, v.TrackID); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.History {
		cols := `id,node_id,track_id,started_at,title,artist,album,genre,cover_hash,measured`
		args := []any{v.ID, v.NodeID, v.TrackID, v.StartedAt, v.Title, v.Artist, v.Album, v.Genre, v.CoverHash, v.Measured}
		if historyCols["group_artist"] {
			cols += ",group_artist"
			args = append(args, v.GroupArtist)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO play_history(`+cols+`) VALUES(`+backupPlaceholders(len(args))+`)`, args...); err != nil {
			return ErrLibraryMaintenance
		}
	}
	for _, v := range b.Daily {
		if _, err := tx.ExecContext(ctx, `INSERT INTO listen_daily(history_id,day,listen_ms,last_played_at) VALUES(?,?,?,?)`, v.HistoryID, v.Day, v.ListenMS, v.LastPlayedAt); err != nil {
			return ErrLibraryMaintenance
		}
	}
	if err := tx.Commit(); err != nil {
		return ErrLibraryMaintenance
	}
	// The restored catalog is a different library than the one the materialized keys
	// and counters describe, so they are rebuilt here rather than waiting for the
	// next scan or restart.
	s.rebuildSnapshotAfterSwap(ctx, "restore")
	return nil
}

// rebuildSnapshotAfterSwap refreshes track_keys, the library counters and the
// per-source counts after a write that replaced the whole catalog. Failures are
// logged, not returned: the data write already succeeded, and browse keeps working
// through the UDF fallback while the snapshot lags.
func (s *Service) rebuildSnapshotAfterSwap(ctx context.Context, what string) {
	if err := s.RebuildTrackKeys(ctx); err != nil {
		slog.Warn("rebuild track keys after "+what, "err", err)
	}
	// A restored index carries the decodable verdict the exporting server computed, which is a
	// statement about that machine's ffmpeg. Reconciling here keeps the console honest on the
	// server the backup landed on instead of waiting for its next start. A cleanup rewrites no
	// playability, so the reconcile costs nothing there.
	if n, err := s.SyncConvertibleDecodable(); err != nil {
		slog.Warn("reconcile convertible tracks after "+what, "err", err)
	} else if n > 0 && what == "restore" {
		slog.Info("恢复后按本机 ffmpeg 可用性校正可播状态", "tracks", n)
	}
	s.refreshDupDirsAfter(ctx, what)
}

func backupPlaceholders(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

type LibraryMaintenanceStats struct {
	Tracks        int64 `json:"tracks"`
	Mounts        int64 `json:"mounts"`
	Playlists     int64 `json:"playlists"`
	History       int64 `json:"history"`
	Covers        int64 `json:"covers"`
	Audit         int64 `json:"audit"`
	CoversBytes   int64 `json:"covers_bytes"`
	CoversOrphan  int64 `json:"covers_orphan"`
	CoverFiles    int64 `json:"cover_files"`
	CoversMissing int64 `json:"covers_missing"`
	Lyrics        int64 `json:"lyrics"`
	LyricsBytes   int64 `json:"lyrics_bytes"`
	LyricsSynced  int64 `json:"lyrics_synced"`
	Albums        int64 `json:"albums"`
	// Lyrics are cached per track, so the source split answers "where did the words come
	// from" without a second read. embedded+sidecar+online+none covers every track: none
	// counts the ones with no text, which includes a pending lookup and a confirmed miss.
	LyricsEmbedded int64 `json:"lyrics_embedded"`
	LyricsSidecar  int64 `json:"lyrics_sidecar"`
	LyricsOnline   int64 `json:"lyrics_online"`
	LyricsNone     int64 `json:"lyrics_none"`
	LyricsPending  int64 `json:"lyrics_pending"`
}

func (s *Service) LibraryMaintenanceStatus() (LibraryMaintenanceStats, error) {
	var out LibraryMaintenanceStats
	// One statement obtains counts from a consistent SQLite read snapshot.
	// Artwork bytes are not summed here: pre-0.83 databases kept 1.6 GB of BLOBs
	// in this table, and LENGTH(data) forced all of it through one read.
	err := s.db.QueryRow(`SELECT (SELECT COUNT(*) FROM tracks),(SELECT COUNT(*) FROM mounts),(SELECT COUNT(*) FROM playlists),(SELECT COUNT(*) FROM play_history),(SELECT COUNT(*) FROM covers),(SELECT COUNT(*) FROM audit),
		(SELECT COUNT(*) FROM covers WHERE `+orphanCoverPredicate+`),
		(SELECT COUNT(*) FROM track_lyrics),
		(SELECT COALESCE(SUM(LENGTH(text)),0) FROM track_lyrics),
		(SELECT COALESCE(SUM(synced),0) FROM track_lyrics),
		(SELECT COUNT(*) FROM (SELECT DISTINCT album, `+albumArtistSQL+` FROM tracks t WHERE t.album<>'')),
		(SELECT COUNT(*) FROM track_lyrics WHERE source='`+lyricsSourceEmbedded+`'),
		(SELECT COUNT(*) FROM track_lyrics WHERE source='`+lyricsSourceSidecar+`'),
		(SELECT COUNT(*) FROM track_lyrics WHERE source='`+lyricsSourceOnline+`'),
		(SELECT COUNT(*) FROM tracks t LEFT JOIN track_lyrics l ON l.track_id=t.id WHERE l.track_id IS NULL OR trim(l.text)=''),
		(SELECT COUNT(*) FROM track_lyrics WHERE source='`+lyricsSourcePending+`')`).
		Scan(&out.Tracks, &out.Mounts, &out.Playlists, &out.History, &out.Covers, &out.Audit,
			&out.CoversOrphan, &out.Lyrics, &out.LyricsBytes, &out.LyricsSynced, &out.Albums,
			&out.LyricsEmbedded, &out.LyricsSidecar, &out.LyricsOnline, &out.LyricsNone, &out.LyricsPending)
	if err != nil {
		return out, ErrLibraryMaintenance
	}
	out.CoversBytes, out.CoverFiles = s.art.Usage()
	out.CoversMissing = s.art.Missing(s.coverHashes())
	return out, nil
}

// coverHashes lists the artwork the database believes it has, so the status page
// can report pictures whose files went missing without reading a single byte.
func (s *Service) coverHashes() []string {
	rows, err := s.db.Query(`SELECT hash FROM covers`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	hashes := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return hashes
		}
		hashes = append(hashes, h)
	}
	return hashes
}

func (s *Service) CleanLibrary(ctx context.Context, kind string, before int64) (int64, error) {
	var query string
	var args []any
	var doomed []string
	switch kind {
	case "orphan-covers":
		query = `DELETE FROM covers WHERE ` + orphanCoverPredicate
	case "catalog":
		query = `DELETE FROM tracks`
	case "audit", "alerts":
		now := time.Now()
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
		if before <= 0 || before >= today {
			return 0, ErrInvalidLibraryCleanup
		}
		// Message-center rows are deduplicated per rule+node, so the cutoff compares
		// against when an alert was last seen; a rule still firing simply re-opens on
		// the next scan pass.
		if kind == "alerts" {
			query = `DELETE FROM alerts WHERE last_at<?`
		} else {
			query = `DELETE FROM audit WHERE at<?`
		}
		args = []any{before}
	default:
		return 0, ErrInvalidLibraryCleanup
	}
	// audit and alerts prune record tables no scan or playback path reads back, so
	// they proceed while a scan holds sourceMu.
	if kind != "audit" && kind != "alerts" {
		if !s.sourceMu.TryLock() {
			return 0, ErrLibraryBusy
		}
		defer s.sourceMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, ErrLibraryMaintenance
	}
	defer tx.Rollback()
	if kind == "catalog" {
		if err := rememberTrackIdentities(ctx, tx, ""); err != nil {
			return 0, ErrLibraryMaintenance
		}
	}
	if kind == "orphan-covers" {
		// The pictures themselves are files, so the doomed hashes have to be known
		// before the DELETE erases the only list of them.
		rows, err := tx.QueryContext(ctx, `SELECT hash FROM covers WHERE `+orphanCoverPredicate)
		if err != nil {
			return 0, ErrLibraryMaintenance
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return 0, ErrLibraryMaintenance
			}
			doomed = append(doomed, h)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, ErrLibraryMaintenance
		}
		rows.Close()
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, ErrLibraryMaintenance
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, ErrLibraryMaintenance
	}
	if err := tx.Commit(); err != nil {
		return 0, ErrLibraryMaintenance
	}
	s.art.Remove(doomed)
	if kind == "catalog" {
		// The counters, the materialized keys and the per-source rows all described
		// the catalog that was just emptied; the folders card would keep showing it.
		s.rebuildSnapshotAfterSwap(ctx, "cleanup")
	}
	return n, nil
}

// orphanCoverPredicate matches artwork no track, play-history row or favorite
// references any more. LibraryMaintenanceStatus counts it, CleanLibrary deletes it.
const orphanCoverPredicate = `NOT EXISTS(SELECT 1 FROM tracks WHERE tracks.cover_hash=covers.hash) AND NOT EXISTS(SELECT 1 FROM play_history WHERE play_history.cover_hash=covers.hash) AND NOT EXISTS(SELECT 1 FROM favorites WHERE favorites.cover_hash=covers.hash)`

// lyricsClearScope maps a lyric cleanup to the cache rows it takes back. "online" removes what the
// provider fetched together with the misses and queued lookups it left behind, so the next play
// asks again; "all" also drops the words read off the files, which a scan or a play re-derives from
// the audio and its sidecar. Neither touches the audio or a .lrc file: the cache is a cache.
func lyricsClearScope(scope string) (string, bool) {
	switch scope {
	case "online":
		return `source IN ('` + lyricsSourceOnline + "','" + lyricsSourceNone + "','" + lyricsSourcePending + `')`, true
	case "all":
		return `1=1`, true
	default:
		return "", false
	}
}

// LyricsClearPreview is what a lyric cleanup would take back. Nothing is written until ClearLyrics.
type LyricsClearPreview struct {
	Scope string `json:"scope"`
	Rows  int64  `json:"rows"`
	Bytes int64  `json:"bytes"`
}

// LyricsClearReport is the cleanup's own answer rather than a second status read: the page marks the
// freed space with the same numbers it just deleted.
type LyricsClearReport struct {
	Scope   string `json:"scope"`
	Deleted int64  `json:"deleted"`
	Freed   int64  `json:"freed_bytes"`
	Applied bool   `json:"applied"`
}

func (s *Service) PreviewLyricsClear(ctx context.Context, scope string) (LyricsClearPreview, error) {
	predicate, ok := lyricsClearScope(scope)
	if !ok {
		return LyricsClearPreview{}, ErrInvalidLyricsScope
	}
	out := LyricsClearPreview{Scope: scope}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(LENGTH(text)),0) FROM track_lyrics WHERE `+predicate).
		Scan(&out.Rows, &out.Bytes)
	if err != nil {
		return out, ErrLibraryMaintenance
	}
	return out, nil
}

// ClearLyrics empties the lyric cache for one scope. The bytes are summed before the DELETE because
// the rows are the only list of their own size, and the whole thing sits behind the same source lock
// a scan takes so cleanup never races a writer.
func (s *Service) ClearLyrics(ctx context.Context, scope string) (LyricsClearReport, error) {
	predicate, ok := lyricsClearScope(scope)
	if !ok {
		return LyricsClearReport{}, ErrInvalidLyricsScope
	}
	report := LyricsClearReport{Scope: scope}
	if !s.sourceMu.TryLock() {
		return report, ErrLibraryBusy
	}
	defer s.sourceMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, ErrLibraryMaintenance
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(LENGTH(text)),0) FROM track_lyrics WHERE `+predicate).
		Scan(&report.Deleted, &report.Freed); err != nil {
		return report, ErrLibraryMaintenance
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM track_lyrics WHERE `+predicate)
	if err != nil {
		return report, ErrLibraryMaintenance
	}
	n, err := result.RowsAffected()
	if err != nil {
		return report, ErrLibraryMaintenance
	}
	report.Deleted = n
	if err := tx.Commit(); err != nil {
		return report, ErrLibraryMaintenance
	}
	report.Applied = true
	return report, nil
}

// OrphanCoverPreview is what an orphan cleanup would take back. Rows counts the cover records the
// orphan predicate matches; bytes sums the artwork files behind them. The cleanup deletes both, so the
// confirmation needs the same two numbers the row shows.
type OrphanCoverPreview struct {
	Rows  int64 `json:"rows"`
	Bytes int64 `json:"bytes"`
}

// PreviewOrphanCovers counts orphan cover records and their artwork files without writing anything, so
// the cleanup dialog can state a number the way the lyric and cover-fill previews do.
func (s *Service) PreviewOrphanCovers(ctx context.Context) (OrphanCoverPreview, error) {
	out := OrphanCoverPreview{}
	rows, err := s.db.QueryContext(ctx, `SELECT hash FROM covers WHERE `+orphanCoverPredicate)
	if err != nil {
		return out, ErrLibraryMaintenance
	}
	defer rows.Close()
	hashes := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return out, ErrLibraryMaintenance
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		return out, ErrLibraryMaintenance
	}
	out.Rows = int64(len(hashes))
	out.Bytes = s.art.OriginalBytes(hashes)
	return out, nil
}
