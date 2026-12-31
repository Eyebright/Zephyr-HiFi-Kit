package library

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// The corpus rows below are real values read off the production library, with the
// row counts they carry in brackets. They are the regression anchor for the whole
// layer: each one pins a specific kind of dirt, so a future edit that quietly
// starts splitting "Singer/Songwriter" or facetting a QQ group number fails here
// instead of in the browse page.
func TestLogicalGenresNormalizesTheRealCorpus(t *testing.T) {
	cases := []struct {
		raw  string
		want []string
	}{
		// Case and spelling duplicates of one genre.
		{"Pop", []string{"Pop"}},                            // 2,323
		{"POP", []string{"Pop"}},                            // 1,588
		{"pop", []string{"Pop"}},                            // 177
		{"progressive Rock", []string{"Progressive Rock"}},  // 11
		{"Clssical", []string{"Classical"}},                 // 5
		{"Classique", []string{"Classical"}},                // 128
		{"Klassik", []string{"Classical"}},                  // 7
		{"R&b", []string{"R&B"}},                            // 10
		{"RandB", []string{"R&B"}},                          // 15
		{"R and B", []string{"R&B"}},                        // 12
		{"Alt. Rock", []string{"Alternative Rock"}},
		{"AlternRock", []string{"Alternative Rock"}}, // 12
		{"Synthpop", []string{"Synth-Pop"}},          // 28
		{"Electro", []string{"Electronic"}},          // 52

		// The same genre written in another language.
		{"民谣", []string{"Folk"}},                       // 11
		{"爵士", []string{"Jazz"}},                       // 10
		{"流行歌曲", []string{"Pop"}},                     // 148
		{"华语流行音乐", []string{"C-Pop"}},                 // 11
		{"粵語流行音樂", []string{"Cantopop"}},              // 24
		{"纯音乐", []string{"Instrumental"}},              // 15
		{"电影原声带", []string{"Soundtrack"}},             // 15
		{"Musiques du monde", []string{"World"}},         // 9
		{"Musique de films", []string{"Soundtrack"}},     // 40
		{"Chanson française", []string{"Chanson"}},       // 64
		{"嘻哈/说唱", []string{"Hip-Hop"}},                 // 1

		// Separators the ";" split never honoured, taken apart when every side names a genre.
		{"Rock / Pop", []string{"Rock", "Pop"}},                     // 115
		{"Bluegrass, Folk Rock", []string{"Bluegrass", "Folk Rock"}}, // 11
		{"Soul / Funk / R&B", []string{"Soul", "Funk", "R&B"}},       // 10
		{"Folk, World, & Country", []string{"Folk", "World", "Country"}}, // 8
		{"Country & Bluegrass", []string{"Country", "Bluegrass"}},       // 48
		{"Pop/Rock", []string{"Pop", "Rock"}},                          // 7
		{"流行音乐/Pop", []string{"Pop"}},                                 // 12
		{"Alt. Rock/Indie Rock", []string{"Alternative Rock", "Indie Rock"}}, // 59
		{"Brazilian Jazz / Bossa Nova", []string{"Brazilian Jazz", "Bossa Nova"}}, // 15
		{"Jazz - Smooth", []string{"Smooth Jazz"}},                    // 1
		{"Folk - Rock", []string{"Folk Rock"}},                        // 13
		{"Classical; Aparté", []string{"Classical"}},                  // 33
		{"C-Pop; 华语男声", []string{"C-Pop"}},                           // 62
		{"EMI  ∕ Pop Music", []string{"Pop"}},                         // 10 (label side dropped)

		// A compound stays whole when splitting it would name a genre nobody tagged.
		{"Singer/Songwriter", []string{"Singer-Songwriter"}},      // 53
		{"Rock & Roll", []string{"Rock & Roll"}},                  // 22
		{"Hip-Hop", []string{"Hip-Hop"}},                          // 10
		{"Classical / 20th Century", []string{"Classical / 20th Century"}}, // 12
		{"Classical//Instrumental//Baroque//Viol", []string{"Classical//Instrumental//Baroque//Viol"}}, // 23

		// Not genres at all: these must file the track under untagged, not under a facet.
		{"", []string{""}},                     // 25,369
		{"Unclassified", []string{""}},         // 12
		{"Other", []string{""}},                // 855
		{"Miscellaneous", []string{""}},        // 12
		{"Divers", []string{""}},               // 46
		{"Album", []string{""}},                // 29
		{"Modern", []string{""}},               // 21
		{"非中文", []string{""}},                  // 1,198
		{"中文", []string{""}},                   // 652
		{"LIVE", []string{""}},                 // 8
		{"Hi-Fi", []string{""}},                // 16
		{"老虎鱼", []string{""}},                  // 252 (label)
		{"TAS", []string{""}},                  // 119 (chart)
		{"Red Hot Audiophile", []string{""}},   // 56
		{"发烧精选合辑", []string{""}},              // 134
		{"Studio Master 192", []string{""}},    // 255 (a quality mark)
		{"Classical_192k", []string{"Classical"}}, // 17 (a mark glued to a real name)
		{"(80)", []string{""}},                 // 11 (bit depth)
		{"24/96", []string{""}},                // 3
		{"QQ:909780808", []string{""}},         // 801
		{"HIFI交流群300080909分享试听", []string{""}}, // 270
		{"www.pt80.net", []string{""}},         // 41
		{"www.pt80.net\\深深D爱", []string{""}},   // 12
		{"©CNHiFi.COM", []string{""}},          // 12
		{"¯\\_(ツ)_/¯", []string{""}},   // 11 (a face, not a genre)
		{"??", []string{""}},                   // 12
		{"p", []string{""}},                    // 1

		// One value carrying a whole list: each tag handled on its own.
		{"Jazz; World; Modern; Ethno; Jewish; Klezmer; Experimental; Big Band; France; Quoi de neuf docteur",
			[]string{"Jazz", "World", "Ethno", "Jewish", "Klezmer", "Experimental", "Big Band", "France"}}, // 11
		{"Psychill, Downtempo, Psybient", []string{"PsyChill", "Downtempo", "Psybient"}}, // 13
		{"Indie pop, Baroque pop, Experimental music", []string{"Indie Pop", "Baroque Pop", "Experimental Music"}}, // 13
		{"Concertos; Romantic", []string{"Concertos", "Romantic"}}, // 6
	}
	for _, c := range cases {
		if got := logicalGenres(c.raw); !reflect.DeepEqual(got, c.want) {
			t.Errorf("logicalGenres(%q) = %#v, want %#v", c.raw, got, c.want)
		}
	}
}

