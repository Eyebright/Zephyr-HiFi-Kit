package localaudio

// goneWatcher state-machine tests (T13). These pin the polling half of the
// Windows device-removal watch without touching any audio API: the platform
// file injects a presence probe, and everything observable — fire-once,
// idempotent stop, silence after stop — is decided here.

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoneWatcherFiresOnceWhenDeviceVanishes(t *testing.T) {
	var alive atomic.Bool
	alive.Store(true)
	var probes atomic.Int64
	var mu sync.Mutex
	fired := 0
	w := startGoneWatcher(5*time.Millisecond,
		func() bool { probes.Add(1); return alive.Load() },
		func() { mu.Lock(); fired++; mu.Unlock() })
	defer w.stop()
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	firedEarly := fired
	mu.Unlock()
	if firedEarly != 0 {
		t.Fatal("the watcher fired while the device was present")
	}
	alive.Store(false)
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := fired
		mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fired = %d, want exactly 1", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	before := probes.Load()
	time.Sleep(50 * time.Millisecond)
	if after := probes.Load(); after != before {
		t.Fatalf("the watcher kept polling after the report: %d -> %d probes", before, after)
	}
	mu.Lock()
	defer mu.Unlock()
	if fired != 1 {
		t.Fatalf("fired = %d, want the report to stay a single event", fired)
	}
}

func TestGoneWatcherStopIsSilentAndIdempotent(t *testing.T) {
	var alive atomic.Bool
	alive.Store(true)
	var fired atomic.Int32
	w := startGoneWatcher(5*time.Millisecond, func() bool { return alive.Load() },
		func() { fired.Add(1) })
	// Stopping twice (Close plus a second teardown path) must not panic and
	// must wait for the poll goroutine to leave before returning.
	w.stop()
	w.stop()
	alive.Store(false)
	time.Sleep(50 * time.Millisecond)
	if n := fired.Load(); n != 0 {
		t.Fatalf("a stopped watcher reported %d disappearances", n)
	}
}

func TestGoneWatcherZeroIntervalGetsABackoff(t *testing.T) {
	// interval <= 0 falls back to the 2s default instead of hot-spinning the
	// probe; a live-device run with a bogus interval must stay quiet.
	var fired atomic.Int32
	var probes atomic.Int64
	w := startGoneWatcher(0, func() bool { probes.Add(1); return true },
		func() { fired.Add(1) })
	defer w.stop()
	time.Sleep(50 * time.Millisecond)
	if n := probes.Load(); n > 1 {
		t.Fatalf("a zero interval polled %d times in 50ms, want the 2s fallback", n)
	}
	if n := fired.Load(); n != 0 {
		t.Fatalf("fired = %d while the probe reports the device alive", n)
	}
}
