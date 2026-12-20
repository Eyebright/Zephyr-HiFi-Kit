//go:build windows

package localaudio

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"hifihub/zat"
)

func TestWaveOutHardwareProbe(t *testing.T) {
	if os.Getenv("HIFIHUB_TEST_WAVEOUT") != "1" {
		t.Skip("set HIFIHUB_TEST_WAVEOUT=1 to test the system output device")
	}
	sink, err := New(Open{Format: zat.S16LE, Rate: 96000, Channels: 2, Volume: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	if err := sink.Write(make([]byte, 48000)); err != nil {
		t.Fatal(err)
	}
	waitPosition(t, sink, 12000)
	if err := sink.Pause(); err != nil {
		t.Fatal(err)
	}
	before, err := sink.Position()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	after, err := sink.Position()
	if err != nil || after != before {
		t.Fatalf("paused position moved from %d to %d: %v", before, after, err)
	}
	if err := sink.Resume(); err != nil {
		t.Fatal(err)
	}
	sink.Reset()
	if pos, err := sink.Position(); err != nil || pos != 0 {
		t.Fatalf("position after reset = %d, %v", pos, err)
	}
	const blocks = 18
	started := time.Now()
	for i := 0; i < blocks; i++ {
		if err := sink.Write(make([]byte, 64<<10)); err != nil {
			t.Fatal(err)
		}
	}
	queued := time.Since(started)
	waitPosition(t, sink, blocks*16384)
	if elapsed := time.Since(started); elapsed > 3300*time.Millisecond {
		t.Fatalf("buffered playback took %v for 3.072 seconds of PCM", elapsed)
	}
	t.Logf("queued in %v, played in %v", queued, time.Since(started))
	written := make(chan error, 1)
	go func() {
		for i := 0; i < 32; i++ {
			if err := sink.Write(make([]byte, 480000)); err != nil {
				written <- err
				return
			}
		}
		written <- nil
	}()
	deadline := time.Now().Add(time.Second)
	for {
		pos, err := sink.Position()
		if err != nil {
			t.Fatal(err)
		}
		if pos > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("silent playback did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	closed := make(chan error, 1)
	go func() { closed <- sink.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not unblock the active write")
	}
	if err := <-written; !errors.Is(err, ErrStopped) {
		t.Fatalf("write after close = %v", err)
	}
}

func waitPosition(t *testing.T, sink Sink, want uint64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		pos, err := sink.Position()
		if err != nil {
			t.Fatal(err)
		}
		if pos == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("position = %d, want %d", pos, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestWaveOutStarvationDetection covers the underrun heuristic without audio
// hardware: the state fields alone decide, so they are set by hand exactly as
// Write and reap leave them.
func TestWaveOutStarvationDetection(t *testing.T) {
	newTestSink := func() *waveOutSink {
		s := &waveOutSink{align: 4, rate: 48000, slots: make(chan struct{}, waveBufferCount)}
		// Write takes one slot before the check, leaving count-1 free.
		for i := 0; i < waveBufferCount-1; i++ {
			s.slots <- struct{}{}
		}
		return s
	}
	cases := []struct {
		name    string
		setup   func(s *waveOutSink)
		starved bool
	}{
		{"fresh stream has not fed yet", func(s *waveOutSink) {}, false},
		{"every buffer consumed after feed", func(s *waveOutSink) { s.primed = true }, true},
		{"work still queued", func(s *waveOutSink) {
			s.primed = true
			s.queued = []*queuedWaveBuffer{{pcm: make([]byte, 8)}}
			s.queuedBytes = 8
		}, false},
		{"a buffer is still in flight", func(s *waveOutSink) {
			s.primed = true
			s.slots <- struct{}{}
		}, false},
		{"paused drain is not starvation", func(s *waveOutSink) { s.primed = true; s.paused = true }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestSink()
			tc.setup(s)
			if got := s.starvedLocked(); got != tc.starved {
				t.Fatalf("starvedLocked() = %v, want %v", got, tc.starved)
			}
		})
	}
}

func TestWaveOutBufferMS(t *testing.T) {
	s := &waveOutSink{align: 4, rate: 48000, slots: make(chan struct{}, waveBufferCount)}
	if got := s.BufferMS(); got != 0 {
		t.Fatalf("empty buffer = %d ms", got)
	}
	// One second of 48 kHz stereo S16LE.
	s.queuedBytes = 48000 * 4
	if got := s.BufferMS(); got != 1000 {
		t.Fatalf("one second of PCM = %d ms", got)
	}
	s.closed = true
	if got := s.BufferMS(); got != 0 {
		t.Fatalf("closed sink still reports %d ms", got)
	}
	s.closed = false
	s.underruns = 3
	if got := s.Underruns(); got != 3 {
		t.Fatalf("Underruns() = %d, want 3", got)
	}
}

// TestWaveOutGoneStateMachine covers the T13 device-removal half of the sink
// without audio hardware: the poll/watch probe and the winmm errno map both
// funnel into markGone, and every write path from there reports a wrapped
// ErrDeviceGone instead of blocking forever on a dead device.
func TestWaveOutGoneStateMachine(t *testing.T) {
	newGoneSink := func() *waveOutSink {
		reaperDone := make(chan struct{})
		close(reaperDone) // no reap goroutine runs on a hand-built sink
		return &waveOutSink{
			align: 4, rate: 48000, devLabel: "USB DAC",
			slots: make(chan struct{}, waveBufferCount), closedCh: make(chan struct{}),
			goneCh: make(chan struct{}), reaperDone: reaperDone,
		}
	}
	// The winmm codes that mean "this index is no longer a device".
	if !waveOutGoneCode(mmsysNotEnabled) || !waveOutGoneCode(mmsysNoDriver) {
		t.Fatal("NOTENABLED/NODRIVER must read as a gone device")
	}
	if waveOutGoneCode(0) || waveOutGoneCode(5) {
		t.Fatal("only the removal codes may read as gone")
	}
	// The machine mapper has no index to vanish; the write error surfaces it.
	if !waveOutDeviceAlive(waveMapper) {
		t.Fatal("the mapper route must always count as alive")
	}

	s := newGoneSink()
	// markGone is idempotent: a second report (poll plus late write error)
	// must not double-close the wake channel.
	s.markGone()
	s.markGone()
	select {
	case <-s.goneCh:
	default:
		t.Fatal("markGone did not wake the parked writers")
	}
	err := s.Write(make([]byte, 4800))
	if !errors.Is(err, ErrDeviceGone) {
		t.Fatalf("write after the removal = %v, want ErrDeviceGone", err)
	}
	if !strings.Contains(err.Error(), "USB DAC") {
		t.Fatalf("the report must name the vanished output: %v", err)
	}
	// A writer parked for a free buffer slot wakes on the removal instead of
	// blocking until Close.
	s = newGoneSink()
	done := make(chan error, 1)
	go func() { done <- s.Write(make([]byte, 4800)) }()
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("write returned before the removal: %v", err)
	default:
	}
	s.markGone()
	select {
	case err := <-done:
		if !errors.Is(err, ErrDeviceGone) {
			t.Fatalf("parked write after the removal = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("markGone did not release the parked write")
	}
	// Close still works on a sink already marked gone (nil watcher included).
	if err := s.Close(); err != nil {
		t.Fatalf("close after the removal = %v", err)
	}
}
