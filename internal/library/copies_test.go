package library

import (
	"context"
	"testing"
)

func TestCopySiblingPath(t *testing.T) {
	cases := []struct {
		rel  string
		want string
	}{
		// The shape the field reports use: a download stamp glued to the stem.
		{"Sebastian Sternal Trio/Paris/01 - Chun Fung Qiu Yu_20161128175653.dsf", "Sebastian Sternal Trio/Paris/01 - Chun Fung Qiu Yu.dsf"},
		{"01 Title_20161128175653.flac", "01 Title.flac"},
		{"a/b/c/深看/02 夜_19991231235959.wav", "a/b/c/深看/02 夜.wav"},
		// Underscores and digits elsewhere are not a stamp.
		{"Album/01 Title.flac", ""},
		{"Album/01_Title_2016.flac", ""},
		{"Album/01 Title_201611281756.flac", ""},    // 13 digits
		{"Album/01 Title_201611281756530.flac", ""}, // 15 digits
		{"Album/01 Title_2016112817565X.flac", ""},  // not all digits
		{"Album/_20161128175653.flac", ""},          // nothing left to match against
		{"Album/01 Title_20161128175653", ""},       // no extension to reattach, so no safe strip
		{"Album/_20161128175653", ""},
		// A stamp inside a directory name is not a stamped file.
		{"Music_20161128175653/01 Title.flac", ""},
		// A dot-file has no stem to strip.
		{"Album/.hidden_20161128175653", ""},
		// Punctuation and spaces before the stamp are just part of the name.
		{"A/01 Title (Live)_20161128175653.flac", "A/01 Title (Live).flac"},
	}
	for _, c := range cases {
		if got := copySiblingPath(c.rel); got != c.want {
			t.Errorf("copySiblingPath(%q) = %q, want %q", c.rel, got, c.want)
		}
	}
}

func TestCopyMarks(t *testing.T) {
	// Same source, same directory, same size, same title, name only a stamp apart.
	rows := []copyRow{
		{id: "keep", sourceID: "m1", relPath: "P/01 Paris.dsf", title: "Paris", size: 100},
		{id: "copy", sourceID: "m1", relPath: "P/01 Paris_20161128175653.dsf", title: "Paris", size: 100},
		// Different bytes: a re-rip, not a duplicate of the same file.
		{id: "t2", sourceID: "m1", relPath: "Q/02 Dawn.dsf", title: "Dawn", size: 200},
		{id: "no", sourceID: "m1", relPath: "Q/02 Dawn_20161128175653.dsf", title: "Dawn", size: 999},
		// Different title: the stamp alone is not enough evidence.
		{id: "t3", sourceID: "m1", relPath: "R/03 Live.flac", title: "Live", size: 300},
		{id: "yes", sourceID: "m1", relPath: "R/03 Live_20161128175653.flac", title: "Live (Take 2)", size: 300},
		// Stamped with no twin left in the catalog: it is the only copy, so it counts.
		{id: "alone", sourceID: "m1", relPath: "S/04 Solo.wav", title: "Solo", size: 400},
		{id: "orphan", sourceID: "m1", relPath: "S/05 Solo_20161128175653.wav", title: "Solo", size: 400},
		// The twin has to live in the same source, not merely share a path.
		{id: "other", sourceID: "m2", relPath: "P/01 Paris_20161128175653.dsf", title: "Paris", size: 100},
		// Two stamps over the same original: both are redundant.
		{id: "t9", sourceID: "m1", relPath: "T/09 One.aiff", title: "One", size: 500},
		{id: "c1", sourceID: "m1", relPath: "T/09 One_20161128175653.aiff", title: "One", size: 500},
		{id: "c2", sourceID: "m1", relPath: "T/09 One_20170101000000.aiff", title: "One", size: 500},
	}
	got := copyMarks(rows)
	want := map[string]string{"copy": "keep", "c1": "t9", "c2": "t9"}
	if len(got) != len(want) {
		t.Fatalf("marks = %+v, want %+v", got, want)
	}
	for id, twin := range want {
		if got[id] != twin {
			t.Errorf("marks[%s] = %q, want %q", id, got[id], twin)
		}
	}
	// The original never becomes the copy of its own copy.
	for _, id := range []string{"keep", "t2", "t3", "alone", "other", "no", "yes", "orphan", "t9"} {
		if _, marked := got[id]; marked {
			t.Errorf("%s must not be marked as a copy", id)
		}
	}
}

