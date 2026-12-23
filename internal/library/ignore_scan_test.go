package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// ignore_scan_test.go — what a directory exclusion list does to an index. The setting
// exists for a source pointed at a folder that holds more than music, so the tests here
// hold the line between "not indexed" and "not there": rows leave, files stay, and the
// references and identifiers that were built on those rows survive to be reused.

func buildIgnoreTree(t *testing.T, root string, rels ...string) map[string]string {
	t.Helper()
	built := map[string]string{}
	for _, rel := range rels {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		buildWAV(t, p)
		built[rel] = p
	}
	return built
}

func trackIDsByRel(t *testing.T, s *Service, sourceID string) map[string]string {
	t.Helper()
	tracks, err := s.ListTracks(sourceID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, tr := range tracks {
		out[tr.RelPath] = tr.ID
	}
	return out
}

func TestScanIgnoreDirsPrunesRowsAndLeavesFiles(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, "/mnt/zephyr")
	target := t.TempDir()
	m := insertMounted(t, s, target)
	files := buildIgnoreTree(t, target,
		"Artist/Album/01 One.wav",
		"Artist/Album/02 Two.wav",
		"Sample/preview A.wav",
		"Sample/deep/preview B.wav",
		"母带4 740G/24bit母带精品2/Stockfisch/01.wav",
		"母带4 740G/24bit母带精品2/别的专辑/01.wav",
	)
	res, err := s.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if res.Count != 6 || res.Added != 6 || res.Removed != 0 || res.Ignored != 0 {
		t.Fatalf("first scan result: %+v", res)
	}

	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs=? WHERE id=?`, "Sample\n母带4 740G/24bit母带精品2/Stockfisch", m.ID); err != nil {
		t.Fatal(err)
	}
	res, err = s.ScanChanges(context.Background(), m.ID, false)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	// Three files sit under an excluded directory: one at the name entry's root, one two
	// levels below it, one at the exact-path entry. Counted walk stays at the four that are
	// still indexed, so an excluded folder is never even reported as seen.
	if res.Count != 3 || res.Ignored != 3 || res.Removed != 0 || res.Unchanged != 3 {
		t.Fatalf("ignore scan result: %+v", res)
	}
	left := trackIDsByRel(t, s, m.ID)
	if len(left) != 3 {
		t.Fatalf("index still holds %d rows: %v", len(left), left)
	}
	for _, rel := range []string{"Sample/preview A.wav", "Sample/deep/preview B.wav", "母带4 740G/24bit母带精品2/Stockfisch/01.wav"} {
		if _, indexed := left[rel]; indexed {
			t.Errorf("%s is on the exclusion list and still indexed", rel)
		}
		if _, err := os.Stat(files[rel]); err != nil {
			t.Errorf("excluding %s touched the file on disk: %v", rel, err)
		}
	}
	for _, rel := range []string{"Artist/Album/01 One.wav", "母带4 740G/24bit母带精品2/别的专辑/01.wav"} {
		if _, indexed := left[rel]; !indexed {
			t.Errorf("%s is not on the exclusion list and lost its row", rel)
		}
	}
	// A scan_result of an excluded folder is not a deletion, and the numbers say so
	// separately: a doubled count is what the album page complained about before.
	stored, err := s.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ScanResult.Ignored != 3 || stored.ScanResult.Removed != 0 {
		t.Fatalf("stored scan_result: %+v", stored.ScanResult)
	}
}

// TestScanIgnoreDirsKeepsReferencesAndTrackIDs is the 口径 the setting is judged by: the
// prune is the same statement that drops a file which left the disk, so favourites and
// play history keep their rows and metadata, and because track_identities outlives the
// tracks row, emptying the list brings the very same track ids back.
func TestScanIgnoreDirsKeepsReferencesAndTrackIDs(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, "/mnt/zephyr")
	target := t.TempDir()
	m := insertMounted(t, s, target)
	buildIgnoreTree(t, target, "Artist/Album/01 One.wav", "Sample/preview A.wav")
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	before := trackIDsByRel(t, s, m.ID)
	ignoredID, keptID := before["Sample/preview A.wav"], before["Artist/Album/01 One.wav"]
	if ignoredID == "" || keptID == "" {
		t.Fatalf("setup: %+v", before)
	}
	if err := s.SaveFavorite(FavoriteRequest{Kind: "track", TrackID: ignoredID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at,title,artist,album,genre,cover_hash,measured)
		VALUES('ph1','n1',?,1,'preview A','Artist','Album','','',0)`, ignoredID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO playlists(id,name,created_at,updated_at) VALUES('p1','夜晚',1,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO playlist_items(playlist_id,position,track_id) VALUES('p1',0,?)`, ignoredID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs='Sample' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	after := trackIDsByRel(t, s, m.ID)
	if _, gone := after["Sample/preview A.wav"]; gone {
		t.Fatal("the excluded row is still indexed")
	}
	if after["Artist/Album/01 One.wav"] != keptID {
		t.Fatal("a row outside the list changed identity")
	}
	for _, q := range []struct {
		name, sql string
	}{
		{"favorites", `SELECT COUNT(*) FROM favorites WHERE track_id=?`},
		{"play_history", `SELECT COUNT(*) FROM play_history WHERE track_id=?`},
		{"playlist_items", `SELECT COUNT(*) FROM playlist_items WHERE track_id=?`},
		{"track_identities", `SELECT COUNT(*) FROM track_identities WHERE id=?`},
	} {
		var n int
		if err := s.db.QueryRow(q.sql, ignoredID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Errorf("%s kept %d rows for the excluded track, want 1", q.name, n)
		}
	}
	var snapTitle, snapArtist string
	if err := s.db.QueryRow(`SELECT title,artist FROM favorites WHERE track_id=?`, ignoredID).Scan(&snapTitle, &snapArtist); err != nil {
		t.Fatal(err)
	}
	if snapTitle != "preview A" {
		t.Fatalf("the favourite kept no usable title: %q", snapTitle)
	}
	// A favourite whose row is gone is not dropped and not playable: ListFavorites keeps the
	// row, answers it from the snapshot it stored, and marks it missing. That is the whole
	// 口径 of the exclusion list — the same verdict a file that left the disk already gets.
	favs, err := s.ListFavorites(FavoriteQuery{Kind: "track"})
	if err != nil {
		t.Fatal(err)
	}
	var gone *Favorite
	for i := range favs.Items {
		if favs.Items[i].TrackID == ignoredID {
			gone = &favs.Items[i]
		}
	}
	if gone == nil {
		t.Fatal("the favourite disappeared with the index row")
	}
	if !gone.Missing || gone.Decodable || gone.TrackCount != 0 {
		t.Errorf("the unindexed favourite is not marked missing: %+v", *gone)
	}
	if gone.Title != snapTitle || gone.Artist != snapArtist {
		t.Errorf("the unindexed favourite lost its snapshot: %+v, want %q/%q", *gone, snapTitle, snapArtist)
	}
	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs='' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	restored := trackIDsByRel(t, s, m.ID)
	if restored["Sample/preview A.wav"] != ignoredID {
		t.Fatalf("un-ignoring minted a new id: %q, want %q", restored["Sample/preview A.wav"], ignoredID)
	}
	again, err := s.ListFavorites(FavoriteQuery{Kind: "track"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range again.Items {
		if f.TrackID == ignoredID && !f.Missing && f.TrackCount == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("the favourite did not become playable again with the row: %+v", again.Items)
	}
}

// TestScanIgnoreDirsFullScanAndNameMatching covers the two things the first test cannot:
// a full scan applies the same rule as an incremental one, and an entry matches whole
// directory names case-insensitively rather than prefix-matching the letters it shares
// with an unrelated folder.
func TestScanIgnoreDirsFullScanAndNameMatching(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, "/mnt/zephyr")
	target := t.TempDir()
	m := insertMounted(t, s, target)
	buildIgnoreTree(t, target, "Artist/Albums/01 One.wav", "Samples/preview A.wav", "artist/sample/preview B.wav")
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := len(trackIDsByRel(t, s, m.ID)); got != 3 {
		t.Fatalf("full scan indexed %d rows, want 3", got)
	}
	// A name matches a directory, not a file with a similar name, and not a deeper path
	// that merely starts with the same letters.
	if _, err := s.db.Exec(`UPDATE mounts SET ignore_dirs='sample' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	res, err := s.ScanChanges(context.Background(), m.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Ignored != 1 || res.Count != 2 {
		t.Fatalf("full scan with an exclusion: %+v", res)
	}
	left := trackIDsByRel(t, s, m.ID)
	if _, kept := left["artist/sample/preview B.wav"]; kept {
		t.Error("the case-insensitive name entry did not match its directory")
	}
	if _, kept := left["Samples/preview A.wav"]; !kept {
		t.Error("Samples is not sample: a name entry must match whole directory names")
	}
	if _, kept := left["Artist/Albums/01 One.wav"]; !kept {
		t.Error("an unrelated row was dropped")
	}
}

func TestAddMountNormalizesIgnoreDirs(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, "/mnt/zephyr")
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "Sample"), 0o755); err != nil {
		t.Fatal(err)
	}
	list := " Sample \r\nSample\r\n音乐/Samples\r\n\r\n"
	m, err := s.AddMount(AddMountRequest{Kind: "local", Path: target, IgnoreDirs: strRef(list)})
	if err != nil {
		t.Fatalf("AddMount: %v", err)
	}
	if m.IgnoreDirs != "Sample\n音乐/Samples" {
		t.Errorf("stored list = %q", m.IgnoreDirs)
	}
	// An omitted field keeps the stored list; an explicitly empty one clears it. The two
	// are distinct because clearing the list is itself the change the page sends.
	kept, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", Path: target})
	if err != nil {
		t.Fatalf("UpdateMount without the field: %v", err)
	}
	if kept.IgnoreDirs != "Sample\n音乐/Samples" {
		t.Errorf("an omitted ignore_dirs reset the list to %q", kept.IgnoreDirs)
	}
	cleared, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", Path: target, IgnoreDirs: strRef("")})
	if err != nil {
		t.Fatalf("UpdateMount clearing the list: %v", err)
	}
	if cleared.IgnoreDirs != "" {
		t.Errorf("ignore_dirs = %q, want empty", cleared.IgnoreDirs)
	}
	for _, bad := range []string{"../Secret", "/abs", "C:/Music", "."} {
		if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", Path: target, IgnoreDirs: strRef(bad)}); err == nil {
			t.Errorf("ignore_dirs %q was accepted", bad)
		}
	}
	// A refused write leaves what the source indexes untouched.
	if back, err := s.GetMount(m.ID); err != nil || back.IgnoreDirs != "" {
		t.Errorf("mount after refusals: %+v %v", back, err)
	}
}
