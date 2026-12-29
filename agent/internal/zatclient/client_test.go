package zatclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net"
	"reflect"
	"sync"
	"syscall"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/agent/internal/usbplayer"
	"hifihub/zat"
)

// --- fake player ---

type testPlayer struct {
	mu         sync.Mutex
	format     zat.Format
	rate       int
	channels   int
	device     string
	pcm        []byte
	writes     int
	drained    bool
	dropped    bool
	closed     bool
	drains     int
	drops      int
	closes     int
	opens      int
	openErr    error
	writeErr   error
	writeFails int
	bitPerf    bool
	perfDetail string
	bufFrames  int
	actual     int
	underruns  uint64
	// invalid models a backend left inactive by Drain (ALSA SETUP, AAudio
	// stopped, USB pump ended): writes fail until Reactivate or Open succeeds.
	invalid       bool
	reactivateErr error
	reactivations int
}

func (p *testPlayer) setUnderruns(n uint64) {
	p.mu.Lock()
	p.underruns = n
	p.mu.Unlock()
}

func (p *testPlayer) Underruns() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.underruns
}

func (p *testPlayer) Open(f zat.Format, rate, ch int, dev string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openErr != nil {
		return p.openErr
	}
	p.format, p.rate, p.channels, p.device = f, rate, ch, dev
	p.invalid = false
	p.closed = false
	p.opens++
	return nil
}
func (p *testPlayer) OpenBitPerfect(f zat.Format, rate, ch int, dev string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openErr != nil {
		return p.openErr
	}
	p.format, p.rate, p.channels, p.device = f, rate, ch, dev
	p.bitPerf = true
	p.invalid = false
	p.closed = false
	p.opens++
	return nil
}

// T3① disclosure fields on the shared fake: perfDetail overrides the BitPerfect
// detail text, bufFrames feeds the BufferFrames probe (0 keeps the 4096 fallback).
func (p *testPlayer) BitPerfect() (bool, string) {
	if p.perfDetail != "" {
		return p.bitPerf, p.perfDetail
	}
	return p.bitPerf, "test"
}

func (p *testPlayer) BufferFrames() int { return p.bufFrames }

func (p *testPlayer) OpenedParams() zat.OpenedParams {
	p.mu.Lock()
	defer p.mu.Unlock()
	rate := p.rate
	if p.actual > 0 {
		rate = p.actual
	}
	return zat.OpenedParams{Format: p.format, Rate: rate, Channels: p.channels}
}

func (p *testPlayer) ActualSampleRate() int { return p.OpenedParams().Rate }

type actualRateOnlyPlayer struct {
	player.Player
	actual int
}

func (p *actualRateOnlyPlayer) ActualSampleRate() int { return p.actual }

func (p *testPlayer) Write(pcm []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.invalid {
		return errors.New("player: snd_pcm_writei: File descriptor in bad state")
	}
	if p.writeFails > 0 {
		p.writeFails--
		if p.writeErr != nil {
			return p.writeErr
		}
		return errors.New("test transient write failure")
	}
	if p.writeErr != nil {
		return p.writeErr
	}
	p.pcm = append(p.pcm, pcm...)
	p.writes++
	return nil
}
func (p *testPlayer) Drain() error {
	p.mu.Lock()
	p.drained = true
	p.invalid = true
	p.drains++
	p.mu.Unlock()
	return nil
}
func (p *testPlayer) Reactivate() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reactivateErr != nil {
		return p.reactivateErr
	}
	p.invalid = false
	p.reactivations++
	return nil
}
func (p *testPlayer) Drop() error {
	p.mu.Lock()
	p.dropped = true
	p.drops++
	p.mu.Unlock()
	return nil
}
func (p *testPlayer) Close() error {
	p.mu.Lock()
	p.closed = true
	p.closes++
	p.mu.Unlock()
	return nil
}
func (p *testPlayer) snapshot() ([]byte, int, bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.pcm...), p.writes, p.drained, p.closed
}
func (p *testPlayer) counts() (opens, drains, drops, closes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opens, p.drains, p.drops, p.closes
}

func (p *testPlayer) reactivationCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reactivations
}

func rampPCM(frames, channels, bps int) []byte {
	pcm := make([]byte, frames*channels*bps)
	for i := 0; i < frames*channels; i++ {
		v := int32((i*137)%65536) - 32768
		off := i * bps
		for k := 0; k < bps; k++ {
			pcm[off+k] = byte(v >> (8 * k))
		}
	}
	return pcm
}

type testUSBProvider struct {
	devices []usbplayer.Device
	req     usbplayer.Request
	closes  int
}

func (p *testUSBProvider) Devices() []usbplayer.Device { return p.devices }
func (p *testUSBProvider) Open(req usbplayer.Request) (usbplayer.Response, error) {
	p.req = req
	return usbplayer.Response{FD: 1, Endpoint: 1, Rate: req.Rate, Channels: req.Channels,
		Subslot: req.Format.BytesPerSample(), FramesPerSecond: 8000, BitPerfect: req.DoP}, nil
}
func (p *testUSBProvider) Close() error { p.closes++; return nil }

// --- fake source (server side of one connection) ---

type fakeSource struct {
	t    *testing.T
	ln   net.Listener
	conn net.Conn
	seq  uint32
}

func newFakeSource(t *testing.T) *fakeSource {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSource{t: t, ln: ln}
}
func (f *fakeSource) addr() string { return f.ln.Addr().String() }
func (f *fakeSource) accept() {
	f.t.Helper()
	_ = f.ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	c, err := f.ln.Accept()
	if err != nil {
		f.t.Fatalf("accept: %v", err)
	}
	f.conn = c
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
}
func (f *fakeSource) read() zat.Frame {
	f.t.Helper()
	fr, err := zat.ReadFrame(f.conn)
	if err != nil {
		f.t.Fatalf("source read: %v", err)
	}
	return fr
}
func (f *fakeSource) send(ty zat.Type, v any) {
	f.t.Helper()
	f.seq++
	fr, err := zat.ControlFrame(ty, f.seq, v)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := zat.WriteFrame(f.conn, fr); err != nil {
		f.t.Fatalf("source send %s: %v", ty, err)
	}
}
func (f *fakeSource) sendAudio(pts uint64, pcm []byte) {
	f.t.Helper()
	f.seq++
	fr := zat.AudioFrame(f.seq, zat.AudioPayload{PTS: pts, TrackID: "trk-1", PCM: pcm})
	if err := zat.WriteFrame(f.conn, fr); err != nil {
		f.t.Fatalf("source audio: %v", err)
	}
}
func (f *fakeSource) close() {
	_ = f.ln.Close()
	if f.conn != nil {
		_ = f.conn.Close()
	}
}

