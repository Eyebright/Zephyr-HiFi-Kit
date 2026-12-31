package zatserver

import (
	"encoding/json"
	"fmt"

	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/library"
)

// These cover the picker's arithmetic contracts from the survey's regression list
// (R-SCORE / R-ALLOC / R-PICK). They run without a database on purpose: the ranking
// rules are the part that silently degrades into "the same five songs forever", and a
// library-backed test only shows that after a minute of playback.

func radioSessionFor(anchor radioAnchor) *RadioSession {
	return &RadioSession{
		DeviceKey: "n1::dac",
		NodeID:    "n1",
		Seed:      "rs_test",
		Novelty:   5,
		Frac:      radioDefaultFrac,
		FreshPct:  radioFreshShare,
		Anchor:    anchor,
	}
}

func TestRadioScoreBonusesAndCaps(t *testing.T) {
	sess := radioSessionFor(radioAnchor{Artist: " Band ", Album: "Album", Genres: "Rock;Jazz;Blues", DurMS: 200_000})
	anchor := sess.Anchor.genreSet()
	c := library.RadioCandidate{
		ID: "t1", Artist: "band", Album: "album", Genre: "rock;jazz;blues",
		DurationMS: 210_000, Favorited: true, PlayCount: 4,
		LastPlayed: time.Now().Add(-200 * 24 * time.Hour).Unix(),
		PlaysWindow: 5, Measured: 5,
	}
	score, fresh, why := radioScore(c, sess, anchor)
	// +3 favourite, +20 genre (capped at two), +5 artist, -2 album, +3 stale,
	// +1 duration, +4 completion.
	if want := 3 + 20 + 5 - 2 + 3 + 1 + 4; score != want {
		t.Fatalf("score = %d, want %d", score, want)
	}
	if !fresh {
		t.Fatal("a track unheard for 200 days must count as fresh")
	}
	// The reason names the three strongest credits in descending value, so the favourite and
	// the long-unheard credit (three each) and the pace credit (one) fall outside the cap.
	if want := "genre2|artist|loved"; why != want {
		t.Fatalf("reason = %q, want %q", why, want)
	}
	// Three shared genres must not beat two.
	wide := c
	wide.Genre = "rock;jazz;blues;metal"
	if alt, _, _ := radioScore(wide, sess, anchor); alt != score {
		t.Fatalf("genre bonus uncapped: %d vs %d", alt, score)
	}
	// A duration outside the ratio band earns nothing.
	long := c
	long.DurationMS = 480_000
	if alt, _, _ := radioScore(long, sess, anchor); alt != score-1 {
		t.Fatalf("duration band leaked: %d vs %d", alt, score)
	}
	// Untagged rows must not credit each other: the library splitter returns one
	// empty value for an absent genre.
	blank := radioSessionFor(radioAnchor{})
	empty := blank.Anchor.genreSet()
	if len(empty) != 0 {
		t.Fatalf("an absent genre produced %v", empty)
	}
	untagged, _, _ := radioScore(library.RadioCandidate{ID: "u", Genre: "", PlayCount: 1, LastPlayed: time.Now().Unix()}, blank, empty)
	if untagged != 0 {
		t.Fatalf("two untagged rows earned %d points", untagged)
	}
}

func TestRadioScoreNeedsTwoSamplesForCompletion(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	anchor := sess.Anchor.genreSet()
	stale := time.Now().Add(-200 * 24 * time.Hour).Unix()
	base, _, _ := radioScore(library.RadioCandidate{ID: "t0", PlayCount: 1, LastPlayed: stale, PlaysWindow: 1, Measured: 0}, sess, anchor)
	// One completed listen is not a rate: it must not move the score at all.
	one, _, _ := radioScore(library.RadioCandidate{ID: "t1", PlayCount: 1, LastPlayed: stale, PlaysWindow: 1, Measured: 1}, sess, anchor)
	if one != base {
		t.Fatalf("a single completed listen moved the score from %d to %d", base, one)
	}
	good, _, _ := radioScore(library.RadioCandidate{ID: "t2", PlayCount: 5, LastPlayed: stale, PlaysWindow: 5, Measured: 5}, sess, anchor)
	bad, _, _ := radioScore(library.RadioCandidate{ID: "t3", PlayCount: 5, LastPlayed: stale, PlaysWindow: 5, Measured: 1}, sess, anchor)
	if good-base != 4 || bad-base != -3 {
		t.Fatalf("completion bands: good %+d bad %+d (base %d)", good-base, bad-base, base)
	}
}

