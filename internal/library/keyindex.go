package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"time"
)

// splitLibraryValues is the dedup rule behind library_values: the entity values
// a JSON expansion yields for the same raw metadata string.
func splitLibraryValues(s string) []string {
	values := []string{}
	seen := map[string]bool{}
	for _, v := range strings.Split(s, ";") {
		v = strings.TrimSpace(v)
		key := strings.ToLower(v)
		if v != "" && !seen[key] {
			seen[key] = true
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		values = append(values, "")
	}
	return values
}

// libraryValues is the Go twin of the library_values SQL function: the split
// and case-insensitive dedupe rules live here so the materialized genre_json /
// composer_json columns hold byte-identical JSON to what a UDF fallback would
// produce for the same row.
func libraryValues(s string) string {
	b, _ := json.Marshal(splitLibraryValues(s))
	return string(b)
}

// libraryDir is the Go twin of the library_dir SQL function.
func libraryDir(s string) string {
	d := path.Dir(s)
	if d == "." {
		return ""
	}
	return d
}

type trackKeyRow struct {
	id, title, artist, album, genre, composer, relPath, groupArtist, sourceID, dupOf, cover string
	size                                                                                    int64
}

// RebuildTrackKeys recomputes the materialized browse keys and the library
// counters after a scan commit, a text repair or a metadata apply. It runs off
// the request path; browse queries keep working (via UDF fallback) while it is
// behind.
func (s *Service) RebuildTrackKeys(ctx context.Context) error {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.rebuildTrackKeys(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Every cached browse/new-albums page was built against the snapshot this
	// rebuild just replaced, so one bump retires them all. The bump inside the
	// rebuild covers the in-transaction callers; this second one closes the window
	// where a reader sampled the generation before the commit landed.
	s.BumpLibraryGeneration()
	return nil
}

// BumpLibraryGeneration records that catalog content changed. Readers that cache a
// derived response key on LibraryGeneration, so they need no list of what changed.
// The new value is also mirrored into server_state by a single background
// persister, which is what lets the durable browse_cache survive a restart: a
// snapshot whose generation no longer matches is recomputed, and a server that
// comes back up resumes from the mirrored number instead of zero. The mirror is
// written off the caller's goroutine on purpose — several bump sites run while a
// transaction holds the single SQLite connection, and a synchronous write there
// would wait on the very connection its caller owns. A crash between the bump and
// the mirror leaves the durable number one step behind; the window is milliseconds
// and the only cost is one stale folder page until the next write moves the counter
// again.
func (s *Service) BumpLibraryGeneration() {
	s.libraryGen.Add(1)
	s.persistGenerationAsync()
	// Live directory windows join tracks by rel_path; any catalog write makes
	// those joins stale, and clearing a bounded map is cheap enough for this path.
	s.clearLiveCache()
}

// BumpStatsGeneration records that play-derived numbers changed: one more play on
// a track, and the badges and plays ordering every page aggregates move with it.
// Only the in-memory counter runs here. A play is not a catalog write, and taking
// the content path for it — clearing the live directory windows, retiring the
// durable folder snapshots, forcing the mirrored generation up the single SQLite
// connection — is what made the click after every play cold. Readers that cannot
// afford to lag (the console's 30-second response cache, so a history list shows
// its newest row) key on this counter; the caches a play may briefly serve stale
// refresh themselves in the background instead.
func (s *Service) BumpStatsGeneration() { s.statsGen.Add(1) }

// StatsGeneration is the invalidation token for play-derived numbers. Like the
// library generation it only moves forward.
func (s *Service) StatsGeneration() int64 { return s.statsGen.Load() }

// persistGenerationAsync wakes the generation persister without ever blocking the
// writer: a pending wake already means "flush whatever the counter says by then".
func (s *Service) persistGenerationAsync() {
	s.genPersistMu.Lock()
	if s.genWake == nil {
		s.genWake = make(chan struct{}, 1)
		go s.genPersistLoop(s.genWake)
	}
	wake := s.genWake
	s.genPersistMu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

// genPersistLoop is the single writer of the mirror row. The upsert re-reads the
// counter at write time, so out-of-order wakeups can never persist a stale value;
// a busy connection (a scan transaction in flight) is retried a bounded number of
// times, because the next bump will wake this loop again anyway.
func (s *Service) genPersistLoop(wake chan struct{}) {
	for range wake {
		for attempt := 0; attempt < 20; attempt++ {
			if err := s.writeLibraryGen(s.LibraryGeneration()); err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
}

// writeLibraryGen mirrors the in-memory counter into server_state.
func (s *Service) writeLibraryGen(n int64) error {
	_, err := s.db.Exec(`INSERT INTO server_state(key,value) VALUES('library_gen',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.FormatInt(n, 10))
	return err
}

// SyncLibraryGeneration writes the current counter to its durable mirror right now,
// bypassing the background persister. Shutdown paths and tests use it to close the
// milliseconds-wide window between a bump and its asynchronous flush.
func (s *Service) SyncLibraryGeneration() error {
	return s.writeLibraryGen(s.LibraryGeneration())
}

// LibraryGeneration is the invalidation token for cached library reads. It only
// ever moves forward, so a cached entry can never be mistaken for the post-write one.
func (s *Service) LibraryGeneration() int64 { return s.libraryGen.Load() }

func (s *Service) rebuildTrackKeys(ctx context.Context, tx *sql.Tx) error {
	// Read everything into memory before writing: the store is a single SQLite
	// connection, so an open rows iteration and interleaved statements would
	// wait on each other forever.
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.title,t.artist,t.album,t.genre,t.composer,t.rel_path,`+albumArtistSQL+
		`,t.source_id,t.size,t.dup_of,t.cover_hash FROM tracks t`)
	if err != nil {
		return err
	}
	var tracks []trackKeyRow
	for rows.Next() {
		var r trackKeyRow
		if err := rows.Scan(&r.id, &r.title, &r.artist, &r.album, &r.genre, &r.composer, &r.relPath, &r.groupArtist,
			&r.sourceID, &r.size, &r.dupOf, &r.cover); err != nil {
			rows.Close()
			return err
		}
		tracks = append(tracks, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	// The copy pass rides this read instead of doing its own: the rows are already
	// in memory, and refreshing the marks here means the counters written below —
	// and every browse total that reads them — are counted over catalog files only.
	copies := make([]copyRow, 0, len(tracks))
	for _, r := range tracks {
		copies = append(copies, copyRow{id: r.id, sourceID: r.sourceID, relPath: r.relPath, title: r.title, size: r.size, dupOf: r.dupOf})
	}
	marks := copyMarks(copies)
	if _, err := applyCopyMarks(ctx, tx, copies, marks); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM track_keys`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO track_keys(id,sort_title,initial_title,sort_album,initial_album,
		sort_artist,initial_artist,sort_group,initial_group,rel_dir,genre_json,genre_logical_json,composer_json)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	albums := map[string]bool{}
	artists := map[string]bool{}
	trackArtists := map[string]bool{}
	genres := map[string]bool{}
	composers := map[string]bool{}
	for _, r := range tracks {
		// A marked row keeps its materialized keys — the folder listing and the
		// album page's "show copies" expansion still sort and search it exactly like
		// any other file — but it feeds no entity counter, which is what stops the
		// album grid, the album page and the home counters from doubling 12 files
		// into 24 tracks.
		if marks[r.id] == "" {
			albums[r.groupArtist+"\x00"+r.album] = true
			artists[r.groupArtist] = true
			trackArtists[r.artist] = true
			for _, g := range logicalGenres(r.genre) {
				genres[g] = true
			}
			for _, c := range splitLibraryValues(r.composer) {
				composers[c] = true
			}
		}
		if _, err := stmt.ExecContext(ctx, r.id,
			pinyinKey(r.title), browseInitial(r.title),
			pinyinKey(r.album), browseInitial(r.album),
			pinyinKey(r.artist), browseInitial(r.artist),
			pinyinKey(r.groupArtist), browseInitial(r.groupArtist),
			libraryDir(r.relPath), libraryValues(r.genre), logicalGenreValues(r.genre), libraryValues(r.composer)); err != nil {
			return err
		}
	}
	if err := s.writeGenreHints(ctx, tx, tracks, marks); err != nil {
		return err
	}
	if err := s.writeCampaigns(ctx, tx, tracks); err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, kv := range []struct {
		key   string
		value int
	}{
		{"tracks", len(tracks) - len(marks)},
		{"albums", len(albums)},
		{"artists", len(artists)},
		{"track_artists", len(trackArtists)},
		{"genres", len(genres)},
		{"composers", len(composers)},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_stats(key,value,built_at) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value,built_at=excluded.built_at`, kv.key, kv.value, now); err != nil {
			return err
		}
	}
	if err := s.rebuildSourceCounts(ctx, tx, now); err != nil {
		return err
	}
	// Any caller that refreshes the materialized snapshot has changed what a cached
	// browse page shows, so the invalidation token moves with it — including the
	// metadata paths that rebuild inside their own transaction.
	s.BumpLibraryGeneration()
	return nil
}

// rebuildSourceCounts materializes "how many tracks does each music source hold"
// next to the library counters. The folders card shows one number per source, and
// asking browse for it walks every track row twice to emit a single line per
// source (measured 2.5s for 497 bytes); this is the same LEFT JOIN against the
// mounts table, so an indexed-but-empty source still answers 0 rather than being
// missing from the map.
func (s *Service) rebuildSourceCounts(ctx context.Context, tx *sql.Tx, now int64) error {
	type sourceCount struct {
		id    string
		count int
	}
	var counts []sourceCount
	// The join condition, not the WHERE, carries the copy filter: an
	// all-copies-yet-marked source must still answer 0 rather than disappear from
	// the map.
	rows, err := tx.QueryContext(ctx, `SELECT m.id,COUNT(t.id) FROM mounts m LEFT JOIN tracks t ON t.source_id=m.id AND t.dup_of='' GROUP BY m.id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var c sourceCount
		if err := rows.Scan(&c.id, &c.count); err != nil {
			rows.Close()
			return err
		}
		counts = append(counts, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	// A source removed since the last rebuild must not keep a stale row.
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_stats WHERE key LIKE 'source_tracks:%'`); err != nil {
		return err
	}
	for _, c := range counts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_stats(key,value,built_at) VALUES(?,?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value,built_at=excluded.built_at`,
			SourceStatsKey(c.id), c.count, now); err != nil {
			return err
		}
	}
	return nil
}

// SourceStatsKey is the library_stats row holding a source's indexed track count.
// The prefix is part of the wire contract: /library/stats returns the flat map and
// the folders card reads its sources back out of it.
func SourceStatsKey(sourceID string) string { return "source_tracks:" + sourceID }

// SeedSourceCount materializes the per-source row for a source that just entered the
// list. The folders card reads its rows out of the snapshot, so a source added since
// the last rebuild would otherwise show "—" instead of the "0 首已索引" that the live
// folders browse used to report; an archived source that comes back keeps whatever it
// still holds. The count is an indexed aggregate over one source, so paying it on an
// add is cheaper than the whole-library folders scan it replaces.
func (s *Service) SeedSourceCount(sourceID string) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE source_id=? AND dup_of=''`, sourceID).Scan(&n); err != nil {
		slog.Warn("count tracks for new source", "source", sourceID, "err", err)
		return
	}
	if _, err := s.db.Exec(`INSERT INTO library_stats(key,value,built_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,built_at=excluded.built_at`,
		SourceStatsKey(sourceID), n, time.Now().Unix()); err != nil {
		slog.Warn("materialize source track count", "source", sourceID, "err", err)
		return
	}
	s.BumpLibraryGeneration()
}

// EnsureTrackKeys rebuilds the materialized keys when the library moved while
// the server was down (upgrade, restore, interrupted rebuild). Cheap enough to
// run at startup, right beside EnsureArtistIndex.
func (s *Service) EnsureTrackKeys(ctx context.Context) error {
	var total, statRows int64
	// Counted the same way the 'tracks' stat is: a library that holds timestamped
	// copies must not look "moved while the server was down" on every single boot.
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracks WHERE dup_of=''`).Scan(&total); err != nil {
		return err
	}
	var stored int64
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM library_stats WHERE key='tracks'`).Scan(&stored)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM track_keys`).Scan(&statRows)
	if total == 0 && stored == 0 && statRows == 0 {
		return nil
	}
	if total == stored && total == statRows {
		return nil
	}
	return s.RebuildTrackKeys(ctx)
}

// bareBrowse reports a query whose entity set is the entire library: no
// filter narrows the grouping, so library_stats already holds the exact
// counts the live CTE would compute (equivalence is under construction —
// both sides group through the same logicalGenres/albumArtist rules).
func bareBrowse(q BrowseQuery) bool {
	if q.Q != "" || q.Artist != nil || q.Album != nil || q.Genre != nil || q.Composer != nil ||
		q.Year != nil || q.YearFrom != nil || q.YearTo != nil || q.Directory != "" ||
		q.Initial != "" || q.SourceID != "" {
		return false
	}
	switch q.Category {
	case "tracks", "albums", "artists", "genres", "composers":
		return true
	}
	return false
}

// statsTotals answers (entity count, track count) from the stats snapshot
// inside the caller's transaction — the store is a single connection, so a
// fresh handle here would wait forever behind the open tx. ok=false means a
// restored old database whose stats were never built; the caller then counts
// the live CTE exactly as before.
func statsTotals(tx *sql.Tx, q BrowseQuery) (total, tracks int, ok bool, err error) {
	key := map[string]string{"tracks": "tracks", "albums": "albums", "genres": "genres", "composers": "composers"}[q.Category]
	if q.Category == "artists" {
		key = "artists"
		if q.ArtistMode == "track" {
			key = "track_artists"
		}
	}
	var t, tr sql.NullInt64
	if err := tx.QueryRow(`SELECT (SELECT value FROM library_stats WHERE key=?),(SELECT value FROM library_stats WHERE key='tracks')`, key).Scan(&t, &tr); err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return 0, 0, false, nil // Pre-stats schema: count live instead.
		}
		return 0, 0, false, err
	}
	if !t.Valid || !tr.Valid {
		return 0, 0, false, nil
	}
	return int(t.Int64), int(tr.Int64), true, nil
}

// LibraryStats answers the home-page counters from the precomputed rows.
func (s *Service) LibraryStats(ctx context.Context) (map[string]int64, error) {
	out := map[string]int64{"tracks": 0, "albums": 0, "artists": 0, "genres": 0}
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM library_stats`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v int64
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// NewAlbum is one "newly added album" card for the home page: the fields the
// overview grid renders, aggregated per album group by pure SQL, newest first.
type NewAlbum struct {
	Artist         string `json:"artist"`
	Album          string `json:"album"`
	CoverHash      string `json:"cover_hash"`
	TrackCount     int    `json:"track_count"`
	DecodableCount int    `json:"decodable_count"`
	Year           int    `json:"year"`
	Genre          string `json:"genre"`
	AddedAt        int64  `json:"added_at"`
	Mtime          int64  `json:"mtime"`
}

type NewAlbumsPage struct {
	Items        []NewAlbum `json:"items"`
	UnknownAdded int        `json:"unknown_added"`
}

// NewAlbums returns the most recently added album groups. The unknown_added
// count reports groups no scan ever dated, so the grid note keeps telling the
// operator why the newest cards may sit still.
func (s *Service) NewAlbums(ctx context.Context, limit int) (NewAlbumsPage, error) {
	page := NewAlbumsPage{Items: []NewAlbum{}}
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+albumArtistSQL+` AS ga,t.album,
		COALESCE(MAX(NULLIF(t.cover_hash,'')),''),COUNT(*),
		COALESCE(SUM(CASE WHEN t.decodable=1 THEN 1 ELSE 0 END),0),
		COALESCE(MAX(t.year),0),COALESCE(MAX(NULLIF(t.genre,'')),''),
		COALESCE(MAX(t.added_at),0),COALESCE(MAX(t.mtime_ns),0)
		FROM tracks t WHERE t.dup_of='' GROUP BY ga,t.album
		ORDER BY COALESCE(MAX(t.added_at),0) DESC,COALESCE(MAX(t.mtime_ns),0) DESC,ga,t.album
		LIMIT ?`, limit)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var a NewAlbum
		if err := rows.Scan(&a.Artist, &a.Album, &a.CoverHash, &a.TrackCount, &a.DecodableCount, &a.Year, &a.Genre, &a.AddedAt, &a.Mtime); err != nil {
			return page, err
		}
		page.Items = append(page.Items, a)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if err := rows.Close(); err != nil {
		return page, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT 1 FROM tracks t GROUP BY `+albumArtistSQL+`,t.album
		HAVING COALESCE(MAX(t.added_at),0)=0)`).Scan(&page.UnknownAdded)
	if err != nil {
		return page, fmt.Errorf("count undated albums: %w", err)
	}
	return page, nil
}
