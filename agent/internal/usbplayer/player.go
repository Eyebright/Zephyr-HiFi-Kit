package usbplayer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/agent/internal/usb"
	"hifihub/agent/internal/usbfs"
	"hifihub/zat"
)

// Transport is the usbfs pump used by the formal player. PumpAsync paces an
// asynchronous OUT endpoint from its feedback endpoint; Pump serves the
// synchronous and adaptive ones.
type Transport interface {
	Pump(byte, usbfs.Geometry, int, int, usbfs.Source, <-chan struct{}) (*usbfs.Stats, error)
	PumpAsync(epOut, epFB byte, g usbfs.Geometry, packets, depth int, src usbfs.Source, stop <-chan struct{}) (*usbfs.Stats, error)
	Abandon()
}

var openTransport = newTransport

// Player sends negotiated PCM or DoP bytes unchanged to a claimed USB
// endpoint, except for one widening case: a stream opened at a format the
// DAC does not pack natively (see open) is bit-extended to the negotiated
// hardware format on the way in.
type Player struct {
	provider  Provider
	device    string
	format    zat.Format
	srcFormat zat.Format
	rate      int
	channels  int
	geometry usbfs.Geometry
	endpoint byte
	fbEP     byte

	mu        sync.RWMutex
	transport Transport
	chunks    chan []byte
	cancel    chan struct{}
	done      chan struct{}
	ending    chan struct{}
	endOnce   sync.Once
	err       error
	closed    bool
	perfect   bool
	detail    string
	written   atomic.Int64

	// Hardware volume state: the feature unit found by the open-time GET_RANGE
	// probe, kept so VOLUME frames can SET_CUR without touching soft gain.
	volUnit  int
	volIface int
	volRange usb.VolumeRange
	hwVol    bool
}

func New(provider Provider, device string) *Player {
	return &Player{provider: provider, device: device}
}

func (p *Player) Open(format zat.Format, rate, channels int, device string) error {
	return p.open(Request{Device: device, Format: format, Rate: rate, Channels: channels})
}

func (p *Player) OpenBitPerfect(format zat.Format, rate, channels int, device string) error {
	return p.open(Request{Device: device, Format: format, Rate: rate, Channels: channels})
}

func (p *Player) OpenDoP(format zat.Format, rate, channels int, device string, dsdRate int) error {
	if format != zat.S24LE || channels != 2 || dsdRate != rate*16 {
		return fmt.Errorf("usbplayer: invalid DoP geometry %s/%d Hz/%d ch/DSD %d", format, rate, channels, dsdRate)
	}
	return p.open(Request{Device: device, Format: format, Rate: rate, Channels: channels, DoP: true, DSDRate: dsdRate})
}

func (p *Player) OpenBitPerfectRequest(req Request) error { return p.open(req) }