func newTestClient(addr string, fp *testPlayer) *Client {
	c := New(addr, "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "hw:0,0", Name: "DAC"}, {HW: "null"}} })
	c.WithPlayerFactory(func() player.Player { return fp })
	return c
}

func runClient(c *Client) chan error {
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
	return done
}

func TestUSBDeviceGone(t *testing.T) {
	for _, err := range []error{syscall.ENODEV, syscall.EBADF, errors.Join(errors.New("usbfs"), syscall.ENODEV)} {
		if !usbDeviceGone(err) {
			t.Fatalf("device-gone error not recognized: %v", err)
		}
	}
	for _, err := range []error{nil, errors.New("underrun"), syscall.EIO, syscall.EPIPE} {
		if usbDeviceGone(err) {
			t.Fatalf("ordinary error treated as device removal: %v", err)
		}
	}
}

func TestClearPreferredDevice(t *testing.T) {
	c := New("", "test", func() (string, string) { return "", "" }, nil)
	c.SetDevice("usb:gone")
	c.clearPreferredDevice("usb:other")
	if c.PreferredDevice() != "usb:gone" {
		t.Fatal("unrelated device removal cleared the preference")
	}
	c.clearPreferredDevice("usb:gone")
	if c.PreferredDevice() != "" || c.Snapshot().PrefDevice != "" {
		t.Fatal("removed USB device remained preferred")
	}
}

func TestUSBCapabilitiesAndHotplugReport(t *testing.T) {
	usb := &testUSBProvider{devices: []usbplayer.Device{{
		ID: "usb:test", Name: "USB DAC", Formats: []zat.Format{zat.S24LE},
		Rates: []int{768000}, MaxChannels: 2, DoP: true, MQA: true,
	}}}
	c := New("127.0.0.1:1", "test", func() (string, string) { return "n", "s" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "default"}} }).WithUSBProvider(usb)
	if c.PreferredDevice() != "usb:test" {
		t.Fatalf("USB DAC was not preferred: %q", c.PreferredDevice())
	}
	caps := c.capabilities()
	if !caps.DoP || !caps.MQA || !reflect.DeepEqual(caps.ALSADevices, []string{"default", "usb:test"}) {
		t.Fatalf("USB capabilities missing: %+v", caps)
	}
	s := newSession(c, nil, "n")
	if report := s.capabilityReport(); report == nil || report.Rates[len(report.Rates)-1] != 768000 {
		t.Fatalf("first capability report: %+v", report)
	}
	if report := s.capabilityReport(); report != nil {
		t.Fatalf("unchanged capabilities reported again: %+v", report)
	}
	usb.devices = nil
	if report := s.capabilityReport(); report == nil || len(report.ALSADevices) != 1 {
		t.Fatalf("unplug report: %+v", report)
	}
}

func TestSetupAckReportsActualOpenedRate(t *testing.T) {
	src := newFakeSource(t)
	defer src.close()
	fp := &testPlayer{actual: 768000}
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	if fr := src.read(); fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 100})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s", TrackID: "t", Format: zat.S16LE,
		Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	fr := src.read()
	if fr.Type != zat.TypeSetupAck {
		t.Fatalf("expected SETUP_ACK, got %s", fr.Type)
	}
	var ack zat.SetupAck
	if err := json.Unmarshal(fr.Payload, &ack); err != nil {
		t.Fatal(err)
	}
	if !ack.OK || ack.Opened.Rate != 768000 {
		t.Fatalf("ack did not report opened rate: %+v", ack)
	}
	_ = src.conn.Close()
	<-done
}

func TestOpenedParamsUsesActualSampleRateWithoutOpenedParams(t *testing.T) {
	setup := zat.Setup{Format: zat.S16LE, Rate: 44100, Channels: 2}
	base := &testPlayer{}
	p := &actualRateOnlyPlayer{Player: base, actual: 768000}
	if err := p.Open(setup.Format, setup.Rate, setup.Channels, "default"); err != nil {
		t.Fatal(err)
	}
	got := openedParams(p, setup)
	if got.Rate != 768000 || got.Format != setup.Format || got.Channels != setup.Channels {
		t.Fatalf("opened params = %+v", got)
	}
	p.actual = 0
	if got := openedParams(p, setup); got.Rate != setup.Rate {
		t.Fatalf("zero actual rate did not fall back to setup: %+v", got)
	}
}

func TestRefreshActualRateTracksPlayerChanges(t *testing.T) {
	c := New("", "test", func() (string, string) { return "", "" }, nil)
	s := newSession(c, nil, "n")
	fp := &testPlayer{rate: 44100, actual: 48000}
	s.refreshActualRate(fp)
	if s.actualRate != 48000 {
		t.Fatalf("actual rate = %d, want 48000", s.actualRate)
	}
	fp.mu.Lock()
	fp.actual = 768000
	fp.mu.Unlock()
	s.refreshActualRate(fp)
	if s.actualRate != 768000 {
		t.Fatalf("actual rate = %d, want 768000", s.actualRate)
	}
}

func TestSnapshotSeparatesSourceAndOutputRates(t *testing.T) {
	src := newFakeSource(t)
	defer src.close()
	fp := &testPlayer{actual: 768000}
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	if fr := src.read(); fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 100})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s", TrackID: "t", Format: zat.S16LE,
		Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	if fr := src.read(); fr.Type != zat.TypeSetupAck {
		t.Fatalf("expected SETUP_ACK, got %s", fr.Type)
	}
	src.send(zat.TypeTrackMeta, zat.TrackMeta{TrackID: "t", Title: "Source", Codec: "flac",
		Rate: 44100, Channels: 2, SourceRate: 96000, SourceBits: 24, BitRate: 2304000})
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap := c.Snapshot()
		if snap.SourceRate == 96000 && snap.SourceBits == 24 && snap.BitRate == 2304000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("source metadata not captured: %+v", snap)
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap := c.Snapshot()
	if snap.Rate != 44100 || snap.OutputRate != 768000 || snap.SourceRate != 96000 || snap.SourceBits != 24 || snap.BitRate != 2304000 {
		t.Fatalf("source/output metadata mixed: %+v", snap)
	}
	_ = src.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("status read: %v", err)
		}
		if fr.Type != zat.TypeStatus {
			continue
		}
		var st zat.Status
		if err := json.Unmarshal(fr.Payload, &st); err != nil {
			t.Fatal(err)
		}
		if st.SessionID == "s" && st.OutputRate == 768000 {
			break
		}
	}
	src.send(zat.TypeTeardown, zat.Teardown{SessionID: "s", Reason: "test_done"})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

// --- tests ---

