package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
)

// keyFixture seeds a deliberately messy catalog: Chinese names (pinyin sort),
// multi-value genres with case duplicates, empty album/artist values, nested
// directories and one undated album.
func keyFixture(t *testing.T) (*Service, string) {
	t.Helper()
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	seedGroupedTrack(t, s, Track{ID: "k1", SourceID: m.ID, Title: "奇迹", Artist: "周杰伦", Album: "范特西", Genre: "流行; Pop;pop", Composer: "周杰伦", Year: 2001, RelPath: "Jay Chou/Fantasy/01.wav", CoverHash: "c1", DurationMS: 3000, AddedAt: 50, MtimeNS: 500, Decodable: true, AlbumGroupArtist: "周杰伦", AlbumGroupKind: AlbumGroupSingle})
	seedGroupedTrack(t, s, Track{ID: "k2", SourceID: m.ID, Title: "Simple Love", Artist: "周杰伦", Album: "范特西", Genre: "Pop", Composer: "方文山", Year: 2001, RelPath: "Jay Chou/Fantasy/02.wav", CoverHash: "", DurationMS: 2500, AddedAt: 50, MtimeNS: 700, Decodable: false, AlbumGroupArtist: "周杰伦", AlbumGroupKind: AlbumGroupSingle})
	seedGroupedTrack(t, s, Track{ID: "k3", SourceID: m.ID, Title: "Alice", Artist: "Adele", Album: "21", Genre: "", Year: 2011, RelPath: "Adele/21/01.wav", DurationMS: 4000, AddedAt: 90, MtimeNS: 900, Decodable: true, AlbumGroupArtist: "Adele", AlbumGroupKind: AlbumGroupSingle})
	// Undated album: no scan ever stamped added_at.
	seedGroupedTrack(t, s, Track{ID: "k4", SourceID: m.ID, Title: "Ghost", Artist: "", Album: "", RelPath: "unsorted.wav", DurationMS: 1000, MtimeNS: 100, Decodable: true})
	if _, err := s.db.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES('p1','local','k1',1)`); err != nil {
		t.Fatal(err)
	}
	return s, m.ID
}

func TestGoHelpersMatchRegisteredUDFs(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	var db = s.db
	// The genre list carries the dirt the normalizer exists for, so the UDF twin is
	// pinned on those shapes too, not just on the plain ones.
	for _, raw := range []string{"", "Rock", "流行; Pop;pop", "  ;  ", "A;;b;A", "Unclassified",
		"Soul / Funk / R&B", "EMI  ∕ Pop Music", "QQ:909780808", "Classical_192k", "¯\\_(ツ)_/¯"} {
		var gotValues, gotDir, gotGenre, wantValues, wantDir, wantGenre string
		if err := db.QueryRow(`SELECT library_values(?), library_dir(?), library_genre_values(?)`, raw, "Album/Track.wav", raw).Scan(&gotValues, &gotDir, &gotGenre); err != nil {
			t.Fatal(err)
		}
		wantValues, wantDir = libraryValues(raw), libraryDir("Album/Track.wav")
		wantGenre = logicalGenreValues(raw)
		if gotValues != wantValues {
			t.Fatalf("library_values(%q): UDF %s != Go %s", raw, gotValues, wantValues)
		}
		if gotGenre != wantGenre {
			t.Fatalf("library_genre_values(%q): UDF %s != Go %s", raw, gotGenre, wantGenre)
		}
		if gotDir != wantDir {
			t.Fatalf("library_dir mismatch: %s != %s", gotDir, wantDir)
		}
	}
	if libraryDir("flat.wav") != "" {
		t.Fatal("flat file directory must be empty")
	}
}

// TestBrowseIdenticalWithAndWithoutKeys is the materialization equivalence gate:
// every browse shape must return byte-identical pages before the rebuild (pure
// UDF path) and after it (materialized columns).
func TestBrowseIdenticalWithAndWithoutKeys(t *testing.T) {
	s, sourceID := keyFixture(t)
	pop := "Pop"
	unknown := ""
	composer := "方文山"
	queries := []BrowseQuery{
		{Category: "tracks", PageSize: 10},
		{Category: "tracks", Sort: "name"},
		{Category: "tracks", Sort: "artist"},
		{Category: "tracks", Sort: "added", Direction: "desc"},
		{Category: "tracks", Sort: "duration", Direction: "desc"},
		{Category: "tracks", Sort: "year"},
		{Category: "tracks", Sort: "plays"},
		{Category: "tracks", Sort: "random", Seed: "abc"},
		{Category: "tracks", Initial: "J"},
		{Category: "tracks", Initial: "#"},
		{Category: "tracks", Q: "爱"},
		{Category: "tracks", Q: "alice", Field: "all"},
		{Category: "albums"},
		{Category: "albums", Sort: "name"},
		{Category: "albums", Sort: "artist"},
		{Category: "albums", Initial: "F"},
		{Category: "albums", Artist: &unknown},
		{Category: "albums", Genre: &pop},
		{Category: "artists"},
		{Category: "artists", ArtistMode: "track"},
		{Category: "artists", Initial: "A"},
		{Category: "genres", Sort: "name"},
		{Category: "genres", Initial: "P"},
		{Category: "composers"},
		{Category: "composers", Composer: &composer},
		{Category: "years", Sort: "name"},
		{Category: "folders", SourceID: sourceID},
		{Category: "folders", SourceID: sourceID, Directory: "Jay Chou"},
		{Category: "folders", SourceID: sourceID, Directory: "Jay Chou", Recursive: true},
		{Category: "folders"},
	}
	before := make([]string, len(queries))
	for i, q := range queries {
		page := mustBrowse(t, s, q)
		b, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		before[i] = string(b)
	}
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, q := range queries {
		page := mustBrowse(t, s, q)
		b, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != before[i] {
			t.Fatalf("browse %+v changed with materialized keys:\nbefore %s\nafter  %s", q, before[i], string(b))
		}
	}
	// Selection ordering must match too (album push path).
	for _, q := range []BrowseQuery{{Category: "albums", Artist: strPtr("周杰伦")}, {Category: "tracks", Sort: "name"}, {Category: "tracks", Sort: "added"}} {
		idsA, err := s.SelectTracks(q)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`DELETE FROM track_keys`); err != nil {
			t.Fatal(err)
		}
		idsB, err := s.SelectTracks(q)
		if err != nil {
			t.Fatal(err)
		}
		bs, _ := json.Marshal(idsA)
		as, _ := json.Marshal(idsB)
		if string(as) != string(bs) {
			t.Fatalf("select %+v changed: %s != %s", q, as, bs)
		}
		if err := s.RebuildTrackKeys(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestTrackKeysStatsAndEnsure(t *testing.T) {
	s, mID := keyFixture(t)
	// Stale before any rebuild: Ensure must detect and fill.
	if err := s.EnsureTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	stats, err := s.LibraryStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 2 genres, not 3: "流行" folds into Pop and "pop" was already a case duplicate,
	// so the fixture's three raw spellings are one facet. The browse-total check
	// below is what proves the counter and the facet page still agree after the merge.
	if stats["tracks"] != 4 || stats["albums"] != 3 || stats["artists"] != 3 || stats["genres"] != 2 {
		t.Fatalf("stats: %+v", stats)
	}
	// Counts must equal what the unfiltered browse totals report.
	for category, key := range map[string]string{"tracks": "tracks", "albums": "albums", "artists": "artists", "genres": "genres"} {
		page := mustBrowse(t, s, BrowseQuery{Category: category, PageSize: 1})
		if int64(page.Total) != stats[key] {
			t.Fatalf("%s total %d != stats %d", category, page.Total, stats[key])
		}
	}
	var builtAt int64
	if err := s.db.QueryRow(`SELECT built_at FROM library_stats WHERE key='tracks'`).Scan(&builtAt); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	var again int64
	if err := s.db.QueryRow(`SELECT built_at FROM library_stats WHERE key='tracks'`).Scan(&again); err != nil {
		t.Fatal(err)
	}
	if again != builtAt {
		t.Fatal("EnsureTrackKeys rebuilt an up-to-date index")
	}
	// A row that bypasses the scan hooks goes stale; Ensure catches it.
	seedGroupedTrack(t, s, Track{ID: "k5", SourceID: mID, Title: "New", RelPath: "new.wav"})
	if err := s.EnsureTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM track_keys WHERE id='k5'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("late row was not materialized")
	}
}

// TestSourceTrackCounts pins the per-source rows the folders card reads instead of
// a whole-library browse: they must match what the live folders page reports per
// source, cover a source with no tracks as 0 rather than as a missing key, and drop
// the row when the source itself is gone.
func TestSourceTrackCounts(t *testing.T) {
	s, mID := keyFixture(t)
	// A second source that was never scanned must report 0 rather than be absent.
	const emptyID = "mnt-empty"
	if _, err := s.db.Exec(`INSERT INTO mounts
		(id,host,share,target,username,password,domain,version,writable,status,detail,created_at,mounted_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		emptyID, "nas", "empty", t.TempDir(), "", "", "", 0, 0, StatusMounted, "", 2, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	stats, err := s.LibraryStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats[SourceStatsKey(mID)] != 4 {
		t.Fatalf("source count %d != 4 seeded tracks", stats[SourceStatsKey(mID)])
	}
	if stats[SourceStatsKey(emptyID)] != 0 {
		t.Fatalf("empty source count %d != 0", stats[SourceStatsKey(emptyID)])
	}
	// The materialized number is the folders page's number, not a near miss.
	page := mustBrowse(t, s, BrowseQuery{Category: "folders", PageSize: 50})
	for _, item := range page.Items {
		if item.Kind != "source" {
			continue
		}
		if int64(item.TrackCount) != stats[SourceStatsKey(item.Value)] {
			t.Fatalf("source %s browse %d != stats %d", item.Value, item.TrackCount, stats[SourceStatsKey(item.Value)])
		}
	}
	// A removed source must not keep reporting a count.
	if _, err := s.db.Exec(`DELETE FROM mounts WHERE id=?`, emptyID); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	stats, err = s.LibraryStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := stats[SourceStatsKey(emptyID)]; ok {
		t.Fatal("stale source count survived the rebuild")
	}
}

// TestLibraryGenerationInvalidatesOnWrites checks the token the console's response
// cache keys on moves for every write that changes what a cached page shows.
func TestLibraryGenerationInvalidatesOnWrites(t *testing.T) {
	s, _ := keyFixture(t)
	before := s.LibraryGeneration()
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.LibraryGeneration() == before {
		t.Fatal("rebuild did not bump the library generation")
	}
	before = s.LibraryGeneration()
	track := "k1"
	if err := s.SaveFavorite(FavoriteRequest{Kind: "track", TrackID: track}); err != nil {
		t.Fatal(err)
	}
	if s.LibraryGeneration() == before {
		t.Fatal("favorite did not bump the library generation")
	}
	before = s.LibraryGeneration()
	if err := s.DeleteFavorite(FavoriteRequest{Kind: "track", TrackID: track}); err != nil {
		t.Fatal(err)
	}
	if s.LibraryGeneration() == before {
		t.Fatal("unfavorite did not bump the library generation")
	}
	before = s.LibraryGeneration()
	if err := s.DeleteFavorite(FavoriteRequest{Kind: "track", TrackID: "never-favorited"}); err != nil {
		t.Fatal(err)
	}
	if s.LibraryGeneration() != before {
		t.Fatal("a delete that removed nothing bumped the generation")
	}
	before = s.LibraryGeneration()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// The metadata paths rebuild inside their own transaction, so the bump cannot
	// live only in the exported RebuildTrackKeys.
	if err := s.rebuildTrackKeys(context.Background(), tx); err != nil {
		t.Fatal(err)
	}
	if s.LibraryGeneration() == before {
		t.Fatal("in-transaction rebuild did not bump the library generation")
	}
}

// TestBrowseStatsShortcut pins the count fast path: whole-library browse
// totals come from library_stats and must equal the live CTE totals that the
// same query computes when the snapshot is missing. Filtered queries never
// consult the snapshot, so a poisoned row must not leak into their totals.
func TestBrowseStatsShortcut(t *testing.T) {
	s, _ := keyFixture(t)
	if err := s.EnsureTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	bare := []BrowseQuery{
		{Category: "tracks"}, {Category: "albums"}, {Category: "artists"},
		{Category: "artists", ArtistMode: "track"}, {Category: "genres"}, {Category: "composers"},
	}
	shortcut := map[string]int{}
	for _, q := range bare {
		page := mustBrowse(t, s, q)
		shortcut[q.Category+q.ArtistMode] = page.Total
		if page.TotalTracks != 4 {
			t.Fatalf("%s total_tracks %d != 4", q.Category, page.TotalTracks)
		}
	}
	// Poison the snapshot: bare totals must follow it (proof the shortcut ran)
	// while any filtered query must keep counting live.
	if _, err := s.db.Exec(`UPDATE library_stats SET value=999999`); err != nil {
		t.Fatal(err)
	}
	if page := mustBrowse(t, s, BrowseQuery{Category: "albums"}); page.Total != 999999 {
		t.Fatal("bare browse did not use the stats snapshot")
	}
	for _, q := range []BrowseQuery{
		{Category: "albums", Initial: "#"}, {Category: "tracks", Q: "Ghost"},
		{Category: "albums", Artist: strPtr("Adele")}, {Category: "genres", Genre: strPtr("Pop")},
	} {
		page := mustBrowse(t, s, q)
		if page.Total == 999999 || page.Total <= 0 || page.Total > 4 {
			t.Fatalf("%+v filtered total %d leaked from stats", q, page.Total)
		}
	}
	// Remove the snapshot entirely (restored old database): totals fall back
	// to exactly what the shortcut reported while stats were healthy.
	if _, err := s.db.Exec(`DELETE FROM library_stats`); err != nil {
		t.Fatal(err)
	}
	for _, q := range bare {
		page := mustBrowse(t, s, q)
		if page.Total != shortcut[q.Category+q.ArtistMode] {
			t.Fatalf("%s/%s fallback total %d != shortcut %d", q.Category, q.ArtistMode, page.Total, shortcut[q.Category+q.ArtistMode])
		}
	}
}

func TestTrackKeysCascadeOnTrackDelete(t *testing.T) {
	s, _ := keyFixture(t)
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM tracks WHERE id='k1'`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM track_keys WHERE id='k1'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("track_keys row survived the track delete")
	}
}

func TestNewAlbumsOrderAndFields(t *testing.T) {
	s, _ := keyFixture(t)
	page, err := s.NewAlbums(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("items: %+v", page.Items)
	}
	// Adele/21 was added last (90), then 周杰伦/范特西 (50), then the undated group.
	if page.Items[0].Album != "21" || page.Items[1].Album != "范特西" {
		t.Fatalf("order: %+v", page.Items)
	}
	fantasy := page.Items[1]
	// The genre aggregate mirrors browse entities: MAX(NULLIF(genre,'')).
	if fantasy.Artist != "周杰伦" || fantasy.TrackCount != 2 || fantasy.DecodableCount != 1 ||
		fantasy.Year != 2001 || fantasy.Genre != "流行; Pop;pop" || fantasy.CoverHash != "c1" || fantasy.AddedAt != 50 {
		t.Fatalf("fantasy card: %+v", fantasy)
	}
	if page.Items[2].AddedAt != 0 {
		t.Fatalf("undated album leaked into dated tail: %+v", page.Items[2])
	}
	if page.UnknownAdded != 1 {
		t.Fatalf("unknown_added: %d", page.UnknownAdded)
	}
	limited, err := s.NewAlbums(context.Background(), 1)
	if err != nil || len(limited.Items) != 1 || limited.Items[0].Album != "21" {
		t.Fatalf("limit: %+v %v", limited, err)
	}
}

// Regression: keys that exist but were built before a metadata edit must not
// outvote the stored row silently forever — the apply paths rebuild in the same
// transaction. Assert the album-mode group column follows a regroup apply here
// via the text repair rebuild ordering instead (cheap proxy: RebuildTrackKeys
// after an UPDATE refreshes sort_group).
func TestRebuildAfterMetadataEdit(t *testing.T) {
	s, _ := keyFixture(t)
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE tracks SET title='Zebra' WHERE id='k3'`); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRow(`SELECT sort_title FROM track_keys WHERE id='k3'`).Scan(&stored); err != nil && err != sql.ErrNoRows {
		t.Fatal(err)
	}
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT sort_title FROM track_keys WHERE id='k3'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != pinyinKey("Zebra") {
		t.Fatalf("sort_title after edit: %q", stored)
	}
	page := mustBrowse(t, s, BrowseQuery{Category: "tracks", Sort: "name"})
	var names []string
	for _, it := range page.Items {
		names = append(names, it.Name)
	}
	// Pinyin order after the edit: Ghost(g) < 奇迹(qiji) <
	// Simple Love(s) < Zebra(z).
	if len(names) != 4 || names[0] != "Ghost" || names[1] != "奇迹" || names[3] != "Zebra" {
		t.Fatalf("track order after edit: %v", names)
	}
}