func (p *Player) open(req Request) error {
	if p.provider == nil {
		return errors.New("usbplayer: no USB host")
	}
	if req.Rate <= 0 || req.Channels <= 0 || req.Format.BytesPerSample() <= 0 {
		return fmt.Errorf("usbplayer: invalid PCM format %s/%d Hz/%d ch", req.Format, req.Rate, req.Channels)
	}
	advertised, formats, dop := false, []zat.Format(nil), false
	var volDevice Device
	for _, dev := range p.provider.Devices() {
		if dev.ID == req.Device {
			advertised, formats, dop, volDevice = true, dev.Formats, dev.DoP, dev
			break
		}
	}
	if !advertised {
		return fmt.Errorf("usbplayer: USB device %q is not available", req.Device)
	}
	if req.DoP && !dop {
		return errors.New("usbplayer: DoP has not been confirmed for this DAC")
	}
	// Many USB DACs pack every PCM sample into four-byte slots (S32_4/S24_4
	// alternates) and offer no format matching a 16- or 24-bit wire stream.
	// Opening those at S32_LE and sign-extending on write stays lossless,
	// where refusing outright would drop the session back to the shared HAL.
	src := req.Format
	if !req.DoP && src != zat.S32LE && (src == zat.S16LE || src == zat.S24LE) &&
		listsFormat(formats, zat.S32LE) {
		req.Format = zat.S32LE
	}
	p.mu.Lock()
	if p.transport != nil || p.closed {
		p.mu.Unlock()
		return errors.New("usbplayer: already open")
	}
	p.mu.Unlock()
	res, err := p.provider.Open(req)
	if err != nil {
		return err
	}
	if res.Rate != req.Rate || res.Channels != req.Channels || res.Subslot != req.Format.BytesPerSample() {
		_ = p.provider.Close()
		return p.openFailed("usbplayer: host converted %s/%d Hz/%d ch to %d B/%d Hz/%d ch", req.Format, req.Rate, req.Channels, res.Subslot, res.Rate, res.Channels)
	}
	tr, err := openTransport(res.FD)
	if err != nil {
		_ = p.provider.Close()
		return p.openFailed("%v", err)
	}
	// The host app cannot switch alternates itself: Android's controlTransfer
	// only sends the raw request, leaving the kernel's alternate record stale
	// so every isochronous submit fails with ENOENT. The usbfs ioctl keeps
	// device and kernel in step.
	if si, ok := tr.(interface{ SetInterface(int, int) error }); ok && res.Alt > 0 {
		if err := si.SetInterface(res.Interface, res.Alt); err != nil {
			_ = p.provider.Close()
			return p.openFailed("usbplayer: set alternate %d on interface %d: %v", res.Alt, res.Interface, err)
		}
	}
	fps := res.FramesPerSecond
	if clock, ok := tr.(interface{ FramesPerSecond() (int, error) }); ok {
		fps, err = clock.FramesPerSecond()
		if err != nil {
			_ = p.provider.Close()
			return err
		}
	}
	g := usbfs.Geometry{Rate: req.Rate, Channels: req.Channels, Subslot: req.Format.BytesPerSample(), FramesPerSecond: fps}
	if err := g.Validate(); err != nil {
		_ = p.provider.Close()
		return err
	}
	if req.DoP && !res.BitPerfect {
		_ = p.provider.Close()
		return errors.New("usbplayer: host did not confirm a bit-perfect DoP path")
	}
	// A writable feature-unit master turns this stream into a hardware-volume
	// one: read the dB travel over the raw fd the kernel handed us. Failure is
	// not fatal — the player simply never claims hardware volume and the
	// server keeps its software-degrade policy.
	var volRange usb.VolumeRange
	hwVol := false
	if volDevice.HwVolume && volDevice.VolumeUnit > 0 {
		if ctl, ok := tr.(controlTransport); ok {
			rq := usb.VolumeRangeRequest(volDevice.VolumeIface, volDevice.VolumeUnit)
			payload, err := ctl.Control(rq.BMRequestType, rq.BRequest, uint16(rq.WValue), uint16(rq.WIndex), nil, rq.ExpectLen)
			vr, ok := usb.DecodeVolumeRange(payload)
			if err == nil && ok {
				volRange, hwVol = vr, true
			}
		}
	}
	if hwVol {
		// Start at the top of the travel; a session below unity gets its
		// VOLUME frame right after SETUP_ACK, and one at unity must not
		// inherit the DAC's previous position.
		if err := setVolume(tr, volDevice.VolumeIface, volDevice.VolumeUnit, volRange, 100); err != nil {
			hwVol = false
		}
	}
	p.mu.Lock()
	p.format, p.srcFormat, p.rate, p.channels = req.Format, src, req.Rate, req.Channels
	p.geometry, p.endpoint, p.fbEP, p.transport = g, byte(res.Endpoint), byte(res.FeedbackEndpoint), tr
	p.perfect, p.detail = res.BitPerfect, res.Detail
	p.volUnit, p.volIface, p.volRange, p.hwVol = volDevice.VolumeUnit, volDevice.VolumeIface, volRange, hwVol
	p.chunks = make(chan []byte, pcmQueueChunks)
	p.cancel = make(chan struct{})
	p.done = make(chan struct{})
	p.ending = make(chan struct{})
	p.endOnce = sync.Once{}
	p.err = nil
	p.mu.Unlock()
	p.startPump()
	return nil
}