// seedCopyTrack writes a catalog row the way the marking pass reads it, size
// included, since byte length is part of the duplicate rule.
func seedCopyTrack(t *testing.T, s *Service, tr Track, size int64) {
	t.Helper()
	seedGroupedTrack(t, s, tr)
	if _, err := s.db.Exec(`UPDATE tracks SET size=? WHERE id=?`, size, tr.ID); err != nil {
		t.Fatal(err)
	}
}

func addCopySource(t *testing.T, s *Service, id, target string) {
	t.Helper()
	_, err := s.db.Exec(`INSERT INTO mounts(id,host,share,target,username,password,domain,version,writable,status,detail,created_at,mounted_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, "cloud", id, target, "", "", "", "v3", 0, StatusMounted, "", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
}

// TestCopyMarksExcludeFromCountsAndPage is the reported bug end to end: an album
// whose folder holds 12 files listed 24 tracks, because a stamped copy of every
// file was catalogued beside the original and the same release also sits on a
// second music source.
func TestCopyMarksExcludeFromCountsAndPage(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	nas := insertMounted(t, s, t.TempDir())
	addCopySource(t, s, "mnt-cloud", t.TempDir())
	album, artist := "Paris", "Sebastian Sternal Trio"
	seed := func(sourceID, id, name string, num, size int64, title string) {
		seedCopyTrack(t, s, Track{
			ID: id, SourceID: sourceID, Title: title, Artist: artist, Album: album,
			RelPath: "Sebastian Sternal Trio/Paris/" + name, Decodable: true,
			DurationMS: 1000, AddedAt: num, AlbumGroupArtist: artist, AlbumGroupKind: AlbumGroupSingle,
		}, size)
	}
	// Three originals plus their three stamped copies on the NAS.
	for i, name := range []string{"01.dsf", "02.dsf", "03.dsf"} {
		title := "Track " + name
		seed(nas.ID, "t"+string(rune('1'+i)), name, int64(i+1), 100, title)
		seed(nas.ID, "k"+string(rune('1'+i)), name[:2]+"_20161128175653"+name[2:], int64(i+1), 100, title)
	}
	// The same release indexed from the cloud source, with its own two tracks.
	seed("mnt-cloud", "u1", "01.dsf", 4, 100, "Track 01.dsf")
	seed("mnt-cloud", "u2", "04.dsf", 5, 120, "Track 04.dsf")

	changed, err := s.MarkTimestampedCopies(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if changed != 3 {
		t.Fatalf("marked rows = %d, want 3", changed)
	}
	if again, err := s.MarkTimestampedCopies(context.Background(), ""); err != nil || again != 0 {
		t.Fatalf("second pass must be idempotent, got %d (%v)", again, err)
	}
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	stats, err := s.LibraryStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Five catalogued recordings: three NAS tracks and two cloud tracks, never eight.
	if stats["tracks"] != 5 {
		t.Fatalf("library_stats tracks = %d, want 5 (%v)", stats["tracks"], stats)
	}
	if got := stats[SourceStatsKey(nas.ID)]; got != 3 {
		t.Fatalf("NAS source count = %d, want 3", got)
	}

	albums := mustBrowse(t, s, BrowseQuery{Category: "albums"})
	if len(albums.Items) != 1 {
		t.Fatalf("album cards = %+v", albums.Items)
	}
	card := albums.Items[0]
	if card.TrackCount != 5 || card.SourceCount != 2 {
		t.Fatalf("album card = %d tracks over %d sources, want 5 over 2", card.TrackCount, card.SourceCount)
	}
	if albums.TotalTracks != 5 {
		t.Fatalf("browse total_tracks = %d, want 5", albums.TotalTracks)
	}

	drill := mustBrowse(t, s, BrowseQuery{Category: "tracks", Artist: &artist, Album: &album, ArtistMode: "album"})
	if len(drill.Items) != 5 {
		t.Fatalf("album page rows = %d, want 5", len(drill.Items))
	}
	// The page says what it left out, so the operator does not have to diff it
	// against the folder by hand.
	if drill.HiddenCopies != 3 {
		t.Fatalf("hidden_copies = %d, want 3", drill.HiddenCopies)
	}

	withCopies := mustBrowse(t, s, BrowseQuery{Category: "tracks", Artist: &artist, Album: &album, ArtistMode: "album", IncludeCopies: true})
	if len(withCopies.Items) != 8 || withCopies.HiddenCopies != 0 {
		t.Fatalf("include_copies page = %d rows, hidden %d, want 8 rows and no hidden note", len(withCopies.Items), withCopies.HiddenCopies)
	}
	marked := map[string]bool{}
	for _, item := range withCopies.Items {
		if item.Track != nil && item.Track.DupOf != "" {
			marked[item.Track.ID] = true
		}
	}
	if len(marked) != 3 {
		t.Fatalf("rows carrying dup_of = %v, want the three stamped copies", marked)
	}

	// A play-all selection follows the same count rule as the album page.
	ids, err := s.SelectTracks(BrowseQuery{Category: "tracks", Artist: &artist, Album: &album, ArtistMode: "album"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 5 {
		t.Fatalf("selection = %d ids, want 5", len(ids))
	}

	// Deleting the original promotes its stamped survivor back into the counts.
	if _, err := s.db.Exec(`DELETE FROM tracks WHERE id='t1'`); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.MarkTimestampedCopies(context.Background(), nas.ID); err != nil || changed != 1 {
		t.Fatalf("clearing the mark after the original left = %d (%v), want 1", changed, err)
	}
	after := mustBrowse(t, s, BrowseQuery{Category: "tracks", Artist: &artist, Album: &album, ArtistMode: "album"})
	if len(after.Items) != 5 || after.HiddenCopies != 2 {
		t.Fatalf("after the original left: %d rows, hidden %d, want 5 rows and 2 hidden", len(after.Items), after.HiddenCopies)
	}
}

// TestBrowseFolderCountsHideCopies keeps the folder tree and the album wall on one
// number: the tile for a folder of 24 files says 12, like the album page does.
func TestBrowseFolderCountsHideCopies(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	seedCopyTrack(t, s, Track{ID: "p1", SourceID: m.ID, Title: "One", Artist: "A", Album: "X",
		RelPath: "X/Y/01 One.dsf", Decodable: true, AddedAt: 1, AlbumGroupArtist: "A", AlbumGroupKind: AlbumGroupSingle}, 10)
	seedCopyTrack(t, s, Track{ID: "p2", SourceID: m.ID, Title: "One", Artist: "A", Album: "X",
		RelPath: "X/Y/01 One_20161128175653.dsf", Decodable: true, AddedAt: 2, AlbumGroupArtist: "A", AlbumGroupKind: AlbumGroupSingle}, 10)
	if _, err := s.MarkTimestampedCopies(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	folder := func(include bool) BrowseItem {
		page := mustBrowse(t, s, BrowseQuery{Category: "folders", SourceID: m.ID, Directory: "X", IncludeCopies: include})
		if len(page.Items) != 1 || page.Items[0].Kind != "folder" {
			t.Fatalf("folder page = %+v, want one X/Y tile", page.Items)
		}
		return page.Items[0]
	}
	if tile := folder(false); tile.TrackCount != 1 {
		t.Fatalf("folder tile counts %d tracks, want 1", tile.TrackCount)
	}
	if tile := folder(true); tile.TrackCount != 2 {
		t.Fatalf("folder tile with copies counts %d tracks, want 2", tile.TrackCount)
	}
	// The listing itself only shows the survivor, and names the marked one when the
	// caller asks for copies.
	rows := mustBrowse(t, s, BrowseQuery{Category: "folders", SourceID: m.ID, Directory: "X/Y", IncludeCopies: true})
	if len(rows.Items) != 2 {
		t.Fatalf("leaf listing = %+v, want both files", rows.Items)
	}
	var copies int
	for _, item := range rows.Items {
		if item.Track != nil && item.Track.DupOf != "" {
			copies++
		}
	}
	if copies != 1 {
		t.Fatalf("leaf listing carries %d marked rows, want 1", copies)
	}
}
