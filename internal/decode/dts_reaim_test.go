package decode

import (
	"io"
	"strings"
	"testing"

	"hifihub/zat"
)

// A surround disc whose terminal cannot take 24-bit output has to stay on the bitstream chain:
// the generic conversion asks ffmpeg for the file, ffmpeg believes the WAV header that promises
// 16-bit stereo, and the DAC receives the packed surround stream as if it were audio. These
// tests pin the re-aim seam that keeps the disc on its own decoder.

// stubBitstream is a bitstream source whose re-aim is observable without ffmpeg in the picture.
type stubBitstream struct {
	format  PCMFormat
	total   uint64
	aimed   []PCMFormat
	refuses PCMFormat
}

func (s *stubBitstream) Format() PCMFormat        { return s.format }
func (s *stubBitstream) TotalSamples() uint64     { return s.total }
func (s *stubBitstream) Read([]byte) (int, error) { return 0, io.EOF }
func (s *stubBitstream) Close() error             { return nil }
func (s *stubBitstream) Bitstream() bool          { return true }

func (s *stubBitstream) Reaim(target PCMFormat) (Decoder, error) {
	s.aimed = append(s.aimed, target)
	if target == s.refuses {
		return nil, io.ErrUnexpectedEOF
	}
	return &stubBitstream{format: target, total: s.total}, nil
}

func TestReaimThroughTheWindowKeepsItsBounds(t *testing.T) {
	inner := &stubBitstream{format: s24At(44100), total: 22127616}
	// The cue window of track 2 of the disc this path was written for.
	seg, err := segmentWindow(inner, 11700024, 22127616)
	if err != nil {
		t.Fatal(err)
	}
	want := PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2}
	nd, ok, err := Reaim(seg, want)
	if err != nil || !ok {
		t.Fatalf("Reaim on a bitstream window = (%v, %v), want it to answer", ok, err)
	}
	if nd.TotalSamples() != 22127616-11700024 {
		t.Errorf("window length after re-aim = %d, want the cue segment untouched", nd.TotalSamples())
	}
	if got := nd.Format(); got != want {
		t.Errorf("Format after re-aim = %+v, want %+v", got, want)
	}
	if len(inner.aimed) != 1 || inner.aimed[0] != want {
		t.Errorf("inner was aimed at %+v, want one call with %+v", inner.aimed, want)
	}
	// Bitstream-ness survives the wrapper, or the fallback ladder would take the generic path.
	if !IsBitstream(nd) {
		t.Error("the windowed bitstream decoder no longer reports itself as one")
	}
}

func TestReaimDeclinesForAPlainFile(t *testing.T) {
	// A file whose header can be trusted has nothing to re-aim: it stays on the existing
	// conversion path, and Reaim must say so instead of inventing an error.
	_, ok, err := Reaim(&stubPlain{format: s24At(44100)}, PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2})
	if ok || err != nil {
		t.Fatalf("Reaim on a plain decoder = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestReaimSurfacesTheRefusal(t *testing.T) {
	refused := PCMFormat{Format: zat.S16LE, Rate: 48000, Channels: 2}
	inner := &stubBitstream{format: s24At(44100), total: 1000, refuses: refused}
	_, ok, err := Reaim(inner, refused)
	if !ok || err == nil {
		t.Fatalf("Reaim = (%v, %v), want the refusal reported rather than routed around", ok, err)
	}
}

// stubPlain is a decoder for a file whose header is honest.
type stubPlain struct{ format PCMFormat }

func (s *stubPlain) Format() PCMFormat        { return s.format }
func (s *stubPlain) TotalSamples() uint64     { return 1000 }
func (s *stubPlain) Read([]byte) (int, error) { return 0, io.EOF }
func (s *stubPlain) Close() error             { return nil }

// TestDTSReaimRejectsImpossibleTargets pins the guards that run before a child is spawned, so a
// mis-negotiated contract fails loudly instead of seeking every track to the wrong offset.
func TestDTSReaimRejectsImpossibleTargets(t *testing.T) {
	d := &dtsDecoder{path: "a.wav", format: s24At(44100), total: 44100}
	for _, target := range []PCMFormat{
		{Format: zat.S16LE, Rate: 48000, Channels: 2},            // a different clock moves every position
		{Format: zat.S16LE, Rate: 44100, Channels: 6},            // the chain downmixes, it does not upmix
		{Format: zat.Format("F32_LE"), Rate: 44100, Channels: 2}, // float is what the +3 dB matrix lives in
	} {
		_, err := d.Reaim(target)
		if err == nil {
			t.Errorf("Reaim(%+v) accepted an impossible target", target)
			continue
		}
		if strings.Contains(err.Error(), "not found") {
			t.Errorf("Reaim(%+v) reached the spawn instead of refusing: %v", target, err)
		}
	}
}

// TestDTSReaimValidTargetReachesTheChain proves the guards do not also reject the contract the
// server's own sound card asks for; with no ffmpeg configured the failure has to be the missing
// binary, which is what the pointable error code is built from.
func TestDTSReaimValidTargetReachesTheChain(t *testing.T) {
	t.Setenv("HIFIHUB_FFMPEG", t.TempDir()+"/definitely-not-ffmpeg")
	d := &dtsDecoder{path: "a.wav", format: s24At(44100), total: 44100}
	_, err := d.Reaim(PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2})
	if err == nil {
		t.Skip("ffmpeg is available here, so the spawn legitimately succeeded")
	}
	for _, refused := range []string{"cannot be served at", "downmixes to 2 channels", "not packed PCM"} {
		if strings.Contains(err.Error(), refused) {
			t.Errorf("the 16-bit stereo target was refused by a guard: %v", err)
		}
	}
}
