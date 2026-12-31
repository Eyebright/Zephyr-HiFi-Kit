package library

import (
	"fmt"
	"testing"
)

func tagged(id, artist, dir, album, cover, genre string) HintRow {
	return HintRow{ID: id, Artist: artist, Dir: dir, Album: album, Cover: cover, Genre: genre, Counted: true}
}

// repeated builds n catalog rows under one artist, each in its own folder so the folder
// grouping cannot rescue a case the artist grouping is meant to decide.
func repeated(prefix, artist, genre string, n int) []HintRow {
	out := make([]HintRow, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, tagged(fmt.Sprintf("%s%d", prefix, i), artist, prefix+"-dir"+fmt.Sprint(i), "", "", genre))
	}
	return out
}

func TestGenreHintsFollowsTheDominanceTiers(t *testing.T) {
	rows := []HintRow{}
	rows = append(rows, repeated("j", "Bill Evans", "Jazz", 7)...)
	rows = append(rows, repeated("b", "Bill Evans", "Blues", 3)...)
	rows = append(rows, tagged("free", "Bill Evans", "", "", "", ""))

	got := genreHints(rows)
	if len(got) != 1 {
		t.Fatalf("7/3 split must rescue exactly the dominant genre, got %+v", got)
	}
	h := got[0]
	if h.TrackID != "free" || h.Genre != "Jazz" || h.Source != HintArtist {
		t.Fatalf("wrong hint %+v", h)
	}
	// 70 is above the scoring floor and below the routeable tier: this row may move the
	// ranking, but the disclosure must not name Jazz for it.
	if h.Weight != 70 {
		t.Fatalf("dominance 7/10 must read 70, got %d", h.Weight)
	}
	if h.Weight >= GenreHintRouteable || h.Weight < GenreHintFloor {
		t.Fatalf("weight %d is not in the ranking-only band [%d,%d)", h.Weight, GenreHintFloor, GenreHintRouteable)
	}
}

func TestGenreHintsDropCrossoverArtists(t *testing.T) {
	rows := []HintRow{}
	rows = append(rows, repeated("j", "Goran Bregovic", "Jazz", 5)...)
	rows = append(rows, repeated("b", "Goran Bregovic", "Blues", 3)...)
	rows = append(rows, repeated("f", "Goran Bregovic", "Folk", 2)...)
	rows = append(rows, tagged("free", "Goran Bregovic", "world", "", "", ""))
	// The same artist's other folders carry one genre each, so the folder grouping is the only
	// thing that can still say something — and it does, about the folder it can see.
	rows = append(rows, tagged("c1", "Various", "world", "", "", "Classical"))
	rows = append(rows, tagged("c2", "Various", "world", "", "", "Classical"))

	got := genreHints(rows)
	if len(got) != 1 || got[0].Genre != "Classical" || got[0].Source != HintFolder {
		t.Fatalf("an artist with no dominant genre must fall through to the folder, got %+v", got)
	}
	if got[0].Weight != 100 {
		t.Fatalf("two matching siblings are full dominance, got %d", got[0].Weight)
	}
}

func TestGenreHintsCapASingleSiblingBelowRouteable(t *testing.T) {
	rows := []HintRow{
		tagged("only", "Clannad", "clannad", "", "", "Celtic New Age"),
		tagged("free", "Clannad", "clannad", "", "", ""),
	}
	got := genreHints(rows)
	// "Celtic New Age" is unknown-but-plausible, so it survives verbatim: the layer keeps what
	// a human tagged rather than deleting what its vocabulary has never met.
	if len(got) != 1 || got[0].Genre != "Celtic New Age" || got[0].Weight != genreHintSingleWeight {
		t.Fatalf("one tagged sibling must be discounted to %d, got %+v", genreHintSingleWeight, got)
	}
	if got[0].Weight >= GenreHintRouteable {
		t.Fatalf("a single sibling must never be routeable, got %+v", got[0])
	}
}

func TestGenreHintsResolvesNoiseIntoAReceiver(t *testing.T) {
	rows := []HintRow{
		tagged("d1", "Chet Baker", "chet", "", "", "Jazz"),
		tagged("d2", "Chet Baker", "chet", "", "", "Jazz"),
		tagged("empty", "Chet Baker", "chet", "", "", ""),
		tagged("placeholder", "Chet Baker", "chet", "", "", "未知"),
		tagged("group-number", "Chet Baker", "chet", "", "", "QQ群387624425"),
	}
	got := genreHints(rows)
	if len(got) != 3 {
		t.Fatalf("empty, placeholder and group-number rows are all unlabeled, got %+v", got)
	}
	seen := map[string]bool{}
	for _, h := range got {
		if h.Genre != "Jazz" || h.Weight != 100 || h.Source != HintArtist {
			t.Fatalf("unexpected hint %+v", h)
		}
		seen[h.TrackID] = true
	}
	for _, id := range []string{"empty", "placeholder", "group-number"} {
		if !seen[id] {
			t.Fatalf("%s got no hint: %+v", id, got)
		}
	}
}

