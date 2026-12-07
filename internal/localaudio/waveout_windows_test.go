//go:build windows

package localaudio

import (
	"errors"
	"os"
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
