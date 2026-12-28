package usbfs

import "testing"

// p441 is the geometry a 44.1 kHz stereo S16 stream sees on a high-speed bus:
// 5.5125 samples per microframe, so the nominal schedule alternates and the
// feedback pacer has to keep the alternation plus the device's own drift.
func p441() Geometry {
	return Geometry{Rate: 44100, Channels: 2, Subslot: 2, FramesPerSecond: 8000}
}

func TestPacerWithoutReadingsMatchesGeometry(t *testing.T) {
	g := p441()
	p := NewPacer(g)
	for _, from := range []int{0, 1, 7, 500, 9999} {
		want := g.WindowSizes(from, 16) // bytes per frame
		got := p.WindowSamples(from, 16)
		for i := range want {
			if got[i]*g.SampleBytes() != want[i] {
				t.Fatalf("from %d frame %d: pacer %d, geometry %d", from, i, got[i], want[i])
			}
		}
	}
}

func TestPacerTelescopesNoRoundingDrift(t *testing.T) {
	g := p441()
	p := NewPacer(g)
	nom := p.Nominal()
	// A steady +30 ppm device clock, refreshed every 8 microframes.
	for f := 100; f < 20000; f += 8 {
		p.SetFeedback(f, uint64(nom+nom*30/1000000))
	}
	// The delivered sample count must sit within one sample of the exact
	// device-clock integral over the same span.
	want := float64(nom+nom*30/1000000) * 19900 / 65536.0
	sb := g.SampleBytes()
	sizes, _ := p.WindowBytes(100, 19900)
	total := 0
	prev := sizes[0]
	for _, s := range sizes {
		if s%sb != 0 {
			t.Fatalf("frame size %d is not a whole sample frame of %d bytes", s, sb)
		}
		if s > prev+sb || s < prev-sb {
			t.Fatalf("frame sizes jump: %d after %d", s, prev)
		}
		if s < 5*sb || s > 6*sb {
			t.Fatalf("frame carries %d bytes, outside the ±1 sample envelope", s)
		}
		total += s / sb
		prev = s
	}
	if diff := float64(total) - want; diff > 1 || diff < -1 {
		t.Fatalf("drift after 19900 frames: %d samples vs exact %.1f", total, want)
	}
}

func TestPacerRejectsGlitchReadings(t *testing.T) {
	g := p441()
	p := NewPacer(g)
	nom := p.Nominal()
	before := p.WindowSamples(10, 4)
	p.SetFeedback(20, uint64(nom/2)) // absurd half-rate reading
	if p.Updates() != 0 || p.Ignored() != 1 {
		t.Fatalf("absurd reading accepted: updates %d ignored %d", p.Updates(), p.Ignored())
	}
	after := p.WindowSamples(10, 4)
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("ignored reading changed the schedule at frame %d", i)
		}
	}
	// A reading back in time is ignored too: the anchor must not rewind.
	p.SetFeedback(50, uint64(nom))
	p.SetFeedback(40, uint64(nom))
	if p.Ignored() != 2 {
		t.Fatalf("rewinding reading not ignored: ignored %d", p.Ignored())
	}
}

func TestPacerRampsInsteadOfStepping(t *testing.T) {
	g := Geometry{Rate: 48000, Channels: 2, Subslot: 2, FramesPerSecond: 8000}
	p := NewPacer(g)
	nom := p.Nominal() // exactly 6 samples per microframe
	// Step to +1% in one reading. Adjacent frames must not jump, and no frame
	// may carry more than a sample above the nominal integer rate.
	p.SetFeedback(1000, uint64(nom+nom/100))
	for round := 0; round < 40; round++ {
		p.SetFeedback(1000+8*(round+1), uint64(nom+nom/100))
	}
	sizes := p.WindowSamples(1000, 64)
	for i, s := range sizes {
		if s > 7 || s < 5 {
			t.Fatalf("frame %d carries %d samples, outside the ±1 envelope", i, s)
		}
		if i > 0 && (s > sizes[i-1]+1 || s < sizes[i-1]-1) {
			t.Fatalf("sizes jump between frames %d and %d", i-1, i)
		}
	}
}

func TestPacerWindowBytesScalesBySampleWidth(t *testing.T) {
	g := Geometry{Rate: 96000, Channels: 2, Subslot: 4, FramesPerSecond: 8000}
	p := NewPacer(g)
	sizes, total := p.WindowBytes(0, 8)
	wantTotal := 0
	for _, s := range sizes {
		if s%8 != 0 {
			t.Fatalf("WindowBytes frame %d is not a whole 8-byte sample", s)
		}
		wantTotal += s
	}
	if total != wantTotal {
		t.Fatalf("WindowBytes total %d, want %d", total, wantTotal)
	}
	if total < 8*11*8 || total > 8*13*8 {
		t.Fatalf("WindowBytes total %d bytes for eight nominal 96 kHz windows", total)
	}
}
