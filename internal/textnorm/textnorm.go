// Package textnorm compares the names a music library holds with the names an
// online service holds. It is not a general fuzzy matcher: it exists because a tag
// written "Come On (Feat. Nobody)" names the same song as "Come On", because a rip
// may case, space and punctuate a title differently from a database entry, and
// because none of that is the remote service's fault.
//
// The rules were proven inside internal/lrclib, where a wrong match writes the wrong
// words into a user's library, and are shared here so the cover filler scores an
// album with exactly the same yardstick the lyric lookup scores a song.
package textnorm

import (
	"strings"
	"unicode"

	"github.com/mozillazg/go-pinyin"
)

// Normalize lowercases a name, drops the bracketed annotations a release puts on a
// title, and keeps only letters and digits. CJK titles keep their characters, so a
// comparison stays meaningful there.
func Normalize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '(', '[', '{', '【', '（', '《', '〈':
			depth++
		case ')', ']', '}', '】', '）', '》', '〉':
			if depth > 0 {
				depth--
			}
		default:
			if depth > 0 {
				continue
			}
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || isSpacedLetter(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// Same reports whether two names denote the same thing once casing, punctuation and
// bracketed annotations are gone. An empty side is never "the same" as anything: two
// untagged files agreeing on nothing must not be treated as a match.
func Same(a, b string) bool {
	x, y := Normalize(a), Normalize(b)
	return x != "" && x == y
}

// Contains covers the compound credits a service stores, where the artist field is
// "Foo, Bar" or "Foo & Bar" and the tag only carries one of them.
func Contains(list, want string) bool {
	x, y := Normalize(want), Normalize(list)
	if x == "" || y == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ';' || r == '&' || r == '/' || r == '、' || r == '，' || r == '＆'
	}) {
		if Normalize(part) == x {
			return true
		}
	}
	return strings.Contains(y, x)
}

// SamePinyin is the second channel a Chinese name needs: the same album tagged in
// traditional characters, or with the full-width spacing a rip carries, normalizes to
// different strings but romanizes to one key.
func SamePinyin(a, b string) bool {
	x, y := PinyinKey(a), PinyinKey(b)
	return x != "" && x == y
}

// Fuzzy accepts a near-miss title: the two must be long enough that a difference of a
// few characters cannot be a different work, and the edit distance must stay inside
// 15% of the longer one. It is a last resort for a match, never a first.
func Fuzzy(a, b string) bool {
	x, y := Normalize(a), Normalize(b)
	if x == "" || y == "" {
		return false
	}
	long := len([]rune(x))
	if n := len([]rune(y)); n > long {
		long = n
	}
	if long < 4 {
		return false
	}
	limit := float64(long) * FuzzyTolerance
	return Distance(x, y, int(limit)+1) <= int(limit)
}

// FuzzyTolerance is how far a normalized title may sit from another and still be the
// same album: enough for a stray subtitle or a tagger's typo, not enough to turn
// "Abbey Road" into "Abbey Rows".
const FuzzyTolerance = 0.15

// Distance is the Levenshtein distance between two rune sequences. max bounds the
// work: when the true distance is at least max, the returned value is max, which is
// all a caller with a threshold needs to know.
func Distance(a, b string, max int) int {
	if max < 1 {
		max = 1
	}
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return min(len(rb), max)
	}
	if len(rb) == 0 {
		return min(len(ra), max)
	}
	dif := len(ra) - len(rb)
	if dif < 0 {
		dif = -dif
	}
	if dif >= max {
		return max
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		best := curr[0]
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			curr[j] = min(min(curr[j-1]+1, prev[j]+1), prev[j-1]+cost)
			if curr[j] < best {
				best = curr[j]
			}
		}
		if best >= max {
			return max
		}
		prev, curr = curr, prev
	}
	return min(prev[len(rb)], max)
}

// PinyinKey romanizes s for sorting and for the CJK comparison channel. Non-Chinese
// runes pass through unchanged, so an English name keys as its own lowercase form.
func PinyinKey(s string) string {
	a := pinyin.NewArgs()
	a.Fallback = func(r rune, _ pinyin.Args) []string { return []string{string(r)} }
	return strings.ToLower(strings.Join(pinyin.LazyPinyin(strings.TrimSpace(s), a), ""))
}

// isSpacedLetter keeps every letter a name may legitimately hold. ASCII letters are
// handled by the caller's branch, so this only ever sees non-ASCII runes.
func isSpacedLetter(r rune) bool {
	return r > 127 && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
