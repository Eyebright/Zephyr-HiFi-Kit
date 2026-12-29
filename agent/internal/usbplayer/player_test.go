package usbplayer

import (
	"bytes"
	"encoding/binary"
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
	mu           sync.Mutex
	out          []byte
	calls        chan struct{}
	controls     []controlCall
	rangePayload []byte
}

// controlCall records one raw control transfer, mirroring what the usbfs
// ioctl hands the kernel for UAC2 volume requests.
type controlCall struct {
	bmRequestType byte
	bRequest      byte
	wValue        uint16
	wIndex        uint16
	data          []byte
	expectLen     int
}

func (f *fakeTransport) Control(bmRequestType, bRequest byte, wValue, wIndex uint16, data []byte, expectLen int) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.controls = append(f.controls, controlCall{bmRequestType, bRequest, wValue, wIndex, data, expectLen})
	if expectLen > 0 {
		return f.rangePayload, nil
	}
	return nil, nil
}

func (f *fakeTransport) snapshotControls() []controlCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]controlCall(nil), f.controls...)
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

func TestPlayerWidensWireToAdvertisedS32(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:test", Formats: []zat.Format{zat.S32LE}}}}
	p := New(provider, "usb:test")
	if err := p.Open(zat.S16LE, 44100, 2, "usb:test"); err != nil {
		t.Fatal(err)
	}
	if provider.req.Format != zat.S32LE {
		t.Fatalf("host was asked for %s, want the advertised S32_LE", provider.req.Format)
	}
	wire := []byte{0x01, 0x00, 0xFF, 0xFF, 0x00, 0x80, 0xFF, 0x7F}
	want := []byte{
		0x00, 0x00, 0x01, 0x00,
		0x00, 0x00, 0xFF, 0xFF,
		0x00, 0x00, 0x00, 0x80,
		0x00, 0x00, 0xFF, 0x7F,
	}
	if err := p.Write(wire); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	out := append([]byte(nil), tr.out...)
	tr.mu.Unlock()
	if !bytes.Contains(out, want) {
		t.Fatalf("widened PCM missing from the USB stream: %x", out)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPlayerWidensS24WireToAdvertisedS32(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:test", Formats: []zat.Format{zat.S32LE}}}}
	p := New(provider, "usb:test")
	if err := p.Open(zat.S24LE, 96000, 2, "usb:test"); err != nil {
		t.Fatal(err)
	}
	wire := []byte{0x01, 0x02, 0x03, 0xFF, 0xFF, 0x80}
	want := []byte{0x00, 0x01, 0x02, 0x03, 0x00, 0xFF, 0xFF, 0x80}
	if err := p.Write(wire); err != nil {
		t.Fatal(err)
	}
	if err := p.Drain(); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	out := append([]byte(nil), tr.out...)
	tr.mu.Unlock()
	if !bytes.Contains(out, want) {
		t.Fatalf("widened 24-bit PCM missing from the USB stream: %x", out)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
}

// volumeAnswer encodes a GET_RANGE answer for a master volume spanning the
// given dB travel.
func volumeAnswer(minDB, maxDB int) []byte {
	vals := []int32{int32(minDB << 16), int32(maxDB << 16), 1 << 15}
	out := []byte{byte(len(vals) * 4), 0}
	for _, v := range vals {
		u := uint32(v)
		out = append(out, byte(u), byte(u>>8), byte(u>>16), byte(u>>24))
	}
	return out
}

func TestPlayerArmsHardwareVolume(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8), rangePayload: volumeAnswer(-48, 0)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:vol", HwVolume: true, VolumeUnit: 3, VolumeIface: 0}}}
	p := New(provider, "usb:vol")
	if err := p.OpenBitPerfect(zat.S32LE, 44100, 2, "usb:vol"); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if !p.HardwareVolume() {
		t.Fatal("hardware volume was not armed")
	}
	controls := tr.snapshotControls()
	if len(controls) != 2 {
		t.Fatalf("expected GET_RANGE then SET_CUR, got %d transfers", len(controls))
	}
	if controls[0].wValue != 0x0202 || controls[0].wIndex != 0x0300 || controls[0].expectLen == 0 {
		t.Fatalf("probe transfer: %+v", controls[0])
	}
	if controls[1].wValue != 0x0201 || len(controls[1].data) != 4 || int32(binary.LittleEndian.Uint32(controls[1].data)) != 0 {
		t.Fatalf("unity set transfer: %+v", controls[1])
	}
	if err := p.SetHardwareVolume(50); err != nil {
		t.Fatal(err)
	}
	controls = tr.snapshotControls()
	last := controls[len(controls)-1]
	if last.wValue != 0x0201 || int32(binary.LittleEndian.Uint32(last.data)) != -24<<16 {
		t.Fatalf("half-scale transfer: %+v", last)
	}
}

func TestPlayerWithoutHardwareVolume(t *testing.T) {
	tr := &fakeTransport{calls: make(chan struct{}, 8), rangePayload: volumeAnswer(-48, 0)}
	installFakeTransport(t, tr)
	provider := &fakeProvider{devices: []Device{{ID: "usb:plain"}}}
	p := New(provider, "usb:plain")
	if err := p.OpenBitPerfect(zat.S32LE, 44100, 2, "usb:plain"); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.HardwareVolume() {
		t.Fatal("plain DAC must not claim hardware volume")
	}
	if err := p.SetHardwareVolume(50); err == nil {
		t.Fatal("SetHardwareVolume must fail on an unarmed stream")
	}
	if len(tr.snapshotControls()) != 0 {
		t.Fatal("no control transfers without an advertised feature unit")
	}
}
