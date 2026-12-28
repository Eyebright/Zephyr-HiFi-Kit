// pacer.go is the clock model for an asynchronous isochronous OUT endpoint.
//
// An async DAC times its samples from its own crystal and tells the host how
// many samples per (micro)frame it is consuming through its feedback endpoint,
// as a 16.16 fixed-point value refreshed every 2^(bRefresh-1) frames. Fed only
// the nominal rate, the host drifts: at 44.1 kHz a 30 ppm crystal difference is
// more than a sample a second, which overruns or starves the device buffer
// within a minute. The pacer therefore integrates the feedback curve over the
// bus frame grid and hands out whole-sample packet sizes whose cumulative total
// tracks the device clock, never the host's guess.
//
// The maths is fixed-point and deterministic so it is testable (and reviewable)
// without hardware: sizes(i) = floor(total(i+1)) - floor(total(i)), where total
// is the integral of the piecewise-linear feedback curve. Telescoping the
// differences means rounding error never accumulates.
package usbfs

// fbScale is the fraction bits of the 16.16 feedback fixed-point format:
// value 65536 means exactly one sample per frame, which is what a UAC2
// asynchronous endpoint reports as samples-per-(micro)frame.
const fbScale = 16

// fbToleranceBits bounds which feedback readings are taken seriously: a reading
// more than 1/64 of nominal away is a glitch (a half-parsed transfer, or a
// device lying before its clock has locked) and is ignored. Real devices sit
// within tens of ppm, six orders of magnitude inside this window.
const fbToleranceBits = 6

// Pacer turns feedback readings into per-frame whole-sample packet sizes.
// Frames are absolute bus frames (the same counter the pump advances its ring
// by); the pacer starts on the nominal schedule, so audio flows before the
// first feedback value lands.
type Pacer struct {
	sampleBytes   int   // bytes of one sample frame across all channels
	rate, fps     int   // nominal schedule source: rate samples per second of fps frames
	nom           int64 // nominal samples per frame, 16.16

	// The live curve is the ramp (f0,v0) -> (f1,v1), flat at v1 beyond f1,
	// with total0 the integral up to f0. Each accepted reading folds the
	// elapsed part into total0 and re-anchors: SetFeedback never rewinds, and
	// the pump only ever queries windows at or ahead of the current frame.
	f0, f1 int
	v0, v1 int64
	total0 int64

	updates int
	ignored int
	last    int64 // most recent accepted raw value, for reporting
}

// NewPacer returns a pacer following the geometry's nominal schedule.
func NewPacer(g Geometry) *Pacer {
	nom := int64(g.Rate) << fbScale / int64(g.FramesPerSecond)
	p := &Pacer{sampleBytes: g.SampleBytes(), rate: g.Rate, fps: g.FramesPerSecond, nom: nom}
	p.f0, p.f1 = 0, 0
	p.v0, p.v1 = nom, nom
	return p
}

// SetFeedback records one decoded feedback reading (samples per frame, 16.16)
// observed at the given bus frame. Readings far outside the tolerance window,
// or at or before the current anchor, are counted as ignored and leave the
// schedule untouched. Each accepted value folds the curve up to this frame
// into the running integral and ramps toward the new value over the observed
// refresh period, so pacing eases onto it instead of stepping.
func (p *Pacer) SetFeedback(frame int, value uint64) {
	lo := p.nom - p.nom>>fbToleranceBits
	hi := p.nom + p.nom>>fbToleranceBits
	if int64(value) < lo || int64(value) > hi || frame <= p.f0 {
		p.ignored++
		return
	}
	p.total0 = p.total(frame)
	p.v0 = p.value(frame)
	p.f0 = frame
	span := frame - p.f1
	if span < 1 {
		span = 1
	}
	p.f1 = frame + span
	p.v1 = int64(value)
	p.updates++
	p.last = int64(value)
}

// Updates counts accepted readings; Ignored counts rejected ones.
func (p *Pacer) Updates() int { return p.updates }
func (p *Pacer) Ignored() int { return p.ignored }

// Value reports the most recent accepted reading (0 when none yet).
func (p *Pacer) Value() int64 { return p.last }

// Nominal returns the nominal samples-per-frame in the same 16.16 scale.
func (p *Pacer) Nominal() int64 { return p.nom }

// value is the instantaneous feedback at a frame at or after the anchor: the
// ramp inside the segment, then flat at its far end.
func (p *Pacer) value(frame int) int64 {
	if frame >= p.f1 {
		return p.v1
	}
	if frame <= p.f0 {
		return p.v0
	}
	return p.v0 + (p.v1-p.v0)*int64(frame-p.f0)/int64(p.f1-p.f0)
}

// rampArea is the exact 16.16 integral of the segment curve from the anchor f0
// to frame x (x >= f0). For the linear ramp that is a trapezoid; past f1 the
// extra distance is flat at v1. The half is taken after the multiply so the
// only error is one sub-sample bit, absorbed by the floors below.
func (p *Pacer) rampArea(x int) int64 {
	if x <= p.f0 {
		return 0
	}
	if x <= p.f1 {
		dx := int64(x - p.f0)
		va := p.v0
		vb := p.value(x)
		return (va + vb) * dx / 2
	}
	full := (p.v0 + p.v1) * int64(p.f1-p.f0) / 2
	return full + p.v1*int64(x-p.f1)
}

// total integrates the curve from frame 0 up to (not including) frame x, in
// 16.16 sample units. Before the first reading folds anything into total0 the
// curve is nominal from frame 0.
func (p *Pacer) total(x int) int64 {
	if p.updates == 0 {
		// Exact nominal integral, matching Geometry.through bit for bit:
		// rate*x frames-worth of samples, in 16.16.
		return int64(uint64(p.rate) * uint64(x) << fbScale / uint64(p.fps))
	}
	if x <= p.f0 {
		// The pump never schedules behind the anchor; answer from the folded
		// integral so a stale window request still telescopes consistently.
		return p.total0 - p.rampAreaBetween(x, p.f0)
	}
	return p.total0 + p.rampArea(x)
}

// rampAreaBetween integrates the segment curve over any a <= b within the
// known model (nominal before f0 is impossible after the first reading, and
// backward queries are rare; approximate with the anchor value).
func (p *Pacer) rampAreaBetween(a, b int) int64 {
	if a >= b {
		return 0
	}
	return p.v0 * int64(b-a)
}

// WindowSamples returns the sample count of each of the n frames starting at
// frame from. Sizes follow the integrated feedback; no extra clamp is needed
// because SetFeedback already rejects readings outside ±1/64 of nominal, so a
// frame never carries more than a sample either side of the nominal integer.
func (p *Pacer) WindowSamples(from, n int) []int {
	out := make([]int, n)
	prev := int(p.total(from) >> fbScale)
	for i := range out {
		cur := int(p.total(from+i+1) >> fbScale)
		out[i] = cur - prev
		prev = cur
	}
	return out
}

// WindowBytes returns the per-frame byte sizes for the given window and their
// total: every WindowSamples entry scaled by the sample frame width, because
// the pump feeds these straight into the isochronous packet descriptors.
func (p *Pacer) WindowBytes(from, n int) (sizes []int, total int) {
	sizes = p.WindowSamples(from, n)
	for i, s := range sizes {
		sizes[i] = s * p.sampleBytes
		total += sizes[i]
	}
	return sizes, total
}
