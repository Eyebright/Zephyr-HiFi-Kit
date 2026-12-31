// Package store opens the SQLite database and applies the schema.
// It uses the pure-Go modernc.org/sqlite driver (no CGO), so the server
// cross-compiles cleanly to linux/amd64 and linux/arm64.
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Store wraps the database handle.
type Store struct {
	DB *sql.DB
	// RDB is a second handle to the same database opened read-only, with a small
	// connection pool. The WAL journal lets readers run beside the single writer,
	// so hot read paths (library browse, the play path's track/mount lookups, the
	// queue) answer from this pool instead of queueing behind whichever statement
	// holds DB. It is only ever used for queries: a statement that writes fails
	// with SQLITE_READONLY by design, which is what keeps the single-writer
	// discipline of DB intact. If the read-only handle cannot be opened (a file
	// layout that rejects it, a driver quirk), RDB falls back to DB itself and the
	// server keeps the old serialized behavior rather than failing to boot.
	RDB *sql.DB
	// Dir is the directory holding the database file. Side-car state that must
	// travel with the database (the content-addressed artwork store) defaults to
	// a subdirectory of it, so a whole-directory backup stays whole.
	Dir string
}

// Open opens (creating if needed) the SQLite database at path and migrates it.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := "file:" + path +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite is a single-writer engine; serialize access to avoid SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{DB: db, Dir: filepath.Dir(path)}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	// The read-only handle opens after migrate: on a fresh database the file and
	// its WAL sidecars must exist before a mode=ro reader can attach. A few hot
	// readers run beside the writer; beyond that a growing pool buys latency, not
	// throughput, on one spinning disk.
	rdsn := "file:" + path + "?mode=ro&_pragma=busy_timeout(5000)"
	rdb, err := sql.Open("sqlite", rdsn)
	if err == nil {
		rdb.SetMaxOpenConns(4)
		err = rdb.Ping()
	}
	if err != nil {
		if rdb != nil {
			_ = rdb.Close()
		}
		s.RDB = db
	} else {
		s.RDB = rdb
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if s.RDB != nil && s.RDB != s.DB {
		defer s.RDB.Close()
	}
	return s.DB.Close()
}

func (s *Store) migrate() error {
	if _, err := s.DB.Exec(schema); err != nil {
		return err
	}
	return s.additiveMigrate()
}

