//go:build cgo && android

package player

/*
#cgo LDFLAGS: -laaudio
#include <aaudio/AAudio.h>
#include <dlfcn.h>
#include <stdlib.h>

typedef aaudio_result_t (*zatSetDeviceIdFn)(AAudioStreamBuilder *, int32_t);

// AAudioStreamBuilder_setDeviceId is API 28+. Calling it by name would make
// libaaudio fail to resolve on API 26/27, so the symbol is looked up at runtime:
// -1 means this Android cannot route, 1 means it refused this device id.
static inline int zatApplyDeviceId(AAudioStreamBuilder *b, int32_t id) {
    zatSetDeviceIdFn fn = (zatSetDeviceIdFn)dlsym(RTLD_DEFAULT, "AAudioStreamBuilder_setDeviceId");
    if (fn == NULL) return -1;
    return fn(b, id) == AAUDIO_OK ? 0 : 1;
}
*/
import "C"

import (
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"
	"unsafe"

	"hifihub/zat"
)

// aaudioPlayer renders PCM through Android's AAudio (NDK, API 26+). It mirrors
// the ALSA backend: blocking writes pace the source at the sample clock. SHARED
// sharing lets the Android mixer resample to the device's native clock so every
// source rate plays reliably (PROTOCOL.md §9); AAudio cannot guarantee MQA bits.
// AAudio has no ALSA names, so an "and:<n>" device is applied through its Android
// AudioManager id; any other name routes to the default output. S24_LE maps to
// AAUDIO_FORMAT_PCM_I24_PACKED (3-byte packed little-endian), matching the wire format exactly.
type aaudioPlayer struct {
	stream     *C.AAudioStream
	frameBytes int
	sf         C.aaudio_format_t
	srcFormat  zat.Format
	srcRate    int
	channels   int
	rs         *resampler
	opened     openCombo
	floatOut   bool
	// device is the output the server asked for; scoped/deviceID carry its Android
	// AudioManager id when that name is routable ("and:<n>").
	device   string
	deviceID int32
	scoped   bool
	// xruns totals AAudioStream_getXRunCount across reopens (the counter dies
	// with each stream); xrunSeen is what the current stream already reported.
	// Only the render goroutine touches the stream, so xrunSeen needs no lock
	// while the status loop reads xruns atomically. In SHARED mode the count
	// includes the system mixer's own underruns and can read high.
	xruns    atomic.Uint64
	xrunSeen int32
}

// openCombo records the builder parameters that actually opened on this
// device so reconnects reuse them instead of negotiating from scratch.
type openCombo struct {
	rate int // 0 leaves the rate unset so AAudio picks the device native clock
	perf C.aaudio_performance_mode_t
	sf   C.aaudio_format_t
}

func newPlatform() Player { return &aaudioPlayer{} }

// AAudio may route through the Android mixer, so it cannot guarantee MQA bits.
func supportsBitPerfect() bool { return false }

func aaudioFormat(f zat.Format) (C.aaudio_format_t, error) {
	switch f {
	case zat.S16LE:
		return C.AAUDIO_FORMAT_PCM_I16, nil
	case zat.S24LE:
		return C.AAUDIO_FORMAT_PCM_I24_PACKED, nil
	case zat.S32LE:
		return C.AAUDIO_FORMAT_PCM_I32, nil
	default:
		return 0, fmt.Errorf("player: unsupported format %s", f)
	}
}

// aaudioFormatABI reports the header's own numbering for the PCM formats the
// negotiation rule compares against, so the android test job can keep the
// plain-int mirrors in aaudio_format.go honest.
func aaudioFormatABI() map[string]int {
	return map[string]int{
		"UNSPECIFIED":    int(C.AAUDIO_FORMAT_UNSPECIFIED),
		"PCM_I16":        int(C.AAUDIO_FORMAT_PCM_I16),
		"PCM_I24_PACKED": int(C.AAUDIO_FORMAT_PCM_I24_PACKED),
		"PCM_I32":        int(C.AAUDIO_FORMAT_PCM_I32),
		"PCM_FLOAT":      int(C.AAUDIO_FORMAT_PCM_FLOAT),
	}
}