// The console stores the listener's preference as an axis, so the seed's own fields are the
// only values a session may narrow by. Reading them is what makes the first batch already
// match the dial rather than the ones after it.
func TestRadioNarrowReadsTheAxisOffTheSeed(t *testing.T) {
	full := radioAnchor{SourceID: "s1", Artist: "Chet Baker", Album: "My Favorite Things", Genres: "Jazz; Bossa"}
	for _, tc := range []struct {
		name, axis string
		want       RadioScope
	}{
		{"genre takes the first value", "genre", RadioScope{Genre: "Jazz"}},
		{"album", "album", RadioScope{Album: "My Favorite Things"}},
		{"artist", "artist", RadioScope{Artist: "Chet Baker"}},
		{"source", "source", RadioScope{SourceID: "s1"}},
		{"library clears every field", "library", RadioScope{}},
		{"an unknown axis narrows nothing", "mood", RadioScope{}},
		{"absent axis keeps what the caller sent", "", RadioScope{Artist: "Elsewhere"}},
	} {
		in := RadioScope{Artist: "Elsewhere", Narrow: tc.axis}
		if tc.axis == "" {
			in = RadioScope{Artist: "Elsewhere"}
		}
		if got := in.resolveNarrow(full); got != tc.want {
			t.Errorf("%s: got %+v want %+v", tc.name, got, tc.want)
		}
	}
	// A seed that does not carry the preferred axis steps to the next wider one it does; the
	// preference degrades instead of quietly widening to the whole library.
	thin := radioAnchor{SourceID: "s1", Artist: "Chet Baker"}
	if got := (RadioScope{Narrow: "genre"}).resolveNarrow(thin); got != (RadioScope{Artist: "Chet Baker"}) {
		t.Errorf("genre on an untagged seed: %+v", got)
	}
	if got := (RadioScope{Narrow: "album"}).resolveNarrow(thin); got != (RadioScope{Artist: "Chet Baker"}) {
		t.Errorf("album on a single: %+v", got)
	}
	if got := (RadioScope{Narrow: "artist"}).resolveNarrow(radioAnchor{SourceID: "s1"}); got != (RadioScope{SourceID: "s1"}) {
		t.Errorf("artist with no artist: %+v", got)
	}
	// Blank genres must not count as a value, and a seed with nothing at all narrows to
	// the whole library whatever was asked.
	if got := (RadioScope{Narrow: "genre"}).resolveNarrow(radioAnchor{Genres: " ; "}); got != (RadioScope{}) {
		t.Errorf("blank genres: %+v", got)
	}
	if got := (RadioScope{Narrow: "album"}).resolveNarrow(radioAnchor{}); got != (RadioScope{}) {
		t.Errorf("anchorless session: %+v", got)
	}
	// The axis is a request field, never session state: a persisted or polled scope must not
	// start carrying it, or the console would read back a narrowing it cannot see the values of.
	if enc, err := json.Marshal(RadioScope{Genre: "Jazz", Narrow: "genre"}); err != nil || strings.Contains(string(enc), "narrow") {
		t.Fatalf("narrow leaked into the session json: %s (%v)", enc, err)
	}
}

func TestRadioWeightHasAFloor(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	now := time.Now().Unix()
	// A disliked row deep in cooldown must stay reachable: the claim is downweighting,
	// not exclusion, and exp(-40/6) alone would be ~1e-3 of any normal weight.
	c := library.RadioCandidate{ID: "t", PlayCount: 9, LastPlayed: now - 60, PlaysRecent: 3, PlaysWindow: 9}
	if w := radioWeight(-40, c, sess, now); !(w >= radioFloor) || math.IsNaN(w) {
		t.Fatalf("weight %v fell below the floor %v", w, radioFloor)
	}
	if w := radioWeight(-40, library.RadioCandidate{ID: "t"}, sess, now); math.Abs(w-radioFloor) > 1e-9 {
		t.Fatalf("an untouched over-penalised row should sit on the floor, got %v", w)
	}
	// The exp half must still rank: +20 genre beats +3 favourite by e^(17/6).
	high := radioWeight(23, library.RadioCandidate{ID: "a"}, sess, now)
	low := radioWeight(3, library.RadioCandidate{ID: "b"}, sess, now)
	if !(high > low*2) {
		t.Fatalf("score spread collapsed: %v vs %v", high, low)
	}
}

