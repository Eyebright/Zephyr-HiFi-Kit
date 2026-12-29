package library

import (
	"strings"
	"testing"
)

func searchFixture(t *testing.T) *Service {
	t.Helper()
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	tracks := []Track{
		{ID: "t1", Title: "Abbey Road", Artist: "The Beatles", Album: "Abbey Road", Year: 1969, RelPath: "Beatles/Abbey Road/01.wav", Decodable: true, DurationMS: 1000, AddedAt: 10},
		{ID: "t2", Title: "Come Together", Artist: "The Beatles", Album: "Abbey Road", Year: 1969, RelPath: "Beatles/Abbey Road/02.wav", Decodable: true, DurationMS: 2000, AddedAt: 20},
		{ID: "t3", Title: "My Abbey", Artist: "Zeta", Album: "My Abbey", Year: 2000, RelPath: "Zeta/My Abbey/01.wav", Decodable: true, DurationMS: 3000, AddedAt: 30},
		{ID: "t4", Title: "To the Abbey", Artist: "Eta", Album: "Pilgrims", Year: 2001, RelPath: "Eta/Pilgrims/01.wav", Decodable: true, DurationMS: 4000, AddedAt: 40},
		{ID: "t5", Title: "Zabbeya", Artist: "Theta", Album: "Subabbey Sound", Year: 2002, RelPath: "Theta/Subabbey/01.wav", Decodable: true, DurationMS: 5000, AddedAt: 50},
		{ID: "t6", Title: "Live-In-Abbey", Artist: "Iota", Album: "Concerts", Year: 2003, RelPath: "Iota/Concerts/01.wav", Decodable: true, DurationMS: 6000, AddedAt: 60},
	}
	for _, tr := range tracks {
		tr.SourceID = m.ID
		seedBrowseTrack(t, s, tr)
	}
	return s
}

func itemNames(page BrowsePage) []string {
	names := []string{}
	for _, item := range page.Items {
		names = append(names, item.Name)
	}
	return names
}

func TestSearchRanksPrefixWordStartThenContains(t *testing.T) {
	s := searchFixture(t)
	bundle, err := s.Search("abbey", 10)
	if err != nil {
		t.Fatal(err)
	}
	// Tier 0: "Abbey Road" (prefix). Tier 1: "My Abbey" (word start). Albums match
	// on the album name, so the "Live-In-Abbey" TITLE never joins this group; the
	// tier-2 contains hit "Subabbey Sound" lands last.
	want := []string{"Abbey Road", "My Abbey", "Subabbey Sound"}
	if got := itemNames(bundle.Albums); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("album ranking: want %v got %v", want, got)
	}
	// Tracks match any field, so "Come Together" rides its album name into the
	// contains tier (alphabetical there, before "Zabbeya").
	wantTracks := []string{"Abbey Road", "Live-In-Abbey", "My Abbey", "To the Abbey", "Come Together", "Zabbeya"}
	if got := itemNames(bundle.Tracks); strings.Join(got, ",") != strings.Join(wantTracks, ",") {
		t.Fatalf("track ranking: want %v got %v", wantTracks, got)
	}
	if bundle.Query != "abbey" || bundle.Limit != 10 {
		t.Fatalf("bundle meta: %+v", bundle)
	}
}

func TestSearchTracksMatchAnyFieldAlbumsOnlyTheirName(t *testing.T) {
	s := searchFixture(t)
	bundle, err := s.Search("beatles", 10)
	if err != nil {
		t.Fatal(err)
	}
	// field=all: songs by the artist surface even though no title repeats the term.
	if names := itemNames(bundle.Tracks); strings.Join(names, ",") != "Abbey Road,Come Together" {
		t.Fatalf("track artist hits: %v", names)
	}
	// Albums and artists search their own name, so no album carries "beatles".
	if bundle.Albums.Total != 0 || len(bundle.Albums.Items) != 0 {
		t.Fatalf("album name-only search: %+v", bundle.Albums)
	}
	if names := itemNames(bundle.Artists); len(names) != 1 || names[0] != "The Beatles" {
		t.Fatalf("artist search: %v", names)
	}
}

func TestSearchPagesTotalsAndLimits(t *testing.T) {
	s := searchFixture(t)
	bundle, err := s.Search("abbey", 2)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Albums.PageSize != 2 || len(bundle.Albums.Items) != 2 || bundle.Albums.Total != 3 {
		t.Fatalf("paged album group: %+v", bundle.Albums)
	}
	if bundle.Tracks.Total != 6 || len(bundle.Tracks.Items) != 2 {
		t.Fatalf("paged track group: %+v", bundle.Tracks)
	}
}

func TestSearchNormalizesTermAndClampsLimit(t *testing.T) {
	s := searchFixture(t)
	bundle, err := s.Search("  Abbey* ", 999)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Query != "Abbey" || bundle.Limit != 50 {
		t.Fatalf("normalization: %+v", bundle)
	}
	if names := itemNames(bundle.Albums); len(names) == 0 || names[0] != "Abbey Road" {
		t.Fatalf("case-insensitive ranking: %v", names)
	}
	if _, err := s.Search("* ", 8); err == nil {
		t.Fatal("wildcard-only term must be rejected")
	}
	if _, err := s.Search("", 8); err == nil {
		t.Fatal("empty term must be rejected")
	}
}

func TestSearchEscapesLikeWildcards(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	for _, tr := range []Track{
		{ID: "p1", Title: "100%_live", Artist: "ABC", RelPath: "p1.wav", Decodable: true, AddedAt: 10},
		{ID: "p2", Title: "1000000x", Artist: "ABC", RelPath: "p2.wav", Decodable: true, AddedAt: 20},
		{ID: "p3", Title: "AxB", Artist: "ABC", RelPath: "p3.wav", Decodable: true, AddedAt: 30},
		{ID: "p4", Title: "AB", Artist: "ABC", RelPath: "p4.wav", Decodable: true, AddedAt: 40},
	} {
		tr.SourceID = m.ID
		seedBrowseTrack(t, s, tr)
	}
	bundle, err := s.Search("100%", 10)
	if err != nil {
		t.Fatal(err)
	}
	if names := itemNames(bundle.Tracks); strings.Join(names, ",") != "100%_live" {
		t.Fatalf("percent must stay a literal: %v", names)
	}
	// An unescaped underscore would let "A_B" match "AxB"; escaped it matches nothing.
	if bundle, err = s.Search("A_B", 10); err != nil {
		t.Fatal(err)
	}
	if names := itemNames(bundle.Tracks); len(names) != 0 {
		t.Fatalf("underscore wildcard leaked: %v", names)
	}
}