const pcmQueueChunks = 8

// controlTransport is the raw control transfer of a usbfs handle: UAC2 volume
// requests the Java USB API cannot reach once the stream is claimed.
type controlTransport interface {
	Control(bmRequestType, bRequest byte, wValue, wIndex uint16, data []byte, expectLen int) ([]byte, error)
}

// setVolume programs a DAC master volume to one console position over the
// opened handle, linear-in-dB across the range read at open.
func setVolume(tr Transport, acInterface, unitID int, vr usb.VolumeRange, percent int) error {
	ctl, ok := tr.(controlTransport)
	if !ok {
		return errors.New("usbplayer: transport cannot send control transfers")
	}
	rq := usb.VolumeSetRequest(acInterface, unitID, usb.VolumeTo1616(vr, percent))
	data, err := usb.FromHex(rq.Data)
	if err != nil {
		return err
	}
	_, err = ctl.Control(rq.BMRequestType, rq.BRequest, uint16(rq.WValue), uint16(rq.WIndex), data, rq.ExpectLen)
	return err
}

// HardwareVolume reports whether the opened stream owns a DAC master volume
// that SetHardwareVolume can drive.
func (p *Player) HardwareVolume() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hwVol && p.transport != nil
}

// SetHardwareVolume moves the DAC's own master volume to a 0..100 position
// while the stream is open, leaving the soft-gain path untouched.
func (p *Player) SetHardwareVolume(percent int) error {
	p.mu.RLock()
	tr, hwVol, iface, unit, vr := p.transport, p.hwVol, p.volIface, p.volUnit, p.volRange
	p.mu.RUnlock()
	if tr == nil || !hwVol {
		return errors.New("usbplayer: stream has no hardware volume")
	}
	return setVolume(tr, iface, unit, vr, percent)
}

// openFailed reports an after-claim open error through the note channel:
// these errors make the ZAT session fall back to the shared HAL without any
// Kotlin-side log of their own.
func (p *Player) openFailed(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	if n, ok := p.provider.(noticer); ok {
		n.Note("usb open fail: " + err.Error())
	}
	return err
}

func (p *Player) startPump() {
	p.mu.RLock()
	tr, g, ep, fb := p.transport, p.geometry, p.endpoint, p.fbEP
	chunks, cancel, done, ending := p.chunks, p.cancel, p.done, p.ending
	p.mu.RUnlock()
	go p.noteRun(g, done)
	go func() {
		var stats *usbfs.Stats
		var err error
		if fb != 0 {
			stats, err = tr.PumpAsync(ep, fb, g, g.PacketsPerURB(), g.DepthFor(8), p.source(chunks, cancel, ending), cancel)
		} else {
			stats, err = tr.Pump(ep, g, g.PacketsPerURB(), g.DepthFor(8), p.source(chunks, cancel, ending), cancel)
		}
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		p.exitNote(stats, err)
		close(done)
	}()
}

// noticer is the optional provider side of pump telemetry: androidcore
// forwards these lines to logcat, where the agent's dropped stderr cannot
// reach. Hosts without the method simply skip the reporting.
type noticer interface{ Note(string) }

func (p *Player) exitNote(stats *usbfs.Stats, err error) {
	n, ok := p.provider.(noticer)
	if !ok {
		return
	}
	if stats == nil {
		n.Note(fmt.Sprintf("pump exit: err=%v", err))
		return
	}
	n.Note(fmt.Sprintf("pump exit: submitted=%d completed=%d bytes=%d frames=%d failures=%d short=%d fb=%d err=%v",
		stats.Submitted, stats.Completed, stats.Bytes, stats.Frames, stats.Failures, stats.ShortSlots, stats.Feedback, err))
}