func TestApplyVolume(t *testing.T) {
	pcm := rampPCM(4, 2, 2)
	if got := applyVolume(pcm, zat.S16LE, 100, false); !bytes.Equal(got, pcm) {
		t.Fatal("unity volume must return input unchanged")
	}
	if got := applyVolume(pcm, zat.S16LE, 0, true); !bytes.Equal(got, make([]byte, len(pcm))) {
		t.Fatal("zero volume must be silence")
	}
	half := applyVolume(pcm, zat.S16LE, 50, false)
	for i := 0; i+2 <= len(pcm); i += 2 {
		src := int16(binary.LittleEndian.Uint16(pcm[i:]))
		got := int16(binary.LittleEndian.Uint16(half[i:]))
		// float64 scale with round-to-nearest: within half an LSB of the exact
		// product, and symmetric about silence (the old truncation biased
		// negative samples toward zero).
		want := float64(src) * percentToGain(50)
		if d := float64(got) - want; d < -0.5 || d > 0.5 {
			t.Fatalf("S16 sample %d: got %d want round(%.1f)", i/2, got, want)
		}
	}
	// T3②: undithered output hugs the exact scale within 0.5 LSB, and dithered
	// output stays within 1.5 LSB (±1 LSB TPDF plus the single rounding) while
	// genuinely decorrelating the quantisation over a long ramp.
	long := rampPCM(2000, 2, 2)
	exact := applyVolume(long, zat.S16LE, 50, false)
	dithered := applyVolume(long, zat.S16LE, 50, true)
	differs := false
	for i := 0; i+2 <= len(long); i += 2 {
		want := float64(int16(binary.LittleEndian.Uint16(long[i:]))) * percentToGain(50)
		for _, s := range []struct {
			name string
			buf  []byte
			lim  float64
		}{{"exact", exact, 0.5}, {"dithered", dithered, 1.5}} {
			got := float64(int16(binary.LittleEndian.Uint16(s.buf[i:])))
			if d := got - want; d < -s.lim - 1e-9 || d > s.lim + 1e-9 {
				t.Fatalf("%s sample %d deviates by %.2f from the exact scale", s.name, i/2, d)
			}
		}
		if int16(binary.LittleEndian.Uint16(dithered[i:])) != int16(binary.LittleEndian.Uint16(exact[i:])) {
			differs = true
		}
	}
	if !differs {
		t.Fatal("dither must decorrelate quantisation on long ramps")
	}
	// S24 and S32 scale without overflow; dither only concerns 16-bit output.
	for _, f := range []zat.Format{zat.S24LE, zat.S32LE} {
		p := rampPCM(4, 2, f.BytesPerSample())
		out := applyVolume(p, f, 50, false)
		if len(out) != len(p) {
			t.Fatalf("%s length mismatch", f)
		}
		if alt := applyVolume(p, f, 50, true); !bytes.Equal(alt, out) {
			t.Fatalf("%s must ignore the dither flag", f)
		}
	}
}

// TestPercentToGainCurve pins the MPD-style exponential loudness mapping: the
// endpoints, monotonicity, and reference positions (the Android endpoint's dB
// readout mirrors this formula, so the numbers are a cross-shell contract).
func TestPercentToGainCurve(t *testing.T) {
	if g := percentToGain(100); g != 1 {
		t.Fatalf("position 100 must be exact unity, got %v", g)
	}
	if g := percentToGain(0); g != 0 {
		t.Fatalf("position 0 must be silence, got %v", g)
	}
	if g := percentToGain(-5); g != 0 {
		t.Fatalf("negative positions clamp to silence, got %v", g)
	}
	if g := percentToGain(140); g != 1 {
		t.Fatalf("positions above 100 clamp to unity, got %v", g)
	}
	refs := []struct{ pct, want float64 }{
		{25, 0.032059},
		{50, 0.119203},
		{75, 0.356088},
	}
	for _, r := range refs {
		if g := percentToGain(r.pct); math.Abs(g-r.want) > 1e-5 {
			t.Fatalf("percentToGain(%v) = %v, want %v", r.pct, g, r.want)
		}
	}
	prev := -1.0
	for i := 0; i <= 100; i++ {
		if g := percentToGain(float64(i)); g <= prev && i > 0 {
			t.Fatalf("curve must rise monotonically: %v at %d follows %v", g, i, prev)
		} else {
			prev = g
		}
	}
}

func TestSetDeviceFromSource(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)

	src.accept()
	if fr := src.read(); fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "zat/0.1", PrebufferMS: 200})
	src.send(zat.TypeSetDevice, zat.SetDevice{Device: "hw:1,0"})

	deadline := time.Now().Add(3 * time.Second)
	for c.PreferredDevice() != "hw:1,0" {
		if time.Now().After(deadline) {
			t.Fatal("SET_DEVICE did not set the preferred device")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Idle STATUS (no session yet) must carry the preferred device.
	var sawPref bool
	for time.Now().Before(deadline) && !sawPref {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			break
		}
		if fr.Type == zat.TypeStatus {
			var st zat.Status
			_ = json.Unmarshal(fr.Payload, &st)
			if st.PrefDevice == "hw:1,0" && st.SessionID == "" {
				sawPref = true
			}
		}
	}
	if !sawPref {
		t.Fatal("idle STATUS never reported pref_device")
	}

	// The preferred device overrides the SETUP suggestion.
	deadline = time.Now().Add(3 * time.Second)
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	var ack zat.SetupAck
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("setup ack: %v", err)
		}
		if fr.Type == zat.TypeSetupAck {
			_ = json.Unmarshal(fr.Payload, &ack)
			break
		}
	}
	if !ack.OK {
		t.Fatalf("setup ack not ok: %+v", ack)
	}
	fp.mu.Lock()
	dev := fp.device
	fp.mu.Unlock()
	if dev != "hw:1,0" {
		t.Fatalf("player opened %q, want preferred hw:1,0", dev)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

// caps.power is the whole reason a server shows a power control, so the agent
// advertises exactly what it was wired with, runs only that, and stops the stream
// before handing the machine to systemd. A verb it never offered is refused with a
// non-fatal ERROR, leaving the session and the connection standing.
func TestHostActionFromSource(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	var mu sync.Mutex
	var ran []string
	powerErr := error(nil)
	var cli *Client
	run := func(action string) error {
		mu.Lock()
		defer mu.Unlock()
		ran = append(ran, action)
		if cli.Playing() {
			powerErr = errors.New("power action ran while playback was still live")
		}
		return nil
	}
	cli = newTestClient(src.addr(), fp).WithPower(
		func() []string { return []string{zat.PowerReboot} }, run)
	c := cli
	done := runClient(c)
	src.accept()
	helloFrame := src.read()
	if helloFrame.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", helloFrame.Type)
	}
	var hello zat.Hello
	if err := json.Unmarshal(helloFrame.Payload, &hello); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(hello.Caps.Power, []string{zat.PowerReboot}) {
		t.Fatalf("caps.power = %v", hello.Caps.Power)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})

	src.send(zat.TypeHostAction, zat.HostAction{Action: zat.PowerSuspend})
	deadline := time.Now().Add(3 * time.Second)
	_ = src.conn.SetReadDeadline(deadline)
	var refused *zat.Error
	for time.Now().Before(deadline) && refused == nil {
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			break
		}
		if fr.Type == zat.TypeHostAction {
			t.Fatal("the agent echoed the host action back")
		}
		if fr.Type == zat.TypeError {
			var ze zat.Error
			_ = json.Unmarshal(fr.Payload, &ze)
			refused = &ze
		}
	}
	if refused == nil || refused.Code != zat.ErrPowerUnsupported || refused.Fatal {
		t.Fatalf("unadvertised action = %+v", refused)
	}
	_ = src.conn.SetReadDeadline(time.Time{})
	if !c.Snapshot().Connected {
		t.Fatal("a refused host action dropped the connection")
	}
	mu.Lock()
	if len(ran) != 0 {
		t.Fatalf("unadvertised action ran: %v", ran)
	}
	mu.Unlock()

	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read() // SETUP_ACK
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	src.sendAudio(0, rampPCM(1000, 2, 2))
	waitPlaying(t, c, true)
	src.send(zat.TypeHostAction, zat.HostAction{Action: zat.PowerReboot})
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done2 := len(ran) > 0
		mu.Unlock()
		if done2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(ran, []string{zat.PowerReboot}) {
		t.Fatalf("advertised action never ran: %v", ran)
	}
	if powerErr != nil {
		t.Fatal(powerErr)
	}
	if c.Playing() {
		t.Fatal("still playing after the host action")
	}
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

