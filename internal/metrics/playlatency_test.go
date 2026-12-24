package metrics

import (
	"testing"
	"time"
)

func TestPlayTimelineCommitStages(t *testing.T) {
	ResetPlayLatency()
	t.Cleanup(ResetPlayLatency)
	tl := BeginPlayTrack("dev-commit")
	base := time.Now()
	tl.MarkAt(PlayStagePrepare, base.Add(100*time.Millisecond))
	tl.MarkAt(PlayStageSetup, base.Add(300*time.Millisecond))
	tl.MarkAt(PlayStageBuffer, base.Add(700*time.Millisecond))
	tl.Commit()
	// A second commit must not double-count.
	tl.Commit()

	snap := PlayLatencySnapshot()
	dev, ok := snap["dev-commit"].(map[string]any)
	if !ok {
		t.Fatalf("device missing from snapshot: %v", snap)
	}
	stages := dev["stages"].(map[string]any)
	want := map[string]float64{
		PlayStagePrepare: 100,
		PlayStageSetup:   200,
		PlayStageBuffer:  400,
		PlayStageTotal:   700,
	}
	for stage, avg := range want {
		h := stages[stage].(map[string]any)
		if h["count"] != int64(1) {
			t.Fatalf("stage %s count = %v want 1", stage, h["count"])
		}
		if h["avg_ms"] != avg {
			t.Fatalf("stage %s avg = %v want %v", stage, h["avg_ms"], avg)
		}
	}
}

func TestPlayTimelineNeedsEveryMark(t *testing.T) {
	ResetPlayLatency()
	t.Cleanup(ResetPlayLatency)
	tl := BeginPlayTrack("dev-partial")
	tl.Mark(PlayStagePrepare)
	tl.Mark(PlayStageSetup)
	tl.Commit() // no first buffered sample yet
	if snap := PlayLatencySnapshot(); len(snap) != 0 {
		t.Fatalf("incomplete timeline recorded: %v", snap)
	}
	// Aborting a play simply never commits: nil receivers must be safe.
	var nilTL *PlayTimeline
	nilTL.Mark("x")
	nilTL.Commit()
}

func TestPlayTimelineFirstMarkWins(t *testing.T) {
	ResetPlayLatency()
	t.Cleanup(ResetPlayLatency)
	tl := BeginPlayTrack("dev-first")
	base := time.Now()
	tl.MarkAt(PlayStagePrepare, base.Add(50*time.Millisecond))
	// Acks arrive in order; the first one wins even if a later retry's ack
	// carries an earlier stamp, so the milestone never moves.
	tl.MarkAt(PlayStageSetup, base.Add(400*time.Millisecond))
	tl.MarkAt(PlayStageSetup, base.Add(9000*time.Millisecond))
	tl.MarkAt(PlayStageBuffer, base.Add(1000*time.Millisecond))
	tl.MarkAt(PlayStageBuffer, base.Add(9500*time.Millisecond))
	tl.Commit()
	stages := PlayLatencySnapshot()["dev-first"].(map[string]any)["stages"].(map[string]any)
	if got := stages[PlayStageSetup].(map[string]any)["avg_ms"]; got != 350.0 {
		t.Fatalf("setup stage kept the later ack: avg = %v want 350", got)
	}
}

func TestStageHistBucketsAndQuantiles(t *testing.T) {
	h := newStageHist()
	// 30ms lands in the (25,50] bucket, 550 in (400,700], 20000 overflows the
	// last edge into the +Inf bucket.
	h.observe(30)
	h.observe(550)
	h.observe(20000)
	counts := h.buckets
	var edges []float64
	for i, c := range counts {
		if c == 0 {
			continue
		}
		if i < len(playBucketsMs) {
			edges = append(edges, playBucketsMs[i])
		}
	}
	if len(counts) != len(playBucketsMs)+1 || counts[len(counts)-1] != 1 {
		t.Fatalf("overflow bucket wrong: %v", counts)
	}
	if len(edges) != 2 || edges[0] != 50 || edges[1] != 700 {
		t.Fatalf("bucket placement wrong: %v", edges)
	}
	if h.count != 3 {
		t.Fatalf("count = %d", h.count)
	}
	p50 := h.quantile(0.5)
	if p50 <= 25 || p50 > 50 {
		t.Fatalf("p50 = %v outside the observed bucket (25,50]", p50)
	}
	p95 := h.quantile(0.95)
	if p95 > 20000 || p95 < 700 {
		t.Fatalf("p95 = %v should reach the overflow sample", p95)
	}
	// A snapshot must expose the edges and counts alongside the quantiles.
	snap := h.snapshot()
	if snap["p50_ms"] == nil || snap["p95_ms"] == nil {
		t.Fatalf("snapshot lacks percentiles: %v", snap)
	}
	if got := snap["counts"].([]int64); got[len(got)-1] != 1 {
		t.Fatalf("snapshot counts wrong: %v", got)
	}
}

func TestStageHistQuantileOverflowDoesNotPanic(t *testing.T) {
	for _, ms := range []float64{20000, 16000} {
		h := newStageHist()
		h.observe(ms)
		if got := h.quantile(0.5); got != playBucketsMs[len(playBucketsMs)-1] {
			t.Fatalf("p50 for overflow-only histogram = %v, want last edge %v", got, playBucketsMs[len(playBucketsMs)-1])
		}
		if got := h.quantile(0.95); got != playBucketsMs[len(playBucketsMs)-1] {
			t.Fatalf("p95 for overflow-only histogram = %v, want last edge %v", got, playBucketsMs[len(playBucketsMs)-1])
		}
		snap := h.snapshot()
		if snap["p50_ms"] == nil || snap["p95_ms"] == nil {
			t.Fatalf("snapshot lacks percentiles: %v", snap)
		}
	}
}

func TestPlayDeviceRegistryBounded(t *testing.T) {
	ResetPlayLatency()
	t.Cleanup(ResetPlayLatency)
	for i := 0; i < maxPlayDevices+10; i++ {
		tl := BeginPlayTrack(string(rune('a'+i%26)) + time.Now().Format("150405.000000") + string(rune('0'+i)))
		now := time.Now()
		tl.MarkAt(PlayStagePrepare, now)
		tl.MarkAt(PlayStageSetup, now)
		tl.MarkAt(PlayStageBuffer, now)
		tl.Commit()
	}
	if snap := PlayLatencySnapshot(); len(snap) > maxPlayDevices {
		t.Fatalf("registry grew past the cap: %d devices", len(snap))
	}
}