// openAAudio builds and opens an AAudio output stream in SHARED mode. A rate of
// 0 leaves the sample rate unset so AAudio picks the device's native clock; the
// caller then resamples the source to that rate. Forcing a specific rate makes
// USB DACs re-enumerate and drop the stream (AAUDIO_ERROR_DISCONNECTED).
func openAAudio(sf C.aaudio_format_t, rate, channels int, exclusive bool, perf C.aaudio_performance_mode_t, deviceID int32, scoped bool) (*C.AAudioStream, C.aaudio_result_t) {
	var b *C.AAudioStreamBuilder
	if rc := C.AAudio_createStreamBuilder(&b); rc != C.AAUDIO_OK {
		return nil, rc
	}
	defer C.AAudioStreamBuilder_delete(b)
	C.AAudioStreamBuilder_setDirection(b, C.AAUDIO_DIRECTION_OUTPUT)
	C.AAudioStreamBuilder_setFormat(b, sf)
	if rate > 0 {
		C.AAudioStreamBuilder_setSampleRate(b, C.int32_t(rate))
	}
	C.AAudioStreamBuilder_setChannelCount(b, C.int32_t(channels))
	C.AAudioStreamBuilder_setPerformanceMode(b, perf)
	// Request a ~1s hardware ring. The default capacity on a USB DAC's direct
	// output is one HAL period (~10ms here), which underruns on the first
	// scheduler or Wi-Fi hiccup: the render loop is paced by the AAudio clock, so
	// a 10ms ring has no margin and the stream goes silent for hundreds of
	// milliseconds while it refills. A deep ring lets the already-buffered PCM
	// (8 software chunks, server pace cap 600ms) absorb jitter without audible
	// dropouts. Latency is irrelevant for network playback, and SHARED mode may
	// clamp this to its own maximum — still far larger than the default.
	C.AAudioStreamBuilder_setBufferCapacityInFrames(b, C.int32_t(aaudioBufferCapacityFrames(rate)))
	if scoped {
		switch C.zatApplyDeviceId(b, C.int32_t(deviceID)) {
		case 0:
		case -1:
			// API < 28: the mixer picks the output, as it did before routing existed.
			slog.Warn("aaudio output routing needs Android 9; playing through the default output")
		default:
			return nil, C.AAUDIO_ERROR_UNAVAILABLE
		}
	}
	// setUsage/setContentType are API 28+; omitted to keep the minSdk 26 (Android
	// 8.0) floor. The default output attributes are correct for music playback.
	if exclusive {
		C.AAudioStreamBuilder_setSharingMode(b, C.AAUDIO_SHARING_MODE_EXCLUSIVE)
	} else {
		C.AAudioStreamBuilder_setSharingMode(b, C.AAUDIO_SHARING_MODE_SHARED)
	}
	var s *C.AAudioStream
	if rc := C.AAudioStreamBuilder_openStream(b, &s); rc != C.AAUDIO_OK {
		return nil, rc
	}
	return s, C.AAUDIO_OK
}