func TestSetupDeviceLockOverridesLocalPreference(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	c.SetDevice("hw:1,0")
	done := runClient(c)

	src.accept()
	if fr := src.read(); fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "zat/0.1", PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-locked", TrackID: "trk-1", Format: zat.S16LE,
		Rate: 44100, Channels: 2, ALSADevice: "hw:0,0", LockDevice: true})

	deadline := time.Now().Add(3 * time.Second)
	var ack zat.SetupAck
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("setup ack: %v", err)
		}
		if fr.Type == zat.TypeSetupAck {
			_ = json.Unmarshal(fr.Payload, &ack)
			break
		}
	}
	if !ack.OK {
		t.Fatalf("setup ack not ok: %+v", ack)
	}
	fp.mu.Lock()
	dev := fp.device
	fp.mu.Unlock()
	if dev != "hw:0,0" {
		t.Fatalf("locked setup opened %q, want server-selected hw:0,0", dev)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-locked"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

func TestHandshakePlaybackRoundTrip(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)

	src.accept()
	hello := src.read()
	if hello.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", hello.Type)
	}
	var h zat.Hello
	_ = json.Unmarshal(hello.Payload, &h)
	if h.NodeID != "n-1" || h.SecretSHA256 != secretHash("secret-1") {
		t.Fatalf("bad hello creds: %+v", h)
	}
	if len(h.Caps.ALSADevices) != 2 {
		t.Fatalf("caps devices not declared: %+v", h.Caps)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{SessionID: "", ServerVersion: "zat/0.1", PrebufferMS: 200})

	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0", TotalSamples: 3000})
	ackF := src.read()
	if ackF.Type != zat.TypeSetupAck {
		t.Fatalf("expected SETUP_ACK, got %s", ackF.Type)
	}
	var ack zat.SetupAck
	_ = json.Unmarshal(ackF.Payload, &ack)
	if !ack.OK || ack.Opened.Rate != 44100 || ack.Opened.Format != zat.S16LE {
		t.Fatalf("bad setup ack: %+v", ack)
	}
	if ack.BufferFrames != 4096 {
		t.Fatalf("BufferFrames = %d, want the no-probe fallback 4096", ack.BufferFrames)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	src.send(zat.TypeTrackMeta, zat.TrackMeta{TrackID: "trk-1", Title: "One More Time", Artist: "Daft Punk", DurationMS: 5000, Codec: "wav", Rate: 44100, Channels: 2})
	pcm := rampPCM(3000, 2, 2)
	// Send in two chunks to exercise multi-frame rendering.
	half := len(pcm) / 2
	half -= half % 4
	src.sendAudio(0, pcm[:half])
	src.sendAudio(uint64(half/4), pcm[half:])

	// Collect a STATUS while playing.
	deadline := time.Now().Add(3 * time.Second)
	var sawPlaying bool
	var lastPTS uint64
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			break
		}
		if fr.Type == zat.TypeStatus {
			var st zat.Status
			_ = json.Unmarshal(fr.Payload, &st)
			if st.State == "playing" {
				sawPlaying = true
				lastPTS = st.PTS
			}
		}
	}
	if !sawPlaying {
		t.Fatal("never received a playing STATUS")
	}
	if !c.Playing() {
		t.Fatal("client.Playing() false during playback")
	}
	snap := c.Snapshot()
	if snap.Title != "One More Time" || snap.Artist != "Daft Punk" {
		t.Fatalf("meta not captured: %+v", snap)
	}

	_ = src.conn.SetDeadline(time.Now().Add(5 * time.Second))
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish after STOP")
	}
	got, writes, _, _ := fp.snapshot()
	if !bytes.Equal(got, pcm) {
		t.Fatalf("rendered PCM != source (%d vs %d bytes, %d writes)", len(got), len(pcm), writes)
	}
	_, drains, drops, closes := fp.counts()
	if drains == 0 || drops != 0 || closes == 0 {
		t.Fatalf("EOF STOP did not drain+close: drains=%d drops=%d closes=%d", drains, drops, closes)
	}
	if lastPTS == 0 {
		t.Fatal("STATUS pts never advanced")
	}
	if c.Playing() {
		t.Fatal("client.Playing() true after STOP")
	}
}

func TestAuthRejected(t *testing.T) {
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), &testPlayer{})
	done := runClient(c)
	src.accept()
	src.read() // HELLO
	src.send(zat.TypeError, zat.Error{Code: zat.ErrAuthFailed, Detail: "secret mismatch", Fatal: true})
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected auth error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client hung on auth rejection")
	}
	if c.Playing() {
		t.Fatal("playing after auth failure")
	}
}

func TestSetupOpenFailure(t *testing.T) {
	fp := &testPlayer{openErr: errors.New("alsa open failed")}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:9,9"})
	ackF := src.read()
	var ack zat.SetupAck
	_ = json.Unmarshal(ackF.Payload, &ack)
	if ack.OK {
		t.Fatal("SETUP_ACK ok=true despite open failure")
	}
	if ack.Detail == "" {
		t.Fatal("SETUP_ACK missing failure detail")
	}
	src.send(zat.TypeTeardown, zat.Teardown{SessionID: "s-1", Reason: "setup_failed"})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung after setup failure")
	}
}

func TestSetupAckCarriesFallbackDisclosure(t *testing.T) {
	fp := &testPlayer{
		perfDetail: zat.SetupFallbackDetail("plug:hw:0,0", "hw:0,0 busy"),
		bufFrames:  2048,
	}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read() // HELLO
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	ackF := src.read()
	var ack zat.SetupAck
	_ = json.Unmarshal(ackF.Payload, &ack)
	if !ack.OK {
		t.Fatalf("SETUP_ACK not ok: %+v", ack)
	}
	if zat.SetupFallbackDevice(ack.Detail) != "plug:hw:0,0" {
		t.Fatalf("SETUP_ACK lost the fallback disclosure: %q", ack.Detail)
	}
	if ack.BitPerfect {
		t.Fatal("plain-path disclosure must not flip bit-perfect")
	}
	if ack.BufferFrames != 2048 {
		t.Fatalf("BufferFrames = %d, want the player-reported 2048", ack.BufferFrames)
	}
	src.send(zat.TypeTeardown, zat.Teardown{SessionID: "s-1", Reason: "done"})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung after disclosure")
	}
}

