// playlatency.go tracks the four start-of-play milestones the field asked for
// (T8): request received → decoder ready → SETUP_ACK → first STATUS with
// BufferMS>0. Timings are accumulated per terminal as histogram buckets so the
// /metrics/server snapshot can publish P50/P95 without keeping every sample.
package metrics

import (
	"sort"
	"sync"
	"time"
)

// Play stage names as they appear in the snapshot.
const (
	PlayStagePrepare = "request_to_decoder" // request received → decoder opened
	PlayStageSetup   = "decoder_to_setup_ack"
	PlayStageBuffer  = "setup_ack_to_first_sample"
	PlayStageTotal   = "request_to_first_sample"
)

// playStageOrder fixes the rendering order of the stages in snapshots.
var playStageOrder = []string{PlayStagePrepare, PlayStageSetup, PlayStageBuffer, PlayStageTotal}

// playBucketsMs are the upper edges (in ms) of the stage histograms. They span
// the observable field range: sub-frame decoder opens up to the current 8s+8s
// SETUP retry budget, so a full two-attempt timeout still lands in a finite
// bucket and stays visible in P95.
var playBucketsMs = []float64{25, 50, 100, 150, 250, 400, 700, 1200, 2000, 3500, 6000, 9000, 15000}

// maxPlayDevices bounds the registry so a churn of short-lived node ids cannot
// grow it without limit; the least recently observed device is dropped first.
const maxPlayDevices = 64

// stageHist accumulates one stage's durations across plays of one device.
type stageHist struct {
	count   int64
	sumMs   float64
	buckets []int64 // len(playBucketsMs)+1; the last is the +Inf overflow
}

func newStageHist() *stageHist {
	return &stageHist{buckets: make([]int64, len(playBucketsMs)+1)}
}

func (h *stageHist) observe(ms float64) {
	h.count++
	h.sumMs += ms
	idx := sort.SearchFloat64s(playBucketsMs, ms)
	// SearchFloat64s returns the first index with edges[i] >= ms; ms exactly on
	// an edge belongs to that bucket, ms above all edges overflows into the last.
	h.buckets[idx]++
}

// quantile estimates the q-th percentile (0..1) from the histogram by linear
// interpolation inside the bucket that holds the rank.
func (h *stageHist) quantile(q float64) float64 {
	if h.count == 0 {
		return 0
	}
	rank := q * float64(h.count)
	if rank < 1 {
		rank = 1
	}
	var cum int64
	low := 0.0
	for i, c := range h.buckets {
		high := playBucketsMs[len(playBucketsMs)-1]
		if i < len(playBucketsMs) {
			high = playBucketsMs[i]
		}
		if cum+c >= int64(rank) {
			span := high - low
			if span <= 0 || c == 0 {
				return high
			}
			pos := (float64(rank) - float64(cum) - 0.5) / float64(c)
			if pos < 0 {
				pos = 0
			}
			if pos > 1 {
				pos = 1
			}
			return low + pos*span
		}
		cum += c
		low = high
	}
	return playBucketsMs[len(playBucketsMs)-1]
}

func (h *stageHist) snapshot() map[string]any {
	out := map[string]any{
		"count":   h.count,
		"avg_ms":  0.0,
		"p50_ms":  roundMs(h.quantile(0.50)),
		"p95_ms":  roundMs(h.quantile(0.95)),
		"buckets": bucketCounts(),
	}
	if h.count > 0 {
		out["avg_ms"] = roundMs(h.sumMs / float64(h.count))
	}
	counts := make([]int64, len(h.buckets))
	copy(counts, h.buckets)
	out["counts"] = counts
	return out
}

func bucketCounts() []float64 {
	out := make([]float64, len(playBucketsMs))
	copy(out, playBucketsMs)
	return out
}

