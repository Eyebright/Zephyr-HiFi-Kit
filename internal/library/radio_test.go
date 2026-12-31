package library

import (
	"context"
	"sort"
	"strings"
	"testing"
)

// Genre is the only scope field that compares a multi-valued column, so it is the one where
// the radio read and the browse page can quietly disagree about which rows share a genre. The
// two paths (materialized track_keys, UDF fallback) have to agree with each other as well.
func TestRadioCandidatesGenreIsMembershipNotSubstring(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	mount := insertMounted(t, s, t.TempDir())
	rows := []Track{
		{ID: "g1", Title: "One", Artist: "Alpha", Album: "Alpha Vol 1", Genre: "Jazz; Rock", RelPath: "Alpha/One.wav", DurationMS: 20000, AddedAt: 1, Decodable: true},
		{ID: "g2", Title: "Two", Artist: "Beta", Album: "Beta Vol 1", Genre: "Progressive Rock", RelPath: "Beta/Two.wav", DurationMS: 20000, AddedAt: 2, Decodable: true},
		{ID: "g3", Title: "Three", Artist: "Gamma", Album: "Gamma Vol 1", Genre: "jazz", RelPath: "Gamma/Three.wav", DurationMS: 20000, AddedAt: 3, Decodable: true},
		{ID: "g4", Title: "Four", Artist: "Delta", Album: "Delta Vol 1", Genre: "", RelPath: "Delta/Four.wav", DurationMS: 20000, AddedAt: 4, Decodable: true},
	}
	for _, tr := range rows {
		tr.SourceID = mount.ID
		seedBrowseTrack(t, s, tr)
	}

	ids := func(scope RadioScope) string {
		t.Helper()
		got, err := s.RadioCandidates("genre-scope", scope, RadioPoolMax)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(got))
		for _, c := range got {
			out = append(out, c.ID)
		}
		sort.Strings(out)
		return "[" + strings.Join(out, " ") + "]"
	}
	// "Rock" must not reach the row tagged "Progressive Rock", and the untagged row must not
	// answer to any genre: splitLibraryValues turns an empty column into one empty value, so
	// matching it would make the tier mean "also untagged".
	check := func(stage string) {
		t.Helper()
		for _, c := range []struct{ genre, want string }{
			{"Rock", "[g1]"},
			{"Jazz", "[g1 g3]"},
			{"jazz", "[g1 g3]"},
			{"Progressive Rock", "[g2]"},
			{"Ambient", "[]"},
			{"", "[g1 g2 g3 g4]"},
		} {
			if got := ids(RadioScope{Genre: c.genre}); got != c.want {
				t.Fatalf("%s: genre %q -> %s, want %s", stage, c.genre, got, c.want)
			}
		}
	}
	check("keyindex fallback")

	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	var keyed int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM track_keys`).Scan(&keyed); err != nil {
		t.Fatal(err)
	}
	if keyed != len(rows) {
		t.Fatalf("track_keys holds %d rows, want %d", keyed, len(rows))
	}
	check("materialized keys")

	// The four scope fields share one WHERE clause, so the join genre needs must not disturb
	// the other three.
	if got := ids(RadioScope{Artist: "Beta"}); got != "[g2]" {
		t.Fatalf("artist scope -> %s", got)
	}
	if got := ids(RadioScope{Album: "Gamma Vol 1"}); got != "[g3]" {
		t.Fatalf("album scope -> %s", got)
	}
	if got := ids(RadioScope{SourceID: mount.ID, Genre: "Rock"}); got != "[g1]" {
		t.Fatalf("combined scope -> %s", got)
	}
	if got := ids(RadioScope{SourceID: "other-mount"}); got != "[]" {
		t.Fatalf("foreign source -> %s, want nothing", got)
	}
}