// TestLogicalGenresKeepsTheTailAsWritten is why this layer is not a whitelist: the
// long tail of the library is full of legitimate genres that no table lists, and
// deleting them would empty the genre facet for those rows.
func TestLogicalGenresKeepsTheTailAsWritten(t *testing.T) {
	for _, raw := range []string{"Klezmer", "Shoegaze", "Krautrock", "Gypsy Swing", "Motown",
		"Anarcho Punk", "Dansk Punk", "Violin Opera Music", "National Folk", "Jazz-House",
		"Psychedelic HipHop", "Post Bop", "Easy Listening", "Big Band", "Ethno", "France"} {
		if got := logicalGenres(raw); len(got) != 1 || got[0] != strings.TrimSpace(raw) {
			// Case-folded vocabulary hits are re-spelled canonically, everything else is kept.
			if canonical, ok := genreResolve(strings.ToLower(raw)); !ok || canonical != got[0] {
				t.Errorf("logicalGenres(%q) = %#v, want the value itself or its canonical spelling", raw, got)
			}
		}
	}
}

// TestLogicalGenresIsAFixedPoint keeps the browse contract honest: the console
// echoes a facet value back as the filter, so normalizing an already-normalized
// value must not move it, and the filter must find the row it came from.
func TestLogicalGenresIsAFixedPoint(t *testing.T) {
	for _, c := range corpusProbeValues() {
		once := logicalGenres(c)
		twice := logicalGenres(strings.Join(once, "; "))
		if !reflect.DeepEqual(once, twice) {
			t.Errorf("logicalGenres(%q): %v then %v is not a fixed point", c, once, twice)
		}
	}
}

// TestLogicalGenreValuesJSON pins the materialized shape: the empty and the
// fully-rejected string both serialize as one empty value, exactly like
// libraryValues, so json_each keeps yielding a row for an untagged track.
func TestLogicalGenreValuesJSON(t *testing.T) {
	for _, raw := range []string{"", "  ;  ", "QQ:909780808", "非中文; 老虎鱼"} {
		var got []string
		if err := json.Unmarshal([]byte(logicalGenreValues(raw)), &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{""}) {
			t.Errorf("logicalGenreValues(%q) = %s, want [\"\"]", raw, logicalGenreValues(raw))
		}
	}
	if logicalGenreValues("POP; Pop") != `["Pop"]` {
		t.Errorf("logicalGenreValues must serialize the canonical spelling: %s", logicalGenreValues("POP; Pop"))
	}
	// The array is never empty, so a stored column can always be json_each'd.
	for _, raw := range []string{"Rock", "¯\\_(ツ)_/¯", "中文"} {
		if got := logicalGenres(raw); len(got) == 0 {
			t.Errorf("logicalGenres(%q) returned an empty slice", raw)
		}
	}
}

// corpusProbeValues walks the head and the dirtiest corners of the real value set.
func corpusProbeValues() []string {
	return []string{"Classical", "Jazz", "Rock", "Pop", "POP", "Alternative", "R&B", "Metal",
		"Folk", "Country", "Blues", "Studio Master 192", "Classical_192k", "EMI  ∕ Pop Music",
		"Jazz; World; Modern; Ethno; Jewish; Klezmer; Experimental; Big Band; France",
		"Classical / Symphony", "Folk, World, & Country", "Singer/Songwriter", "Rock & Roll",
		"Pop-Folk", "Baroque", "非中文", "¯\\_(ツ)_/¯", "Classical//Instrumental//Baroque//Viol"}
}