// liveReporter exposes the usbfs handle's URB counters when the transport has
// them; test transports without Live simply skip the extra field.
func (p *Player) liveReporter() (func() (int64, int64, int64, int32, int32, string), bool) {
	p.mu.RLock()
	tr := p.transport
	p.mu.RUnlock()
	lv, ok := tr.(interface {
		Live() (int64, int64, int64, int32, int32, string)
	})
	if !ok {
		return nil, false
	}
	return lv.Live, true
}

func (p *Player) noteRun(g usbfs.Geometry, done <-chan struct{}) {
	n, ok := p.provider.(noticer)
	if !ok {
		return
	}
	const period = 5 * time.Second
	t := time.NewTicker(period)
	defer t.Stop()
	var last int64
	for {
		select {
		case <-done:
			return
		case <-t.C:
			w := p.written.Load()
			urb := ""
			if lv, ok := p.liveReporter(); ok {
				s, c, f, st, ac, det := lv()
				urb = fmt.Sprintf(" urbs=sub %d out %d fb %d last_status=%d last_bytes=%d %s", s, c, f, st, ac, det)
			}
			n.Note(fmt.Sprintf("pump live: wrote=%d B/5s nominal=%d total_writes=%d%s", w-last, int64(g.BytesPerSecond())*int64(period/time.Second), w, urb))
			last = w
		}
	}
}

func (p *Player) source(chunks <-chan []byte, cancel <-chan struct{}, ending <-chan struct{}) usbfs.Source {
	var pending []byte
	return func(dst []byte) (int, error) {
		for len(pending) < len(dst) {
			select {
			case chunk := <-chunks:
				pending = append(pending, chunk...)
				continue
			default:
			}
			select {
			case <-ending:
				if len(pending) == 0 {
					return 0, io.EOF
				}
			case <-cancel:
				return 0, errors.New("usbplayer: stopped")
			default:
			}
			break
		}
		n := copy(dst, pending)
		pending = pending[n:]
		clear(dst[n:])
		return len(dst), nil
	}
}

func (p *Player) Write(pcm []byte) error {
	p.mu.RLock()
	frameBytes, chunks, cancel, done := p.frameBytes(), p.chunks, p.cancel, p.done
	hw, wire := p.format, p.srcFormat
	err, closed := p.err, p.closed
	p.mu.RUnlock()
	if err != nil {
		return err
	}
	if closed || chunks == nil {
		return errors.New("usbplayer: not open")
	}
	if len(pcm) == 0 {
		return nil
	}
	if len(pcm)%frameBytes != 0 {
		return fmt.Errorf("usbplayer: %d bytes is not whole %d-byte samples", len(pcm), frameBytes)
	}
	if hw != wire {
		pcm = widenPCM(pcm, wire)
	}
	select {
	case chunks <- pcm:
		p.written.Add(int64(len(pcm)))
		return nil
	case <-done:
		return p.Health()
	case <-cancel:
		return errors.New("usbplayer: stopped")
	}
}

// frameBytes sizes the wire stream: Write validates what the ZAT session
// sends, which is srcFormat-wide even when the endpoint was opened wider.
func (p *Player) frameBytes() int {
	f := p.srcFormat
	if f == "" {
		f = p.format
	}
	return f.BytesPerSample() * p.channels
}

func listsFormat(formats []zat.Format, want zat.Format) bool {
	for _, f := range formats {
		if f == want {
			return true
		}
	}
	return false
}