// additiveMigrate adds columns introduced after the initial schema to existing
// databases. Each ALTER is guarded by a PRAGMA table_info check so re-running
// migration on an up-to-date database is a no-op (idempotent, additive only).
func (s *Store) additiveMigrate() error {
	type col struct{ table, name, decl string }
	cols := []col{
		// nodes: management + licensing + OS-update + console fields (FR-3/4/6).
		{"nodes", "build_flavor", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "upgrade_format", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "note", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "ip", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "authorized", "INTEGER NOT NULL DEFAULT 0"},
		{"nodes", "authorized_at", "INTEGER NOT NULL DEFAULT 0"},
		{"nodes", "play_protect", "INTEGER NOT NULL DEFAULT 1"},
		{"nodes", "auto_os_update", "INTEGER NOT NULL DEFAULT 0"},
		{"nodes", "os_window", "TEXT NOT NULL DEFAULT '23:00–07:00'"},
		{"nodes", "offline_after", "INTEGER NOT NULL DEFAULT 90"},
		{"nodes", "dac_arbitration", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "dac_device", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "secret", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "secret_hash", "TEXT NOT NULL DEFAULT ''"},
		{"nodes", "cpu", "REAL NOT NULL DEFAULT 0"},
		{"nodes", "mem_mb", "REAL NOT NULL DEFAULT 0"},
		{"nodes", "temp_c", "REAL NOT NULL DEFAULT 0"},
		// nodes: the agent process's own CPU/RSS share (agent_cpu, agent_mem_mb)
		// and the name of the process holding the DAC (dac_holder_process), all
		// refreshed by every heartbeat alongside the whole-machine numbers.
		{"nodes", "agent_cpu", "REAL NOT NULL DEFAULT 0"},
		{"nodes", "agent_mem_mb", "REAL NOT NULL DEFAULT 0"},
		{"nodes", "dac_holder_process", "TEXT NOT NULL DEFAULT ''"},
		// nodes: 'agent' is a terminal that registered over its own connection;
		// 'local' is the server's own machine, written by the server at startup.
		// The distinction replaces the scattered nodeID == "local" comparisons: the
		// host row is managed like any terminal, but nothing may dispatch remote
		// commands, install packages or consume a license seat through it.
		{"nodes", "kind", "TEXT NOT NULL DEFAULT 'agent'"},
		// nodes: the ZAT transport a terminal last reached the source with (3b).
		{"nodes", "zat_tls_mode", "TEXT NOT NULL DEFAULT ''"},
		// update_nodes: the machine-readable agent-upgrade stage the last command
		// reached (download|verify|install|dpkg|restart), surfaced on fleet rows (T23①).
		{"update_nodes", "stage", "TEXT NOT NULL DEFAULT ''"},
		// alerts: lifecycle status + ack/resolve timestamps (FR-7.1).
		{"alerts", "kind", "TEXT NOT NULL DEFAULT ''"},
		{"alerts", "status", "TEXT NOT NULL DEFAULT 'open'"},
		{"alerts", "ack_at", "INTEGER NOT NULL DEFAULT 0"},
		{"alerts", "resolved_at", "INTEGER NOT NULL DEFAULT 0"},
		// audit: human detail + duration (FR-7.2).
		{"audit", "detail", "TEXT NOT NULL DEFAULT ''"},
		{"audit", "duration_ms", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: embedded album art reference (covers table, sha256-keyed).
		{"tracks", "cover_hash", "TEXT NOT NULL DEFAULT ''"},
		{"tracks", "genre", "TEXT NOT NULL DEFAULT ''"},
		{"tracks", "added_at", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "album_artist", "TEXT NOT NULL DEFAULT ''"},
		{"tracks", "composer", "TEXT NOT NULL DEFAULT ''"},
		{"tracks", "year", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "disc_number", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "track_number", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "mtime_ns", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "bit_rate", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: MQA marker (tagged or sample-analysis detected).
		{"tracks", "mqa", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "mqa_checked", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: CUE-split virtual tracks reference a sample window in the image.
		{"tracks", "cue_start", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "cue_end", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: convertible marks a file this build has no native decoder for but
		// ffmpeg can turn into PCM, so the probe gave a sample rate and a channel count.
		// It is a property of the format alone and never changes at runtime; decodable
		// is the playable answer, and library.SyncConvertibleDecodable keeps it equal to
		// "native or (ffmpeg present and convertible)" as the dependency comes and goes.
		{"tracks", "convertible", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: album-view grouping is derived per release, not read from a file.
		{"tracks", "compilation", "INTEGER NOT NULL DEFAULT 0"},
		{"tracks", "album_group_artist", "TEXT NOT NULL DEFAULT ''"},
		{"tracks", "album_group_kind", "TEXT NOT NULL DEFAULT ''"},
		// tracks: play_count is the maintained aggregate of play_history rows
		// for this track (hidden rows included, matching every other taste
		// aggregation), so browse no longer GROUP BYs the whole history table
		// per request. migrateTrackPlayCounts backfills and keeps it in sync.
		{"tracks", "play_count", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: last_radio_pick_at is when the radio picker put this row into a
		// queue, which is a different moment from when it was played: play_history
		// only records plays, so without this marker a batch of five queued picks
		// is invisible to the next pick and the same track comes back twice. It is
		// deliberately absent from the library backup DTO — the cooldown is a
		// derived preference signal that play_history still carries after a
		// restore, and the export is already at its size limit.
		{"tracks", "last_radio_pick_at", "INTEGER NOT NULL DEFAULT 0"},
		// tracks: dup_of marks a timestamped duplicate of another row — same source,
		// same directory, same byte size, same title, and a file name that differs
		// only by the `_YYYYMMDDHHMMSS` stamp a downloader appends on a collision.
		// The marked row is the same recording stored twice, so every library count
		// hides it; browse shows it again on request (include_copies). The pass that
		// fills it lives in internal/library/copies.go and files on disk are never
		// touched, so an upgrade is reversible by clearing the column.
		{"tracks", "dup_of", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "kind", "TEXT NOT NULL DEFAULT 'smb'"},
		{"mounts", "text_encoding", "TEXT NOT NULL DEFAULT 'auto'"},
		{"mounts", "last_scan", "INTEGER NOT NULL DEFAULT 0"},
		{"mounts", "scan_result", "TEXT NOT NULL DEFAULT '{}'"},
		// mounts: per-source incremental scan settings. auto_scan is 0 (never
		// auto-scans) or 1 (auto-scans on its own interval); -1 is the legacy
		// "follow the global card" value that still reads as on and is converted at
		// boot by library.MigrateAutoScanDefaults. scan_interval_min is 0 for "use
		// the startup default", which is 30 minutes. Both keep the historical
		// defaults so an upgraded database behaves as it did before the migration.
		{"mounts", "auto_scan", "INTEGER NOT NULL DEFAULT -1"},
		{"mounts", "scan_interval_min", "INTEGER NOT NULL DEFAULT 0"},
		// mounts: per-source directory exclusions. Newline-separated directories
		// written relative to the source root; an entry without a slash is a folder
		// name skipped at any depth. The scan walk refuses to enter them and drops the
		// index rows it had for their files, the same statement a vanished file is
		// dropped with, so files on disk and the favourites and history that point at
		// them are untouched and emptying the list brings the same track ids back.
		// Parsing lives in internal/library/ignore.go. Empty means "skip nothing",
		// which is every source written before this column existed.
		{"mounts", "ignore_dirs", "TEXT NOT NULL DEFAULT ''"},
		// mounts: remote WebDAV sources. Only kind='webdav' rows read these, so
		// existing local and SMB rows keep the empty defaults and their lifecycle
		// is untouched. base_url is the normalised server root without userinfo,
		// remote_path the selected folder inside it, tls_mode/cert_pin the
		// certificate policy, and cred_cipher names how the password column is
		// stored: 'plain' for every row written before the credential box existed,
		// 'aes-gcm' once a password is sealed with the per-server master key.
		{"mounts", "base_url", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "remote_path", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "tls_mode", "TEXT NOT NULL DEFAULT 'verify'"},
		{"mounts", "cert_pin", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "cred_cipher", "TEXT NOT NULL DEFAULT 'plain'"},
		{"play_history", "title", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "artist", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "album", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "genre", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "cover_hash", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "measured", "INTEGER NOT NULL DEFAULT 0"},
		// play_history: the album-group artist at play time. A compilation carries a
		// different per-track artist on every file, so grouping recent albums on
		// "artist" alone splits one release into one card per performer.
		{"play_history", "group_artist", "TEXT NOT NULL DEFAULT ''"},
		// app_versions: distro package name for format=apt entries.
		{"app_versions", "apt_package", "TEXT NOT NULL DEFAULT ''"},
		// apps: how the artifact is obtained (distro | vendor | self).
		{"apps", "origin", "TEXT NOT NULL DEFAULT 'self'"},
		{"apps", "role", "TEXT NOT NULL DEFAULT ''"},
		{"apps", "archs", "TEXT NOT NULL DEFAULT ''"},
		{"apps", "notes", "TEXT NOT NULL DEFAULT ''"},
		{"sessions", "device_key", "TEXT NOT NULL DEFAULT ''"},
		{"play_history", "device_key", "TEXT NOT NULL DEFAULT ''"},
		// hidden keeps taste stats alive while the listener tidies the lists:
		// hidden rows stay in every aggregation and only drop out of display.
		{"play_history", "hidden", "INTEGER NOT NULL DEFAULT 0"},
		{"node_devices", "reported_name", "TEXT NOT NULL DEFAULT ''"},
		{"node_devices", "volume", "INTEGER NOT NULL DEFAULT 100"},
		{"node_devices", "dsd_mode", "TEXT NOT NULL DEFAULT 'pcm'"},
		// node_devices: legacy MQA software-processing opt-in column. The console
		// dropped the per-device switch (MQA now degrades automatically whenever
		// the software chain is active), and the column is no longer read; it
		// stays in the migration list so databases that carry it keep migrating
		// cleanly.
		{"node_devices", "mqa_software", "INTEGER NOT NULL DEFAULT 0"},
		// node_devices: per-output volume policy. "auto" is the smart-decide
		// status quo (DAC master volume when the device offers one, software
		// chain otherwise); "software" always plays through the processed path
		// so the slider is live even on bit-perfect material; "fixed" pins
		// bit-perfect tracks at unity and leaves the gain to a downstream
		// preamp — volume changes neither degrade nor program the DAC.
		{"node_devices", "volume_mode", "TEXT NOT NULL DEFAULT 'auto'"},
		// enabled_set marks the rows whose activation an operator chose by hand.
		// The host's outputs are switched on by enumeration unless this says
		// otherwise, which is what lets a row created before the host had a
		// node row of its own stop being stuck off forever.
		{"node_devices", "enabled_set", "INTEGER NOT NULL DEFAULT 0"},
		// node_devices: what kind of output a row is and what it can accept. An ALSA row
		// stays 'alsa'; a UPnP renderer carries 'dlna' plus the capability its description
		// and GetProtocolInfo produced, which is what decides the container it is handed and
		// the highest rate the encoder may aim for. Formats is a comma list of the short
		// tokens (lpcm, wav, flac, mp3, …), empty meaning "nothing was advertised", which
		// still plays LPCM.
		{"node_devices", "transport", "TEXT NOT NULL DEFAULT 'alsa'"},
		{"node_devices", "formats", "TEXT NOT NULL DEFAULT ''"},
		{"node_devices", "max_rate", "INTEGER NOT NULL DEFAULT 0"},
		{"node_devices", "gapless", "INTEGER NOT NULL DEFAULT 0"},
		{"playback_device_dsp", "mode", "TEXT NOT NULL DEFAULT 'graphic'"},
		{"playback_device_dsp", "peq", "TEXT NOT NULL DEFAULT '[]'"},
		// node_queue: per-terminal playback mode + frozen shuffle order.
		{"node_queue", "mode", "TEXT NOT NULL DEFAULT 'sequence'"},
		{"node_queue", "shuffle_order", "TEXT NOT NULL DEFAULT '[]'"},
		// playback_queue: linear order preserved while shuffle is active, so
		// leaving shuffle can restore the original queue order.
		{"playback_queue", "sequence_order", "TEXT NOT NULL DEFAULT '[]'"},
		// track_lyrics: the online lyrics lookup leaves a receipt. provider_id is the
		// entry the text came from, fetched_at is when the last request was answered or
		// failed — the difference between "this song has no lyrics" and "we could not ask
		// yet" is what decides whether the row is retried, so it must survive a restart.
		{"track_lyrics", "provider_id", "TEXT NOT NULL DEFAULT ''"},
		{"track_lyrics", "fetched_at", "INTEGER NOT NULL DEFAULT 0"},
		// mounts: source-model fields. root_path is the filesystem root the scanner
		// and playback resolver derive absolute paths from; for existing rows it is
		// backfilled from target. volume_uuid identifies a removable drive (USB);
		// last_seen_at records when the source was last reachable; label is the
		// operator-chosen display name independent of the share/host columns.
		{"mounts", "root_path", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "volume_uuid", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "last_seen_at", "INTEGER NOT NULL DEFAULT 0"},
		{"mounts", "label", "TEXT NOT NULL DEFAULT ''"},
		{"mounts", "removable", "INTEGER NOT NULL DEFAULT 0"},
		// airplay_speakers: compat is the operator's RAOP compatibility-mode switch.
		// A row written before the column existed defaults to off, which is exactly the
		// command-line shape that release built, so the upgrade itself changes nothing.
		{"airplay_speakers", "compat", "INTEGER NOT NULL DEFAULT 0"},
		// browse_cache: stats_gen records the play-statistics generation a snapshot was
		// computed under. Content (libraryGen) must still match exactly for the row to
		// be trusted at all; a stats-only difference serves the page and triggers one
		// background refresh, so a recorded play no longer retires the folder snapshot.
		{"browse_cache", "stats_gen", "INTEGER NOT NULL DEFAULT 0"},
		// track_keys: genre_logical_json holds the normalized genre entity list (see
		// library.logicalGenres). It is deliberately nullable rather than
		// NOT NULL DEFAULT '': browse reads it through
		// COALESCE(k.genre_logical_json, library_genre_values(t.genre)), and a row that
		// the upgrade rebuild has not reached yet must fall through to the UDF. A
		// constant '' would be non-NULL, so every pre-rebuild row would hand json_each
		// an empty string and the genre facet would come back blank until a full
		// rebuild ran. genre_json keeps the raw split for the same reason in reverse:
		// an older binary still reads it after a downgrade.
		{"track_keys", "genre_logical_json", "TEXT"},
	}
	for _, c := range cols {
		if err := s.addColumnIfMissing(c.table, c.name, c.decl); err != nil {
			return fmt.Errorf("add column %s.%s: %w", c.table, c.name, err)
		}
	}
	if err := s.backfillNodeSecretHashes(); err != nil {
		return err
	}
	// Cover indexes depend on columns added above, so they are created here
	// rather than in the initial schema batch (where the columns may not exist
	// yet on a fresh database).
	for _, idx := range []string{
		`CREATE INDEX IF NOT EXISTS idx_tracks_cover ON tracks(cover_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_history_cover ON play_history(cover_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_favorites_cover ON favorites(cover_hash)`,
	} {
		if _, err := s.DB.Exec(idx); err != nil {
			return fmt.Errorf("create cover index: %w", err)
		}
	}
	if err := s.migrateTrackPlayCounts(); err != nil {
		return err
	}
	if err := s.backfillListeningSnapshots(); err != nil {
		return err
	}
	if err := s.backfillListeningGroupArtists(); err != nil {
		return err
	}
	if err := s.migratePlaybackDeviceState(); err != nil {
		return err
	}
	if err := s.migrateDLNADeviceGate(); err != nil {
		return err
	}
	if err := s.deleteNodeOfflineAlerts(); err != nil {
		return err
	}
	return s.migrateSourceModel()
}

// migrateDLNADeviceGate turns renderers an older build had approved into enabled outputs.
//
// Before 0.94 the DLNA approval button wrote the device row itself, switched on. From 0.94 the
// only thing that makes an output pushable is the 播放设备管理 switch, and discovery registers
// what it finds switched off — so an upgrade would otherwise leave every speaker the operator
// had already approved sitting in the list disabled, mid-library, with nothing saying why.
//
// One-time, and deliberately narrow:
//
//	registered, device row on, nobody's hand on it   → left alone
//	registered, device row off and never switched   → switched on (an approval was a choice)
//	registered, device row off because it was off   → left off; the operator turned it off
//	                                             = enabled_set, which only a switch writes
//	registered with no device row at all            → created switched on
//
// It runs before the discovery loop starts, so rows this version created itself — off, and
// never switched — cannot be read as an old approval.
func (s *Store) migrateDLNADeviceGate() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key='dlna_device_gate_v1')`).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	// The match is on hw rather than transport: an older build could write the output row before
	// it stamped the transport column, and a renderer row nobody has switched is what has to be
	// recognised, not a row that happens to carry a label.
	if _, err := tx.Exec(`UPDATE node_devices SET enabled=1,enabled_set=1,transport='dlna'
		WHERE hw='upnp' AND enabled=0 AND enabled_set=0
			AND node_id IN (SELECT node_id FROM dlna_renderers WHERE approved_at>0)`); err != nil {
		return fmt.Errorf("enable approved dlna devices: %w", err)
	}
	// Capability columns are left at their defaults: the next discovery pass reads the device's
	// own protocol info and fills them, and inventing a format list here would be a guess an
	// operator could not see the basis for.
	if _, err := tx.Exec(`INSERT INTO node_devices
		(node_id,hw,name,reported_name,enabled,enabled_set,sort,volume,transport)
		SELECT d.node_id,'upnp','',COALESCE(d.name,''),1,1,0,100,'dlna' FROM dlna_renderers d
		WHERE d.approved_at>0 AND NOT EXISTS(
			SELECT 1 FROM node_devices v WHERE v.node_id=d.node_id AND v.hw='upnp')`); err != nil {
		return fmt.Errorf("backfill dlna device rows: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO server_state(key,value) VALUES('dlna_device_gate_v1','1')`); err != nil {
		return fmt.Errorf("mark dlna device gate: %w", err)
	}
	return tx.Commit()
}

// Reopening covers legacy writes without replacing existing hashes or raw outbound HMAC keys.
func (s *Store) backfillNodeSecretHashes() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin node secret hash backfill: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT node_id,secret FROM nodes WHERE secret_hash='' AND secret<>''`)
	if err != nil {
		return fmt.Errorf("query node secret hash backfill: %w", err)
	}
	defer rows.Close()
	type nodeHash struct{ id, hash string }
	var hashes []nodeHash
	for rows.Next() {
		var id, secret string
		if err := rows.Scan(&id, &secret); err != nil {
			return fmt.Errorf("scan node secret hash backfill: %w", err)
		}
		digest := sha256.Sum256([]byte(secret))
		hashes = append(hashes, nodeHash{id: id, hash: hex.EncodeToString(digest[:])})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read node secret hash backfill: %w", err)
	}
	// Finish reading before issuing updates on the store's single connection.
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close node secret hash backfill rows: %w", err)
	}
	for _, n := range hashes {
		if _, err := tx.Exec(`UPDATE nodes SET secret_hash=? WHERE node_id=? AND secret_hash=''`, n.hash, n.id); err != nil {
			return fmt.Errorf("backfill node secret hash: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit node secret hash backfill: %w", err)
	}
	return nil
}

func (s *Store) migratePlaybackDeviceState() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key='playback_device_state_v1')`).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order)
		SELECT n.node_id || '::' || COALESCE(NULLIF(n.dac_device,''),'default'),q.track_ids,q.position,q.updated_at,q.mode,q.shuffle_order
		FROM node_queue q JOIN nodes n ON n.node_id=q.node_id`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO playback_sleep_timer(device_key,stop_at)
		SELECT n.node_id || '::' || COALESCE(NULLIF(n.dac_device,''),'default'),t.stop_at
		FROM node_sleep_timer t JOIN nodes n ON n.node_id=t.node_id`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO server_state(key,value) VALUES('playback_device_state_v1','1')`); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateTrackPlayCounts materialises play_history into tracks.play_count.
//
// Browse answered "played n times" and the plays sort by grouping the whole
// history table inside every page request — work that sits on exactly the hot
// path it slows down, while the rows only change when something is played. One
// backfill covers the existing rows; the triggers keep every later insert,
// delete and track_id rewrite in step. A track row created after its own
// history (rescan of a removed mount, library restore) re-counts at insert
// time, so the column cannot drift past a schema the DB itself wrote.
// Triggers rather than call-site bookkeeping because the restore path and the
// test fixtures write these tables outside the service helpers.
func (s *Store) migrateTrackPlayCounts() error {
	// The triggers and the per-track recount ride play_history(track_id); the
	// old schema only ever indexed started_at and cover_hash.
	if _, err := s.DB.Exec(`CREATE INDEX IF NOT EXISTS idx_history_track ON play_history(track_id)`); err != nil {
		return fmt.Errorf("create history track index: %w", err)
	}
	const marker = "track_play_count_v1"
	var done bool
	if err := s.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key=?)`, marker).Scan(&done); err != nil {
		return fmt.Errorf("check track play count backfill: %w", err)
	}
	if !done {
		if _, err := s.DB.Exec(`UPDATE tracks SET play_count=(SELECT COUNT(*) FROM play_history ph WHERE ph.track_id=tracks.id)`); err != nil {
			return fmt.Errorf("backfill track play counts: %w", err)
		}
		if _, err := s.DB.Exec(`INSERT INTO server_state(key,value) VALUES(?, '1')`, marker); err != nil {
			return fmt.Errorf("mark track play count backfill: %w", err)
		}
	}
	for _, trg := range []string{
		`CREATE TRIGGER IF NOT EXISTS play_history_track_count_ins AFTER INSERT ON play_history BEGIN
			UPDATE tracks SET play_count=play_count+1 WHERE id=NEW.track_id;
		END`,
		`CREATE TRIGGER IF NOT EXISTS play_history_track_count_del AFTER DELETE ON play_history BEGIN
			UPDATE tracks SET play_count=CASE WHEN play_count>0 THEN play_count-1 ELSE 0 END WHERE id=OLD.track_id;
		END`,
		`CREATE TRIGGER IF NOT EXISTS play_history_track_count_upd AFTER UPDATE OF track_id ON play_history WHEN OLD.track_id<>NEW.track_id BEGIN
			UPDATE tracks SET play_count=CASE WHEN play_count>0 THEN play_count-1 ELSE 0 END WHERE id=OLD.track_id;
			UPDATE tracks SET play_count=play_count+1 WHERE id=NEW.track_id;
		END`,
		// Recount, not zero: history that predates the row (hidden-source
		// rescans, restore ordering) belongs to the track the moment it exists.
		`CREATE TRIGGER IF NOT EXISTS tracks_play_count_refill AFTER INSERT ON tracks BEGIN
			UPDATE tracks SET play_count=(SELECT COUNT(*) FROM play_history WHERE track_id=NEW.id) WHERE id=NEW.id;
		END`,
	} {
		if _, err := s.DB.Exec(trg); err != nil {
			return fmt.Errorf("create play count trigger: %w", err)
		}
	}
	return nil
}

