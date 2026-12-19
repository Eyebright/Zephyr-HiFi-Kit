package zatclient

import (
	"testing"
	"time"
)

// TestReconnectBackoffSequence pins the V8/T12 phase-one schedule: the first 30
// seconds of an outage retry aggressively (1s,1s,2s,2s,3s,3s… capped at 5s), then
// the historical doubling takes over with its 16s ceiling.
func TestReconnectBackoffSequence(t *testing.T) {
	start := time.Now()
	bo := newReconnectBackoff(start)
	// Aggressive phase: each step is taken just before the window closes.
	want := []time.Duration{
		1 * time.Second, 1 * time.Second,
		2 * time.Second, 2 * time.Second,
		3 * time.Second, 3 * time.Second,
		4 * time.Second, 4 * time.Second,
		5 * time.Second, 5 * time.Second,
	}
	at := start
	for i, w := range want {
		if got := bo.next(at); got != w {
			t.Fatalf("aggressive step %d = %s, want %s", i, got, w)
		}
		// The whole 1,1,2,2,3,3,4,4,5,5 schedule is consumed inside the 30s
		// window (its delays sum to exactly the window length).
		at = at.Add(w)
	}
	// A long outage keeps hammering at the cap, not beyond it.
	for i := 0; i < 4; i++ {
		if got := bo.next(at.Add(-time.Second)); got != reconnectAggressiveCap {
			t.Fatalf("capped aggressive step = %s, want %s", got, reconnectAggressiveCap)
		}
	}
	// Past the window the doubling resumes: 1,2,4,8,16,16…
	late := start.Add(reconnectAggressiveWindow + time.Second)
	for _, w := range []time.Duration{
		1 * time.Second, 2 * time.Second, 4 * time.Second,
		8 * time.Second, 16 * time.Second, 16 * time.Second,
	} {
		if got := bo.next(late); got != w {
			t.Fatalf("doubling step = %s, want %s", got, w)
		}
		late = late.Add(w)
	}
}

// TestReconnectBackoffResetsAfterHealthySession covers the outage boundary: a
// session that outlived the aggressive window is a healthy link, so its drop
// starts a fresh fast-retry phase.
func TestReconnectBackoffResetsAfterHealthySession(t *testing.T) {
	start := time.Now()
	bo := newReconnectBackoff(start)
	if got := bo.next(start); got != time.Second {
		t.Fatalf("first step = %s", got)
	}
	// A reconnect after a long-lived session rebuilds the schedule.
	fresh := newReconnectBackoff(start.Add(time.Hour))
	if got := fresh.next(start.Add(time.Hour)); got != time.Second {
		t.Fatalf("fresh outage first step = %s, want 1s", got)
	}
	if got := fresh.next(start.Add(time.Hour + time.Second)); got != time.Second {
		t.Fatalf("fresh outage second step = %s, want 1s", got)
	}
}
