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
	if modes != 4 {
		t.Fatalf("modes=%d want 4", modes)
	}
}

func TestArtistIndexGenreMode(t *testing.T) {
	s, m := browseFixture(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`UPDATE tracks SET genre=''`); err != nil {
		t.Fatal(err)
	}
	// One track carries two genres; another carries a padded single value; a
	// third has no genre at all.
	favoriteExec(t, s, `INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,genre,duration_ms,codec,decodable,scanned_at)
		VALUES('g1',?,?, 'g1.flac','G1','A','Al1','摇滚;民谣',60000,'flac',1,1),
		('g2',?,?, 'g2.flac','G2','A','Al2',' 古典 ',60000,'flac',1,1),
		('g3',?,?, 'g3.flac','G3','A','Al3','',60000,'flac',1,1)`, m, "/test/g1.flac", m, "/test/g2.flac", m, "/test/g3.flac")
	if err := s.RebuildArtistIndex(ctx); err != nil {
		t.Fatal(err)
	}
	idx, err := s.ArtistIndex(ctx, "genre")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]ArtistIndexEntry{}
	for _, item := range idx.Items {
		byName[item.Name] = item
	}
	if _, ok := byName[" 古典 "]; ok || byName["古典"].TrackCount != 1 {
		t.Fatalf("padded genre not trimmed/merged: %+v", idx.Items)
	}
	if byName["摇滚"].TrackCount != 1 || byName["民谣"].TrackCount != 1 {
		t.Fatalf("multi-value split wrong: %+v", idx.Items)
	}
	if _, ok := byName[""]; ok {
		t.Fatal("empty genre indexed")
	}
}
