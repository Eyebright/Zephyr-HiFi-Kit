package core

import (
	"context"
	"testing"
	"time"

	"hifihub/agent/internal/config"
)

// newTestCore builds an unregistered core: every sleep call resolves the device
// key locally without touching (unreachable) management APIs.
func newTestCore(t *testing.T) *Core {
	t.Helper()
	cfg := config.Config{ServerURL: "http://127.0.0.1:1", DataDir: t.TempDir(), Alias: "sleep-test"}
	c, err := newCore(cfg, "test-machine-id")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// T15: the terminal's local sleep deadline overrides the server timer, dedupes
// per device_key, and still fires when the server is unreachable. The test core
// is never registered, which is exactly the offline shape: sleepKey falls back
// to "" and no server call is attempted.

func TestLocalSleepArmsAndValidates(t *testing.T) {
	c := newTestCore(t)
	if _, err := c.SetSleepTimer(context.Background(), 0); err != ErrSleepMinutes {
		t.Fatalf("minutes=0 = %v want ErrSleepMinutes", err)
	}
	if _, err := c.SetSleepTimer(context.Background(), sleepMaxMinutes+1); err != ErrSleepMinutes {
		t.Fatalf("over-max = %v want ErrSleepMinutes", err)
	}
	stopAt, err := c.SetSleepTimer(context.Background(), 30)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Now().Add(29 * time.Minute)
	if got := time.Unix(stopAt, 0); got.Before(want) || got.After(time.Now().Add(31*time.Minute)) {
		t.Fatalf("stop_at = %v, want ~now+30m", got)
	}
	c.sleepMu.Lock()
	armed := c.sleepStop[""]
	n := len(c.sleepTimers)
	c.sleepMu.Unlock()
	if armed != stopAt || n != 1 {
		t.Fatalf("timer not armed for the key: %d %d", armed, n)
	}
}

func TestLocalSleepDedupesPerDeviceKey(t *testing.T) {
	c := newTestCore(t)
	first, err := c.SetSleepTimer(context.Background(), 15)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.SetSleepTimer(context.Background(), 45)
	if err != nil {
		t.Fatal(err)
	}
	if second <= first {
		t.Fatalf("rearming must move the deadline: %d -> %d", first, second)
	}
	c.sleepMu.Lock()
	defer c.sleepMu.Unlock()
	if len(c.sleepStop) != 1 || len(c.sleepTimers) != 1 {
		t.Fatalf("rearming stacked timers: %v %d", c.sleepStop, len(c.sleepTimers))
	}
	if c.sleepStop[""] != second {
		t.Fatalf("dedup kept the old deadline: %v", c.sleepStop)
	}
}

func TestLocalSleepFiresStopsAndForgets(t *testing.T) {
	c := newTestCore(t)
	stopped := 0
	c.sleepStopFn = func() error { stopped++; return nil }
	if _, err := c.SetSleepTimer(context.Background(), 60); err != nil {
		t.Fatal(err)
	}
	c.sleepMu.Lock()
	timer := c.sleepTimers[""]
	c.sleepMu.Unlock()
	if timer == nil || !timer.Stop() {
		// Stop() returns false if it already fired or was stopped; disarm manually
		// so the deadline can only be reached through fireSleep below.
		if timer != nil {
			timer.Stop()
		}
	}
	// Offline guarantee: the core was never registered, yet firing is purely
	// local and must stop playback.
	c.fireSleep("")
	if stopped != 1 {
		t.Fatalf("fire did not stop playback: %d", stopped)
	}
	c.sleepMu.Lock()
	empty := len(c.sleepStop) == 0 && len(c.sleepTimers) == 0
	c.sleepMu.Unlock()
	if !empty {
		t.Fatal("fired timers were not forgotten")
	}
	// A second fire on the gone deadline is harmless.
	c.fireSleep("")
	if stopped != 1 {
		t.Fatalf("re-fire re-stopped playback: %d", stopped)
	}
}

func TestLocalSleepCancelClears(t *testing.T) {
	c := newTestCore(t)
	stopped := 0
	c.sleepStopFn = func() error { stopped++; return nil }
	if _, err := c.SetSleepTimer(context.Background(), 20); err != nil {
		t.Fatal(err)
	}
	if err := c.CancelSleep(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.sleepMu.Lock()
	empty := len(c.sleepStop) == 0 && len(c.sleepTimers) == 0
	c.sleepMu.Unlock()
	if !empty {
		t.Fatal("cancel left the deadline behind")
	}
	time.Sleep(50 * time.Millisecond)
	if stopped != 0 {
		t.Fatal("cancelled timer still fired")
	}
	// Cancelling when nothing is armed is a no-op success.
	if err := c.CancelSleep(context.Background()); err != nil {
		t.Fatalf("cancel while off: %v", err)
	}
}

func TestSleepStatePrefersLocal(t *testing.T) {
	c := newTestCore(t)
	if st := c.SleepState(context.Background()); st.StopAt != 0 || st.Source != "" {
		t.Fatalf("fresh core reports a deadline: %+v", st)
	}
	stopAt, err := c.SetSleepTimer(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	st := c.SleepState(context.Background())
	if st.LocalStopAt != stopAt || st.StopAt != stopAt || st.Source != "local" {
		t.Fatalf("local timer not preferred: %+v", st)
	}
	if err := c.CancelSleep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := c.SleepState(context.Background()); st.StopAt != 0 || st.Source != "" {
		t.Fatalf("after cancel: %+v", st)
	}
}