// widenPCM sign-extends 16- or 24-bit packed samples into 32-bit slots,
// byte-for-byte the value a hardware S32_4 alternate expects.
func widenPCM(pcm []byte, from zat.Format) []byte {
	bps := from.BytesPerSample()
	out := make([]byte, len(pcm)/bps*4)
	switch from {
	case zat.S16LE:
		for i, o := 0, 0; i+2 <= len(pcm); i, o = i+2, o+4 {
			v := int32(int16(binary.LittleEndian.Uint16(pcm[i:]))) << 16
			binary.LittleEndian.PutUint32(out[o:], uint32(v))
		}
	case zat.S24LE:
		for i, o := 0, 0; i+3 <= len(pcm); i, o = i+3, o+4 {
			v := int32(pcm[i]) | int32(pcm[i+1])<<8 | int32(pcm[i+2])<<16
			if v&0x800000 != 0 {
				v |= ^0xFFFFFF
			}
			binary.LittleEndian.PutUint32(out[o:], uint32(v<<8))
		}
	}
	return out
}

func (p *Player) Drain() error {
	p.mu.RLock()
	ending, done := p.ending, p.done
	p.mu.RUnlock()
	if ending == nil || done == nil {
		return nil
	}
	p.endOnce.Do(func() { close(ending) })
	<-done
	return p.Health()
}

// Reactivate restarts the USB pump after a draining END: the claimed interface
// and transport stay open, so the next track can feed the same endpoint again.
func (p *Player) Reactivate() error {
	p.mu.Lock()
	if p.closed || p.transport == nil || p.ending == nil || p.done == nil {
		p.mu.Unlock()
		return errors.New("usbplayer: not open")
	}
	select {
	case <-p.done:
	default:
		p.mu.Unlock()
		return errors.New("usbplayer: stream still active")
	}
	p.chunks = make(chan []byte, pcmQueueChunks)
	p.cancel = make(chan struct{})
	p.done = make(chan struct{})
	p.ending = make(chan struct{})
	p.endOnce = sync.Once{}
	p.err = nil
	p.mu.Unlock()
	p.startPump()
	return nil
}

func (p *Player) Drop() error {
	p.mu.Lock()
	if p.transport == nil {
		p.mu.Unlock()
		return nil
	}
	tr, cancel, done := p.transport, p.cancel, p.done
	p.cancel, p.done = nil, nil
	p.mu.Unlock()
	if cancel != nil {
		close(cancel)
	}
	if done != nil {
		<-done
	}
	tr.Abandon()
	p.mu.Lock()
	for {
		select {
		case <-p.chunks:
		default:
			p.chunks = make(chan []byte, pcmQueueChunks)
			p.cancel = make(chan struct{})
			p.done = make(chan struct{})
			p.ending = make(chan struct{})
			p.endOnce = sync.Once{}
			p.err = nil
			p.mu.Unlock()
			p.startPump()
			return nil
		}
	}
}

func (p *Player) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	tr, cancel, done := p.transport, p.cancel, p.done
	p.transport, p.cancel, p.done = nil, nil, nil
	p.mu.Unlock()
	if cancel != nil {
		close(cancel)
	}
	if done != nil {
		<-done
	}
	if tr != nil {
		tr.Abandon()
	}
	if p.provider != nil {
		return p.provider.Close()
	}
	return nil
}

func (p *Player) ActualSampleRate() int { return p.rate }

func (p *Player) OpenedParams() zat.OpenedParams {
	return zat.OpenedParams{Format: p.format, Rate: p.rate, Channels: p.channels}
}

func (p *Player) BitPerfect() (bool, string) { return p.perfect, p.detail }

// Underruns reports nothing: the usbfs pump zero-fills a starved URB instead of
// failing, and its tail is indistinguishable from the end of a track, so any
// counter here would false-positive on every clean EOF.
func (p *Player) Underruns() uint64 { return 0 }

func (p *Player) Health() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.err
}

var _ player.Player = (*Player)(nil)
var _ player.BitPerfectPlayer = (*Player)(nil)
