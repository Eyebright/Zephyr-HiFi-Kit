package zatserver

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"net"
	"testing"

	"hifihub/server/internal/decode"
	"hifihub/zat"
)

func makeSinePCM(format zat.Format, rate, channels int, freq, amp float64, frames int) []byte {
	bps := format.BytesPerSample()
	out := make([]byte, frames*channels*bps)
	for i := 0; i < frames; i++ {
		v := amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))
		for ch := 0; ch < channels; ch++ {
			off := (i*channels + ch) * bps
			switch format {
			case zat.S16LE:
				binary.LittleEndian.PutUint16(out[off:off+2], uint16(int16(math.Round(v*32767))))
			case zat.S24LE:
				n := int32(math.Round(v * 8388607))
				out[off] = byte(n)
				out[off+1] = byte(n >> 8)
				out[off+2] = byte(n >> 16)
			case zat.S32LE:
				binary.LittleEndian.PutUint32(out[off:off+4], uint32(int32(math.Round(v*2147483647))))
			}
		}
	}
	return out
}

func feedTone(a *spectrumAnalyzer, format zat.Format, rate, channels int, freq float64, rounds int) {
	chunk := makeSinePCM(format, rate, channels, freq, 0.8, 4096)
	for i := 0; i < rounds; i++ {
		a.Feed(chunk)
	}
}

func bandCenter(rate int, index int) float64 {
	analysisRate := rate
	factor := 1
	for analysisRate > 48000 {
		factor++
		analysisRate = rate / factor
	}
	maxFreq := math.Min(spectrumMaxHz, 0.45*float64(analysisRate))
	minFreq := spectrumMinHz
	if maxFreq <= minFreq*2 {
		minFreq = maxFreq / 8
	}
	return minFreq * math.Pow(maxFreq/minFreq, (float64(index)+0.5)/float64(SpectrumBandCount))
}

func peakBand(bands []float64) int {
	peak := 0
	for i, v := range bands {
		if v > bands[peak] {
			peak = i
		}
	}
	return peak
}

func assertPeakNear(t *testing.T, bands []float64, rate int, freq float64) {
	t.Helper()
	if len(bands) != SpectrumBandCount {
		t.Fatalf("bands = %d, want %d", len(bands), SpectrumBandCount)
	}
	peak := peakBand(bands)
	center := bandCenter(rate, peak)
	ratio := center / freq
	if ratio < 0.72 || ratio > 1.38 {
		t.Fatalf("peak band %d center %.1f Hz does not match tone %.1f Hz: %v", peak, center, freq, bands)
	}
	if bands[peak] < 0.75 {
		t.Fatalf("peak band %d = %.3f, want strong tone: %v", peak, bands[peak], bands)
	}
}

func TestSpectrumAnalyzerTracksToneFrequency(t *testing.T) {
	low := newSpectrumAnalyzer(48000, 2, zat.S16LE)
	if low == nil {
		t.Fatal("analyzer not built for PCM")
	}
	feedTone(low, zat.S16LE, 48000, 2, 1000, 12)
	snap := low.Snapshot()
	if snap.Seq < 10 {
		t.Fatalf("seq = %d, analyzer did not update at the expected rate", snap.Seq)
	}
	if snap.Level < 0.4 {
		t.Fatalf("level = %.3f, want a loud tone", snap.Level)
	}
	for i, v := range snap.Bands {
		if v < 0 || v > 1 || math.IsNaN(v) {
			t.Fatalf("band %d out of range: %.3f", i, v)
		}
	}
	assertPeakNear(t, snap.Bands, 48000, 1000)

	high := newSpectrumAnalyzer(48000, 2, zat.S16LE)
	feedTone(high, zat.S16LE, 48000, 2, 5000, 12)
	highSnap := high.Snapshot()
	assertPeakNear(t, highSnap.Bands, 48000, 5000)
	if peakBand(highSnap.Bands) <= peakBand(snap.Bands) {
		t.Fatalf("5 kHz peak band %d did not move above 1 kHz peak band %d", peakBand(highSnap.Bands), peakBand(snap.Bands))
	}

	// 96 kHz S24_LE is decimated to a 48 kHz analysis rate and decoded correctly.
	decimated := newSpectrumAnalyzer(96000, 2, zat.S24LE)
	if decimated == nil || decimated.factor != 2 || decimated.analysisRate != 48000 {
		t.Fatalf("96 kHz analyzer = %+v", decimated)
	}
	feedTone(decimated, zat.S24LE, 96000, 2, 5000, 12)
	assertPeakNear(t, decimated.Snapshot().Bands, 96000, 5000)
}

func TestSpectrumAnalyzerSilenceDecaysToNeutral(t *testing.T) {
	silent := newSpectrumAnalyzer(44100, 2, zat.S16LE)
	silent.Feed(make([]byte, 44100*4))
	snap := silent.Snapshot()
	if snap.Level != 0 {
		t.Fatalf("silent input level = %.3f, want 0", snap.Level)
	}
	for i, v := range snap.Bands {
		if v != 0 {
			t.Fatalf("silent input band %d = %.3f, want 0", i, v)
		}
	}

	a := newSpectrumAnalyzer(48000, 2, zat.S16LE)
	feedTone(a, zat.S16LE, 48000, 2, 1000, 12)
	a.Feed(make([]byte, 48000*4*2))
	decayed := a.Snapshot()
	peak := peakBand(decayed.Bands)
	if decayed.Level > 0.05 || decayed.Bands[peak] > 0.08 {
		t.Fatalf("silence did not decay: level %.3f peak %.3f", decayed.Level, decayed.Bands[peak])
	}
}