// openStreamNegotiated walks a ladder of builder combinations because devices
// disagree on what openStream accepts: some reject PERFORMANCE_MODE_NONE or an
// unset sample rate with AAUDIO_ERROR_ILLEGAL_ARGUMENT (-898), and pre-API-31
// platforms reject the packed 24/32-bit integer formats. The first combination
// that opens wins and is remembered for reconnects.
func (p *aaudioPlayer) openStreamNegotiated(rate, channels int) (*C.AAudioStream, error) {
	ladder := []openCombo{
		{0, C.AAUDIO_PERFORMANCE_MODE_NONE, p.sf},
		{rate, C.AAUDIO_PERFORMANCE_MODE_LOW_LATENCY, p.sf},
		{0, C.AAUDIO_PERFORMANCE_MODE_LOW_LATENCY, p.sf},
	}
	if p.sf != C.AAUDIO_FORMAT_PCM_FLOAT {
		ladder = append(ladder,
			openCombo{0, C.AAUDIO_PERFORMANCE_MODE_NONE, C.AAUDIO_FORMAT_PCM_FLOAT},
			openCombo{rate, C.AAUDIO_PERFORMANCE_MODE_LOW_LATENCY, C.AAUDIO_FORMAT_PCM_FLOAT})
	}
	if p.opened.sf != 0 {
		ladder = append([]openCombo{p.opened}, ladder...)
	}
	var lastRC C.aaudio_result_t
	for _, c := range ladder {
		s, rc := openAAudio(c.sf, c.rate, channels, false, c.perf, p.deviceID, p.scoped)
		if rc == C.AAUDIO_OK {
			actual := int(C.AAudioStream_getFormat(s))
			if !streamFormatAcceptable(int(c.sf), actual) {
				// The open succeeded but Android answered with a different sample
				// width than requested — a 16-bit mixer under a packed-24 request is
				// the usual case in shared mode. Writing the source's own frames to
				// it plays every track fast and thin, so reject the rung and let the
				// ladder fall through to the float combo, which pcmToFloat handles.
				C.AAudioStream_close(s)
				lastRC = C.AAUDIO_ERROR_INVALID_FORMAT
				slog.Warn("aaudio stream sample width rejected",
					"requested_format", int(c.sf),
					"stream_format", actual,
					"device", p.device)
				continue
			}
			p.opened = c
			slog.Info("aaudio stream opened",
				"requested_rate", c.rate,
				"stream_rate", int(C.AAudioStream_getSampleRate(s)),
				"performance_mode", int(c.perf),
				"requested_format", int(c.sf),
				"stream_format", actual,
				"buffer_capacity_frames", int(C.AAudioStream_getBufferCapacityInFrames(s)),
				"device", p.device)
			return s, nil
		}
		lastRC = rc
		if rc != C.AAUDIO_ERROR_ILLEGAL_ARGUMENT && rc != C.AAUDIO_ERROR_INVALID_FORMAT {
			break
		}
	}
	if p.scoped {
		// A named output that cannot be opened (a mid-play reopen after the DAC
		// left) is the same gone-device signal; SETUP-time failures take this
		// path too but are answered through SETUP_ACK, not a device_gone report.
		return nil, fmt.Errorf("%w: AAudio cannot open output %q: %d", ErrDeviceGone, p.device, int(lastRC))
	}
	return nil, fmt.Errorf("player: AAudioStreamBuilder_openStream: %d", int(lastRC))
}

func (p *aaudioPlayer) Open(format zat.Format, rate, channels int, device string) error {
	if channels <= 0 || rate <= 0 {
		return fmt.Errorf("player: invalid rate/channels %d/%d", rate, channels)
	}
	sf, err := aaudioFormat(format)
	if err != nil {
		return err
	}
	if p.stream != nil {
		p.Close()
	}
	// Open at the device's native clock (rate 0) instead of forcing the source
	// rate: forcing a new rate makes USB DACs re-enumerate and drop the stream.
	// The source is then resampled to whatever rate the stream actually runs at.
	p.sf = sf
	p.opened = openCombo{}
	p.xruns.Store(0)
	p.xrunSeen = 0
	p.device = device
	p.deviceID, p.scoped = 0, false
	if id, ok := androidDeviceID(device); ok {
		p.deviceID, p.scoped = int32(id), true
	}
	s, err := p.openStreamNegotiated(rate, channels)
	if err != nil {
		return err
	}
	if rc := C.AAudioStream_requestStart(s); rc != C.AAUDIO_OK {
		C.AAudioStream_close(s)
		return fmt.Errorf("player: AAudioStream_requestStart: %d", int(rc))
	}
	p.stream = s
	p.configure(format, rate, channels)
	return nil
}

