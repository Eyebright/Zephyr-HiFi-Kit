package media

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// lrcStampHint matches the leading timestamp of a cached lyric line.
var lrcStampHint = regexp.MustCompile(`^\[\d{2}:\d{2}\.\d{3}\]`)

func TestSidecarLyricsPathPrefersPlainLRC(t *testing.T) {
	dir := t.TempDir()
	audio := filepath.Join(dir, "song.flac")
	if err := os.WriteFile(audio, []byte("fLaC"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"song.elrc", "song.ttml", "song.lrc"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, ok := SidecarLyricsPath(audio)
	if !ok || filepath.Base(got) != "song.lrc" {
		t.Fatalf("sidecar = %q %v, want the plain LRC to win", got, ok)
	}
	// Without it, TTML is the next documented spelling, then enhanced LRC.
	if err := os.Remove(filepath.Join(dir, "song.lrc")); err != nil {
		t.Fatal(err)
	}
	if got, _ := SidecarLyricsPath(audio); filepath.Base(got) != "song.ttml" {
		t.Fatalf("sidecar = %q, want the ttml file", got)
	}
	if err := os.Remove(filepath.Join(dir, "song.ttml")); err != nil {
		t.Fatal(err)
	}
	if got, _ := SidecarLyricsPath(audio); filepath.Base(got) != "song.elrc" {
		t.Fatalf("sidecar = %q, want the elrc file", got)
	}
	if err := os.Remove(filepath.Join(dir, "song.elrc")); err != nil {
		t.Fatal(err)
	}
	if _, ok := SidecarLyricsPath(audio); ok {
		t.Fatalf("no sidecar expected, got %q", got)
	}
	// Windows rips spell the extension in any case; the match must not care.
	if err := os.WriteFile(filepath.Join(dir, "SONG.LRC"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := SidecarLyricsPath(audio); !ok || !strings.EqualFold(filepath.Base(got), "SONG.LRC") {
		t.Fatalf("case-insensitive sidecar = %q %v", got, ok)
	}
}

func TestReadSidecarLyricsConvertsTTML(t *testing.T) {
	dir := t.TempDir()
	audio := filepath.Join(dir, "song.wav")
	if err := os.WriteFile(audio, []byte("RIFF"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := `<?xml version="1.0" encoding="UTF-8"?>
<tt xml:lang="en" xmlns="http://www.w3.org/ns/ttml">
 <body><div><p begin="00:00:12.500" end="00:00:16.000">蓝色屋顶</p></div></body>
</tt>`
	if err := os.WriteFile(filepath.Join(dir, "song.ttml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSidecarLyrics(audio, "")
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	if !strings.HasPrefix(got, "[00:12.500]蓝色屋顶") {
		t.Fatalf("converted sidecar = %q", got)
	}
	if !looksLikeSyncedLRC(got) {
		t.Fatalf("converted sidecar is not the shape the library parses: %q", got)
	}
}

func TestReadSidecarLyricsRejectsUnreadableTTML(t *testing.T) {
	dir := t.TempDir()
	audio := filepath.Join(dir, "song.wav")
	if err := os.WriteFile(audio, []byte("RIFF"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A truncated document is not lyrics: handing it to the LRC reader would show tags.
	if err := os.WriteFile(filepath.Join(dir, "song.ttml"), []byte("<tt><body><p begin="), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSidecarLyrics(audio, ""); !errors.Is(err, ErrNoLyrics) {
		t.Fatalf("err = %v, want ErrNoLyrics", err)
	}
}

func TestReadSidecarLyricsKeepsPlainLRCAsIs(t *testing.T) {
	dir := t.TempDir()
	audio := filepath.Join(dir, "song.wav")
	if err := os.WriteFile(audio, []byte("RIFF"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A UTF-8 BOM is what Windows lyric tools write; the reader must not show it.
	bom := string(rune(0xFEFF))
	raw := bom + "[00:01.00]你好\n[00:02.00]世界\n"
	if err := os.WriteFile(filepath.Join(dir, "song.lrc"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSidecarLyrics(audio, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "[00:01.00]你好") || strings.ContainsRune(got, 0xFEFF) {
		t.Fatalf("sidecar text = %q", got)
	}
}

func TestTTMLToLRCWordsAndUnits(t *testing.T) {
	doc := `<tt xmlns="http://www.w3.org/ns/ttml" tt:frameRate="25">
<body>
 <p begin="00:00:01.000" end="00:00:03.000">
  <span begin="00:00:01.000">I </span><span begin="00:00:01.600">wanna </span><span begin="00:00:02.200">be </span>
 </p>
 <p begin="2.5s">seconds offset</p>
 <p begin="1500ms">millis</p>
 <p begin="00:00:04:12">frames</p>
 <p>no timing at all</p>
</body></tt>`
	got, ok := TTMLToLRC(doc)
	if !ok {
		t.Fatalf("convert failed: %q", got)
	}
	for _, want := range []string{
		"[00:01.000]<00:01.000>I <00:01.600>wanna <00:02.200>be",
		"[00:02.500]seconds offset",
		"[00:01.500]millis",
		// 12 frames at 25fps is 480ms past the four second mark.
		"[00:04.480]frames",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "no timing at all") {
		t.Fatalf("an untimed paragraph must not be guessed:\n%s", got)
	}
}

func TestTTMLToLRCRejectsGarbage(t *testing.T) {
	for _, doc := range []string{"", "not xml at all", "<tt><body></body></tt>"} {
		if _, ok := TTMLToLRC(doc); ok {
			t.Fatalf("TTMLToLRC(%q) claimed success", doc)
		}
	}
}

func TestLyricsFileToLRCPreservesWordTiming(t *testing.T) {
	doc := `version: '1.0'
metadata:
  language: 'en'
lines:
- text: I wanna be alone
  start_ms: 3610
  end_ms: 6484
  words:
  - text: 'I '
    start_ms: 3610
  - text: 'wanna '
    start_ms: 4010
  - text: 'be alone'
    start_ms: 4610
- text: 下一句
  start_ms: 7000
`
	got, ok := LyricsFileToLRC(doc)
	if !ok {
		t.Fatalf("convert failed: %q", got)
	}
	want := "[00:03.610]<00:03.610>I <00:04.010>wanna <00:04.610>be alone\n[00:07.000]下一句\n"
	if got != want {
		t.Fatalf("converted =\n%q\nwant\n%q", got, want)
	}
}

func TestLyricsFileToLRCRefusesWhatItCannotRead(t *testing.T) {
	// A block scalar or a flow list is more YAML than this reader claims, so it must say
	// so and let the caller use the line-synced text instead.
	for _, doc := range []string{
		"lines:\n- text: >\n    folded\n",
		"lines: [{text: hi, start_ms: 1}]\n",
		"just a scalar\n",
	} {
		if _, ok := LyricsFileToLRC(doc); ok {
			t.Fatalf("LyricsFileToLRC(%q) claimed success", doc)
		}
	}
}

func TestNormalizeLyricsTextDispatch(t *testing.T) {
	if _, ok := NormalizeLyricsText("ttml", `<tt><body><p begin="00:00:01.000">x</p></body></tt>`); !ok {
		t.Fatal("ttml must convert")
	}
	if text, ok := NormalizeLyricsText("lrc", "[00:01.00]x"); !ok || text != "[00:01.00]x" {
		t.Fatalf("lrc must pass through: %q %v", text, ok)
	}
	if _, ok := NormalizeLyricsText("unknown", "x"); ok {
		t.Fatal("an unnamed format is not a lyric text this server can cache")
	}
}

// looksLikeSyncedLRC checks the two properties a converted sidecar must have for the
// library's single LRC parser to follow the song: a bracketed stamp per line and no
// leftover markup. The media package must not import the library, so the shape is
// asserted here instead of end to end.
func looksLikeSyncedLRC(text string) bool {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return false
	}
	if strings.ContainsAny(text, "<>") {
		return false
	}
	return lrcStampHint.MatchString(lines[0])
}