func TestRadioCooldownDecaysAndReadsPicks(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	now := time.Now().Unix()
	justPlayed := library.RadioCandidate{ID: "t", PlayCount: 2, LastPlayed: now - 60, PlaysRecent: 1}
	pen, ok := radioCooldown(justPlayed, sess, now)
	if !ok {
		t.Fatal("a play one minute ago must apply a penalty")
	}
	if math.Abs(pen-radioPenFloor) > 0.06 {
		t.Fatalf("fresh-play penalty %v, want the curve's floor %v", pen, radioPenFloor)
	}
	longAgo := library.RadioCandidate{ID: "t", PlayCount: 2, LastPlayed: now - int64((30 * 24 * time.Hour).Seconds())}
	if pen, _ := radioCooldown(longAgo, sess, now); pen < 0.99 {
		t.Fatalf("a 30-day gap should be back to neutral, got %v", pen)
	}
	// Queueing counts even though nothing was heard: an unheard batch is not "untouched".
	picked := library.RadioCandidate{ID: "t", PlayCount: 2, LastPlayed: now - int64((10*24*time.Hour).Seconds()), LastPicked: now - 120}
	if pen, _ := radioCooldown(picked, sess, now); pen > 0.75 {
		t.Fatalf("a track queued two minutes ago was not held back: %v", pen)
	}
	if _, ok := radioCooldown(library.RadioCandidate{ID: "t"}, sess, now); ok {
		t.Fatal("a row never played and never queued must carry no penalty")
	}
	if pen, _ := radioCooldown(library.RadioCandidate{ID: "t", LastPlayed: now + 3600}, sess, now); pen < radioPenFloor {
		t.Fatalf("a clock-skewed future play broke the floor: %v", pen)
	}
	// A burst holds back harder than a single listen; a high-novelty radio holds back less.
	single := library.RadioCandidate{ID: "t", PlayCount: 1, LastPlayed: now - 18*3600, PlaysRecent: 1}
	burst := single
	burst.PlaysRecent = 3
	sessDefault := radioSessionFor(radioAnchor{})
	sessDefault.Novelty = 0
	exploratory := radioSessionFor(radioAnchor{})
	exploratory.Novelty = 10
	singlePen, _ := radioCooldown(single, sessDefault, now)
	burstPen, _ := radioCooldown(burst, sessDefault, now)
	if !(burstPen < singlePen) {
		t.Fatalf("burst penalty %v should be stronger than a single listen %v", burstPen, singlePen)
	}
	explPen, _ := radioCooldown(single, exploratory, now)
	if !(explPen > singlePen) {
		t.Fatalf("novelty 10 should cool less than novelty 0: %v vs %v", explPen, singlePen)
	}
}

func TestRadioScoreAllDropsQueuedAndAnchor(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	sess.AnchorID = "anchor"
	now := time.Now().Unix()
	cands := []library.RadioCandidate{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "anchor"}}
	scored := radioScoreAll(cands, sess, []string{"b"}, now)
	if len(scored) != 2 {
		t.Fatalf("queued and anchor rows survived: %d picks", len(scored))
	}
	for i, p := range scored {
		if p.ID == "b" || p.ID == "anchor" {
			t.Fatalf("excluded row served: %s", p.ID)
		}
		if p.Weight < radioFloor {
			t.Fatalf("weight below floor: %v", p.Weight)
		}
		if i > 0 && scored[i-1].Score < p.Score {
			t.Fatal("the pool must stay ordered by score for the window to mean anything")
		}
	}
	if len(radioScoreAll(cands, sess, []string{"a", "b", "c", "anchor"}, now)) != 0 {
		t.Fatal("a fully queued pool must yield nothing rather than repeats")
	}
}

func TestRadioArtistCapQuota(t *testing.T) {
	if got := radioArtistCap(5, 0.4); got != 2 {
		t.Fatalf("40%% of 5 = %d, want 2 (ceil, so the cap is not silently tightened)", got)
	}
	if got := radioArtistCap(5, 0.5); got != 3 {
		t.Fatalf("50%% of 5 = %d, want 3", got)
	}
	for _, frac := range []float64{0, -1, math.NaN(), math.Inf(-1), 1.0 / 3} {
		if got := radioArtistCap(5, frac); got < 1 || got > 5 {
			t.Fatalf("fraction %v produced cap %d", frac, got)
		}
	}
	for _, frac := range []float64{1, 2, math.Inf(1)} {
		if got := radioArtistCap(5, frac); got != 5 {
			t.Fatalf("fraction %v should allow the whole batch, got %d", frac, got)
		}
	}
}

func TestRadioFreshTargetCarriesRemainder(t *testing.T) {
	// 30% of a five-track batch is 1.5 tracks. Rounding up every time would serve 40%;
	// rounding down would serve 20%. The carry alternates instead.
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 30
	var got []int
	total := 0
	for i := 0; i < 6; i++ {
		target, carry := radioFreshTarget(5, sess.FreshPct, sess.FreshCarry)
		got = append(got, target)
		total += target
		sess.FreshCarry = carry
	}
	want := []int{2, 1, 2, 1, 2, 1}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fresh quota over six batches = %v, want %v", got, want)
		}
	}
	if total != 9 {
		t.Fatalf("six batches at 30%% of 5 should serve 9 fresh rows, got %d", total)
	}
	if c := radioClampCarry(-900); c != -50 {
		t.Fatalf("debt escaped the clamp: %d", c)
	}
	if c := radioClampCarry(900); c != 50 {
		t.Fatalf("credit escaped the clamp: %d", c)
	}
}

func radioPool(artists, albums []string) []radioPick {
	out := make([]radioPick, 0, len(artists))
	for i := range artists {
		out = append(out, radioPick{
			ID: string(rune('a'+i)) + string(rune('0'+i/26)), Artist: artists[i], Album: albums[i],
			Weight: 1, Fresh: i%2 == 0, Score: len(artists) - i,
		})
	}
	return out
}

