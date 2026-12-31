package library

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Genre metadata in this library is not a controlled vocabulary, and the raw
// column shows four distinct kinds of dirt: the same genre spelled three ways
// (Pop / POP / pop), a compound value behind separators that the ";" split never
// honoured (Bluegrass, Folk Rock / Soul / Funk / R&B / EMI ∕ Pop Music), the same
// genre across languages (Classique, Klassik, 民謡 vs Folk), and values that are
// not genres at all — a label name, a forum URL, a QQ group number, a bit-depth
// marker, 中文/非中文. logicalGenres turns one raw string into the entity values
// the browse facet, the radio genre credit and the related-album score should all
// treat as the same membership.
//
// Two decisions are deliberate. It never rolls a sub-genre up to a parent:
// "Progressive Rock" yields exactly itself, because a rolled-up row would be
// pulled back into the "Rock" filter — the text-containment behaviour the
// candidate and member predicates were just aligned to exclude (调研附录 F.8.2).
// Widening a filter is a product decision, not a spelling fix. And it never
// invents a split it cannot name: a compound is only taken apart when every side
// resolves to a known genre, so "Singer/Songwriter" and "Classical / 20th Century"
// stay whole instead of producing a "Singer" or a "20th Century" facet nobody
// tagged.
//
// A value that is neither known nor noise is kept as written. The long tail here
// is real (Klezmer, Shoegaze, Krautrock, Gypsy Swing, Motown), and a whitelist
// would delete it.

// genreVocabulary holds the canonical spelling of every genre name this layer
// recognizes, keyed by its folded form. Folding is lowercase plus whitespace
// collapse, which is what merges POP/Pop/pop and "progressive Rock".
var genreVocabulary = map[string]string{}

// genreAliases maps a spelling onto a canonical name: language equivalents,
// frequent typos and the punctuation variants of one genre.
var genreAliases = map[string]string{
	"classical music": "Classical", "classique": "Classical", "klassik": "Classical",
	"clssical": "Classical", "clasical": "Classical", "classic": "Classical",
	"folk music": "Folk", "民謡": "Folk", "民谣": "Folk",
	"爵士": "Jazz", "摇滚": "Rock",
	"流行": "Pop", "流行歌曲": "Pop", "流行音乐": "Pop", "pop music": "Pop", "popular": "Pop",
	"华语流行": "C-Pop", "华语流行音乐": "C-Pop", "chinese pop": "C-Pop", "国语流行": "C-Pop",
	"粵語流行音樂": "Cantopop", "粤语": "Cantopop",
	"嘻哈": "Hip-Hop", "说唱": "Hip-Hop", "hiphop": "Hip-Hop", "hip hop": "Hip-Hop",
	"纯音乐": "Instrumental", "唱作人": "Singer-Songwriter", "电影原声带": "Soundtrack",
	"musique du monde": "World", "musiques du monde": "World", "world music": "World",
	"musique de films": "Soundtrack", "film": "Soundtrack", "film score": "Soundtrack",
	"bande originale": "Soundtrack", "pirates of the caribbean": "Soundtrack",
	"electro": "Electronic",
	"alt. rock": "Alternative Rock", "alternrock": "Alternative Rock",
	"randb": "R&B", "r and b": "R&B", "rhythm and blues": "R&B",
	"synthpop": "Synth-Pop", "synth pop": "Synth-Pop",
	"chanson française": "Chanson", "chanson francaise": "Chanson",
	"rock and roll": "Rock & Roll", "rock'n'roll": "Rock & Roll",
	"singer/songwriter": "Singer-Songwriter", "singer songwriter": "Singer-Songwriter",
	"jazz - smooth": "Smooth Jazz", "smooth jazz": "Smooth Jazz",
	"folk - rock": "Folk Rock", "christmas songs": "Christmas", "pop-rock": "Pop Rock", "pop/folk": "Pop Folk",
	"folk-rock": "Folk Rock", "folk rock": "Folk Rock", "country pop": "Country Pop",
	"jazz vocal": "Jazz Vocal", "vocal jazz": "Jazz Vocal", "experimental music": "Experimental Music",
	"baroque pop": "Baroque Pop", "indie pop": "Indie Pop", "downtempo": "Downtempo",
	"pop-folk": "Pop Folk",
}