func roundMs(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

// playDevice holds one terminal's stage histograms plus the recency stamp used
// for eviction.
type playDevice struct {
	mu     sync.Mutex
	stages map[string]*stageHist
	seen   time.Time
}

var playLatency = struct {
	mu      sync.Mutex
	devices map[string]*playDevice
}{devices: make(map[string]*playDevice, 8)}

// observePlay adds one committed sample set for a device.
func observePlay(device string, stages map[string]float64) {
	playLatency.mu.Lock()
	d := playLatency.devices[device]
	if d == nil {
		if len(playLatency.devices) >= maxPlayDevices {
			// Evict the least recently observed device to keep the registry bounded.
			var oldestKey string
			var oldest time.Time
			first := true
			for k, v := range playLatency.devices {
				v.mu.Lock()
				seen := v.seen
				v.mu.Unlock()
				if first || seen.Before(oldest) {
					oldestKey, oldest, first = k, seen, false
				}
			}
			delete(playLatency.devices, oldestKey)
		}
		d = &playDevice{stages: make(map[string]*stageHist, len(playStageOrder))}
		playLatency.devices[device] = d
	}
	d.mu.Lock()
	d.seen = time.Now()
	for _, stage := range playStageOrder {
		ms, ok := stages[stage]
		if !ok {
			continue
		}
		h := d.stages[stage]
		if h == nil {
			h = newStageHist()
			d.stages[stage] = h
		}
		h.observe(ms)
	}
	d.mu.Unlock()
	playLatency.mu.Unlock()
}

// PlayLatencySnapshot renders the per-device start-of-play histograms for the
// /metrics/server payload.
func PlayLatencySnapshot() map[string]any {
	playLatency.mu.Lock()
	devices := make(map[string]*playDevice, len(playLatency.devices))
	for k, v := range playLatency.devices {
		devices[k] = v
	}
	playLatency.mu.Unlock()
	out := make(map[string]any, len(devices))
	for key, d := range devices {
		d.mu.Lock()
		stages := make(map[string]any, len(d.stages))
		for stage, h := range d.stages {
			stages[stage] = h.snapshot()
		}
		d.mu.Unlock()
		out[key] = map[string]any{"stages": stages}
	}
	return out
}

// PlayTimeline records the milestone instants of a single play request. Marks
// are first-write-wins, so retries and the fallback ladder's later SETUPs never
// overwrite the first acknowledged timings. The sample only reaches the
// histograms when Commit runs with the first buffered sample marked, so aborted
// plays stay out of the distribution. It is nil-safe: every method accepts a nil
// receiver so callers do not have to guard.
type PlayTimeline struct {
	device string
	t0     time.Time

	mu        sync.Mutex
	marks     map[string]time.Time
	committed bool
}

// BeginPlayTrack starts a timeline for one play request on the given device.
func BeginPlayTrack(device string) *PlayTimeline {
	return &PlayTimeline{device: device, t0: time.Now()}
}

// Mark stamps the first occurrence of a milestone at the current time.
func (t *PlayTimeline) Mark(stage string) {
	if t == nil {
		return
	}
	t.MarkAt(stage, time.Now())
}

// MarkAt stamps a milestone at an explicit time (test seam).
func (t *PlayTimeline) MarkAt(stage string, at time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.marks == nil {
		t.marks = make(map[string]time.Time, 4)
	}
	if _, dup := t.marks[stage]; !dup {
		t.marks[stage] = at
	}
	t.mu.Unlock()
}

// Commit folds the recorded milestones into the per-device histograms. It is
// idempotent and only records once the full chain is present: request →
// decoder → setup ack → first buffered sample.
func (t *PlayTimeline) Commit() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.committed {
		return
	}
	decoder, okDec := t.marks[PlayStagePrepare]
	ack, okAck := t.marks[PlayStageSetup]
	sample, okSamp := t.marks[PlayStageBuffer]
	if !okDec || !okAck || !okSamp {
		return
	}
	t.committed = true
	ms := func(from, to time.Time) float64 { return float64(to.Sub(from).Microseconds()) / 1000 }
	stages := map[string]float64{
		PlayStagePrepare: ms(t.t0, decoder),
		PlayStageSetup:   ms(decoder, ack),
		PlayStageBuffer:  ms(ack, sample),
		PlayStageTotal:   ms(t.t0, sample),
	}
	observePlay(t.device, stages)
}

// ResetPlayLatency clears the registry; tests use it to start from zero.
func ResetPlayLatency() {
	playLatency.mu.Lock()
	playLatency.devices = make(map[string]*playDevice)
	playLatency.mu.Unlock()
}
