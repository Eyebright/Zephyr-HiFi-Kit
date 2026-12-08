package dsp

import (
	"errors"
	"math"
	"strings"
	"testing"

	"hifihub/zat"
)

func TestValidPresetName(t *testing.T) {
	for _, name := range []string{"书房 + 低音", strings.Repeat("曲", MaxPresetNameRunes), "a"} {
		if !ValidPresetName(name) {
			t.Errorf("ValidPresetName(%q) = false, want true", name)
		}
	}
	// Runes, not bytes: 40 CJK characters fit, 41 do not, and padding is trimmed before counting.
	if ValidPresetName(strings.Repeat("曲", MaxPresetNameRunes+1)) {
		t.Error("a name longer than the bound was accepted")
	}
	// Padding is trimmed before counting, so whitespace around a short name cannot fail a save.
	if !ValidPresetName(strings.Repeat(" ", MaxPresetNameRunes+1) + "曲") {
		t.Error("padding that trims back inside the bound was rejected")
	}
	for _, name := range []string{"", "   ", "曲线\n换行", "tab\there", "bell\x07"} {
		if ValidPresetName(name) {
			t.Errorf("ValidPresetName(%q) = true, want false", name)
		}
	}
}

func TestNormalizeSavedClampsAndRoundTrips(t *testing.T) {
	bands := make([]float64, BandCount)
	for i := range bands {
		bands[i] = float64(i-i/2) * 40 // far outside what the engine allows
	}
	cfg := Config{Enabled: true, Preamp: 90, Bands: bands, Mode: "graphic"}
	saved, err := NormalizeSaved(" p1 ", "  书房  ", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID != "p1" || saved.Name != "书房" {
		t.Fatalf("identity not trimmed: %+v", saved)
	}
	if saved.Preamp != 6 {
		t.Fatalf("preamp = %v, want the +6 ceiling", saved.Preamp)
	}
	if len(saved.Bands) != BandCount {
		t.Fatalf("bands = %d, want %d", len(saved.Bands), BandCount)
	}
	for i, g := range saved.Bands {
		if g < -12 || g > 12 {
			t.Fatalf("band %d gain = %v, outside ±12", i, g)
		}
	}
	// Reading the row back is what the sliders do: same curve, and never a switch flipped.
	back := saved.Config()
	if back.Enabled {
		t.Fatal("applying a preset switched EQ on")
	}
	if back.Preamp != saved.Preamp || len(back.Bands) != len(saved.Bands) {
		t.Fatalf("round trip changed the curve: %+v", back)
	}
	for i := range back.Bands {
		if back.Bands[i] != saved.Bands[i] {
			t.Fatalf("band %d round trip = %v, want %v", i, back.Bands[i], saved.Bands[i])
		}
	}
	if saved.View().User != true {
		t.Fatal("a stored curve must be offered for deletion")
	}
	if _, err := NormalizeSaved("p2", "", cfg); !errors.Is(err, ErrPresetName) {
		t.Fatalf("empty name error = %v, want ErrPresetName", err)
	}
}

func TestSavedPresetCurveIsTheCurveItStores(t *testing.T) {
	// A named curve has to behave like the sliders that drew it: the response the engine reports for
	// a saved preset must match the response for the same gains typed by hand.
	cfg := Config{Enabled: true, Preamp: -2, Bands: []float64{6, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, -4, 0}, Mode: "graphic"}
	saved, err := NormalizeSaved("warm", "暖声", cfg)
	if err != nil {
		t.Fatal(err)
	}
	stored := NewEngine(Config{Enabled: true, Preset: saved.ID, Preamp: saved.Preamp, Bands: saved.Bands, Mode: saved.Mode}, 48000, 2, zat.S32LE, false)
	if got := stored.ResponseAt(BandCenters[0]); math.Abs(got-(6-2)) > 0.15 {
		t.Fatalf("saved curve at 25 Hz = %v dB, want the band gain plus preamp", got)
	}
	if got := stored.ResponseAt(BandCenters[14]); math.Abs(got-(-4-2)) > 0.15 {
		t.Fatalf("saved curve at 16 kHz = %v dB, want the band gain plus preamp", got)
	}
	// Reading the row back is the console's "pick a preset" path, and the device's own switch is what
	// decides whether the curve touches PCM: an off device stays byte-transparent.
	disabled := NewEngine(saved.Config(), 48000, 2, zat.S32LE, false)
	if disabled.Enabled() {
		t.Fatal("a stored curve must not arrive enabled")
	}
	in := sineS32(1000, 48000, 0.5, 2048)
	out := append([]byte(nil), in...)
	disabled.Process(out)
	if string(out) != string(in) {
		t.Fatal("applying a preset shaped audio while the device's EQ was off")
	}
}

func TestBuiltInViewsMatchTheReferenceTable(t *testing.T) {
	views := BuiltInViews()
	if len(views) != len(Presets) {
		t.Fatalf("views = %d, table = %d", len(views), len(Presets))
	}
	for i, v := range views {
		p := Presets[i]
		if v.ID != p.ID || v.NameZH != p.NameZH || v.NameEN != p.NameEN {
			t.Fatalf("view %d = %+v, want %+v", i, v, p)
		}
		if v.User {
			t.Errorf("reference curve %s must not be offered for deletion", v.ID)
		}
		if len(v.Bands) != BandCount {
			t.Errorf("reference curve %s carries %d gains, want %d", v.ID, len(v.Bands), BandCount)
		}
	}
	// "custom" is the console's own marker, not a curve; the panel appends it and would show it twice.
	for _, v := range views {
		if v.ID == "custom" {
			t.Fatal("BuiltInViews leaked the custom marker")
		}
	}
}