func TestLocalStopSendsTeardown(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read() // SETUP_ACK
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	src.sendAudio(0, rampPCM(1000, 2, 2))

	// Wait until the client reports playing, then stop locally.
	waitPlaying(t, c, true)
	if err := c.Stop(); err != nil {
		t.Fatalf("local stop: %v", err)
	}
	// The source must receive TEARDOWN.
	_ = src.conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var sawTeardown bool
	for {
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			break
		}
		if fr.Type == zat.TypeTeardown {
			var td zat.Teardown
			_ = json.Unmarshal(fr.Payload, &td)
			if td.Reason == "user_stop" {
				sawTeardown = true
				break
			}
		}
	}
	if !sawTeardown {
		t.Fatal("local stop did not send TEARDOWN(user_stop)")
	}
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish after local stop")
	}
	if c.Playing() {
		t.Fatal("playing after local stop")
	}
}

func TestPauseDiscardsAudioThenResume(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	// Prebuffer off: the chunks this test feeds are far below any target, and the
	// pause path — not the first-write gate — is what is under test.
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	paused, err := c.TogglePause()
	if err != nil || !paused {
		t.Fatalf("toggle pause: paused=%v err=%v", paused, err)
	}
	if c.Playing() {
		t.Fatal("Playing() true while paused")
	}
	if _, _, _, closes := fp.counts(); closes != 0 {
		t.Fatal("non-ALSA player was closed on pause")
	}
	// Audio sent while paused must be discarded.
	src.sendAudio(0, rampPCM(500, 2, 2))
	time.Sleep(150 * time.Millisecond)
	if _, writes, _, _ := fp.snapshot(); writes != 0 {
		t.Fatalf("audio rendered while paused: %d writes", writes)
	}
	// Resume.
	paused, _ = c.TogglePause()
	if paused {
		t.Fatal("expected resume")
	}
	waitPlaying(t, c, true)
	src.sendAudio(500, rampPCM(500, 2, 2))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, writes, _, _ := fp.snapshot(); writes == 0 {
		t.Fatal("no audio rendered after resume")
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

// gatePlayer blocks the first Write until released, emulating the ALSA sample
// clock so a pause can land mid-render (the real-device resume scenario).
type gatePlayer struct {
	*testPlayer
	gate chan struct{}
}

func (g *gatePlayer) Write(pcm []byte) error {
	<-g.gate
	return g.testPlayer.Write(pcm)
}

type pauseReleasePlayer struct{ *testPlayer }

func (*pauseReleasePlayer) SupportsPauseRelease() {}

type releasePlayerFactory struct {
	mu       sync.Mutex
	players  []*testPlayer
	openErrs map[int]error
}

func (f *releasePlayerFactory) newPlayer() player.Player {
	f.mu.Lock()
	defer f.mu.Unlock()
	index := len(f.players)
	fp := &testPlayer{openErr: f.openErrs[index]}
	f.players = append(f.players, fp)
	return &pauseReleasePlayer{testPlayer: fp}
}

func (f *releasePlayerFactory) snapshot() []*testPlayer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*testPlayer(nil), f.players...)
}