// genreNoiseWords are values that carry no genre meaning at all: placeholders,
// language and vocal-gender facets, pressing and label marks.
var genreNoiseWords = map[string]bool{
	"未知": true, "unknown": true, "undefined": true, "unclassifiable": true, "unclassified": true,
	"misc": true, "miscellaneous": true, "test disc": true, "divers": true, "other": true,
	"album": true, "hifi": true, "hi-fi": true, "h-i-f-i": true, "live": true, "karaoke": true,
	"非中文": true, "中文": true, "女中文": true, "男中文": true, "华语男声": true, "华语女声": true,
	"黑胶": true, "lp录音": true, "无损音乐": true, "怀旧音乐": true, "modern": true,
	"tas": true, "发烧精选合辑": true, "老虎鱼": true, "red hot audiophile": true,
	"stockfisch": true, "aparté": true, "aparte": true, "emi": true, "peira pm21": true,
	"studio master": true, "hi-res": true, "hires": true, "quoi de neuf docteur": true,
	"风云音乐谷": true, "p": true,
}

// genreNoisePatterns cover the shapes that no genre name can have: a group number
// or a disc id inside the text, a web address, a file-system or copyright trace,
// and a token that is nothing but digits and punctuation (a bit-depth or a sample
// rate that landed in the genre tag).
var genreNoisePatterns = []*regexp.Regexp{
	regexp.MustCompile(`[0-9]{5,}`),
	regexp.MustCompile(`(?i)\b(www|bbs)\.`),
	regexp.MustCompile(`(?i)\.(com|net|org)\b`),
	regexp.MustCompile(`(?i)qq`),
	regexp.MustCompile(`群|公司|论坛|論壇`),
	regexp.MustCompile(`[©【】\\]`),
	regexp.MustCompile(`(?i)studio master`),
	regexp.MustCompile(`^[\s\d/.()\[\]{}~?*-]+$`),
}

// genreQualityStrip removes the recording-quality marks that get appended to a
// real genre name, so "Classical_192k" still reads as Classical.
var genreQualityStrip = regexp.MustCompile(`(?i)[ _\-/](192|176|96|88|64|48|44|32|24|16)\s?k(hz)?$|[ _\-/](24|16)\s?bit$`)

// genreSeparatorSet splits a compound value into candidates. "&" and "-" only count
// with spaces around them, so R&B and Hip-Hop survive; a compound that resolves as
// one genre name (Rock & Roll) never reaches this at all.
var genreSeparatorSet = regexp.MustCompile(`[,;/]| & | - `)

var genreSpaceCollapse = regexp.MustCompile(`\s+`)

func init() {
	for _, name := range []string{
		"A Cappella", "Acid", "Acid Jazz", "Alternative", "Alternative Pop", "Alternative Rock",
		"Ambient", "Anarcho Punk", "Acoustic", "Acoustic Rock", "Ballad", "Baroque", "Baroque Pop",
		"Bass", "Be-Bop", "Big Band",
		"Bluegrass", "Blues", "Blues Rock", "Bossa Nova", "Brazilian Jazz", "C-Pop", "Cantopop",
	"Chamber Music",
		"Chanson", "Choral", "Christmas", "Classic Rock", "Classical", "Concertos", "Contemporary",
		"Contemporary Blues", "Contemporary Jazz", "Country", "Country Pop", "Crossover", "Dance",
		"Dansk Punk", "Disco", "Downtempo", "Dub", "Easy Listening", "Electronic", "Electronica",
		"Ethnic", "Ethno", "Experimental", "Experimental Music", "Flamenco", "Folk", "Folk Rock",
		"Free Jazz", "Funk", "Fusion", "Gospel", "Guitar", "Gypsy Swing", "Hard Rock", "Hardcore",
		"Hip-Hop", "House", "Indie", "Indie Pop", "Indie Rock", "Instrumental", "Instrumental Pop",
		"J-Pop", "Jazz", "Jazz Fusion", "Jazz Piano", "Jazz Vocal", "Jazz-House", "K Pop", "Klezmer",
		"Krautrock", "Latin", "Latin Jazz", "Metal", "Modern Classical", "Modern Jazz", "Motown",
		"Musical", "National Folk", "New Age", "Oldies", "Opera", "Orchestral", "Organ", "Piano",
		"Pop", "Pop Folk", "Pop Rock", "Post Bop", "Progressive Rock", "Psybient", "PsyChill",
		"Psychedelic HipHop", "Punk", "R&B", "Rap", "Reggae", "Romantic", "Rock", "Rock & Roll",
		"Shoegaze", "Singer-Songwriter", "Smooth Jazz", "Soul", "Soul Funk Rap", "Soundtrack",
		"Strings", "Swing", "Symphony", "Synth-Pop", "Tango", "Techno", "Trip-Hop", "Trance",
		"Vocal", "Vocal Electronica", "World", "World Pop",
	} {
		genreVocabulary[strings.ToLower(name)] = name
	}
	for from, to := range genreAliases {
		genreAliases[strings.ToLower(from)] = to
	}
	for word := range genreNoiseWords {
		genreNoiseWords[strings.ToLower(word)] = true
	}
}