// Freeze legacy metadata once, so future catalog changes cannot rewrite history.
func (s *Store) backfillListeningSnapshots() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return fmt.Errorf("begin listening snapshot backfill: %w", err)
	}
	defer tx.Rollback()
	const marker = "listening_history_snapshot_v1"
	var done bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key=?)`, marker).Scan(&done); err != nil {
		return fmt.Errorf("check listening snapshot backfill: %w", err)
	}
	if done {
		return nil
	}
	if _, err := tx.Exec(`UPDATE play_history AS h SET
		title=COALESCE(NULLIF(h.title,''),(SELECT t.title FROM tracks t WHERE t.id=h.track_id),''),
		artist=COALESCE(NULLIF(h.artist,''),(SELECT t.artist FROM tracks t WHERE t.id=h.track_id),''),
		album=COALESCE(NULLIF(h.album,''),(SELECT t.album FROM tracks t WHERE t.id=h.track_id),''),
		genre=COALESCE(NULLIF(h.genre,''),(SELECT t.genre FROM tracks t WHERE t.id=h.track_id),''),
		cover_hash=COALESCE(NULLIF(h.cover_hash,''),(SELECT t.cover_hash FROM tracks t WHERE t.id=h.track_id),'')
		WHERE h.measured=0 AND EXISTS(SELECT 1 FROM tracks t WHERE t.id=h.track_id)
		AND (h.title='' OR h.artist='' OR h.album='' OR h.genre='' OR h.cover_hash='')`); err != nil {
		return fmt.Errorf("backfill listening snapshots: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO server_state(key,value) VALUES(?, '1')`, marker); err != nil {
		return fmt.Errorf("mark listening snapshot backfill: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit listening snapshot backfill: %w", err)
	}
	return nil
}