func TestPauseReleasesALSAAndResumeReopens(t *testing.T) {
	factory := &releasePlayerFactory{}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" }, nil)
	c.WithPlayerFactory(factory.newPlayer)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	c1 := rampPCM(500, 2, 2)
	c2 := rampPCM(500, 2, 2)
	src.sendAudio(0, c1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := factory.snapshot()[0].snapshot(); writes > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	src.send(zat.TypePause, zat.Pause{SessionID: "s-1"})
	waitPlaying(t, c, false)
	players := factory.snapshot()
	if len(players) != 1 {
		t.Fatalf("players after pause=%d want 1", len(players))
	}
	_, _, drops, closes := players[0].counts()
	if drops == 0 || closes == 0 {
		t.Fatalf("pause did not release ALSA: drops=%d closes=%d", drops, closes)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	src.sendAudio(500, c2)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		players = factory.snapshot()
		if len(players) == 2 {
			if _, writes, _, _ := players[1].snapshot(); writes > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	players = factory.snapshot()
	if len(players) != 2 {
		t.Fatalf("players after resume=%d want 2", len(players))
	}
	first, _, _, _ := players[0].snapshot()
	second, writes, _, closed := players[1].snapshot()
	if writes == 0 || closed {
		t.Fatalf("resume player not rendering: writes=%d closed=%v", writes, closed)
	}
	if !bytes.Equal(append(first, second...), append(c1, c2...)) {
		t.Fatal("resume PCM not continuous across ALSA reopen")
	}

	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

// TestStatusCarriesUnderrunsAcrossPlayerRelease pins the underrun telemetry
// wiring: STATUS must carry the live player count, and a released player must
// fold its count into the session at close so history survives the reopen on
// resume.
func TestStatusCarriesUnderrunsAcrossPlayerRelease(t *testing.T) {
	factory := &releasePlayerFactory{}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" }, nil)
	c.WithPlayerFactory(factory.newPlayer)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 50})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	factory.snapshot()[0].setUnderruns(2)
	waitStatusUnderruns(t, src, 2)

	src.send(zat.TypePause, zat.Pause{SessionID: "s-1"})
	waitPlaying(t, c, false)
	if _, _, _, closes := factory.snapshot()[0].counts(); closes == 0 {
		t.Fatal("pause did not release the player, so its count never folded in")
	}
	// The released count keeps reporting while no live player exists.
	waitStatusUnderruns(t, src, 2)

	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	deadline := time.Now().Add(2 * time.Second)
	for len(factory.snapshot()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	players := factory.snapshot()
	if len(players) != 2 {
		t.Fatalf("resume did not reopen a player: %d players", len(players))
	}
	players[1].setUnderruns(1)
	waitStatusUnderruns(t, src, 3)

	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func waitStatusUnderruns(t *testing.T, src *fakeSource, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		_ = src.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("status read while waiting for %d underruns: %v", want, err)
		}
		if fr.Type != zat.TypeStatus {
			continue
		}
		var st zat.Status
		if err := json.Unmarshal(fr.Payload, &st); err != nil {
			t.Fatal(err)
		}
		if st.SessionID == "s-1" && st.Underruns == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("STATUS never reported %d underruns, last %+v", want, st)
		}
	}
}

func TestLocalPauseReleaseResumeFailure(t *testing.T) {
	factory := &releasePlayerFactory{openErrs: map[int]error{1: errors.New("resume open failed")}}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" }, nil)
	c.WithPlayerFactory(factory.newPlayer)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	paused, err := c.TogglePause()
	if err != nil || !paused {
		t.Fatalf("local pause: paused=%v err=%v", paused, err)
	}
	players := factory.snapshot()
	if len(players) != 1 {
		t.Fatalf("players after local pause=%d want 1", len(players))
	}
	if _, _, _, closes := players[0].counts(); closes == 0 {
		t.Fatal("local pause did not release ALSA")
	}

	paused, err = c.TogglePause()
	if err == nil || !paused {
		t.Fatalf("resume failure: paused=%v err=%v", paused, err)
	}
	if c.Playing() || c.Snapshot().State != string(zat.StateStopped) {
		t.Fatalf("resume failure left invalid state: %+v", c.Snapshot())
	}
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func TestEOFStopDrainsFinalBuffer(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default", TotalSamples: 500})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	src.sendAudio(0, rampPCM(500, 2, 2))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && c.Snapshot().PTS < 500 {
		time.Sleep(20 * time.Millisecond)
	}
	if c.Snapshot().PTS < 500 {
		t.Fatal("PTS did not reach total samples")
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	for time.Now().Before(deadline) {
		_, drains, drops, closes := fp.counts()
		if drains > 0 && closes > 0 {
			if drops != 0 {
				t.Fatalf("EOF dropped final buffer: drops=%d", drops)
			}
			src.close()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("client hung")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("EOF STOP did not drain+close")
}

// TestPauseHoldsQueuedAudioThenResume pauses while a render is blocked and more
// chunks are queued: the held chunks must survive the pause and render on
// resume (a nil-channel pause gate without a resume wake hangs here).
func TestPauseHoldsQueuedAudioThenResume(t *testing.T) {
	fp := &testPlayer{}
	gp := &gatePlayer{testPlayer: fp, gate: make(chan struct{})}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "null"}} })
	c.WithPlayerFactory(func() player.Player { return gp })
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "null"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	c1 := rampPCM(500, 2, 2)
	c2 := rampPCM(500, 2, 2)
	c3 := rampPCM(500, 2, 2)
	src.sendAudio(0, c1)
	time.Sleep(80 * time.Millisecond) // renderLoop is now blocked inside Write
	src.sendAudio(500, c2)
	src.sendAudio(1000, c3)
	src.send(zat.TypePause, zat.Pause{SessionID: "s-1"})
	waitSessionPaused(t, c)
	close(gp.gate) // finish the in-flight write so PAUSE can close the player
	waitPlaying(t, c, false)
	time.Sleep(150 * time.Millisecond)
	if _, writes, _, _ := fp.snapshot(); writes != 1 {
		t.Fatalf("held chunks rendered while paused: writes=%d want 1", writes)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	pcm, writes, _, _ := fp.snapshot()
	if writes != 3 {
		t.Fatalf("resume did not render held chunks: writes=%d want 3", writes)
	}
	want := append(append(append([]byte{}, c1...), c2...), c3...)
	if !bytes.Equal(pcm, want) {
		t.Fatal("resume PCM not continuous with pre-pause audio")
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

// quiescePlayer mimics the AAudio backend: it can silence its device ring
// (Quiesce) without releasing the handle, and a write on a quiesced stream
// fails until Reactivate, exactly like a stopped AAudio stream. It never
// declares SupportsPauseRelease, so pause must take the quiesce path.
type quiescePlayer struct {
	*testPlayer
	qmu      sync.Mutex
	quiesces int
}

func (q *quiescePlayer) Quiesce() error {
	q.testPlayer.mu.Lock()
	q.testPlayer.invalid = true
	q.testPlayer.mu.Unlock()
	q.qmu.Lock()
	q.quiesces++
	q.qmu.Unlock()
	return nil
}

func (q *quiescePlayer) quiesceCount() int {
	q.qmu.Lock()
	defer q.qmu.Unlock()
	return q.quiesces
}

// TestPauseQuiescesWithoutReopen is the Android pause path: the stream is
// silenced (no multi-second device-ring tail), the handle stays open (no USB
// re-enumeration), and the resume wakes the stream before rendering on.
func TestPauseQuiescesWithoutReopen(t *testing.T) {
	fp := &testPlayer{}
	qp := &quiescePlayer{testPlayer: fp}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "hw:0,0", Name: "DAC"}, {HW: "null"}} })
	c.WithPlayerFactory(func() player.Player { return qp })
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	c1 := rampPCM(500, 2, 2)
	src.sendAudio(0, c1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, writes, _, _ := fp.snapshot(); writes != 1 {
		t.Fatalf("first chunk not rendered: writes=%d", writes)
	}

	src.send(zat.TypePause, zat.Pause{SessionID: "s-1"})
	waitSessionPaused(t, c)
	if qp.quiesceCount() != 1 {
		t.Fatalf("pause did not quiesce the stream: quiesces=%d want 1", qp.quiesceCount())
	}
	if _, drains, drops, closes := fp.counts(); drains != 0 || drops != 0 || closes != 0 {
		t.Fatalf("quiesce must not go through drain/drop/close: drains=%d drops=%d closes=%d", drains, drops, closes)
	}
	// A write racing past the quiesce gate would fail the stopped stream and
	// surface as a session error; paused audio must simply be discarded.
	src.sendAudio(500, rampPCM(500, 2, 2))
	time.Sleep(150 * time.Millisecond)
	if _, writes, _, _ := fp.snapshot(); writes != 1 {
		t.Fatalf("audio rendered while quiesced: writes=%d want 1", writes)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	c3 := rampPCM(500, 2, 2)
	src.sendAudio(1000, c3)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	pcm, writes, _, _ := fp.snapshot()
	if writes != 2 {
		t.Fatalf("resume did not render: writes=%d want 2", writes)
	}
	if fp.reactivationCount() != 1 {
		t.Fatalf("resume did not reactivate the quiesced stream: %d", fp.reactivationCount())
	}
	want := append(append([]byte{}, c1...), c3...)
	if !bytes.Equal(pcm, want) {
		t.Fatal("post-resume PCM not continuous")
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func TestSeekSkipsForward(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default", TotalSamples: 2000})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	// Seek to sample 1000; the first 1000 samples must be skipped.
	if err := c.Seek(1000); err != nil {
		t.Fatal(err)
	}
	pcm := rampPCM(2000, 2, 2)
	src.sendAudio(0, pcm[:1000*4])    // entirely before target -> discarded
	src.sendAudio(1000, pcm[1000*4:]) // from target -> rendered
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, _, _, _ := fp.snapshot(); len(got) >= 1000*4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _, _, _ := fp.snapshot()
	if !bytes.Equal(got, pcm[1000*4:]) {
		t.Fatalf("seek rendered wrong range: got %d bytes want %d", len(got), len(pcm)-1000*4)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func TestVolumeAppliedToRender(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	if err := c.SetVolume(50); err != nil {
		t.Fatal(err)
	}
	// Let the gain ramp retire (volumeRampWindow + slack): this case pins the
	// settled scale; the slide itself is covered by TestVolumeRampsToTarget.
	time.Sleep(200 * time.Millisecond)
	pcm := rampPCM(500, 2, 2)
	src.sendAudio(0, pcm)
	want := applyVolume(pcm, zat.S16LE, 50, false)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got, _, _, _ := fp.snapshot(); len(got) >= len(want) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _, _, _ := fp.snapshot()
	// The soft-volume render path dithers (session is not bit-perfect): every
	// sample must stay within 1.5 LSB of the exact half-scale product
	// (±1 LSB TPDF plus the single round-to-nearest).
	if len(got) < len(want) {
		t.Fatalf("rendered %d bytes, want at least %d", len(got), len(want))
	}
	for i := 0; i+2 <= len(want); i += 2 {
		scale := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) * percentToGain(50)
		gap := float64(int16(binary.LittleEndian.Uint16(got[i:]))) - scale
		if gap < -1.5 || gap > 1.5 {
			t.Fatalf("rendered sample %d deviates by %.2f from the settled curve", i/2, gap)
		}
	}
	if c.Snapshot().Volume != 50 {
		t.Fatalf("snapshot volume = %d", c.Snapshot().Volume)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func TestPingPong(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypePing, zat.Ping{Nonce: "abc123"})
	_ = src.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var sawPong bool
	for {
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			break
		}
		if fr.Type == zat.TypePong {
			var p zat.Pong
			_ = json.Unmarshal(fr.Payload, &p)
			if p.Nonce == "abc123" {
				sawPong = true
				break
			}
		}
	}
	if !sawPong {
		t.Fatal("no PONG with matching nonce")
	}
	src.send(zat.TypeTeardown, zat.Teardown{Reason: "bye"})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func waitSessionPaused(t *testing.T, c *Client) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		s := c.cur
		c.mu.Unlock()
		if s != nil {
			s.mu.Lock()
			paused := s.paused
			s.mu.Unlock()
			if paused {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("session never became paused")
}

func waitPlaying(t *testing.T, c *Client, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.Playing() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Playing() never became %v", want)
}

func TestMQASetupLocksVolume(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)

	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{SessionID: "", ServerVersion: "zat/0.1", PrebufferMS: 0})

	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-mqa", TrackID: "trk-mqa", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0", TotalSamples: 1000, MQA: true})
	var ack zat.SetupAck
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("setup ack: %v", err)
		}
		if fr.Type == zat.TypeSetupAck {
			_ = json.Unmarshal(fr.Payload, &ack)
			break
		}
	}
	if !ack.OK || !ack.BitPerfect {
		t.Fatalf("MQA setup ack = %+v", ack)
	}
	fp.mu.Lock()
	if !fp.bitPerf {
		t.Fatal("player did not open the bit-perfect path")
	}
	fp.mu.Unlock()

	src.send(zat.TypePlay, zat.Play{SessionID: "s-mqa"})
	src.send(zat.TypeVolume, zat.Volume{SessionID: "s-mqa", Volume: 20})
	pcm := rampPCM(1000, 2, 2)
	src.sendAudio(0, pcm)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if vol := c.Snapshot().Volume; vol != 100 {
		t.Fatalf("MQA session volume = %d want 100", vol)
	}
	got, _, _, _ := fp.snapshot()
	if !bytes.Equal(got, pcm) {
		t.Fatalf("MQA PCM was altered: got %d bytes, want %d", len(got), len(pcm))
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-mqa"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

func TestDoPSetupLocksVolume(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)

	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{SessionID: "", ServerVersion: "zat/0.1", PrebufferMS: 0})

	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-dop", TrackID: "trk-dop", Format: zat.S24LE, Rate: 176400, Channels: 2, ALSADevice: "hw:0,0", TotalSamples: 1000, DoP: true, DSDRate: 2822400})
	var ack zat.SetupAck
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("setup ack: %v", err)
		}
		if fr.Type == zat.TypeSetupAck {
			_ = json.Unmarshal(fr.Payload, &ack)
			break
		}
	}
	if !ack.OK || !ack.BitPerfect {
		t.Fatalf("DoP setup ack = %+v", ack)
	}
	fp.mu.Lock()
	if !fp.bitPerf {
		t.Fatal("player did not open the bit-perfect path")
	}
	fp.mu.Unlock()
	deadline = time.Now().Add(3 * time.Second)
	var snap Snapshot
	for time.Now().Before(deadline) {
		snap = c.Snapshot()
		if snap.DoP && snap.DSDRate == 2822400 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !snap.DoP || snap.DSDRate != 2822400 {
		t.Fatalf("snapshot = %+v", snap)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-dop"})
	src.send(zat.TypeVolume, zat.Volume{SessionID: "s-dop", Volume: 20})
	pcm := rampPCM(1000*6, 1, 1) // six bytes per DoP frame; opaque bytes
	src.sendAudio(0, pcm)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if vol := c.Snapshot().Volume; vol != 100 {
		t.Fatalf("DoP session volume = %d want 100", vol)
	}
	got, _, _, _ := fp.snapshot()
	if !bytes.Equal(got, pcm) {
		t.Fatalf("DoP PCM was altered: got %d bytes, want %d", len(got), len(pcm))
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-dop"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

func TestDeviceReportTracksHotplug(t *testing.T) {
	old := cardsSignature
	defer func() { cardsSignature = old }()
	sig := "cards-v1"
	cardsSignature = func() string { return sig }
	devs := []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}}
	c := New("127.0.0.1:0", "test", func() (string, string) { return "", "" }, func() []zat.ALSADevice { return devs })
	s := newSession(c, nil, "n")
	now := time.Now()
	hws, info := s.deviceReport(now)
	if len(hws) != 1 || hws[0] != "hw:0,0" || len(info) != 1 || info[0].Name != "b1" {
		t.Fatalf("first report wrong: %v %v", hws, info)
	}
	if hws, _ := s.deviceReport(now.Add(time.Second)); hws != nil {
		t.Fatalf("unchanged card list must not re-report: %v", hws)
	}
	sig = "cards-v2"
	devs = append(devs, zat.ALSADevice{HW: "hw:3,0", Name: "AUDIO"})
	hws, info = s.deviceReport(now.Add(2 * time.Second))
	if len(hws) != 2 || hws[1] != "hw:3,0" || len(info) != 2 || info[1].Name != "AUDIO" {
		t.Fatalf("hotplug not reported: %v %v", hws, info)
	}
	sig = "cards-v3"
	devs = nil
	hws, info = s.deviceReport(now.Add(3 * time.Second))
	if hws == nil || len(hws) != 0 || info == nil || len(info) != 0 {
		t.Fatalf("removing the last device must report explicit empty lists: %v %v", hws, info)
	}
	if hws, _ := s.deviceReport(now.Add(4 * time.Second)); hws != nil {
		t.Fatalf("unchanged empty device list must not re-report: %v", hws)
	}

	// Without procfs the signature stays empty; fall back to periodic refresh.
	sig = ""
	devs = []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}, {HW: "hw:3,0", Name: "AUDIO"}}
	s2 := newSession(c, nil, "n2")
	if hws, _ := s2.deviceReport(now); len(hws) != 2 {
		t.Fatalf("first report without procfs: %v", hws)
	}
	if hws, _ := s2.deviceReport(now.Add(10 * time.Second)); hws != nil {
		t.Fatalf("fallback refreshed too early: %v", hws)
	}
	if hws, _ := s2.deviceReport(now.Add(devRefreshEvery + time.Second)); len(hws) != 2 {
		t.Fatalf("fallback refresh missing: %v", hws)
	}
}