func TestAttachSpectrumAnalyzerSkipsNonPCM(t *testing.T) {
	cases := []struct {
		name string
		ps   *playState
		want bool
	}{
		{"pcm", &playState{format: zat.S16LE, rate: 44100, channels: 2}, true},
		{"dop", &playState{format: zat.S16LE, rate: 44100, channels: 2, dop: true}, false},
		{"bitstream", &playState{format: zat.S16LE, rate: 44100, channels: 2, bitstream: decode.PCMFormat{Format: zat.S16LE, Rate: 48000, Channels: 2}}, false},
		{"bad format", &playState{format: "nope", rate: 44100, channels: 2}, false},
		{"no channels", &playState{format: zat.S16LE, rate: 44100}, false},
	}
	for _, tc := range cases {
		ps := tc.ps
		ps.attachSpectrumAnalyzer()
		if (ps.spectrum != nil) != tc.want {
			t.Fatalf("%s: spectrum=%v want %v", tc.name, ps.spectrum != nil, tc.want)
		}
	}
}

func TestProcessAudioFrameFeedsSpectrumAfterEQ(t *testing.T) {
	ps := &playState{format: zat.S16LE, rate: 48000, channels: 2}
	ps.attachSpectrumAnalyzer()
	if ps.spectrum == nil {
		t.Fatal("analyzer not attached")
	}
	chunk := makeSinePCM(zat.S16LE, 48000, 2, 1000, 0.8, 4096)
	for i := 0; i < 12; i++ {
		f := zat.AudioFrame(uint32(i), zat.AudioPayload{PTS: uint64(i * 4096), TrackID: "track-a", PCM: chunk})
		processAudioFrame(ps, f)
	}
	snap := ps.spectrum.Snapshot()
	assertPeakNear(t, snap.Bands, 48000, 1000)
}

func TestSpectrumDeviceReportsActivePausedAndInactive(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "spec-node", true)
	key := makeDeviceKey(nodeID, "default")
	if err := h.nodes.SetDeviceEnabled(nodeID, "default", true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ps := &playState{
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		sessionID: "session-spec", trackID: "track-spec", deviceKey: key,
		format: zat.S16LE, rate: 48000, channels: 2,
		resumeCh: make(chan struct{}), seekWake: make(chan struct{}),
	}
	ps.attachSpectrumAnalyzer()
	feedTone(ps.spectrum, zat.S16LE, 48000, 2, 1000, 12)
	server, client := net.Pipe()
	defer client.Close()
	e := &endpoint{nodeID: nodeID, conn: server, srv: h.srv, play: ps, caps: zat.Caps{MaxChannels: 2}}
	h.srv.mu.Lock()
	h.srv.conns[nodeID] = e
	h.srv.mu.Unlock()
	t.Cleanup(func() {
		h.srv.mu.Lock()
		if h.srv.conns[nodeID] == e {
			delete(h.srv.conns, nodeID)
		}
		h.srv.mu.Unlock()
	})

	st, err := h.srv.SpectrumDevice(nodeID, key)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || st.SessionID != "session-spec" || st.TrackID != "track-spec" || !st.Playing || st.Paused {
		t.Fatalf("active spectrum state = %+v", st)
	}
	if len(st.Bands) != SpectrumBandCount || st.Seq == 0 || st.Level <= 0 {
		t.Fatalf("spectrum payload missing data: %+v", st)
	}
	assertPeakNear(t, st.Bands, 48000, 1000)
	if st.Rate != 48000 || st.DeviceKey != key {
		t.Fatalf("spectrum metadata = %+v", st)
	}

	ps.mu.Lock()
	ps.paused = true
	ps.mu.Unlock()
	paused, err := h.srv.SpectrumDevice(nodeID, key)
	if err != nil {
		t.Fatal(err)
	}
	if !paused.Active || !paused.Paused || paused.Playing {
		t.Fatalf("paused spectrum state = %+v", paused)
	}
	if paused.TrackID != st.TrackID || len(paused.Bands) != len(st.Bands) || paused.Bands[peakBand(st.Bands)] != st.Bands[peakBand(st.Bands)] {
		t.Fatalf("paused state lost the analyzed shape: before %+v after %+v", st, paused)
	}

	e.mu.Lock()
	e.play = nil
	e.mu.Unlock()
	inactive, err := h.srv.SpectrumDevice(nodeID, key)
	if err != nil {
		t.Fatal(err)
	}
	if inactive.Active || inactive.SessionID != "" || len(inactive.Bands) != 0 {
		t.Fatalf("no-session spectrum state = %+v", inactive)
	}

	offlineID, _ := h.register(t, "spec-offline", true)
	offline, err := h.srv.SpectrumDevice(offlineID, makeDeviceKey(offlineID, "default"))
	if err != nil {
		t.Fatal(err)
	}
	if offline.Active || len(offline.Bands) != 0 {
		t.Fatalf("offline spectrum state = %+v", offline)
	}
	if _, err := h.srv.SpectrumDevice(nodeID, "bad-key"); !errors.Is(err, ErrInvalidDeviceKey) {
		t.Fatalf("invalid device key err = %v", err)
	}
}