// backfillListeningGroupArtists resolves the album-group artist for history rows
// written before play_history.group_artist existed. The group key is snapshotted
// at play time—like the other history metadata—so a later retag never rewrites
// listening statistics. Rows whose track is already gone keep the empty default;
// Listening falls back to the per-track artist snapshot for those.
// Idempotent: it only fills empty values, so it runs on every boot without a marker.
func (s *Store) backfillListeningGroupArtists() error {
	if _, err := s.DB.Exec(`UPDATE play_history SET group_artist=COALESCE(NULLIF(t.album_group_artist,''),
		COALESCE(NULLIF(t.album_artist,''),t.artist))
		FROM tracks t WHERE t.id=play_history.track_id AND play_history.group_artist=''
		AND COALESCE(NULLIF(t.album_group_artist,''),COALESCE(NULLIF(t.album_artist,''),t.artist))<>''`); err != nil {
		return fmt.Errorf("backfill listening group artists: %w", err)
	}
	return nil
}

// addColumnIfMissing runs ALTER TABLE ADD COLUMN only when the column is absent.
func (s *Store) addColumnIfMissing(table, name, decl string) error {
	rows, err := s.DB.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, pk int
		var colName, colType string
		var dflt any
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if colName == name {
			return rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.DB.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + name + ` ` + decl)
	return err
}

// deleteNodeOfflineAlerts removes legacy node_offline alert rows. The node_offline
// rule was removed in the message-center rebrand; this migration cleans up any
// rows created by older versions.
func (s *Store) deleteNodeOfflineAlerts() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key='migration_delete_node_offline_alerts_v1')`).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM alerts WHERE kind='node_offline'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO server_state(key,value) VALUES('migration_delete_node_offline_alerts_v1','1')`); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateSourceModel renames the mount_id column to source_id in the tracks,
// track_identities and album_cover_jobs tables and backfills root_path on the
// mounts table from the existing target column. The migration is guarded by a
// server_state marker so it runs exactly once and is safe to re-open on an
// already-migrated database (idempotent). The mounts table itself keeps its
// name so that foreign-key references from tracks and track_identities remain
// valid without a full table rebuild; only the child column name changes.
func (s *Store) migrateSourceModel() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var done bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM server_state WHERE key='migration_source_model_v1')`).Scan(&done); err != nil {
		return err
	}
	if done {
		return nil
	}
	// Rename mount_id → source_id only when the old column still exists.
	// Fresh databases already carry source_id from the schema constant.
	if s.hasColumn(tx, "tracks", "mount_id") {
		if _, err := tx.Exec(`ALTER TABLE tracks RENAME COLUMN mount_id TO source_id`); err != nil {
			return fmt.Errorf("rename tracks.mount_id: %w", err)
		}
	}
	if s.hasColumn(tx, "track_identities", "mount_id") {
		if _, err := tx.Exec(`ALTER TABLE track_identities RENAME COLUMN mount_id TO source_id`); err != nil {
			return fmt.Errorf("rename track_identities.mount_id: %w", err)
		}
	}
	if s.hasColumn(tx, "album_cover_jobs", "mount_id") {
		// album_cover_jobs has two source concepts: mount_id (which music source
		// the album belongs to) and source_id (cover image provenance). Rename
		// the provenance column first to avoid a name collision.
		if s.hasColumn(tx, "album_cover_jobs", "source_id") {
			if _, err := tx.Exec(`ALTER TABLE album_cover_jobs RENAME COLUMN source_id TO cover_source_id`); err != nil {
				return fmt.Errorf("rename album_cover_jobs.source_id: %w", err)
			}
		}
		if _, err := tx.Exec(`ALTER TABLE album_cover_jobs RENAME COLUMN mount_id TO source_id`); err != nil {
			return fmt.Errorf("rename album_cover_jobs.mount_id: %w", err)
		}
	}
	// Rename the legacy index to match the new column name.
	if s.hasIndex(tx, "idx_tracks_mount") {
		if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_tracks_mount`); err != nil {
			return fmt.Errorf("drop legacy index: %w", err)
		}
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_tracks_source ON tracks(source_id)`); err != nil {
		return fmt.Errorf("create source index: %w", err)
	}
	// Backfill root_path from target for existing mount rows. For local and SMB
	// sources target already holds the filesystem root; for remote sources the
	// column is a scratch directory that the scanner resolves differently, so
	// leaving root_path empty is correct (the library layer fills it at use).
	if _, err := tx.Exec(`UPDATE mounts SET root_path = target WHERE root_path = '' AND kind IN ('local','smb')`); err != nil {
		return fmt.Errorf("backfill root_path: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO server_state(key,value) VALUES('migration_source_model_v1','1')`); err != nil {
		return fmt.Errorf("mark source model migration: %w", err)
	}
	return tx.Commit()
}

