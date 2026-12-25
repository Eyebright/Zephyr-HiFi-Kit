package usbplayer

import (
	"bytes"
	"errors"
	"io"
	"sync"
	"testing"

	"hifihub/agent/internal/usbfs"
	"hifihub/zat"
)

type fakeProvider struct {
	req     Request
	devices []Device
	closes  int
	err     error
}

func (f *fakeProvider) Devices() []Device { return f.devices }
func (f *fakeProvider) Open(req Request) (Response, error) {
	f.req = req
	if f.err != nil {
		return Response{}, f.err
	}
	return Response{FD: 9, Endpoint: 1, Rate: req.Rate, Channels: req.Channels, Subslot: req.Format.BytesPerSample(), FramesPerSecond: 8000, BitPerfect: req.DoP}, f.err
}
func (f *fakeProvider) Close() error { f.closes++; return nil }

type fakeTransport struct {
	mu    sync.Mutex
	out   []byte
	calls chan struct{}
}

func (f *fakeTransport) Pump(_ byte, _ usbfs.Geometry, _, _ int, src usbfs.Source, stop <-chan struct{}) (*usbfs.Stats, error) {
	buf := make([]byte, 48)
	for {
		select {
		case <-stop:
			return &usbfs.Stats{}, nil
		default:
		}
		n, err := src(buf)
		select {
		case f.calls <- struct{}{}:
		default:
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return &usbfs.Stats{}, nil
			}
			return nil, err
		}
		f.mu.Lock()
		f.out = append(f.out, buf[:n]...)
		f.mu.Unlock()
	}
}
func (f *fakeTransport) PumpAsync(epOut, _ byte, g usbfs.Geometry, packets, depth int, src usbfs.Source, stop <-chan struct{}) (*usbfs.Stats, error) {
	return f.Pump(epOut, g, packets, depth, src, stop)
}
func (f *fakeTransport) Abandon() {}

func installFakeTransport(t *testing.T, tr *fakeTransport) {
	t.Helper()
	old := openTransport
	openTransport = func(int) (Transport, error) { return tr, nil }
	t.Cleanup(func() { openTransport = old })
}

func TestPlayerStreamsPCMAndDrains(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:test"}}}
	p := New(provider, "usb:test")
	if err := p.Open(zat.S24LE, 384000, 2, "usb:test"); err != nil {
		t.Fatal(err)
	}
	if p.ActualSampleRate() != 384000 || p.OpenedParams().Channels != 2 {
		t.Fatalf("wrong opened parameters: %+v", p.OpenedParams())
	}
	pcm := []byte{1, 2, 3, 4, 5, 6}
	if err := p.Write(pcm); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(); err != nil {
		t.Fatal(err)
	}
	if n := p.Underruns(); n != 0 {
		t.Fatalf("the usbfs pump zero-fills a starved URB instead of failing, so it must report 0 underruns, got %d", n)
	}
	tr.mu.Lock()
	out := append([]byte(nil), tr.out...)
	tr.mu.Unlock()
	if !bytes.Contains(out, pcm) {
		t.Fatalf("USB stream lost PCM: %x", out)
	}
	if err := p.Close(); err != nil || provider.closes != 1 {
		t.Fatalf("close: err=%v closes=%d", err, provider.closes)
	}
}

func TestPlayerSendsSilenceAndRestartsAfterDrop(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:test"}}}
	p := New(provider, "usb:test")
	if err := p.Open(zat.S16LE, 48000, 2, "usb:test"); err != nil {
		t.Fatal(err)
	}
	<-tr.calls
	if err := p.Drop(); err != nil {
		t.Fatal(err)
	}
	<-tr.calls
	tr.mu.Lock()
	for _, b := range tr.out {
		if b != 0 {
			tr.mu.Unlock()
			t.Fatalf("idle USB stream was not silent: %x", tr.out)
		}
	}
	tr.mu.Unlock()
	if provider.closes != 0 {
		t.Fatal("Drop released the claimed USB interface")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPlayerReactivatesAfterDrain(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:test"}}}
	p := New(provider, "usb:test")
	if err := p.Open(zat.S24LE, 384000, 2, "usb:test"); err != nil {
		t.Fatal(err)
	}
	first := []byte{1, 2, 3, 4, 5, 6}
	if err := p.Write(first); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(); err != nil {
		t.Fatal(err)
	}
	if err := p.Reactivate(); err != nil {
		t.Fatalf("reactivate after drain: %v", err)
	}
	second := []byte{9, 10, 11, 12, 13, 14}
	if err := p.Write(second); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	out := append([]byte(nil), tr.out...)
	tr.mu.Unlock()
	if !bytes.Contains(out, first) || !bytes.Contains(out, second) {
		t.Fatalf("USB stream lost audio across reactivate: %x", out)
	}
	if provider.closes != 0 {
		t.Fatal("Reactivate released the claimed USB interface")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPlayerValidatesDoPAndProviderGeometry(t *testing.T) {
	installFakeTransport(t, &fakeTransport{calls: make(chan struct{}, 1)})
	provider := &fakeProvider{devices: []Device{{ID: "usb:test"}}}
	p := New(provider, "usb:test")
	if err := p.OpenDoP(zat.S24LE, 176400, 2, "usb:test", 2822400); err == nil {
		t.Fatal("accepted DoP without advertised support")
	}
	provider.devices = []Device{{ID: "usb:test", DoP: true}}
	if err := p.OpenDoP(zat.S24LE, 176400, 2, "usb:test", 2822401); err == nil {
		t.Fatal("accepted invalid DSD rate")
	}
	if err := p.OpenDoP(zat.S24LE, 176400, 2, "usb:test", 2822400); err != nil {
		t.Fatal(err)
	}
	if !provider.req.DoP {
		t.Fatal("DoP request was not forwarded")
	}
	if perfect, _ := p.BitPerfect(); !perfect {
		t.Fatal("DoP stream was not marked bit-perfect")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}