// configure records the source format and builds a resampler when the stream's
// actual rate differs from the source rate.
func (p *aaudioPlayer) configure(format zat.Format, rate, channels int) {
	p.srcFormat, p.srcRate, p.channels = format, rate, channels
	p.xrunSeen = 0
	p.floatOut = C.AAudioStream_getFormat(p.stream) == C.AAUDIO_FORMAT_PCM_FLOAT
	bps := format.BytesPerSample()
	if p.floatOut {
		bps = 4
	}
	p.frameBytes = bps * channels
	p.rs = nil
	streamRate := int(C.AAudioStream_getSampleRate(p.stream))
	streamFormat := C.AAudioStream_getFormat(p.stream)
	if streamRate > 0 && streamRate != rate {
		p.rs = newResampler(rate, streamRate, channels, format.BytesPerSample())
	}
	slog.Info("aaudio stream configured",
		"source_rate", rate,
		"stream_rate", streamRate,
		"source_format", string(format),
		"stream_format", int(streamFormat),
		"channels", channels,
		"resampling", p.rs != nil)
}

// ActualSampleRate reports the rate the opened stream is really running at.
// In SHARED mode AAudio resamples to the device's native clock, which can differ
// from the requested source rate (e.g. a DAC fixed at 768 kHz).
func (p *aaudioPlayer) ActualSampleRate() int {
	if p.stream == nil {
		return 0
	}
	return int(C.AAudioStream_getSampleRate(p.stream))
}

func (p *aaudioPlayer) Write(pcm []byte) error {
	if p.stream == nil {
		return errors.New("player: device not open")
	}
	if p.frameBytes <= 0 {
		return errors.New("player: invalid frame size")
	}
	outputRate := p.ActualSampleRate()
	outputFormat := C.AAudioStream_getFormat(p.stream)
	// Convert the source to the stream's native rate when they differ; the
	// resampler carries state across calls so the stream stays continuous.
	if p.rs != nil {
		pcm = p.rs.process(pcm)
		if len(pcm) == 0 {
			return nil
		}
	}
	if p.floatOut {
		pcm = pcmToFloat(pcm, p.srcFormat)
		if len(pcm) == 0 {
			return nil
		}
	}
	frames := len(pcm) / p.frameBytes
	offset := 0
	reopens := 0
	for offset < frames {
		n := C.AAudioStream_write(p.stream,
			unsafe.Pointer(&pcm[offset*p.frameBytes]),
			C.int32_t(frames-offset), C.int64_t(200000000)) // 200 ms blocking timeout
		if n == C.AAUDIO_ERROR_DISCONNECTED {
			// The output device was invalidated (a USB DAC re-enumerates when its
			// clock changes). AAudio's documented recovery is to close and reopen
			// the stream; retry a few times before giving up so a transient
			// disconnect does not abort playback. Once the retries run out the
			// device is gone for good: report it wrapped in ErrDeviceGone so the
			// ZAT client files a device_gone ERROR and the source demotes the
			// session to the node's fallback output (T13).
			if reopens >= 3 {
				return fmt.Errorf("%w: AAudioStream_write: %d, stream gone after 3 reopens (device disconnected)",
					ErrDeviceGone, int(n))
			}
			reopens++
			if err := p.reopen(); err != nil {
				return err
			}
			newRate := p.ActualSampleRate()
			newFormat := C.AAudioStream_getFormat(p.stream)
			// The converted buffer belongs to the old stream clock; replaying it
			// at a new rate would shift pitch and tempo. A parameter change here
			// also means Android re-routed the output (the DAC left and the
			// stream landed on another device): the requested device is gone,
			// same report, let the source decide the fallback.
			if newRate != outputRate || newFormat != outputFormat {
				slog.Warn("aaudio stream parameters changed after reconnect",
					"old_rate", outputRate, "new_rate", newRate,
					"old_format", int(outputFormat), "new_format", int(newFormat))
				return fmt.Errorf("%w: AAudio stream changed from %d Hz/format %d to %d Hz/format %d after reconnect",
					ErrDeviceGone, outputRate, int(outputFormat), newRate, int(newFormat))
			}
			continue
		}
		if n < 0 {
			return fmt.Errorf("player: AAudioStream_write: %d", int(n))
		}
		if n == 0 {
			return errors.New("player: AAudioStream_write stalled")
		}
		offset += int(n)
	}
	p.sampleXRuns()
	return nil
}