// hasColumn reports whether the named column exists in the given table.
func (s *Store) hasColumn(tx *sql.Tx, table, column string) bool {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false
		}
		if name == column {
			return true
		}
	}
	return false
}

// hasIndex reports whether the named index exists in the database.
func (s *Store) hasIndex(tx *sql.Tx, name string) bool {
	var n int
	err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, name).Scan(&n)
	return err == nil && n > 0
}

const schema = `
CREATE TABLE IF NOT EXISTS apps (
  app_id              TEXT PRIMARY KEY,
  name                TEXT NOT NULL,
  category            TEXT NOT NULL,
  origin              TEXT NOT NULL DEFAULT 'self',
  upstream            TEXT,
  license             TEXT,
  maintainer_state    TEXT,
  self_build_required INTEGER NOT NULL DEFAULT 0,
  default_channel     TEXT,
  role                TEXT NOT NULL DEFAULT '',
  archs               TEXT NOT NULL DEFAULT '',
  notes               TEXT NOT NULL DEFAULT '',
  created_at          INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS app_versions (
  id                 TEXT PRIMARY KEY,
  app_id             TEXT NOT NULL REFERENCES apps(app_id),
  version            TEXT NOT NULL,
  arch               TEXT NOT NULL,
  format             TEXT,
  artifact_path      TEXT,
  size               INTEGER NOT NULL DEFAULT 0,
  sha256             TEXT,
  signature          TEXT,
  signed             INTEGER NOT NULL DEFAULT 0,
  build_flags        TEXT,
  capabilities       TEXT,
  distro_support     TEXT,
  glibc_min          TEXT,
  units              TEXT,
  ports              TEXT,
  config_template_id TEXT,
  deps_apps          TEXT,
  deps_pkgs          TEXT,
  occupies_dac       INTEGER NOT NULL DEFAULT 0,
  build_commit       TEXT,
  airplay2_enabled   INTEGER NOT NULL DEFAULT 0,
  qplay_ver          INTEGER NOT NULL DEFAULT 0,
  patched            INTEGER NOT NULL DEFAULT 0,
  banned             INTEGER NOT NULL DEFAULT 0,
  lifecycle          TEXT NOT NULL DEFAULT 'available',
  build_time         INTEGER,
  published_at       INTEGER,
  UNIQUE(app_id, version, arch)
);
CREATE INDEX IF NOT EXISTS idx_versions_app ON app_versions(app_id);

CREATE TABLE IF NOT EXISTS boms (
  bom_id           TEXT NOT NULL,
  version          INTEGER NOT NULL,
  role             TEXT,
  apps             TEXT,
  dep_closure      TEXT,
  config_templates TEXT,
  variables        TEXT,
  units_enabled    TEXT,
  aux_actions      TEXT,
  status           TEXT NOT NULL DEFAULT 'draft',
  created_at       INTEGER NOT NULL,
  updated_at       INTEGER NOT NULL,
  PRIMARY KEY (bom_id, version)
);

CREATE TABLE IF NOT EXISTS nodes (
  node_id          TEXT PRIMARY KEY,
  alias            TEXT,
  node_group       TEXT,
  tags             TEXT,
  arch             TEXT,
  distro           TEXT,
  kernel           TEXT,
  status           TEXT NOT NULL DEFAULT 'unknown',
  last_seen        INTEGER,
  bom_id           TEXT,
  bom_version      INTEGER,
  agent_version    TEXT,
  build_flavor     TEXT NOT NULL DEFAULT '',
  upgrade_format   TEXT NOT NULL DEFAULT '',
  playing          INTEGER NOT NULL DEFAULT 0,
  active_proto     TEXT,
  dac_holder_pid   INTEGER,
  cert_fingerprint TEXT,
  registered_at    INTEGER NOT NULL
);

-- node_metrics_history is a bounded ring of per-node runtime samples. The heartbeat
-- writes one row every metricsSampleInterval (5 min) from the whole-machine numbers
-- already stored on the nodes row, so the console can draw a 7-day trend without a
-- separate collector. Pruned two ways on every insert: rows older than the 7-day
-- horizon, and, as a hard ceiling against any heartbeat storm, the oldest rows past
-- metricsHistoryCap per node. (node_id, ts) is the key so a sample is unique per
-- instant and the newest-N trim can walk the clustered index.
CREATE TABLE IF NOT EXISTS node_metrics_history (
  node_id      TEXT NOT NULL,
  ts           INTEGER NOT NULL,
  cpu          REAL NOT NULL DEFAULT 0,
  mem_mb       REAL NOT NULL DEFAULT 0,
  temp_c       REAL NOT NULL DEFAULT 0,
  agent_cpu    REAL NOT NULL DEFAULT 0,
  agent_mem_mb REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_node_metrics_key ON node_metrics_history(node_id, ts);
CREATE INDEX IF NOT EXISTS idx_node_metrics_ts ON node_metrics_history(ts);

CREATE TABLE IF NOT EXISTS installed_apps (
  node_id     TEXT NOT NULL,
  app_id      TEXT NOT NULL,
  version     TEXT,
  package     TEXT,
  unit        TEXT,
  enabled     INTEGER NOT NULL DEFAULT 0,
  config_hash TEXT,
  build_flags TEXT,
  source      TEXT,
  PRIMARY KEY (node_id, app_id)
);

CREATE TABLE IF NOT EXISTS drifts (
  node_id  TEXT NOT NULL,
  app_id   TEXT NOT NULL,
  kind     TEXT NOT NULL,
  detail   TEXT,
  first_at INTEGER NOT NULL,
  PRIMARY KEY (node_id, app_id, kind)
);

CREATE TABLE IF NOT EXISTS jobs (
  id          TEXT PRIMARY KEY,
  node_id     TEXT NOT NULL,
  bom_id      TEXT,
  kind        TEXT NOT NULL,
  state       TEXT NOT NULL,
  phases      TEXT,
  reason      TEXT,
  created_at  INTEGER NOT NULL,
  started_at  INTEGER,
  finished_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_jobs_node ON jobs(node_id);
CREATE INDEX IF NOT EXISTS idx_jobs_state ON jobs(state);

CREATE TABLE IF NOT EXISTS sessions (
  id            TEXT PRIMARY KEY,
  node_id       TEXT NOT NULL,
  proto         TEXT NOT NULL,
  source_client TEXT,
  state         TEXT,
  format        TEXT,
  volume        INTEGER,
  dac_device    TEXT,
  started_at    INTEGER NOT NULL,
  ended_at      INTEGER
);
CREATE INDEX IF NOT EXISTS idx_sessions_node ON sessions(node_id);

CREATE TABLE IF NOT EXISTS alerts (
  id       TEXT PRIMARY KEY,
  rule     TEXT NOT NULL,
  severity TEXT NOT NULL,
  node_id  TEXT,
  message  TEXT,
  first_at INTEGER NOT NULL,
  last_at  INTEGER NOT NULL,
  count    INTEGER NOT NULL DEFAULT 1,
  acked_by TEXT
);

CREATE TABLE IF NOT EXISTS audit (
  id     TEXT PRIMARY KEY,
  actor  TEXT,
  ip     TEXT,
  action TEXT NOT NULL,
  target TEXT,
  params TEXT,
  result TEXT,
  reason TEXT,
  at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit(at);

CREATE TABLE IF NOT EXISTS build_records (
  id           TEXT PRIMARY KEY,
  app_id       TEXT NOT NULL,
  version      TEXT,
  arch         TEXT,
  strategy     TEXT,
  source_hash  TEXT,
  patch_hashes TEXT,
  build_flags  TEXT,
  dep_manifest TEXT,
  build_host   TEXT,
  output_hash  TEXT,
  state        TEXT NOT NULL DEFAULT 'queued',
  log_path     TEXT,
  started_at   INTEGER NOT NULL,
  finished_at  INTEGER
);

CREATE TABLE IF NOT EXISTS config_templates (
  id         TEXT PRIMARY KEY,
  app_id     TEXT NOT NULL,
  name       TEXT,
  body       TEXT,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS registration_tokens (
  token      TEXT PRIMARY KEY,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used       INTEGER NOT NULL DEFAULT 0,
  node_id    TEXT
);

CREATE TABLE IF NOT EXISTS license (
  id           INTEGER PRIMARY KEY CHECK (id = 1),
  key          TEXT NOT NULL DEFAULT '',
  account      TEXT NOT NULL DEFAULT '',
  seats        INTEGER NOT NULL DEFAULT 0,
  expires_at   INTEGER NOT NULL DEFAULT 0,
  activated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS commands (
  id            TEXT PRIMARY KEY,
  node_id       TEXT NOT NULL,
  type          TEXT NOT NULL,
  params        TEXT NOT NULL DEFAULT '{}',
  status        TEXT NOT NULL DEFAULT 'pending',
  created_at    INTEGER NOT NULL,
  finished_at   INTEGER NOT NULL DEFAULT 0,
  result_status TEXT NOT NULL DEFAULT '',
  log           TEXT NOT NULL DEFAULT '',
  data          TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_commands_node ON commands(node_id, status);

CREATE TABLE IF NOT EXISTS osupdates (
  node_id    TEXT PRIMARY KEY,
  state      TEXT NOT NULL DEFAULT '{}',
  updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS netdiag (
  node_id    TEXT PRIMARY KEY,
  state      TEXT NOT NULL DEFAULT '{}',
  updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS rollouts (
  id           TEXT PRIMARY KEY,
  name         TEXT NOT NULL DEFAULT '',
  bom_id       TEXT NOT NULL DEFAULT '',
  bom_version  INTEGER NOT NULL DEFAULT 0,
  status       TEXT NOT NULL DEFAULT 'pending',
  current_ring INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  rings        TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS server_state (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS update_nodes (
  node_id      TEXT PRIMARY KEY,
  target       TEXT NOT NULL DEFAULT '',
  state        TEXT NOT NULL DEFAULT 'pending',
  attempts     INTEGER NOT NULL DEFAULT 0,
  last_attempt INTEGER NOT NULL DEFAULT 0,
  command_id   TEXT NOT NULL DEFAULT '',
  detail       TEXT NOT NULL DEFAULT '',
  stage        TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS mounts (
  id         TEXT PRIMARY KEY,
  host       TEXT NOT NULL,
  share      TEXT NOT NULL,
  target     TEXT NOT NULL,
  username   TEXT NOT NULL DEFAULT '',
  password   TEXT NOT NULL DEFAULT '',
  domain     TEXT NOT NULL DEFAULT '',
  version    TEXT NOT NULL DEFAULT '3.0',
  text_encoding TEXT NOT NULL DEFAULT 'auto',
  writable   INTEGER NOT NULL DEFAULT 0,
  status     TEXT NOT NULL DEFAULT 'unmounted',
  detail     TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  mounted_at INTEGER NOT NULL DEFAULT 0
);
-- volume_discoveries: USB volumes the watcher found but the operator has not
-- approved yet. An appeared event for an unknown volume is recorded here as
-- pending (never mounted or scanned); "ignore" keeps the UUID as ignored so the
-- volume stops prompting, and "unignore" files it pending again. A volume whose
-- confirmation created a mounts row leaves this table entirely: the source row
-- is the durable "trust" record, and replugs follow it without a prompt.
CREATE TABLE IF NOT EXISTS volume_discoveries (
  uuid        TEXT PRIMARY KEY,
  mount_point TEXT NOT NULL,
  label       TEXT NOT NULL DEFAULT '',
  fs_type     TEXT NOT NULL DEFAULT '',
  total_bytes INTEGER NOT NULL DEFAULT 0,
  state       TEXT NOT NULL DEFAULT 'pending',
  first_seen  INTEGER NOT NULL,
  last_seen   INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS tracks (
  id            TEXT PRIMARY KEY,
  source_id     TEXT NOT NULL REFERENCES mounts(id),
  path          TEXT NOT NULL,
  rel_path      TEXT NOT NULL,
  title         TEXT NOT NULL DEFAULT '',
  artist        TEXT NOT NULL DEFAULT '',
  album         TEXT NOT NULL DEFAULT '',
  codec         TEXT NOT NULL DEFAULT '',
  container     TEXT NOT NULL DEFAULT '',
  rate          INTEGER NOT NULL DEFAULT 0,
  channels      INTEGER NOT NULL DEFAULT 0,
  bits          INTEGER NOT NULL DEFAULT 0,
  bit_rate      INTEGER NOT NULL DEFAULT 0,
  total_samples INTEGER NOT NULL DEFAULT 0,
  duration_ms   INTEGER NOT NULL DEFAULT 0,
  decodable     INTEGER NOT NULL DEFAULT 0,
  mqa           INTEGER NOT NULL DEFAULT 0,
  mqa_checked   INTEGER NOT NULL DEFAULT 0,
  size          INTEGER NOT NULL DEFAULT 0,
  scanned_at    INTEGER NOT NULL,
  UNIQUE(source_id, rel_path)
);
-- idx_tracks_source is created by migrateSourceModel, not here: pre-rename
-- databases still carry tracks(mount_id) at schema-batch time, and an index on
-- a not-yet-existing column would abort the batch (the same rule the cover
-- indexes in additiveMigrate follow).

-- Materialized artist index: artist grouping and pinyin keys are computed once
-- per scan instead of on every browse request.
CREATE TABLE IF NOT EXISTS artist_index (
  mode          TEXT NOT NULL,
  name          TEXT NOT NULL,
  sort_key      TEXT NOT NULL,
  initial       TEXT NOT NULL,
  first_char    TEXT NOT NULL,
  track_count   INTEGER NOT NULL DEFAULT 0,
  album_count   INTEGER NOT NULL DEFAULT 0,
  duration_ms   INTEGER NOT NULL DEFAULT 0,
  cover_hash    TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(mode,name)
);
CREATE INDEX IF NOT EXISTS idx_artist_index_initial ON artist_index(mode,initial,sort_key,name);
CREATE INDEX IF NOT EXISTS idx_artist_index_sort ON artist_index(mode,sort_key,name);
CREATE TABLE IF NOT EXISTS artist_index_meta (
  mode      TEXT PRIMARY KEY,
  built_at  INTEGER NOT NULL DEFAULT 0,
  tracks    INTEGER NOT NULL DEFAULT 0
);

-- Per-track materializations of the browse SQL functions (pinyin sort keys,
-- initials, genre/composer JSON expansion, album directory). Rebuilt by
-- library.RebuildTrackKeys after every scan, text repair and metadata apply;
-- browse queries COALESCE these with the UDF so a row that predates the last
-- rebuild still reads correctly, it just pays the callback for that row.
CREATE TABLE IF NOT EXISTS track_keys (
  id            TEXT PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
  sort_title    TEXT,
  initial_title TEXT,
  sort_album    TEXT,
  initial_album TEXT,
  sort_artist   TEXT,
  initial_artist TEXT,
  sort_group    TEXT,
  initial_group TEXT,
  rel_dir       TEXT,
  genre_json    TEXT,
  genre_logical_json TEXT,
  composer_json TEXT
);

-- Genre hints: labels a row never had, derived from what its artist / folder / album /
-- cover neighbours are tagged (library.genreHints, P2 charter §14). Rebuilt in the same
-- pass as track_keys because a hint describes a row's neighbours, not the row.
--
-- This table is the reason the radio can fill a face at all on a library where 45.7% of
-- rows carry no usable genre, and it is kept out of tracks.genre and genre_logical_json on
-- purpose: those hold what the tagger wrote, so a rescan can rewrite them without fighting a
-- derivation. weight is neighbour dominance in hundredths; a reader may name the genre in a
-- "why this track" line only at >=80, and must name the source instead below that.
CREATE TABLE IF NOT EXISTS track_genre_hint (
  track_id   TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  genre      TEXT NOT NULL,
  weight     INTEGER NOT NULL,
  source     TEXT NOT NULL,
  derived_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (track_id, genre)
);

-- Campaign labels (企划): what a row's own folder path says about the release — 试音碟 /
-- 现场演出 / 发烧录音 / 纯器乐 / 发烧重制 — from the explicit dictionary in
-- library.campaignRules (P2 charter §14.5-1). Rebuilt in the same pass as track_keys. The column
-- holds the dictionary key ("live", "audiophile"), never display copy, so rewording the console
-- cannot invalidate a derived row.
--
-- This is a second axis, not a genre: the words describe how a disc was made or what a series
-- was for, and they are checked by opening the folder, so they never enter tracks.genre,
-- genre_logical_json, track_genre_hint or the browse genre facet. Radio may credit a shared
-- campaign and the console may say 同企划; a filterable genre list may not.
--
-- Unlike a hint, a campaign marks tagged rows too — the axes are orthogonal — and there is no
-- weight column, because the claim comes from this row's path rather than from neighbours.
CREATE TABLE IF NOT EXISTS track_campaign (
  track_id   TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  campaign   TEXT NOT NULL,
  source     TEXT NOT NULL,
  derived_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (track_id, campaign)
);

-- Unfiltered library counters for the home page, written by the same rebuild
-- pass as track_keys so a scan commit updates both together.
CREATE TABLE IF NOT EXISTS library_stats (
  key      TEXT PRIMARY KEY,
  value    INTEGER NOT NULL DEFAULT 0,
  built_at INTEGER NOT NULL DEFAULT 0
);

-- Persistent snapshots of the unfiltered folder-browse pages. Every row carries
-- the library generation it was computed under; BumpLibraryGeneration moves that
-- counter on every write which changes browse content (scans, metadata applies,
-- favorites, cover backfill), and the counter itself is durable in server_state,
-- so a page here is only ever served while it still matches the current
-- generation — after a restart included. Rows from older generations can never
-- match again and are pruned on each write.
CREATE TABLE IF NOT EXISTS browse_cache (
  key        TEXT PRIMARY KEY,
  gen        INTEGER NOT NULL,
  body       TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

-- Identity survives catalog cleanup and temporarily missing files, but not source deletion.
CREATE TABLE IF NOT EXISTS track_identities (
  id       TEXT PRIMARY KEY,
  source_id TEXT NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
  rel_path TEXT NOT NULL,
  added_at INTEGER NOT NULL CHECK (added_at >= 0),
  UNIQUE(source_id, rel_path)
);

-- Covers hold metadata only: the bytes live in the content-addressed artwork
-- directory (HIFIHUB_COVERS_DIR). Databases created before 0.83 still carry the
-- legacy data BLOB and the cover_variants table until library.MigrateCovers
-- offloads the blobs and drops both; nothing reads them in the meantime.
CREATE TABLE IF NOT EXISTS covers (
  hash       TEXT PRIMARY KEY,
  mime       TEXT NOT NULL,
  created_at INTEGER NOT NULL
);

-- Where an album cover came from. Its own table rather than columns on covers:
-- library.MigrateCovers rebuilds covers from hash/mime/created_at only, and the music
-- library backup exports those three, so provenance written here survives both instead
-- of being silently dropped. Keyed by hash because the same picture can be the answer
-- for two albums and only needs one origin.
CREATE TABLE IF NOT EXISTS cover_provenance (
  hash         TEXT PRIMARY KEY,
  source       TEXT NOT NULL,
  source_id    TEXT NOT NULL DEFAULT '',
  source_url   TEXT NOT NULL DEFAULT '',
  width        INTEGER NOT NULL DEFAULT 0,
  height       INTEGER NOT NULL DEFAULT 0,
  bytes        INTEGER NOT NULL DEFAULT 0,
  license_note TEXT NOT NULL DEFAULT '',
  fetched_at   INTEGER NOT NULL DEFAULT 0
);

-- The cover-fill queue: which albums are still missing art, what the last attempt
-- concluded, and when the next one may run. It doubles as the negative-result cache, so
-- an album the services have no answer for is not asked about again for a month.
CREATE TABLE IF NOT EXISTS album_cover_jobs (
  album_key       TEXT PRIMARY KEY,
  source_id       TEXT NOT NULL DEFAULT '',
  directory       TEXT NOT NULL DEFAULT '',
  album           TEXT NOT NULL,
  album_artist    TEXT NOT NULL,
  mbid            TEXT NOT NULL DEFAULT '',
  rgmbid          TEXT NOT NULL DEFAULT '',
  state           TEXT NOT NULL DEFAULT 'queued',
  source          TEXT NOT NULL DEFAULT '',
  cover_source_id TEXT NOT NULL DEFAULT '',
  cover_hash      TEXT NOT NULL DEFAULT '',
  score           INTEGER NOT NULL DEFAULT 0,
  score_breakdown TEXT NOT NULL DEFAULT '{}',
  candidates      TEXT NOT NULL DEFAULT '[]',
  attempts        INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT NOT NULL DEFAULT '',
  next_at         INTEGER NOT NULL DEFAULT 0,
  fetched_at      INTEGER NOT NULL DEFAULT 0,
  reviewed        INTEGER NOT NULL DEFAULT 0,
  updated_at      INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS album_cover_jobs_due ON album_cover_jobs(state, next_at);

CREATE TABLE IF NOT EXISTS track_lyrics (
  track_id        TEXT PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
  source          TEXT NOT NULL DEFAULT 'none',
  synced          INTEGER NOT NULL DEFAULT 0,
  text            TEXT NOT NULL DEFAULT '',
  lines           TEXT NOT NULL DEFAULT '[]',
  source_mtime_ns INTEGER NOT NULL DEFAULT 0,
  source_size     INTEGER NOT NULL DEFAULT 0,
  updated_at      INTEGER NOT NULL DEFAULT 0,
  provider_id     TEXT NOT NULL DEFAULT '',
  fetched_at      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS node_queue (
  node_id       TEXT PRIMARY KEY,
  track_ids     TEXT NOT NULL DEFAULT '[]',
  position      INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL DEFAULT 0,
  mode          TEXT NOT NULL DEFAULT 'sequence',
  shuffle_order TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS playback_queue (
  device_key    TEXT PRIMARY KEY,
  track_ids     TEXT NOT NULL DEFAULT '[]',
  position      INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL DEFAULT 0,
  mode          TEXT NOT NULL DEFAULT 'sequence',
  shuffle_order TEXT NOT NULL DEFAULT '[]',
  sequence_order TEXT NOT NULL DEFAULT '[]'
);

CREATE TABLE IF NOT EXISTS playback_sleep_timer (
  device_key TEXT PRIMARY KEY,
  stop_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS playback_device_dsp (
  device_key TEXT PRIMARY KEY,
  enabled    INTEGER NOT NULL DEFAULT 0,
  preset     TEXT NOT NULL DEFAULT 'flat',
  preamp     REAL NOT NULL DEFAULT 0,
  bands      TEXT NOT NULL DEFAULT '[0,0,0,0,0,0,0,0,0,0]',
  updated_at INTEGER NOT NULL DEFAULT 0
);

-- Curves the listener named and kept, shared by every device. The device keeps its own
-- playback_device_dsp row; this table only stores what a preset dropdown can offer.
CREATE TABLE IF NOT EXISTS dsp_user_presets (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  preamp     REAL NOT NULL DEFAULT 0,
  bands      TEXT NOT NULL DEFAULT '[]',
  mode       TEXT NOT NULL DEFAULT 'graphic',
  peq        TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS node_sleep_timer (
  node_id TEXT PRIMARY KEY,
  stop_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS node_devices (
  node_id TEXT NOT NULL,
  hw      TEXT NOT NULL,
  name    TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 0,
  enabled_set INTEGER NOT NULL DEFAULT 0,
  sort    INTEGER NOT NULL DEFAULT 0,
  volume  INTEGER NOT NULL DEFAULT 100,
  PRIMARY KEY (node_id, hw)
);

-- dlna_renderers: the UPnP renderers an operator approved, and where each one was last
-- reachable. A renderer is a node row (kind='dlna') plus one device row, but its identity is
-- a UDN, and a UDN is not a legal node id; this table is the map between the two. It also
-- holds the control URLs, which are the only way to reach a device that does not answer
-- searches from the port it advertised.
CREATE TABLE IF NOT EXISTS dlna_renderers (
  node_id     TEXT PRIMARY KEY,
  udn         TEXT NOT NULL UNIQUE,
  name        TEXT NOT NULL DEFAULT '',
  address     TEXT NOT NULL DEFAULT '',
  avt_url     TEXT NOT NULL DEFAULT '',
  rc_url      TEXT NOT NULL DEFAULT '',
  cm_url      TEXT NOT NULL DEFAULT '',
  approved_at INTEGER NOT NULL DEFAULT 0,
  last_seen   INTEGER NOT NULL DEFAULT 0
);

-- airplay_speakers: the AirPlay outputs discovery has seen, and what each one needs to be driven
-- again. An AirPlay speaker is not a node of its own: it is one more output of the machine running
-- the server, reached by a sidecar process rather than by ALSA, so its device row lives in
-- node_devices beside the sound cards with hw = the id the speaker advertised. That id is stable
-- across an address change, which is why it can be the primary key here while a renderer needs the
-- separate udn/node_id map above. The address, port and TXT records are the connection details a
-- restart has to restore without waiting for the next browse; cred_cipher names how the pairing
-- credential is stored, mirroring mounts.cred_cipher, and password is the AirPlay passcode a
-- secured receiver asks for — both sealed, both never sent back out. cred_kind says which sidecar
-- flag the credential belongs to ('auth' for an AirPlay 2 pairing blob, 'secret' for a legacy RAOP
-- one). The two are not interchangeable, so reading the kind back off the value length would just
-- produce a session that fails with an authentication error nobody can explain.
CREATE TABLE IF NOT EXISTS airplay_speakers (
  hw          TEXT PRIMARY KEY,
  name        TEXT NOT NULL DEFAULT '',
  address     TEXT NOT NULL DEFAULT '',
  port        INTEGER NOT NULL DEFAULT 0,
  host        TEXT NOT NULL DEFAULT '',
  model       TEXT NOT NULL DEFAULT '',
  airplay2    INTEGER NOT NULL DEFAULT 0,
  txt         TEXT NOT NULL DEFAULT '',
  raop        TEXT NOT NULL DEFAULT '',
  max_rate    INTEGER NOT NULL DEFAULT 0,
  added_at    INTEGER NOT NULL DEFAULT 0,
  last_seen   INTEGER NOT NULL DEFAULT 0,
  cred_cipher TEXT NOT NULL DEFAULT 'plain',
  cred_kind   TEXT NOT NULL DEFAULT '',
  credential  TEXT NOT NULL DEFAULT '',
  password    TEXT NOT NULL DEFAULT '',
  -- compat is the operator's RAOP compatibility-mode switch, and the only column here
  -- that is not a sighting: discovery writes everything above it and never this one, so
  -- a browse pass cannot flip an operator's choice back. It rewrites two sidecar flags
  -- on the legacy route (--encrypt, and --am as an AirPort-class sender), which is what
  -- makes libraop send the Apple-Challenge header some third-party receivers gate their
  -- ANNOUNCE acceptance on.
  compat      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS play_history (
  id         TEXT PRIMARY KEY,
  node_id    TEXT NOT NULL,
  track_id   TEXT NOT NULL,
  started_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_history_at ON play_history(started_at);

-- recent_pins is the shortlist tail of the history drill (P1-3): kind-keyed so
-- track pins land today (kind='track', key=track id) and album/artist pins can
-- join later without a new table. Pinned rows survive the soft history clear
-- (play_history keeps its rows anyway) and are re-frozen into the list order
-- every time GET /history runs.
CREATE TABLE IF NOT EXISTS recent_pins (
  kind      TEXT NOT NULL,
  key       TEXT NOT NULL,
  pinned_at INTEGER NOT NULL,
  PRIMARY KEY (kind, key)
);

CREATE TABLE IF NOT EXISTS listen_daily (
  history_id     TEXT NOT NULL REFERENCES play_history(id) ON DELETE CASCADE,
  day            INTEGER NOT NULL,
  listen_ms      INTEGER NOT NULL DEFAULT 0,
  last_played_at INTEGER NOT NULL,
  PRIMARY KEY (history_id, day)
);
CREATE INDEX IF NOT EXISTS idx_listen_day ON listen_daily(day);

CREATE TABLE IF NOT EXISTS playlists (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS playlist_items (
  playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
  position    INTEGER NOT NULL,
  track_id    TEXT NOT NULL,
  PRIMARY KEY (playlist_id, position)
);

-- Favorites retain metadata when catalog rows disappear; deliberately no tracks FK.
CREATE TABLE IF NOT EXISTS favorites (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  kind        TEXT NOT NULL CHECK (kind IN ('track','album')),
  track_id    TEXT NOT NULL DEFAULT '',
  title       TEXT NOT NULL DEFAULT '',
  artist      TEXT NOT NULL DEFAULT '',
  album       TEXT NOT NULL DEFAULT '',
  cover_hash  TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  codec       TEXT NOT NULL DEFAULT '',
  decodable   INTEGER NOT NULL DEFAULT 0,
  added_at    INTEGER NOT NULL,
  CHECK ((kind='track' AND track_id<>'') OR (kind='album' AND track_id=''))
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_favorites_track ON favorites(track_id) WHERE kind='track';
CREATE UNIQUE INDEX IF NOT EXISTS idx_favorites_album ON favorites(artist,album) WHERE kind='album';
CREATE INDEX IF NOT EXISTS idx_favorites_added ON favorites(kind,added_at DESC,id DESC);

CREATE TABLE IF NOT EXISTS apt_sources (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  url        TEXT NOT NULL,
  components TEXT NOT NULL DEFAULT 'main',
  key_url    TEXT NOT NULL DEFAULT '',
  distros    TEXT NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL
);

-- agent_tokens: revocable bearer credentials for the Streamable HTTP MCP
-- endpoint. Only the SHA-256 of the secret is stored; the plaintext is shown
-- once at creation. scope 'read' sees query tools, 'control' adds playback.
CREATE TABLE IF NOT EXISTS agent_tokens (
  id         TEXT PRIMARY KEY,
  hash       TEXT NOT NULL UNIQUE,
  label      TEXT NOT NULL DEFAULT '',
  scope      TEXT NOT NULL CHECK (scope IN ('read','control')),
  created_at INTEGER NOT NULL,
  last_used  INTEGER NOT NULL DEFAULT 0
);

-- Duplicate folders: the same recordings indexed from two places. One row per folder
-- taking part in a group, which is what makes a four-way mirror readable as one review
-- item instead of six pairwise notes. grp is a display ordinal reassigned on every
-- rebuild, so a member is addressed by (source_id, dir) — the same pair the exclusion
-- list is written with. status carries the operator's verdict forward through rebuilds:
-- 'excluded' means the folder is already on mounts.ignore_dirs, 'dismissed' means it was
-- reviewed and is deliberately kept, 'pending' means it still needs a decision.
-- Everything here is derived from tracks: library.RefreshDupDirs rebuilds the table after
-- a scan that moved rows and EnsureDupDirs fills it on the first boot after an upgrade, so
-- the library JSON backup leaves it out and an import recomputes it.
CREATE TABLE IF NOT EXISTS dup_dirs (
  source_id  TEXT NOT NULL REFERENCES mounts(id) ON DELETE CASCADE,
  dir        TEXT NOT NULL,
  grp        INTEGER NOT NULL DEFAULT 0,
  verdict    TEXT NOT NULL DEFAULT 'full',
  files      INTEGER NOT NULL DEFAULT 0,
  bytes      INTEGER NOT NULL DEFAULT 0,
  matched    INTEGER NOT NULL DEFAULT 0,
  overlap    INTEGER NOT NULL DEFAULT 0,
  keep_flag  INTEGER NOT NULL DEFAULT 0,
  status     TEXT NOT NULL DEFAULT 'pending',
  album      TEXT NOT NULL DEFAULT '',
  artist     TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (source_id, dir)
);

CREATE INDEX IF NOT EXISTS dup_dirs_group ON dup_dirs(grp, status);
`
