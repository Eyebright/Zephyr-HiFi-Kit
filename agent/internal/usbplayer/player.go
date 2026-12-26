package usbplayer

import (
	"errors"
	"fmt"
	"io"
	"sync"

	"hifihub/agent/internal/player"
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

// Player sends negotiated PCM or DoP bytes unchanged to a claimed USB endpoint.
type Player struct {
	provider Provider
	device   string
	format   zat.Format
	rate     int
	channels int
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
	advertised, dop := false, false
	for _, dev := range p.provider.Devices() {
		if dev.ID == req.Device {
			advertised = true
			dop = dev.DoP
			break
		}
	}
	if !advertised {
		return fmt.Errorf("usbplayer: USB device %q is not available", req.Device)
	}
	if req.DoP && !dop {
		return errors.New("usbplayer: DoP has not been confirmed for this DAC")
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
		return fmt.Errorf("usbplayer: host converted %s/%d Hz/%d ch to %d B/%d Hz/%d ch", req.Format, req.Rate, req.Channels, res.Subslot, res.Rate, res.Channels)
	}
	tr, err := openTransport(res.FD)
	if err != nil {
		_ = p.provider.Close()
		return err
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
	p.mu.Lock()
	p.format, p.rate, p.channels = req.Format, req.Rate, req.Channels
	p.geometry, p.endpoint, p.fbEP, p.transport = g, byte(res.Endpoint), byte(res.FeedbackEndpoint), tr
	p.perfect, p.detail = res.BitPerfect, res.Detail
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

func (p *Player) startPump() {
	p.mu.RLock()
	tr, g, ep, fb := p.transport, p.geometry, p.endpoint, p.fbEP
	chunks, cancel, done, ending := p.chunks, p.cancel, p.done, p.ending
	p.mu.RUnlock()
	go func() {
		var err error
		if fb != 0 {
			_, err = tr.PumpAsync(ep, fb, g, g.PacketsPerURB(), g.DepthFor(4), p.source(chunks, cancel, ending), cancel)
		} else {
			_, err = tr.Pump(ep, g, g.PacketsPerURB(), g.DepthFor(4), p.source(chunks, cancel, ending), cancel)
		}
		p.mu.Lock()
		p.err = err
		p.mu.Unlock()
		close(done)
	}()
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
	select {
	case chunks <- pcm:
		return nil
	case <-done:
		return p.Health()
	case <-cancel:
		return errors.New("usbplayer: stopped")
	}
}

func (p *Player) frameBytes() int { return p.format.BytesPerSample() * p.channels }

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