// hwVolumePlayer is a strict-path player that also owns a DAC master volume,
// mirroring what usbplayer.Player reports after a successful GET_RANGE probe.
type hwVolumePlayer struct {
	testPlayer
	hvMu  sync.Mutex
	hvSet []int
}

func (p *hwVolumePlayer) HardwareVolume() bool { return true }

func (p *hwVolumePlayer) SetHardwareVolume(v int) error {
	p.hvMu.Lock()
	p.hvSet = append(p.hvSet, v)
	p.hvMu.Unlock()
	return nil
}

func (p *hwVolumePlayer) hardwarePositions() []int {
	p.hvMu.Lock()
	defer p.hvMu.Unlock()
	return append([]int(nil), p.hvSet...)
}

func TestMQAHardwareVolumePath(t *testing.T) {
	fp := &hwVolumePlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := New(src.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "hw:0,0", Name: "DAC"}, {HW: "null"}} })
	c.WithPlayerFactory(func() player.Player { return fp })
	done := runClient(c)

	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{SessionID: "", ServerVersion: "zat/0.1", PrebufferMS: 0})

	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-hw", TrackID: "trk-hw", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "hw:0,0", TotalSamples: 1000, MQA: true})
	var ack zat.SetupAck
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("setup ack: %v", err)
		}
		if fr.Type == zat.TypeSetupAck {
			_ = json.Unmarshal(fr.Payload, &ack)
			break
		}
	}
	if !ack.OK || !ack.BitPerfect || !ack.HwVolume {
		t.Fatalf("MQA hardware-volume setup ack = %+v", ack)
	}

	src.send(zat.TypePlay, zat.Play{SessionID: "s-hw"})
	src.send(zat.TypeVolume, zat.Volume{SessionID: "s-hw", Volume: 20})
	src.send(zat.TypeVolume, zat.Volume{SessionID: "s-hw", Volume: 60})
	pcm := rampPCM(1000, 2, 2)
	src.sendAudio(0, pcm)

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(fp.hardwarePositions()) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, writes, _, _ := fp.snapshot()
		if writes > 0 && len(fp.hardwarePositions()) >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	positions := fp.hardwarePositions()
	if len(positions) != 2 || positions[0] != 20 || positions[1] != 60 {
		t.Fatalf("hardware volume positions = %v", positions)
	}
	// P3.3: the snapshot reports the loudness the listener hears — the hardware
	// position — while the soft scale stays pinned (byte check below).
	snap := c.Snapshot()
	if snap.Volume != 60 || !snap.HwVolume {
		t.Fatalf("hardware-volume session should report the DAC position: %+v", snap)
	}
	got, _, _, _ := fp.snapshot()
	if !bytes.Equal(got, pcm) {
		t.Fatalf("bit-perfect bytes were altered: got %d bytes, want %d", len(got), len(pcm))
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-hw"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client did not finish")
	}
}