// sampleXRuns folds the current stream's xrun counter into the session total.
// Only the render goroutine calls it (it reads p.stream); getXRunCount returns
// a negative error code which is simply skipped.
func (p *aaudioPlayer) sampleXRuns() {
	if p.stream == nil {
		return
	}
	if n := int32(C.AAudioStream_getXRunCount(p.stream)); n > p.xrunSeen {
		p.xruns.Add(uint64(n - p.xrunSeen))
		p.xrunSeen = n
	}
}

func (p *aaudioPlayer) Underruns() uint64 { return p.xruns.Load() }

// reopen closes and reopens the stream after a disconnect, giving the device a
// moment to settle (USB re-enumeration) before reopening at its native clock.
func (p *aaudioPlayer) reopen() error {
	oldRS, oldFloatOut := p.rs, p.floatOut
	p.sampleXRuns()
	if p.stream != nil {
		C.AAudioStream_requestStop(p.stream)
		C.AAudioStream_close(p.stream)
		p.stream = nil
	}
	time.Sleep(200 * time.Millisecond)
	s, err := p.openStreamNegotiated(p.srcRate, p.channels)
	if err != nil {
		return err
	}
	if rc := C.AAudioStream_requestStart(s); rc != C.AAUDIO_OK {
		C.AAudioStream_close(s)
		return fmt.Errorf("player: AAudioStream_requestStart: %d", int(rc))
	}
	p.stream = s
	p.configure(p.srcFormat, p.srcRate, p.channels)
	if oldRS != nil && p.rs != nil && oldFloatOut == p.floatOut &&
		oldRS.step == p.rs.step && oldRS.channels == p.rs.channels && oldRS.bytesPer == p.rs.bytesPer {
		p.rs = oldRS
	}
	return nil
}

// Drain stops the stream so pending samples are flushed to the output. AAudio
// has no ALSA-style drain; requestStop completes the buffered frames.
func (p *aaudioPlayer) Drain() error {
	if p.stream == nil {
		return nil
	}
	p.sampleXRuns()
	C.AAudioStream_requestStop(p.stream)
	return nil
}

func (p *aaudioPlayer) Reactivate() error {
	if p.stream == nil {
		return errors.New("player: device not open")
	}
	if rc := C.AAudioStream_requestStart(p.stream); rc != C.AAUDIO_OK {
		return fmt.Errorf("player: AAudioStream_requestStart: %d", int(rc))
	}
	return nil
}

func (p *aaudioPlayer) Drop() error {
	if p.stream == nil {
		return nil
	}
	p.sampleXRuns()
	C.AAudioStream_requestStop(p.stream)
	return nil
}

// Quiesce silences the stream for a pause without closing it: the ~1s buffer
// ring keeps sounding after the render loop stops writing, so requestStop plus
// requestFlush discards it and the listener hears the pause immediately. The
// handle stays open (closing one re-enumerates USB DACs on this class of
// device); resume goes through Reactivate before the next write.
func (p *aaudioPlayer) Quiesce() error {
	if p.stream == nil {
		return nil
	}
	p.sampleXRuns()
	if rc := C.AAudioStream_requestStop(p.stream); rc != C.AAUDIO_OK {
		return fmt.Errorf("player: AAudioStream_requestStop: %d", int(rc))
	}
	if rc := C.AAudioStream_requestFlush(p.stream); rc != C.AAUDIO_OK {
		return fmt.Errorf("player: AAudioStream_requestFlush: %d", int(rc))
	}
	return nil
}

func (p *aaudioPlayer) Close() error {
	if p.stream == nil {
		return nil
	}
	p.sampleXRuns()
	C.AAudioStream_requestStop(p.stream)
	C.AAudioStream_close(p.stream)
	p.stream = nil
	return nil
}