func TestRadioSampleRespectsArtistCapAndAlbumGap(t *testing.T) {
	// Twelve rows, three artists, twelve distinct albums: every constraint is
	// satisfiable, so the sampler must never need to relax.
	artists := []string{"A", "A", "A", "A", "A", "A", "B", "B", "B", "C", "C", "C"}
	albums := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"}
	scored := radioPool(artists, albums)
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 0
	picked := radioSample(scored, 5, radioArtistCap(5, sess.Frac), sess, nil)
	if len(picked) != 5 {
		t.Fatalf("picked %d of a pool of 12", len(picked))
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	seenAlbum := map[string]bool{}
	for _, p := range picked {
		counts[p.Artist]++
		if seen[p.ID] {
			t.Fatalf("duplicate inside one batch: %s", p.ID)
		}
		seen[p.ID] = true
		if seenAlbum[p.Album] {
			t.Fatalf("album %s repeated inside one batch", p.Album)
		}
		seenAlbum[p.Album] = true
	}
	for artist, n := range counts {
		if n > 2 {
			t.Fatalf("artist %s served %d times in a batch of 5 (cap 2)", artist, n)
		}
	}
	// The tail of this batch suppresses its albums in the next one.
	sess.LastAlbums = radioTailWindow(sess.LastAlbums, picked, radioGap, func(p radioPick) string { return p.Album })
	sess.LastArtists = radioTailWindow(sess.LastArtists, picked, radioGap, func(p radioPick) string { return p.Artist })
	if len(sess.LastAlbums) != radioGap {
		t.Fatalf("album window should hold the last %d picks, got %v", radioGap, sess.LastAlbums)
	}
	next := radioSample(scored, 5, radioArtistCap(5, sess.Frac), sess, nil)
	gap := map[string]bool{sess.LastAlbums[0]: true, sess.LastAlbums[1]: true}
	for _, p := range next {
		if gap[p.Album] {
			t.Fatalf("album %s repeated across the batch boundary", p.Album)
		}
	}
}

func TestRadioSampleSpacesArtistsAcrossBatches(t *testing.T) {
	// Eight artists, two rows each: the batch quota alone would happily serve the same
	// artist in every batch, so the spacing window is what keeps a big artist from
	// turning the run into an artist radio.
	artists := []string{}
	albums := []string{}
	for i := 0; i < 16; i++ {
		artists = append(artists, string(rune('A'+i/2)))
		albums = append(albums, "al"+strconv.Itoa(i))
	}
	scored := radioPool(artists, albums)
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 0
	first := radioSample(scored, 5, radioArtistCap(5, sess.Frac), sess, nil)
	sess.LastArtists = radioTailWindow(nil, first, radioArtistSpacing, func(p radioPick) string { return p.Artist })
	if len(sess.LastArtists) != radioArtistSpacing {
		t.Fatalf("the spacing window should hold %d picks, got %v", radioArtistSpacing, sess.LastArtists)
	}
	second := radioSample(scored, 5, radioArtistCap(5, sess.Frac), sess, nil)
	if len(second) != 5 {
		t.Fatalf("spacing stalled the batch at %d picks", len(second))
	}
	spaced := map[string]bool{}
	for _, a := range sess.LastArtists {
		spaced[a] = true
	}
	for _, p := range second {
		if spaced[p.Artist] {
			t.Fatalf("artist %s returned inside the %d-pick spacing window", p.Artist, radioArtistSpacing)
		}
	}
	// A pool with no other artist must relax the spacing rather than stop serving.
	one := radioSample(radioPool([]string{"Solo", "Solo"}, []string{"x", "y"}), 2, 2,
		&RadioSession{Frac: radioDefaultFrac, LastArtists: []string{"Solo", "Solo"}}, nil)
	if len(one) != 2 {
		t.Fatalf("an unavoidable repeat cost the batch: %d of 2 picks", len(one))
	}
}

func TestRadioSampleRelaxesBeforeGivingUp(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 0
	// One artist owns the top of the ranking and the albums collide, so a naive picker
	// either breaks a constraint or returns fewer rows than asked for. Serving all five
	// with a broken gap beats stalling.
	scored := radioPool(
		[]string{"A", "A", "A", "A", "A", "B", "C"},
		[]string{"x", "x", "x", "y", "y", "x", "y"},
	)
	picked := radioSample(scored, 5, 2, sess, nil)
	if len(picked) != 5 {
		t.Fatalf("picker stalled at %d picks", len(picked))
	}
	seen := map[string]bool{}
	for _, p := range picked {
		if seen[p.ID] {
			t.Fatalf("duplicate after relaxation: %s", p.ID)
		}
		seen[p.ID] = true
	}
}

// A derived label borrows what the neighbours agree on, never a genre this file carries: the
// credit is half of a real one, the token names the grouping the listener can check, and the
// ranking-only band moves the score in silence.
func TestRadioScoreCreditsHintsWithoutNamingAGenre(t *testing.T) {
	sess := radioSessionFor(radioAnchor{Artist: "Chet Baker", Genres: "Jazz"})
	anchor := sess.Anchor.genreSet()
	bare := library.RadioCandidate{ID: "h0", Artist: "Someone Else", PlayCount: 1,
		LastPlayed: time.Now().Add(-200 * 24 * time.Hour).Unix()}
	bareScore, _, bareWhy := radioScore(bare, sess, anchor)

	strong := bare
	strong.ID = "h1"
	strong.Hints = []library.GenreHint{{Genre: "Jazz", Weight: library.GenreHintRouteable, Source: library.HintArtist}}
	score, _, why := radioScore(strong, sess, anchor)
	if score-bareScore != radioHintStrong {
		t.Fatalf("routeable hint moved the score by %d, want %d", score-bareScore, radioHintStrong)
	}
	if !strings.Contains(why, radioTokenHintArtist) {
		t.Fatalf("a decisive hint must name its source: %q", why)
	}
	if strings.Contains(why, radioTokenGenre) || strings.Contains(why, radioTokenGenre2) {
		t.Fatalf("a hint may never be disclosed as a genre credit: %q", why)
	}

	weak := bare
	weak.ID = "h2"
	weak.Hints = []library.GenreHint{{Genre: "Jazz", Weight: library.GenreHintFloor, Source: library.HintAlbum}}
	weakScore, _, weakWhy := radioScore(weak, sess, anchor)
	if weakScore-bareScore != radioHintWeak {
		t.Fatalf("ranking-only hint moved the score by %d, want %d", weakScore-bareScore, radioHintWeak)
	}
	if weakWhy != bareWhy {
		t.Fatalf("a hint under the routeable tier must stay silent: %q vs %q", weakWhy, bareWhy)
	}

	// A row tagged with the anchor's own genre earns the real credit and borrows nothing, so a
	// hint can never top up a label the file already has.
	tagged := strong
	tagged.ID = "h3"
	tagged.Genre = "Jazz"
	tagScore, _, tagWhy := radioScore(tagged, sess, anchor)
	if tagScore-bareScore != 10 {
		t.Fatalf("a tagged row should earn the genre credit alone: %d", tagScore-bareScore)
	}
	if strings.Contains(tagWhy, radioTokenHintArtist) {
		t.Fatalf("a tagged row does not need the neighbours: %q", tagWhy)
	}

	// A hint about a genre the anchor does not carry earns nothing, and neither does any hint
	// when the anchor has no genre at all.
	other := strong
	other.ID = "h4"
	other.Hints = []library.GenreHint{{Genre: "Classical", Weight: 100, Source: library.HintArtist}}
	if s, _, _ := radioScore(other, sess, anchor); s != bareScore {
		t.Fatalf("a non-overlapping hint scored %d, want %d", s, bareScore)
	}
	blank := radioSessionFor(radioAnchor{Artist: "Chet Baker"})
	if s, _, _ := radioScore(strong, blank, blank.Anchor.genreSet()); s != mustScore(bare, blank) {
		t.Fatalf("a genreless anchor must not be matched by a guess: %d", s)
	}
}

// mustScore is the reference point for the delta assertions above.
func mustScore(c library.RadioCandidate, sess *RadioSession) int {
	score, _, _ := radioScore(c, sess, sess.Anchor.genreSet())
	return score
}

// A campaign is the second axis of §14.5-1: the word is in the folder, so the credit is not
// tiered the way a borrowed label is, it is named, and it also applies to a row that already
// carries a genre. An unknown stored key stays silent — the console has no wording for it.
func TestRadioScoreCreditsSharedCampaign(t *testing.T) {
	sess := radioSessionFor(radioAnchor{Artist: "Chet Baker", Campaigns: []string{library.CampaignAudiophile}})
	anchor := sess.Anchor.genreSet()
	bare := library.RadioCandidate{ID: "c0", Artist: "Someone Else", PlayCount: 1,
		LastPlayed: time.Now().Add(-200 * 24 * time.Hour).Unix()}
	bareScore, _, bareWhy := radioScore(bare, sess, anchor)

	shared := bare
	shared.ID = "c1"
	shared.Campaigns = []string{library.CampaignAudiophile}
	score, _, why := radioScore(shared, sess, anchor)
	if score-bareScore != radioCampaignCredit {
		t.Fatalf("shared campaign moved the score by %d, want %d", score-bareScore, radioCampaignCredit)
	}
	if !strings.Contains(why, radioTokenPlanAudio) {
		t.Fatalf("a shared campaign is checkable copy, so it may be named: %q", why)
	}

	// Orthogonal axes: a tagged row keeps its genre credit and adds the campaign one, where a
	// hint is only ever borrowed when the row's own labels earn nothing.
	both := shared
	both.ID = "c2"
	both.Genre = "Jazz"
	tagged := radioSessionFor(radioAnchor{Artist: "Chet Baker", Genres: "Jazz",
		Campaigns: []string{library.CampaignAudiophile}})
	tagScore, _, tagWhy := radioScore(both, tagged, tagged.Anchor.genreSet())
	bareTagged := both
	bareTagged.Campaigns = nil
	bareScore2, _, _ := radioScore(bareTagged, tagged, tagged.Anchor.genreSet())
	if tagScore-bareScore2 != radioCampaignCredit {
		t.Fatalf("a tagged row should stack the campaign credit, got %d over %d", tagScore, bareScore2)
	}
	if !strings.Contains(tagWhy, radioTokenGenre) || !strings.Contains(tagWhy, radioTokenPlanAudio) {
		t.Fatalf("both credits belong in the sentence: %q", tagWhy)
	}

	// A different campaign is not a reason, and neither is one the dictionary no longer knows.
	other := bare
	other.ID = "c3"
	other.Campaigns = []string{library.CampaignLive}
	otherScore, _, otherWhy := radioScore(other, sess, anchor)
	if otherScore != bareScore || otherWhy != bareWhy {
		t.Fatalf("an unrelated campaign must move nothing: %d/%q vs %d/%q", otherScore, otherWhy, bareScore, bareWhy)
	}
	stale := radioSessionFor(radioAnchor{Artist: "Chet Baker", Campaigns: []string{"retired_series"}})
	staleCand := bare
	staleCand.ID = "c4"
	staleCand.Campaigns = []string{"retired_series"}
	staleScore, _, staleWhy := radioScore(staleCand, stale, stale.Anchor.genreSet())
	if staleScore != bareScore || staleWhy != bareWhy {
		t.Fatalf("a key with no token must stay silent: %d %q vs %d %q", staleScore, staleWhy, bareScore, bareWhy)
	}
}

// A face that fell back to derived labels stops one step short of that ladder (§14.5): the
// album gap still gives way, so the limit narrows the ladder rather than shutting the face
// off, but an artist inside the spacing window is not served again even when that leaves the
// batch short — a hint groups by artist, so a B face that relaxed all the way is one artist's
// greatest hits.
func TestRadioSampleWidenedFaceHoldsArtistRules(t *testing.T) {
	clash := radioPool([]string{"A", "A", "B", "B"}, []string{"x", "x", "y", "y"})
	sess := &RadioSession{Frac: radioDefaultFrac, Hints: true}
	if got := radioSample(clash, 4, 4, sess, nil); len(got) != 4 {
		t.Fatalf("a widened face lost the album relaxation as well: %d picks", len(got))
	}
	pool := radioPool([]string{"Solo", "Solo"}, []string{"x", "y"})
	sess.LastArtists = []string{"Solo", "Solo"}
	if got := radioSample(pool, 2, 2, sess, nil); len(got) != 0 {
		t.Fatalf("a widened face repeated an artist inside the spacing window: %+v", got)
	}
}

func TestRadioSampleFillsFreshQuota(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 100
	scored := radioPool(
		[]string{"A", "B", "C", "D", "E", "F", "G", "H"},
		[]string{"1", "2", "3", "4", "5", "6", "7", "8"},
	)
	// radioPool marks even indices fresh, so a full quota must draw only those.
	picked := radioSample(scored, 4, 4, sess, nil)
	if len(picked) != 4 {
		t.Fatalf("picked %d", len(picked))
	}
	for _, p := range picked {
		if !p.Fresh {
			t.Fatalf("a 100%% discovery quota served the known row %s", p.ID)
		}
	}
	if sess.FreshCarry != 0 {
		t.Fatalf("a met quota left debt behind: %d", sess.FreshCarry)
	}
	// With nothing fresh left, the batch must still fill rather than stall.
	known := radioPool([]string{"A", "B", "C", "D"}, []string{"1", "2", "3", "4"})
	for i := range known {
		known[i].Fresh = false
	}
	sess.FreshCarry = 0
	if got := radioSample(known, 4, 4, sess, nil); len(got) != 4 {
		t.Fatalf("an unreachable quota stalled the batch: %d of 4", len(got))
	}
}

func TestRadioSampleHandlesTinyPoolAndBadWeights(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	tiny := []radioPick{{ID: "a", Artist: "A", Album: "x", Weight: 1, Fresh: true}}
	if got := radioSample(tiny, 5, 2, sess, nil); len(got) != 1 {
		t.Fatalf("tiny pool served %d picks", len(got))
	}
	broken := []radioPick{
		{ID: "a", Artist: "A", Album: "x", Weight: math.NaN()},
		{ID: "b", Artist: "B", Album: "y", Weight: math.Inf(1)},
		{ID: "c", Artist: "C", Album: "z", Weight: 0},
		{ID: "d", Artist: "D", Album: "w", Weight: 2},
	}
	for _, rnd := range []func() float64{nil, func() float64 { return math.NaN() }, func() float64 { return -1 }, func() float64 { return 0.5 }} {
		if got := radioSample(broken, 4, 4, sess, rnd); len(got) != 4 {
			t.Fatalf("invalid weights or random source cost picks: %d of 4", len(got))
		}
	}
	if radioSample(nil, 5, 2, sess, nil) != nil {
		t.Fatal("an empty pool must return nothing")
	}
}

func TestRadioSampleDrawsByWeight(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 0
	scored := radioPool([]string{"A", "B", "C"}, []string{"1", "2", "3"})
	scored[0].Weight, scored[1].Weight, scored[2].Weight = 100, 1, radioFloor
	// r=0 always lands on the first slice of the distribution, which the heaviest row
	// owns; r near 1 walks to the tail, which must still be drawable.
	bottom := 0
	for i := 0; i < 200; i++ {
		if radioSample(scored, 1, 1, sess, func() float64 { return 0 })[0].ID == scored[0].ID {
			bottom++
		}
	}
	if bottom != 200 {
		t.Fatalf("the heaviest row won %d/200 draws at r=0", bottom)
	}
	tail := map[string]int{}
	for i := 0; i < 200; i++ {
		tail[radioSample(scored, 1, 1, sess, func() float64 { return 0.9999 })[0].ID]++
	}
	if tail[scored[2].ID] == 0 {
		t.Fatal("a floored weight was never reachable: downweighting became exclusion")
	}
}

func TestRadioScoreReasonNamesCreditsNotPenalties(t *testing.T) {
	sess := radioSessionFor(radioAnchor{Artist: "A", Album: "al", Genres: "Rock;Jazz", DurMS: 200_000})
	anchor := sess.Anchor.genreSet()
	// A row the ranking likes: two shared genres, the anchor artist, a clean completion record.
	liked := library.RadioCandidate{ID: "t", Artist: "A", Album: "other", Genre: "rock;jazz",
		DurationMS: 210_000, PlayCount: 5, LastPlayed: time.Now().Add(-10 * time.Second).Unix(), PlaysWindow: 5, Measured: 5}
	if s, _, why := radioScore(liked, sess, anchor); s < 20 || why != "genre2|artist|loved" {
		t.Fatalf("a liked row scored %d and claimed %q", s, why)
	}
	// A row the ranking pushes down must not advertise its penalties: the album collision and
	// the skip rate are reasons for it to be absent, not present.
	costly := library.RadioCandidate{ID: "t", Artist: "B", Album: "al", PlayCount: 5,
		LastPlayed: time.Now().Add(-200 * 24 * time.Hour).Unix(), PlaysWindow: 5, Measured: 1}
	if s, _, why := radioScore(costly, sess, anchor); s >= 0 || why != radioTokenAway {
		t.Fatalf("a penalised row scored %d and claimed %q", s, why)
	}
	// Never played at all is the credit the discovery quota exists to serve.
	if _, _, why := radioScore(library.RadioCandidate{ID: "t", PlayCount: 0}, radioSessionFor(radioAnchor{}), nil); why != radioTokenUnheard {
		t.Fatalf("an unheard row claimed %q", why)
	}
}

func TestRadioScoreAllFlagsCooledRows(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	now := time.Now().Unix()
	recent := library.RadioCandidate{ID: "recent", PlayCount: 3, LastPlayed: now - 120, PlaysRecent: 2, PlaysWindow: 3, Measured: 3}
	old := library.RadioCandidate{ID: "old", PlayCount: 3, LastPlayed: now - int64((7 * 24 * time.Hour).Seconds()), PlaysWindow: 3, Measured: 3}
	byID := map[string]string{}
	for _, p := range radioScoreAll([]library.RadioCandidate{recent, old}, sess, nil, now) {
		byID[p.ID] = p.Reason
	}
	if !strings.Contains(byID["recent"], radioTokenCooling) {
		t.Fatalf("a pick queued two minutes ago went unlabelled: %q", byID["recent"])
	}
	// The curve's far tail is not a decision the listener can hear, so it must not claim one.
	if strings.Contains(byID["old"], radioTokenCooling) {
		t.Fatalf("a week-old play still reads as cooling: %q", byID["old"])
	}
}

func TestRadioSampleFlagsRelaxedBatches(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	sess.FreshPct = 0
	// One artist owns the whole ranking and the albums collide, so five rows only fit by
	// breaking the artist cap and the album gap. Every row of that batch must say so.
	crowded := radioPool(
		[]string{"A", "A", "A", "A", "A", "B", "C"},
		[]string{"x", "x", "x", "y", "y", "x", "y"},
	)
	picked := radioSample(crowded, 5, 2, sess, nil)
	if len(picked) != 5 {
		t.Fatalf("picker stalled at %d picks", len(picked))
	}
	for _, p := range picked {
		if !strings.Contains(p.Reason, radioTokenLoose) {
			t.Fatalf("a batch that broke its spacing rules left %s unlabelled: %q", p.ID, p.Reason)
		}
	}
	// A pool with room to spare must not claim it relaxed anything, and giving up the discovery
	// quota is pacing rather than a rule the listener can hear.
	roomy := radioPool(
		[]string{"A", "A", "B", "B", "C", "C", "D", "D", "E", "E", "F", "F"},
		[]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12"},
	)
	quiet := radioSessionFor(radioAnchor{})
	quiet.FreshPct = 100
	for _, p := range radioSample(roomy, 5, 2, quiet, nil) {
		if strings.Contains(p.Reason, radioTokenLoose) {
			t.Fatalf("a batch that fit its own rules claimed %q", p.Reason)
		}
	}
}

func TestRadioAddTokenStaysBounded(t *testing.T) {
	if got := radioAddToken("", radioTokenCooling); got != radioTokenCooling {
		t.Fatalf("an empty reason became %q", got)
	}
	if got := radioAddToken(radioTokenCooling, radioTokenCooling); got != radioTokenCooling {
		t.Fatalf("a duplicate token appended: %q", got)
	}
	if got := radioAddToken("x", ""); got != "x" {
		t.Fatalf("an empty token changed the reason to %q", got)
	}
	if got := radioAddToken("a|b|c|d", "e"); got != "a|b|c|d|e" {
		t.Fatalf("the status slot was refused: %q", got)
	}
	if got := radioAddToken("a|b|c|d|e", "f"); got != "a|b|c|d|e" {
		t.Fatalf("the reason grew past its cap: %q", got)
	}
}

func TestRadioRecordReasonsKeepsTheNewest(t *testing.T) {
	sess := radioSessionFor(radioAnchor{})
	for i := 0; i < radioReasonKeep/radioBatch+3; i++ {
		batch := make([]radioPick, 0, radioBatch)
		for k := 0; k < radioBatch; k++ {
			// One row per batch has nothing to explain, so it must not take a slot.
			reason := ""
			if k > 0 {
				reason = radioTokenFav
			}
			batch = append(batch, radioPick{ID: fmt.Sprintf("t%d", i*radioBatch+k), Reason: reason})
		}
		radioRecordReasons(sess, batch)
	}
	if len(sess.Reasons) != radioReasonKeep {
		t.Fatalf("reason list holds %d, want the cap %d", len(sess.Reasons), radioReasonKeep)
	}
	if got, want := sess.Reasons[len(sess.Reasons)-1].TrackID, fmt.Sprintf("t%d", (radioReasonKeep/radioBatch+2)*radioBatch+radioBatch-1); got != want {
		t.Fatalf("the newest entry is %s, want %s", got, want)
	}
	// Forty-four rows were credited across eleven batches, so the cap drops the first four —
	// every credited row of the opening batch — and the uncredited pick never took a slot.
	if got, want := sess.Reasons[0].TrackID, "t6"; got != want {
		t.Fatalf("the oldest survivor is %s, want %s (empty reasons and the overflow drop off first)", got, want)
	}
	for _, r := range sess.Reasons {
		if r.Reason == "" {
			t.Fatalf("an unexplained pick took a slot: %s", r.TrackID)
		}
	}
}

// R-ROTATE: swapping faces has to be worth a second candidate read, so three things must all
// hold — the read was truncated (there is a library behind the slice), the slice has too
// little left to serve, and the last roll is old enough that a dry pool isn't just churn.
func TestRadioShouldRotateGates(t *testing.T) {
	now := time.Now().Unix()
	hold := int64(radioRotateHold.Seconds())
	cases := []struct {
		name           string
		read, eligible int
		rotatedAt      int64
		want           bool
	}{
		{"读满上限且见底", radioPoolMax, radioRotateEligible - 1, 0, true},
		{"见底到零也算", radioPoolMax, 0, 0, true},
		{"还剩一批可选就不换", radioPoolMax, radioRotateEligible, 0, false},
		{"没读满上限即范围就这么大", radioPoolMax - 1, 0, 0, false},
		{"刚换过还在冷却里", radioPoolMax, 0, now - hold + 60, false},
		{"冷却期满再换", radioPoolMax, 0, now - hold, true},
	}
	for _, c := range cases {
		sess := radioSessionFor(radioAnchor{Artist: "Aurora"})
		sess.RotatedAt = c.rotatedAt
		if got := radioShouldRotate(c.read, c.eligible, sess, now); got != c.want {
			t.Fatalf("%s: radioShouldRotate(%d, %d, rotated_at=%d) = %v, want %v",
				c.name, c.read, c.eligible, c.rotatedAt, got, c.want)
		}
	}
}