func TestGainRampSlidesToTarget(t *testing.T) {
	s := &session{volume: 100}
	now := time.Now()
	if p, r := s.rampedPercentLocked(now); p != 100 || r {
		t.Fatalf("idle ramp = %v,%v want 100,false", p, r)
	}
	// A change arms the slide from the position the next chunk would use.
	s.rampFrom, s.rampStart, s.rampOn = 100, now, true
	s.volume = 50
	if p, r := s.rampedPercentLocked(now.Add(75 * time.Millisecond)); !r || p != 75 {
		t.Fatalf("mid-window ramp = %v,%v want 75,true", p, r)
	}
	if p, r := s.rampedPercentLocked(now.Add(160 * time.Millisecond)); r || p != 50 {
		t.Fatalf("settled ramp = %v,%v want 50,false", p, r)
	}
	// Chained drags re-arm from the interpolated position, not the old end.
	s.rampFrom, s.rampStart, s.rampOn = 75, now, true
	s.volume = 20
	if p, _ := s.rampedPercentLocked(now.Add(15 * time.Millisecond)); p < 69 || p > 70 {
		t.Fatalf("re-armed ramp started at %v want ~69.5", p)
	}
}

// TestVolumeRampsToTarget is the click-suppression path: the chunk rendered
// while the ramp is still open must not have jumped to the new scale, and the
// settled chunks must land on it.
func TestVolumeRampsToTarget(t *testing.T) {
	fp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), fp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	if err := c.SetVolume(50); err != nil {
		t.Fatal(err)
	}
	c1 := rampPCM(500, 2, 2)
	src.sendAudio(0, c1)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, writes, _, _ := fp.snapshot()
	if writes < 1 || len(got) < len(c1) {
		t.Fatalf("first chunk not rendered: writes=%d len=%d", writes, len(got))
	}
	// Near the ramp's start the gain is still close to unity: the loudest
	// sample of this ramp sits at ±max, so a jump to half-scale would move it
	// by thousands — the slide must keep it within a tenth of the original.
	step := 0
	for i := 0; i+2 <= len(got); i += 2 {
		orig := int16(binary.LittleEndian.Uint16(c1[i:]))
		cur := int16(binary.LittleEndian.Uint16(got[i:]))
		if d := int(cur) - int(orig); d > step || -d > step {
			step = maxAbs(d)
		}
	}
	if limit := maxAbs(int(int16(binary.LittleEndian.Uint16(c1[500:])))) / 5; step > limit {
		t.Fatalf("first chunk stepped %d samples past unity, want within %d", step, limit)
	}

	time.Sleep(200 * time.Millisecond)
	c2 := rampPCM(500, 2, 2)
	src.sendAudio(500, c2)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := fp.snapshot(); writes >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, writes, _, _ = fp.snapshot()
	if writes < 2 || len(got) < 2*len(c1) {
		t.Fatalf("second chunk not rendered: writes=%d len=%d", writes, len(got))
	}
	settled := got[len(c1):]
	for i := 0; i+2 <= len(c2); i += 2 {
		scale := float64(int16(binary.LittleEndian.Uint16(c2[i:]))) * percentToGain(50)
		gap := float64(int16(binary.LittleEndian.Uint16(settled[i:]))) - scale
		if gap < -1.5 || gap > 1.5 {
			t.Fatalf("settled sample %d deviates by %.2f from the curve scale", i/2, gap)
		}
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

func maxAbs(d int) int {
	if d < 0 {
		return -d
	}
	return d
}
