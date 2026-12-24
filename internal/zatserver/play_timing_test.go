package zatserver

import (
	"context"
	"testing"
	"time"

	"hifihub/server/internal/metrics"
	"hifihub/zat"
)

// T8: the play path stamps request received → decoder ready → SETUP_ACK → the
// first STATUS with BufferMS>0, and the first buffered sample commits the four
// stage timings into the /metrics/server histograms, per terminal.

func waitPlayLatency(t *testing.T, device string, minCount int64) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := metrics.PlayLatencySnapshot()
		if dev, ok := snap[device].(map[string]any); ok {
			stages, _ := dev["stages"].(map[string]any)
			total := stages[metrics.PlayStageTotal].(map[string]any)
			if total["count"] != nil && total["count"].(int64) >= minCount {
				return stages
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("play latency for %s never reached count %d: %v", device, minCount, metrics.PlayLatencySnapshot())
	return nil
}

func TestStartPlayMilestonesRecordLatency(t *testing.T) {
	metrics.ResetPlayLatency()
	t.Cleanup(metrics.ResetPlayLatency)
	h := setup(t)
	nodeID, secret := h.register(t, "ep-play-latency", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{persistent: true}, ready, events)
	<-ready

	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	stages := waitPlayLatency(t, nodeID, 1)
	for _, stage := range []string{metrics.PlayStagePrepare, metrics.PlayStageSetup, metrics.PlayStageBuffer, metrics.PlayStageTotal} {
		h := stages[stage].(map[string]any)
		if h["count"] != int64(1) {
			t.Fatalf("stage %s count = %v want 1", stage, h["count"])
		}
		if h["p50_ms"] == nil || h["p95_ms"] == nil {
			t.Fatalf("stage %s missing percentiles: %v", stage, h)
		}
	}
	// Milestones must be ordered: total is the sum of the three segments.
	seg := func(name string) float64 {
		return stages[name].(map[string]any)["avg_ms"].(float64)
	}
	if seg(metrics.PlayStageTotal) < seg(metrics.PlayStagePrepare)+seg(metrics.PlayStageSetup) {
		t.Fatalf("total %v shorter than prepare+setup %v+%v", seg(metrics.PlayStageTotal), seg(metrics.PlayStagePrepare), seg(metrics.PlayStageSetup))
	}
	// The bucket list renders the same edges for every stage so the console can
	// draw them without extra config.
	if buckets, _ := stages[metrics.PlayStageTotal].(map[string]any)["buckets"].([]float64); len(buckets) == 0 {
		t.Fatalf("stage histogram lacks bucket edges: %v", stages[metrics.PlayStageTotal])
	}

	// A second play on the same terminal accumulates the same histogram.
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("second StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	stages = waitPlayLatency(t, nodeID, 2)
	if got := stages[metrics.PlayStageTotal].(map[string]any)["count"]; got != int64(2) {
		t.Fatalf("second play did not accumulate: count = %v", got)
	}
	_ = h.srv.Stop(nodeID)
}

// waitPlayError polls the status until the background play tail records a
// failure for this endpoint and returns its text. The play POST is answered at
// the install, so every handshake-era failure reaches the console this way.
func waitPlayError(t *testing.T, srv *Server, nodeID string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st, err := srv.Status(nodeID)
		if err == nil && st.PlayError != "" {
			return st.PlayError
		}
		if time.Now().After(deadline) {
			t.Fatalf("no play_error recorded within %v (status err=%v)", timeout, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// An aborted play (the terminal refuses every SETUP) never reaches a buffered
// sample, so it must not pollute the distributions.
func TestStartPlayAbortDoesNotRecordLatency(t *testing.T) {
	metrics.ResetPlayLatency()
	t.Cleanup(metrics.ResetPlayLatency)
	h := setup(t)
	nodeID, secret := h.register(t, "ep-play-latency-abort", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		rejectSetup: func(zat.Setup) bool { return true },
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("the play POST is answered at the install: %v", err)
	}
	// The refusal is discovered by the background tail and reported as play_error.
	waitPlayError(t, h.srv, nodeID, 10*time.Second)
	// Give any stray late STATUS a moment; none may commit a sample, so the
	// aborted terminal must be entirely absent from the histogram registry.
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		if snap := metrics.PlayLatencySnapshot(); snap[nodeID] != nil {
			t.Fatalf("aborted play recorded latency for %s: %v", nodeID, snap[nodeID])
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
}