func TestGenreHintsBoundsAndOrdersOneRow(t *testing.T) {
	rows := []HintRow{
		tagged("a1", "Trio", "trio", "", "", "Jazz;Blues;Rock"),
		tagged("a2", "Trio", "trio", "", "", "Jazz;Blues;Rock"),
		tagged("free", "Trio", "trio", "", "", ""),
	}
	got := genreHints(rows)
	// Every genre sits at 100, so the cap has to pick deterministically — map order would
	// otherwise change which two labels a rebuild files, and with them the next reason string.
	if len(got) != GenreHintMax {
		t.Fatalf("one row must carry at most %d hints, got %+v", GenreHintMax, got)
	}
	if got[0].Genre != "Blues" || got[1].Genre != "Jazz" {
		t.Fatalf("ties must break by name, got %+v", got)
	}
}

func TestGenreHintsUsesAlbumThenCoverWhenArtistAndFolderAreBlind(t *testing.T) {
	byAlbum := []HintRow{
		tagged("k1", "", "", "Kind of Blue", "", "Jazz"),
		tagged("k2", "", "", "Kind of Blue", "", "Jazz"),
		tagged("free", "", "", "Kind of Blue", "", ""),
	}
	got := genreHints(byAlbum)
	if len(got) != 1 || got[0].Source != HintAlbum {
		t.Fatalf("empty artist and folder must fall through to the album name, got %+v", got)
	}
	byCover := []HintRow{
		tagged("h1", "", "", "", "abc123", "Jazz"),
		tagged("free", "", "", "", "abc123", ""),
	}
	got = genreHints(byCover)
	if len(got) != 1 || got[0].Source != HintCover {
		t.Fatalf("a shared cover is the last grouping left, got %+v", got)
	}
}

func TestGenreHintsNeverMixesSourcesForOneRow(t *testing.T) {
	rows := []HintRow{
		tagged("a1", "Miles Davis", "mile", "", "", "Jazz"),
		tagged("a2", "Miles Davis", "mile", "", "", "Jazz"),
		tagged("c1", "Miles Davis", "mile", "", "", "Blues"),
		tagged("c2", "Various Artists", "other", "", "", "Classical"),
		tagged("c3", "Various Artists", "other", "", "", "Classical"),
		tagged("free", "Miles Davis", "other", "", "", ""),
	}
	got := genreHints(rows)
	// The artist group rescues this row at 2/3, so the folder's perfect Classical dominance must
	// not add a second story to the same row.
	if len(got) != 1 || got[0].Source != HintArtist || got[0].Genre != "Jazz" || got[0].Weight != 66 {
		t.Fatalf("first rescuing grouping wins alone, got %+v", got)
	}
}

func TestGenreHintsSkipsMarkedCopiesBothWays(t *testing.T) {
	rows := []HintRow{
		{ID: "donor", Artist: "Echo", Dir: "echo", Genre: "Jazz"},
		{ID: "copy", Artist: "Echo", Dir: "echo", Genre: ""},
	}
	if got := genreHints(rows); len(got) != 0 {
		t.Fatalf("an uncounted row neither donates nor receives, got %+v", got)
	}
	// The same pair with both rows counted gives the copy nothing extra either: it is rescued,
	// but the library hides it, so the hint is inert — asserting here that the pass does not
	// special-case it keeps the wiring honest when the caller starts filtering.
	rows[0].Counted = true
	rows[1].Counted = true
	if got := genreHints(rows); len(got) != 1 || got[0].TrackID != "copy" {
		t.Fatalf("with both rows counted the untagged one is rescued, got %+v", got)
	}
}

func TestGenreHintsIgnoresRowsNothingCovers(t *testing.T) {
	rows := []HintRow{
		tagged("lonely", "Nobody", "", "", "", ""),
		tagged("tagged-other", "Someone", "elsewhere", "other", "xyz", "Jazz"),
	}
	if got := genreHints(rows); len(got) != 0 {
		t.Fatalf("an isolated untagged row must stay unlabeled, got %+v", got)
	}
}
