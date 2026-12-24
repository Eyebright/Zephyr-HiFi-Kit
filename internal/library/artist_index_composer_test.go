package library

import (
	"context"
	"testing"
)

func TestArtistIndexComposerMode(t *testing.T) {
	s, _ := browseFixture(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE tracks SET composer='Beethoven' WHERE id<>(SELECT MIN(id) FROM tracks);
		UPDATE tracks SET composer='' WHERE id=(SELECT MIN(id) FROM tracks)`); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildArtistIndex(ctx); err != nil {
		t.Fatal(err)
	}
	idx, err := s.ArtistIndex(ctx, "composer")
	if err != nil {
		t.Fatal(err)
	}
	if idx.Total != 1 || len(idx.Items) != 1 || idx.Items[0].Name != "Beethoven" {
		t.Fatalf("composer index=%+v", idx)
	}
	if idx.Items[0].Initial != "B" {
		t.Fatalf("initial=%q", idx.Items[0].Initial)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if idx.Items[0].TrackCount != total-1 {
		t.Fatalf("track_count=%d want %d", idx.Items[0].TrackCount, total-1)
	}
	// The empty composer tag must not become a tile.
	for _, item := range idx.Items {
		if item.Name == "" {
			t.Fatal("unnamed composer indexed")
		}
	}
	// An index built before the composer mode existed must be refreshed by
	// EnsureArtistIndex, so upgrading servers fill the 作曲家 tab on boot.
	if _, err := s.db.Exec(`DELETE FROM artist_index_meta WHERE mode='composer'`); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureArtistIndex(ctx); err != nil {
		t.Fatal(err)
	}
	var modes int
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT mode) FROM artist_index_meta`).Scan(&modes); err != nil {
		t.Fatal(err)
	}
	if modes != 3 {
		t.Fatalf("modes=%d want 3", modes)
	}
}