// genreClean normalizes whitespace and look-alike punctuation, keeping the casing
// of whatever a human tagged.
func genreClean(s string) string {
	s = strings.NewReplacer("∕", "/", "／", "/", "＆", "&", "：", ":", "，", ",", "\u00a0", " ").Replace(s)
	return strings.TrimSpace(genreSpaceCollapse.ReplaceAllString(s, " "))
}

// genreIsNoise reports a token that must not become a facet value at all.
func genreIsNoise(s string) bool {
	key := strings.ToLower(s)
	if key == "" || genreNoiseWords[key] {
		return true
	}
	for _, re := range genreNoisePatterns {
		if re.MatchString(key) {
			return true
		}
	}
	return false
}

// genreResolve names the canonical value for a token, or fails when the token is
// outside the vocabulary.
func genreResolve(s string) (string, bool) {
	key := strings.ToLower(s)
	if v, ok := genreAliases[key]; ok {
		return v, true
	}
	if v, ok := genreVocabulary[key]; ok {
		return v, true
	}
	// A quality mark glued onto a real name is still that name.
	if stripped := strings.TrimSpace(genreQualityStrip.ReplaceAllString(key, " ")); stripped != key {
		if v, ok := genreAliases[stripped]; ok {
			return v, true
		}
		if v, ok := genreVocabulary[stripped]; ok {
			return v, true
		}
	}
	return "", false
}

// genrePartValues turns one ";"-delimited piece into canonical values.
func genrePartValues(part string) []string {
	clean := genreClean(part)
	if clean == "" || genreIsNoise(clean) {
		return nil
	}
	// Whole-value first: a compound name is one genre, not two.
	if v, ok := genreResolve(clean); ok {
		return []string{v}
	}
	parts := []string{}
	for _, p := range genreSeparatorSet.Split(clean, -1) {
		if p = genreClean(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 2 {
		// Unknown and plausible: keep it exactly as tagged.
		return []string{clean}
	}
	values := make([]string, 0, len(parts))
	for _, p := range parts {
		if genreIsNoise(p) {
			continue
		}
		p = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(p, "&"), "and "))
		v, ok := genreResolve(p)
		if !ok {
			// One side is not a genre this vocabulary knows. Splitting would
			// credit a facet the tagger never wrote, so keep the compound whole.
			return []string{clean}
		}
		values = append(values, v)
	}
	return values
}

// logicalGenres normalizes a raw genre string into canonical entity values,
// deduped case-insensitively in first-seen order. A string with nothing left after
// normalization yields the same single empty value as splitLibraryValues, which is
// what files a track under the untagged bucket instead of a junk facet.
func logicalGenres(raw string) []string {
	values := []string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ";") {
		for _, v := range genrePartValues(part) {
			key := strings.ToLower(v)
			if !seen[key] {
				seen[key] = true
				values = append(values, v)
			}
		}
	}
	if len(values) == 0 {
		return []string{""}
	}
	return values
}

// logicalGenreValues is the Go twin of the library_genre_values SQL function: the
// rules live here so a materialized column and a UDF fallback hold byte-identical
// JSON for the same raw string.
func logicalGenreValues(s string) string {
	b, _ := json.Marshal(logicalGenres(s))
	return string(b)
}
