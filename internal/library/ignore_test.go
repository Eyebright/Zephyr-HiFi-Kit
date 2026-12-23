package library

import (
	"strconv"
	"strings"
	"testing"
)

func TestNormalizeIgnoreDirs(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"empty stays empty", "", ""},
		{"blank lines and spaces go", "  \n\n Sample \n\t \n", "Sample"},
		{"order survives", "B\nA\nB", "B\nA"},
		{"case duplicates fold", "Sample\nsample\nSAMPLE", "Sample"},
		{"backslashes become slashes", "母带4 740G\\24bit母带精品2", "母带4 740G/24bit母带精品2"},
		{"surrounding slashes go", "Sample//", "Sample"},
		{"nested path stays one entry", " 24bit母带精品2/Stockfisch 老虎鱼合集 ", "24bit母带精品2/Stockfisch 老虎鱼合集"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeIgnoreDirs(tc.raw)
			if err != nil {
				t.Fatalf("valid list refused: %v", err)
			}
			if got != tc.want {
				t.Errorf("NormalizeIgnoreDirs(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
	for _, raw := range []string{
		".",
		"./Sample",
		"../Sample",
		"Sample/../..",
		"/Sample",
		"//",
		"C:/Music",
		"\\\\nas\\share\\Music",
		"Sample/*",
		"音乐?",
		"A//B",
	} {
		if _, err := NormalizeIgnoreDirs(raw); err == nil {
			t.Errorf("NormalizeIgnoreDirs(%q) was accepted", raw)
		}
	}
	if _, err := NormalizeIgnoreDirs("Sample\n" + strings.Repeat("x", MaxIgnoreEntryChars+1)); err == nil {
		t.Error("an over-long entry was accepted")
	}
	if _, err := NormalizeIgnoreDirs(strings.Repeat("d\n", MaxIgnoreEntries+1)); err != nil {
		t.Fatalf("the entry cap must not refuse a list it can fold: %v", err)
	}
	list := []string{}
	for i := 0; i <= MaxIgnoreEntries; i++ {
		list = append(list, "d"+strconv.Itoa(i))
	}
	if _, err := NormalizeIgnoreDirs(strings.Join(list, "\n")); err == nil {
		t.Error("more than the entry cap was accepted")
	}
	if _, err := NormalizeIgnoreDirs(strings.Repeat("y", MaxIgnoreDirsChars+1)); err == nil {
		t.Error("an over-long list was accepted")
	}
}

func TestIgnoreDirsMatching(t *testing.T) {
	g := parseIgnoreDirs("Sample\n24bit母带精品2/Stockfisch\n备份")
	if g.empty() {
		t.Fatal("a parsed list reported itself empty")
	}
	for _, tc := range []struct {
		rel string
		dir bool
	}{
		{"Sample", true},
		{"sample", true},
		{"音乐/Sample", true},
		{"a/b/备份/深层", true},
		{"24bit母带精品2/Stockfisch", true},
		{"24bit母带精品2", false},
		{"别的/Stockfisch", false},
		{"Samples", false},
		{"Sample.flac", false},
		{"", false},
		{".", false},
		{"/", false},
	} {
		if got := g.dir(tc.rel); got != tc.dir {
			t.Errorf("dir(%q) = %v, want %v", tc.rel, got, tc.dir)
		}
	}
	for _, tc := range []struct {
		rel   string
		ignrd bool
	}{
		{"Sample/preview.flac", true},
		{"音乐/Sample/deep/preview.dsf", true},
		{"24bit母带精品2/Stockfisch/album/01.dsf", true},
		{"24bit母带精品2/别的专辑/01.dsf", false},
		{"Sample.flac", false},
		{"顶层.dsf", false},
	} {
		if got := g.file(tc.rel); got != tc.ignrd {
			t.Errorf("file(%q) = %v, want %v", tc.rel, got, tc.ignrd)
		}
	}
	var none ignoreDirs
	if !none.empty() || none.dir("Sample") || none.file("Sample/a.flac") {
		t.Error("the zero value must match nothing")
	}
	if p := parseIgnoreDirs(""); !p.empty() {
		t.Error("an empty column must match nothing")
	}
}
