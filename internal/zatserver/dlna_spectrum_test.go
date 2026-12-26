package zatserver

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/zat"
)

// The DLNA backdrop is fed from a shadow decode rather than the pull stream, so these tests drive
// analyzeDLNA directly and read the analyzer it publishes onto the session. They use a WAV tone,
// which the native decoder reads on every platform, so no ffmpeg is required to prove the feed.

// TestAnalyzeDLNAFeedsPositionPacedSpectrum proves the whole chain: a live session opens a decode,
// publishes an analyzer, and feeds it PCM paced to the position the device reports, so the curve
// carries the tone being heard.
func TestAnalyzeDLNAFeedsPositionPacedSpectrum(t *testing.T) {
	dir := t.TempDir()
	const (
		rate     = 44100
		freq     = 1000.0
		seconds  = 3
		frames   = rate * seconds
		fileName = "tone.wav"
	)
	wavPath := filepath.Join(dir, fileName)
	writeWAV(t, wavPath, rate, 2, 16, makeSinePCM(zat.S16LE, rate, 2, freq, 0.8, frames))

	track := library.Track{ID: "tone", Codec: "wav", Rate: rate, Channels: 2, DurationMS: seconds * 1000, TotalSamples: uint64(frames)}
	ctx, cancel := context.WithCancel(context.Background())
	ps := &playState{ctx: ctx, cancel: cancel, done: make(chan struct{}), sessionID: "s", trackID: track.ID}
	ds := &dlnaSession{track: track, rate: rate, total: uint64(frames), path: wavPath}
	ds.confirm(0, true, time.Now())

	analyzed := make(chan struct{})
	go func() { analyzeDLNA(ps, ds); close(analyzed) }()
	// Cancel and wait for the goroutine to release its file handle before t.TempDir removes the
	// tree; on Windows an open decoder is "used by another process" and the cleanup fails. Registered
	// after t.TempDir so it runs first (LIFO).
	t.Cleanup(func() { cancel(); <-analyzed })

	// The shadow decode follows the reported position, which advances with wall time, so the curve
	// needs a real play-through to reach enough frames for a stable peak. Poll with a generous bound
	// and assert once the analyzer has settled.
	deadline := time.Now().Add(5 * time.Second)
	for {
		ps.mu.Lock()
		spec := ps.spectrum
		ps.mu.Unlock()
		if spec != nil {
			snap := spec.Snapshot()
			if snap.Seq >= 10 && snap.Level > 0.4 {
				assertPeakNear(t, snap.Bands, rate, freq)
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("backdrop never tracked the tone: analyzer present=%v", spec != nil)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestAnalyzeDLNAStaysNeutralWithoutADecoder proves the curve is cosmetic: a track whose backdrop
// cannot be decoded — DSD, exactly as the ZAT path declines a bitstream — leaves the session without
// an analyzer instead of failing the play.
func TestAnalyzeDLNAStaysNeutralWithoutADecoder(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cases := []struct {
		name  string
		track library.Track
		path  string
		rate  int
	}{
		// DSD is refused inside openAnalysisDecoder, before any decoder or ffmpeg is touched.
		{"dsd", library.Track{ID: "dsd", Codec: "dsd", Rate: 88200, DurationMS: 1000}, filepath.Join(t.TempDir(), "missing.dsf"), 88200},
		// An empty path (a remote-only stream) and a zero session rate both short-circuit before the
		// decode, so neither reaches a codec that might otherwise fall back to ffmpeg.
		{"empty path", library.Track{ID: "nop", Codec: "mp3", Rate: 44100}, "", 44100},
		{"no rate", library.Track{ID: "nor", Codec: "mp3", Rate: 44100}, filepath.Join(t.TempDir(), "song.mp3"), 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ps := &playState{ctx: ctx, cancel: cancel, done: make(chan struct{}), trackID: tc.track.ID}
			ds := &dlnaSession{track: tc.track, rate: tc.rate, path: tc.path}
			ds.confirm(0, true, time.Now())
			done := make(chan struct{})
			go func() { analyzeDLNA(ps, ds); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("analyzeDLNA did not return for a track with no decode")
			}
			ps.mu.Lock()
			spec := ps.spectrum
			ps.mu.Unlock()
			if spec != nil {
				t.Fatal("backdrop stayed neutral expected, analyzer was attached")
			}
		})
	}
}

// TestAnalyzeDLNARepositionsToASoughtPosition drives the seek branch: a session confirmed partway
// into a track must not decode across the gap from zero, but land on the reported position and carry
// the curve from there. This is what keeps the backdrop honest after a device seek.
func TestAnalyzeDLNARepositionsToASoughtPosition(t *testing.T) {
	dir := t.TempDir()
	const (
		rate    = 44100
		freq    = 2000.0
		seconds = 6
		frames  = rate * seconds
	)
	wavPath := filepath.Join(dir, "seek.wav")
	writeWAV(t, wavPath, rate, 2, 16, makeSinePCM(zat.S16LE, rate, 2, freq, 0.8, frames))

	track := library.Track{ID: "seek", Codec: "wav", Rate: rate, Channels: 2, DurationMS: seconds * 1000, TotalSamples: uint64(frames)}
	ctx, cancel := context.WithCancel(context.Background())
	ps := &playState{ctx: ctx, cancel: cancel, done: make(chan struct{}), sessionID: "s", trackID: track.ID}
	ds := &dlnaSession{track: track, rate: rate, total: uint64(frames), path: wavPath}
	// Confirmed 4s in — well past the two-second drift window — so the first tick repositions.
	ds.confirm(uint64(rate*4), true, time.Now())

	analyzed := make(chan struct{})
	go func() { analyzeDLNA(ps, ds); close(analyzed) }()
	t.Cleanup(func() { cancel(); <-analyzed })

	deadline := time.Now().Add(5 * time.Second)
	for {
		ps.mu.Lock()
		spec := ps.spectrum
		ps.mu.Unlock()
		if spec != nil {
			snap := spec.Snapshot()
			if snap.Seq >= 8 && snap.Level > 0.4 {
				assertPeakNear(t, snap.Bands, rate, freq)
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("repositioned backdrop never tracked the tone")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestOpenAnalysisDecoderCoversTheServingShapes pins the format routing the coverage promise rests
// on: DSD is refused, a CUE segment the native decoder cannot read is refused rather than widened
// to the whole side, and a plain WAV decodes natively.
func TestOpenAnalysisDecoderCoversTheServingShapes(t *testing.T) {
	dir := t.TempDir()
	wavPath := filepath.Join(dir, "plain.wav")
	writeWAV(t, wavPath, 44100, 2, 16, makeSinePCM(zat.S16LE, 44100, 2, 440, 0.5, 44100))

	dec, err := openAnalysisDecoder(wavPath, library.Track{Codec: "wav", Rate: 44100, DurationMS: 1000})
	if err != nil {
		t.Fatalf("wav analysis decode: %v", err)
	}
	if dec == nil {
		t.Fatal("wav analysis decoder nil")
	}
	if pf := dec.Format(); pf.Rate != 44100 || pf.Channels != 2 || !pf.Format.Valid() {
		t.Fatalf("wav analysis format = %+v", pf)
	}
	_ = dec.Close()

	if _, err := openAnalysisDecoder(filepath.Join(dir, "x.dsf"), library.Track{Codec: "dsd", Rate: 88200}); err == nil {
		t.Fatal("DSD must stay neutral")
	}
	// A CUE segment of a format the native decoder cannot open has no bounded ffmpeg fallback here;
	// the file need not exist because the guard fires before any decoder is opened.
	cueTrack := library.Track{Codec: "mp3", Rate: 44100, CueStart: 44100, CueEnd: 88200, DurationMS: 1000}
	if _, err := openAnalysisDecoder(filepath.Join(dir, "album.mp3"), cueTrack); err == nil {
		t.Fatal("unbounded CUE segment must refuse the whole-side fallback")
	}
}
