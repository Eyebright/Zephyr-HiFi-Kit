package library

import (
	"context"
	"fmt"
	"testing"
)

func TestPreviewAndRegroupAlbums(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	// A library scanned before grouping existed: every card falls back to the
	// track's own artist, so one sampler occupies four cards.
	for i, artist := range []string{"Alpha", "Beta", "Gamma", "Delta"} {
		seedBrowseTrack(t, s, Track{
			ID: fmt.Sprintf("g%d", i+1), SourceID: m.ID, Title: fmt.Sprintf("Track %d", i+1),
			Artist: artist, Album: "国语经典101", RelPath: fmt.Sprintf("Sampler/国语经典101/0%d Track %d.wav", i+1, i+1),
			Decodable: true, DurationMS: 1000 * (i + 1), AddedAt: int64(i + 1),
		})
	}
	mustSaveFavorite(t, s, FavoriteRequest{Kind: "album", TrackID: "g1"})

	preview, err := s.PreviewAlbumRegroup()
	if err != nil {
		t.Fatal(err)
	}
	if preview.Updated != 4 || preview.AlbumsBefore != 4 || preview.AlbumsAfter != 1 || preview.FavoriteMigrated != 1 || preview.FavoriteMerged != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	var stored string
	if err := s.db.QueryRow(`SELECT album_group_artist FROM tracks WHERE id='g1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "" {
		t.Fatalf("preview wrote grouping: %q", stored)
	}

	result, err := s.RegroupAlbums(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Updated != 4 || result.Albums != 1 || result.FavoriteMigrated != 1 || result.FavoriteMerged != 0 {
		t.Fatalf("apply = %+v", result)
	}
	rows, err := s.db.Query(`SELECT album_group_artist,album_group_kind FROM tracks`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var artist, kind string
		if err := rows.Scan(&artist, &kind); err != nil {
			t.Fatal(err)
		}
		if artist != VariousArtists || kind != AlbumGroupVarious {
			t.Fatalf("stored group = %q/%q", artist, kind)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT artist FROM favorites WHERE kind='album'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != VariousArtists {
		t.Fatalf("favorite album card = %q", stored)
	}
	if err := s.db.QueryRow(`SELECT name FROM artist_index WHERE mode='album' AND name=?`, VariousArtists).Scan(&stored); err != nil {
		t.Fatalf("group artist missing from the artist index: %v", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM artist_index WHERE mode='album' AND name='Alpha'`); n != 0 {
		t.Fatalf("old card artist still indexed: %d", n)
	}
	if albums := mustBrowse(t, s, BrowseQuery{Category: "albums"}); albums.Total != 1 || albums.Items[0].Artist != VariousArtists || albums.Items[0].TrackCount != 4 {
		t.Fatalf("album view after regroup: %+v", albums)
	}
	again, err := s.PreviewAlbumRegroup()
	if err != nil {
		t.Fatal(err)
	}
	if again != (AlbumRegroupPreview{AlbumsBefore: 1, AlbumsAfter: 1}) {
		t.Fatalf("second preview = %+v", again)
	}
}

func countRows(t *testing.T, s *Service, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
