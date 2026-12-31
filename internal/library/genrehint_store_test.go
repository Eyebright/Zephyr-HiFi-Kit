package library

import (
	"testing"
)

// hintFixture seeds a catalog where one artist has a dominant genre, one row sits under it
// untagged, and one untagged row has nothing beside it at all.
func hintFixture(t *testing.T) *Service {
	t.Helper()
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := insertMounted(t, s, t.TempDir())
	seed := func(id, artist, rel, genre string) {
		t.Helper()
		seedGroupedTrack(t, s, Track{ID: id, SourceID: m.ID, Title: id, Artist: artist, Album: artist,
			RelPath: rel, Genre: genre, DurationMS: 3000, AddedAt: 50, MtimeNS: 500, Decodable: true,
			AlbumGroupArtist: artist, AlbumGroupKind: AlbumGroupSingle})
	}
	seed("j1", "Chet Baker", "Chet Baker/Born/01.wav", "Jazz")
	seed("j2", "Chet Baker", "Chet Baker/Born/02.wav", "Jazz")
	seed("b1", "Chet Baker", "Chet Baker/Born/03.wav", "Blues")
	seed("free", "Chet Baker", "Chet Baker/Born/04.wav", "")
	seed("lone", "Nobody", "Elsewhere/01.wav", "")
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRebuildTrackKeysMaterializesGenreHints(t *testing.T) {
	s := hintFixture(t)
	rows, err := s.db.Query(`SELECT track_id,genre,weight,source FROM track_genre_hint ORDER BY track_id,genre`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type got struct {
		id, genre, source string
		weight            int
	}
	var listed []got
	for rows.Next() {
		var g got
		if err := rows.Scan(&g.id, &g.genre, &g.weight, &g.source); err != nil {
			t.Fatal(err)
		}
		listed = append(listed, g)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	// Only the untagged row under a rescued artist is hinted, and the Blues minority (1/3) is
	// dropped rather than filed as a second label the tagger never wrote.
	if len(listed) != 1 || listed[0].id != "free" || listed[0].genre != "Jazz" ||
		listed[0].source != HintArtist || listed[0].weight != 66 {
		t.Fatalf("unexpected hint rows %+v", listed)
	}
}

func TestRadioCandidatesCarryGenreHints(t *testing.T) {
	s := hintFixture(t)
	cands, err := s.RadioCandidates("seed", RadioScope{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]RadioCandidate{}
	for _, c := range cands {
		byID[c.ID] = c
	}
	free, ok := byID["free"]
	if !ok {
		t.Fatalf("the untagged row must be poolable at all, got %d candidates", len(cands))
	}
	if len(free.Hints) != 1 || free.Hints[0].Genre != "Jazz" || free.Hints[0].Weight != 66 ||
		free.Hints[0].Source != HintArtist || free.Hints[0].TrackID != "free" {
		t.Fatalf("candidate lost its hints: %+v", free.Hints)
	}
	for _, id := range []string{"j1", "j2", "b1", "lone"} {
		if c, ok := byID[id]; ok && len(c.Hints) != 0 {
			t.Fatalf("%s must carry no hint (tagged, or beyond rescue): %+v", id, c.Hints)
		}
	}
}

// A face narrowed by genre is a promise, so mode A must not admit the untagged row at all;
// mode B admits it because the neighbours label it decisively. Same seed, same scope, only the
// flag differs.
func TestRadioGenreScopeAdmitsHintsOnlyWhenWidened(t *testing.T) {
	s := hintFixture(t)
	read := func(allow bool) map[string]bool {
		t.Helper()
		cands, err := s.RadioCandidates("seed", RadioScope{Genre: "Jazz", AllowHints: allow}, 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, c := range cands {
			out[c.ID] = true
		}
		return out
	}
	strict := read(false)
	if !strict["j1"] || !strict["j2"] || strict["b1"] || strict["free"] || strict["lone"] {
		t.Fatalf("true-tag narrowing must hold: %v", strict)
	}
	wide := read(true)
	if !wide["free"] {
		t.Fatalf("mode B must admit the row its folder labels Jazz: %v", wide)
	}
	if wide["lone"] {
		t.Fatalf("a row nobody can label stays out even widened: %v", wide)
	}
	if wide["b1"] {
		t.Fatalf("a row tagged Blues does not join a Jazz face because its neighbours are Jazz: %v", wide)
	}
}

// Retagging the siblings moves the hint to another genre, so the widened Jazz face must stay
// closed to that row: the gate reads the current distribution, not the one at first build.
func TestRadioGenreScopeFollowsRetaggedNeighbours(t *testing.T) {
	s := hintFixture(t)
	if _, err := s.db.Exec(`UPDATE tracks SET genre='Blues' WHERE id IN ('j1','j2')`); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	cands, err := s.RadioCandidates("seed", RadioScope{Genre: "Jazz", AllowHints: true}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.ID == "free" {
			t.Fatalf("a row whose neighbours now read Blues must not join a Jazz face: %+v", c)
		}
	}
}

// A hint table rebuilt after the tags move must not keep describing the old library: the
// derivation is a statement about neighbours, so it is recomputed wholesale.
func TestGenreHintsFollowRetaggedNeighbours(t *testing.T) {
	s := hintFixture(t)
	if _, err := s.db.Exec(`UPDATE tracks SET genre='Classical' WHERE id IN ('j1','j2','b1')`); err != nil {
		t.Fatal(err)
	}
	if err := s.RebuildTrackKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	var genre string
	var weight int
	err := s.db.QueryRow(`SELECT genre,weight FROM track_genre_hint WHERE track_id='free'`).Scan(&genre, &weight)
	if err != nil {
		t.Fatalf("retagged neighbours must move the hint: %v", err)
	}
	if genre != "Classical" || weight != 100 {
		t.Fatalf("hint still reads the old distribution: %s %d", genre, weight)
	}
}
