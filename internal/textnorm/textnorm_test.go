package textnorm

import (
	"strings"
	"testing"
)

// The normalization rules were proven inside internal/lrclib before they moved here,
// so the cases that used to live in that package's tests are kept alive below: a
// decorated tag still has to read as the plain name the database holds.
func TestNormalizeDropsDecorations(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Song (Live at Royal Albert Hall)", "song"},
		{"歌 [现场版]", "歌"},
		{"Don't Stop Me Now - 1991 Remaster", "dontstopmenow1991remaster"},
		{"  Come On (Feat. Nobody)  ", "comeon"},
		{"We Will Rock You（现场）", "wewillrockyou"},
		{"Bohemian Rhapsody 【单曲版】", "bohemianrhapsody"},
		{"《月亮代表我的心》", ""},
		{"Abbey Road", "abbeyroad"},
		{"ABBA GOLD 20 CD", "abbagold20cd"},
		{"", ""},
		{"   ", ""},
		{"!!!", ""},
		// An opener that is never closed swallows the rest of the name, so the tag reads as
		// empty and matches nothing. That is the safe direction for a matcher: a decorated
		// title may miss its cover, an unknown string may not claim the wrong one.
		{"(unbalanced", ""},
		{"A\\B/C.D", "abcd"},
		// An unmatched closer must not open a suppression window for the rest of
		// the name.
		{"Song) Live", "songlive"},
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeKeepsCJKAndFoldsOnlyCase(t *testing.T) {
	// Full-width and traditional forms are deliberately not folded here: the cover
	// filler gives those pairs a second channel through PinyinKey instead, and
	// folding them would make Normalize lose the distinction a user's own tag holds.
	if got := Normalize("説愛"); got != "説愛" {
		t.Fatalf("Normalize(CJK) = %q", got)
	}
	if !Same("説愛", "説愛 ") {
		t.Fatal("trailing space must not break equality")
	}
	if Same("説愛", "说爱") {
		t.Fatal("traditional and simplified differ after Normalize; use SamePinyin")
	}
}

func TestSameNeverMatchesEmpty(t *testing.T) {
	if Same("", "") || Same("Song", "") || Same("", "Song") {
		t.Fatal("an empty name is never the same as another")
	}
	if !Same("Song", "song") {
		t.Fatal("case must not matter")
	}
	if Same("Song", "Another Song") {
		t.Fatal("distinct names stay distinct")
	}
}

func TestContainsHandlesCompoundCredits(t *testing.T) {
	cases := []struct {
		list, want string
		expect     bool
	}{
		{"Foo, Bar", "Bar", true},
		{"Foo & Bar", "Foo", true},
		{"Foo；Bar", "Foo", true},
		{"Foo/Bar", "Bar", true},
		{"甲、乙", "甲", true},
		{"Pink Floyd", "Floyd", true},
		// A CJK name that is a prefix of another is accepted here: Contains is also the lyric
		// lookup's generous channel, and a length guard would change that behaviour. The cover
		// filler guards the short-substring case in its own caller instead.
		{"宇多田ヒカル", "宇多田", true},
		{"Queen", "", false},
		{"", "Queen", false},
	}
	for _, c := range cases {
		if got := Contains(c.list, c.want); got != c.expect {
			t.Errorf("Contains(%q, %q) = %v, want %v", c.list, c.want, got, c.expect)
		}
	}
}

func TestPinyinKey(t *testing.T) {
	if !SamePinyin("周杰倫", "周杰伦") {
		t.Fatal("traditional and simplified must romanize to one key")
	}
	if !SamePinyin("邓丽君", "邓丽君") {
		t.Fatal("a name must key as itself")
	}
	if SamePinyin("邓丽君", "周杰倫") {
		t.Fatal("different names must not collide")
	}
	if got := PinyinKey("Bohemian Rhapsody"); got != "bohemian rhapsody" {
		t.Fatalf("PinyinKey(English) = %q, want the lowercase name unchanged", got)
	}
	if SamePinyin("", " ") {
		t.Fatal("an empty name keys as nothing")
	}
	// A mixed CJK/ASCII title keeps both halves; the fallback must not drop runes.
	if got := PinyinKey("爱 你 3000"); !strings.Contains(got, "3000") || !strings.Contains(got, "ai") {
		t.Fatalf("PinyinKey(mixed) = %q", got)
	}
}

func TestFuzzy(t *testing.T) {
	cases := []struct {
		a, b   string
		expect bool
	}{
		{"Abbey Road", "Abbey Rows", false},
		{"Dark Side of the Moon", "Dark Side of The Moon", true},
		{"Rumours", "Rumors", true},
		// Short names have no room for a near-miss: one character is already a
		// different word.
		{"Ab", "Ac", false},
		{"", "Abbey Road", false},
		// One character in a seven-character title is inside the 15% tolerance, so a name alone
		// cannot tell these apart. The cover filler does not ask it to: the artist gate, which a
		// Hamma's Orchestra release fails against Pink Floyd, is what keeps this channel from
		// filing the wrong picture.
		{"The Wall", "The Fall", true},
	}
	for _, c := range cases {
		if got := Fuzzy(c.a, c.b); got != c.expect {
			t.Errorf("Fuzzy(%q, %q) = %v, want %v", c.a, c.b, got, c.expect)
		}
	}
}

func TestDistanceBoundedWork(t *testing.T) {
	if d := Distance("kitten", "sitting", 10); d != 3 {
		t.Fatalf("Distance = %d, want 3", d)
	}
	// A cap the true distance exceeds reports the cap, and the long-string case the
	// filler actually hits must stay inside the caller's threshold without error.
	if d := Distance("aaaaaaaaaa", "bbbbbbbbbb", 4); d != 4 {
		t.Fatalf("bounded Distance = %d, want the cap 4", d)
	}
	long := strings.Repeat("x", 4000)
	if d := Distance(long, long+"y", 3); d != 1 {
		t.Fatalf("long Distance = %d, want 1", d)
	}
	if d := Distance("", "", 5); d != 0 {
		t.Fatalf("empty Distance = %d", d)
	}
	if d := Distance("", "abc", 2); d != 2 {
		t.Fatalf("Distance from empty = %d, want the cap", d)
	}
	if d := Distance("abc", "abc", 0); d != 0 {
		t.Fatalf("max<1 must still answer, got %d", d)
	}
}
