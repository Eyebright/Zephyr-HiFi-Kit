package zatserver

import (
	"context"
	"testing"
	"time"

	"hifihub/zat"
)

// TestWaterLevelSplitsStagesAndFallsBack pins how a STATUS report lands on the
// endpoint: the split stages when the terminal publishes them, the legacy single
// number when it does not, and the drift measurement the pacing loop consumes.
func TestWaterLevelSplitsStagesAndFallsBack(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ps := &playState{ctx: ctx, sessionID: "s-1"}
	e := &endpoint{srv: &Server{}, play: ps, bytesPerMS: 176}

	e.acceptStatus(zat.Status{SessionID: "s-1", State: "playing", PTS: 4410,
		BufferMS: 420, QueueMS: 300, HwMS: 120, ClockPPM: 40}, time.Now())
	if e.queueMS != 300 || e.hwMS != 120 {
		t.Fatalf("stages not stored: queue=%d hw=%d", e.queueMS, e.hwMS)
	}
	if e.bufferMS != 420 {
		t.Fatalf("split total not carried: %d", e.bufferMS)
	}
	if e.clockPPM != 40 {
		t.Fatalf("drift report dropped: %d ppm", e.clockPPM)
	}

	// A terminal that only measures one number still drives the total.
	e.acceptStatus(zat.Status{SessionID: "s-1", State: "playing", PTS: 8820, BufferMS: 100}, time.Now())
	if e.queueMS != 0 || e.hwMS != 0 || e.bufferMS != 100 {
		t.Fatalf("legacy report not projected onto the total: %+v", e)
	}

	// A stale session must not touch the water level at all.
	e.acceptStatus(zat.Status{SessionID: "other", BufferMS: 900, QueueMS: 900}, time.Now())
	if e.bufferMS != 100 || e.queueMS != 0 {
		t.Fatalf("stale session rewrote the buffer: buffer=%d queue=%d", e.bufferMS, e.queueMS)
	}
}

// TestPaceElapsedTracksTerminalClock proves the drift term closes the loop: a
// slow terminal clock drains less audio than the server's wall clock advanced, so
// the in-flight estimate stays conservative. Small measurements are ignored and
// the correction is bounded, which is what keeps the gate from flapping.
func TestPaceElapsedTracksTerminalClock(t *testing.T) {
	for _, tt := range []struct {
		name string
		wall int64
		ppm  int
		want int64
	}{
		{"no drift", 1000, 0, 1000},
		{"deadband ignored", 1000, 9, 1000},
		{"negative deadband ignored", 1000, -9, 1000},
		{"slow clock", 1000, 100, 999},   // half gain => 50 ppm => 999.95
		{"fast clock", 1000, -100, 1000}, // rounds down toward the safe side
		{"clamped", 1000, 100_000, 999},  // capped at paceDriftCapPPM then halved
		{"no elapsed", 0, 500, 0},
		{"negative elapsed", -5, 500, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := paceElapsedMS(tt.wall, tt.ppm); got != tt.want {
				t.Fatalf("paceElapsedMS(%d, %d) = %d, want %d", tt.wall, tt.ppm, got, tt.want)
			}
		})
	}
	if got := paceElapsedMS(10_000, 300); got >= 10_000 {
		t.Fatalf("a slow clock must consume less than wall time: %d", got)
	}
	// The correction must never move the ceiling by enough to invert the gate.
	if trimmed := 10_000 - paceElapsedMS(10_000, 1_000_000); trimmed > paceMaxMS/5 {
		t.Fatalf("drift trim can outrun the ceiling: %d ms", trimmed)
	}
}

// TestPaceGateHysteresis checks the anti-oscillation band: once the pump is
// blocked at the ceiling it waits for the buffer to fall clearly below it, and a
// fresh STATUS re-decides from real data.
func TestPaceGateHysteresis(t *testing.T) {
	e := &endpoint{bytesPerMS: 1000, lastStatus: time.Now()}
	e.bufferMS = paceMaxMS + 20
	if e.paceAllows() {
		t.Fatal("pump allowed above the ceiling")
	}
	if !e.paceBlocked {
		t.Fatal("crossing the ceiling must latch the gate")
	}
	// Inside the band: still blocked, so one boundary report cannot restart a burst.
	e.bufferMS = paceMaxMS - paceResumeMarginMS/2
	if e.paceAllows() {
		t.Fatal("pump resumed inside the hysteresis band")
	}
	e.bufferMS = paceMaxMS - paceResumeMarginMS - 10
	if !e.paceAllows() {
		t.Fatal("pump never resumed below the band")
	}
	if e.paceBlocked {
		t.Fatal("gate stayed latched after resuming")
	}
}

// TestStatusProjectsWaterLevelStages drives the whole report path: a fake terminal
// publishing the split, the server projecting it onto PlayStatus together with the
// synthesized end-to-end figure, and the prebuffer target reaching the terminal.
func TestStatusProjectsWaterLevelStages(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "water-level", true)
	trackID, _ := h.addWAVTrack(t, 40000)
	endpointStatus = func(sid string, pts uint64) zat.Status {
		return zat.Status{SessionID: sid, State: "playing", PTS: pts,
			BufferMS: 420, QueueMS: 300, HwMS: 120, ClockPPM: 60}
	}
	t.Cleanup(func() { endpointStatus = nil })

	ready := make(chan struct{}, 1)
	done := make(chan epResult, 1)
	go runEndpoint(t, h.srv.Addr(), nodeID, secret, ready, done)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}

	var st PlayStatus
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = h.srv.Status(nodeID)
		if st.QueueMS == 300 && st.HwMS == 120 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.QueueMS != 300 || st.HwMS != 120 {
		t.Fatalf("status did not carry the stage split: %+v", st)
	}
	if st.BufferMS != 420 {
		t.Fatalf("legacy total changed: %d", st.BufferMS)
	}
	// The synthesized figure may sit below the reported stages by at most what the
	// terminal rendered since its last report, and above them by what is in flight.
	if st.BufferedMS < st.BufferMS-200 || st.BufferedMS > st.BufferMS+paceMaxMS {
		t.Fatalf("synthesized water level does not track the stages: %d vs %+v", st.BufferedMS, st)
	}

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("endpoint: %v", res.err)
		}
		if res.setup.PrebufferMS != defaultPrebufferMS {
			t.Fatalf("SETUP prebuffer not tunable from one place: %d", res.setup.PrebufferMS)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("endpoint timed out")
	}
}
