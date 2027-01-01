package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/dsp"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// ctrlEvent is one frame observed by the controllable fake endpoint.
type ctrlEvent struct {
	typ      zat.Type
	setup    zat.Setup
	meta     zat.TrackMeta
	play     zat.Play
	seek     zat.Seek
	stop     zat.Stop
	volume   zat.Volume
	hostAct  string
	audioPTS uint64
	audioLen int
}

type ctrlOpts struct {
	caps        zat.Caps
	bitPerfect  bool
	openedRate  int
	outputRate  int
	rejectRates map[int]bool
	rejectSetup func(zat.Setup) bool
	// silentSetup acknowledges nothing for the SETUPs it selects, which is how a
	// terminal that is still busy (or deaf) looks to the server.
	silentSetup   func(zat.Setup) bool
	statusPTS     *atomic.Uint64
	persistent    bool
	deviceUpdates <-chan []zat.ALSADevice
	// setupAckDetail rides on an OK SetupAck, e.g. the T3① plug-fallback token.
	setupAckDetail string
	// ackHwVolume is the SETUP_ACK's answer to the caps' hw_volume promise.
	// Default true mirrors a terminal whose GET_RANGE probe armed fine; false
	// is the probe refusing after claim, which the server must degrade around.
	ackHwVolume *bool
}

// runCtrlEndpoint authenticates and stays connected across sessions, auto-ACKing
// every SETUP and forwarding observed frames to events. AUDIO is answered with a
// fixed PTS=0 STATUS so the source's drain wait keeps the session alive (the
// test controls lifetime via Stop/Seek rather than a simulated playback clock).
func runCtrlEndpoint(t *testing.T, addr, nodeID, secret string, ready chan<- struct{}, events chan<- ctrlEvent) {
	runCtrlEndpointOpts(t, addr, nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2}}, ready, events)
}

func runCtrlEndpointOpts(t *testing.T, addr, nodeID, secret string, opts ctrlOpts, ready chan<- struct{}, events chan<- ctrlEvent) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Errorf("dial: %v", err)
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: opts.caps}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Errorf("hello: %v", err)
		return
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil || ack.Type != zat.TypeHelloAck {
		t.Errorf("hello ack: %v %s", err, ack.Type)
		return
	}
	ready <- struct{}{}
	var mu sync.Mutex
	var wmu sync.Mutex // serializes frame writes (STATUS ticker vs SETUP_ACK)
	var sid string
	paused := false
	devices := slices.Clone(opts.caps.ALSADevices)
	deviceInfo := slices.Clone(opts.caps.ALSADeviceInfo)
	// Periodic STATUS like the real agent's statusLoop, so the server sees
	// pause/state convergence even when no audio is flowing.
	stopStatus := make(chan struct{})
	defer close(stopStatus)
	go func() {
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopStatus:
				return
			case update, ok := <-opts.deviceUpdates:
				if !ok {
					return
				}
				mu.Lock()
				devices = devices[:0]
				deviceInfo = append(deviceInfo[:0], update...)
				for _, d := range update {
					devices = append(devices, d.HW)
				}
				mu.Unlock()
			case <-tk.C:
				mu.Lock()
				state := "playing"
				if paused {
					state = "paused"
				}
				pts := uint64(0)
				if opts.statusPTS != nil {
					pts = opts.statusPTS.Load()
				}
				st := zat.Status{SessionID: sid, State: state, PTS: pts, BufferMS: 100,
					OutputRate: opts.outputRate, ALSADevices: slices.Clone(devices), ALSADeviceInfo: slices.Clone(deviceInfo)}
				mu.Unlock()
				stf, _ := zat.ControlFrame(zat.TypeStatus, 3, st)
				wmu.Lock()
				err := zat.WriteFrame(conn, stf)
				wmu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}()
	for {
		fr, err := zat.ReadFrame(conn)
		if err != nil {
			return
		}
		switch fr.Type {
		case zat.TypeSetup:
			var su zat.Setup
			_ = json.Unmarshal(fr.Payload, &su)
			mu.Lock()
			sid = su.SessionID
			paused = false
			mu.Unlock()
			if opts.silentSetup != nil && opts.silentSetup(su) {
				events <- ctrlEvent{typ: zat.TypeSetup, setup: su}
				continue
			}
			ok := !opts.rejectRates[su.Rate] && (opts.rejectSetup == nil || !opts.rejectSetup(su))
			detail := ""
			if !ok {
				detail = "rate rejected by test endpoint"
			} else if opts.setupAckDetail != "" {
				detail = opts.setupAckDetail
			}
			openedRate := su.Rate
			if opts.openedRate > 0 {
				openedRate = opts.openedRate
			}
			ackHw := opts.bitPerfect
			if opts.ackHwVolume != nil {
				ackHw = *opts.ackHwVolume
			}
			sa := zat.SetupAck{SessionID: su.SessionID, OK: ok, Detail: detail, BitPerfect: opts.bitPerfect,
				HwVolume: ackHw,
				Opened:   zat.OpenedParams{Format: su.Format, Rate: openedRate, Channels: su.Channels}, BufferFrames: 1024}
			sf, _ := zat.ControlFrame(zat.TypeSetupAck, 2, sa)
			wmu.Lock()
			_ = zat.WriteFrame(conn, sf)
			wmu.Unlock()
			events <- ctrlEvent{typ: zat.TypeSetup, setup: su}
		case zat.TypePlay:
			var pl zat.Play
			_ = json.Unmarshal(fr.Payload, &pl)
			mu.Lock()
			paused = false
			mu.Unlock()
			events <- ctrlEvent{typ: zat.TypePlay, play: pl}
		case zat.TypeTrackMeta:
			var meta zat.TrackMeta
			_ = json.Unmarshal(fr.Payload, &meta)
			events <- ctrlEvent{typ: zat.TypeTrackMeta, meta: meta}
		case zat.TypePause:
			mu.Lock()
			paused = true
			mu.Unlock()
			events <- ctrlEvent{typ: zat.TypePause}
		case zat.TypeSeek:
			var sk zat.Seek
			_ = json.Unmarshal(fr.Payload, &sk)
			events <- ctrlEvent{typ: zat.TypeSeek, seek: sk}
		case zat.TypeVolume:
			var v zat.Volume
			_ = json.Unmarshal(fr.Payload, &v)
			events <- ctrlEvent{typ: zat.TypeVolume, volume: v}
		case zat.TypeHostAction:
			// The fake endpoint keeps running: a real machine would be rebooting,
			// and the test needs to see the frame rather than a dropped connection.
			var ha zat.HostAction
			_ = json.Unmarshal(fr.Payload, &ha)
			events <- ctrlEvent{typ: zat.TypeHostAction, hostAct: ha.Action}
		case zat.TypeAudio:
			ap, err := zat.DecodeAudio(fr.Payload)
			if err != nil {
				return
			}
			events <- ctrlEvent{typ: zat.TypeAudio, audioPTS: ap.PTS, audioLen: len(ap.PCM)}
		case zat.TypeStop:
			var st zat.Stop
			_ = json.Unmarshal(fr.Payload, &st)
			events <- ctrlEvent{typ: zat.TypeStop, stop: st}
			mu.Lock()
			sid = ""
			paused = false
			mu.Unlock()
			if !opts.persistent {
				return
			}
		case zat.TypeTeardown:
			return
		}
	}
}

func waitState(t *testing.T, h *harness, nodeID, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, _ := h.srv.Status(nodeID)
		if st.State == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _ := h.srv.Status(nodeID)
	t.Fatalf("state = %q want %q", st.State, want)
}

func waitEvent(t *testing.T, events <-chan ctrlEvent, typ zat.Type, timeout time.Duration) ctrlEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-events:
			if ev.typ == typ {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", typ)
		}
	}
}

// drainEvents empties pending events for dur (e.g. in-flight audio after pause).
func drainEvents(events <-chan ctrlEvent, dur time.Duration) {
	deadline := time.After(dur)
	for {
		select {
		case <-events:
		case <-deadline:
			return
		}
	}
}

// collectEvents gathers events arriving within dur, preserving order. Used for
// seek assertions where SEEK/SETUP/PLAY frames race each other.
func collectEvents(events <-chan ctrlEvent, dur time.Duration) []ctrlEvent {
	var out []ctrlEvent
	deadline := time.After(dur)
	for {
		select {
		case ev := <-events:
			out = append(out, ev)
		case <-deadline:
			return out
		}
	}
}

func findEvent(evs []ctrlEvent, typ zat.Type) (ctrlEvent, int) {
	for i, ev := range evs {
		if ev.typ == typ {
			return ev, i
		}
	}
	return ctrlEvent{}, -1
}

func expectNoEvent(t *testing.T, events <-chan ctrlEvent, typ zat.Type, dur time.Duration) {
	t.Helper()
	deadline := time.After(dur)
	for {
		select {
		case ev := <-events:
			if ev.typ == typ {
				t.Fatalf("unexpected %s during quiet window", typ)
			}
		case <-deadline:
			return
		}
	}
}

func TestPauseResumeGate(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-pause", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready

	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	waitEvent(t, events, zat.TypeAudio, 3*time.Second)

	if err := h.srv.Pause(nodeID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitEvent(t, events, zat.TypePause, 3*time.Second)
	waitState(t, h, nodeID, string(zat.StatePaused), 3*time.Second)
	drainEvents(events, 200*time.Millisecond)
	expectNoEvent(t, events, zat.TypeAudio, 400*time.Millisecond)

	if err := h.srv.Resume(nodeID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	waitEvent(t, events, zat.TypeAudio, 3*time.Second)
	waitState(t, h, nodeID, string(zat.StatePlaying), 3*time.Second)

	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

func TestSeekBothDirections(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-seek", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET path=? WHERE id=?`, filepath.Join(t.TempDir(), "untrusted.wav"), trackID); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready

	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	waitEvent(t, events, zat.TypeAudio, 3*time.Second)

	// Pause first so no stale audio races the seek assertions.
	if err := h.srv.Pause(nodeID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitEvent(t, events, zat.TypePause, 3*time.Second)
	drainEvents(events, 200*time.Millisecond)

	// Forward seek while paused: re-SETUP + PLAY(StartPTS) + re-PAUSE, no audio.
	if err := h.srv.Seek(nodeID, 100000); err != nil {
		t.Fatalf("Seek forward: %v", err)
	}
	evs := collectEvents(events, 600*time.Millisecond)
	if _, i := findEvent(evs, zat.TypeSeek); i < 0 {
		t.Fatalf("no SEEK frame in %+v", evs)
	}
	su, si := findEvent(evs, zat.TypeSetup)
	if si < 0 {
		t.Fatalf("no re-SETUP in %+v", evs)
	}
	if su.setup.TotalSamples != 200000 {
		t.Fatalf("re-SETUP total samples wrong: %+v", su.setup)
	}
	pl, pi := findEvent(evs, zat.TypePlay)
	if pi < 0 || pl.play.StartPTS != 100000 {
		t.Fatalf("PLAY StartPTS wrong: %+v", evs)
	}
	if _, pa := findEvent(evs, zat.TypePause); pa < 0 || si > pi || pi > pa {
		t.Fatalf("expected SETUP<PLAY<PAUSE order: %+v", evs)
	}
	if _, ai := findEvent(evs, zat.TypeAudio); ai >= 0 {
		t.Fatalf("audio leaked while paused after seek: %+v", evs)
	}

	if err := h.srv.Resume(nodeID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	ev := waitEvent(t, events, zat.TypeAudio, 3*time.Second)
	if ev.audioPTS != 100000 {
		t.Fatalf("first audio PTS after forward seek = %d want 100000", ev.audioPTS)
	}

	// Backward seek: same restart path, audio resumes at the earlier target.
	if err := h.srv.Pause(nodeID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitEvent(t, events, zat.TypePause, 3*time.Second)
	drainEvents(events, 200*time.Millisecond)
	if err := h.srv.Seek(nodeID, 5000); err != nil {
		t.Fatalf("Seek backward: %v", err)
	}
	evs = collectEvents(events, 600*time.Millisecond)
	if _, i := findEvent(evs, zat.TypeSetup); i < 0 {
		t.Fatalf("no re-SETUP for backward seek: %+v", evs)
	}
	pl, pi = findEvent(evs, zat.TypePlay)
	if pi < 0 || pl.play.StartPTS != 5000 {
		t.Fatalf("backward PLAY StartPTS wrong: %+v", evs)
	}
	if err := h.srv.Resume(nodeID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	ev = waitEvent(t, events, zat.TypeAudio, 3*time.Second)
	if ev.audioPTS != 5000 {
		t.Fatalf("first audio PTS after backward seek = %d want 5000", ev.audioPTS)
	}

	// Seeks must not record extra history rows.
	var n int
	if err := h.st.DB.QueryRow(`SELECT COUNT(*) FROM play_history WHERE node_id=?`, nodeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("history rows = %d want 1", n)
	}

	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

func TestSeekDuringDrain(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-drain", true)
	trackID, _ := h.addWAVTrack(t, 40000) // 3 chunks: source EOFs quickly
	if _, err := h.st.DB.Exec(`UPDATE tracks SET path=? WHERE id=?`, filepath.Join(t.TempDir(), "untrusted.wav"), trackID); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready

	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	for i := 0; i < 3; i++ {
		waitEvent(t, events, zat.TypeAudio, 3*time.Second)
	}
	// Source finished sending; the session lives in awaitPlaybackEnd (PTS=0).
	expectNoEvent(t, events, zat.TypeAudio, 300*time.Millisecond)

	if err := h.srv.Seek(nodeID, 20000); err != nil {
		t.Fatalf("Seek during drain: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	pl := waitEvent(t, events, zat.TypePlay, 3*time.Second)
	if pl.play.StartPTS != 20000 {
		t.Fatalf("PLAY StartPTS = %d want 20000", pl.play.StartPTS)
	}
	ev := waitEvent(t, events, zat.TypeAudio, 3*time.Second)
	if ev.audioPTS != 20000 {
		t.Fatalf("audio after drain seek PTS = %d want 20000", ev.audioPTS)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

func TestVolumeAndNoSession(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-vol", true)
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready

	if err := h.srv.Pause(nodeID); err != ErrNoSession {
		t.Fatalf("Pause idle: got %v want ErrNoSession", err)
	}
	if err := h.srv.Seek(nodeID, 0); err != ErrNoSession {
		t.Fatalf("Seek idle: got %v want ErrNoSession", err)
	}

	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatalf("SetVolume: %v", err)
	}
	ev := waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if ev.volume.Volume != 40 || ev.volume.SessionID != "" {
		t.Fatalf("VOLUME payload wrong: %+v", ev.volume)
	}
	st, _ := h.srv.Status(nodeID)
	if st.Volume != 40 {
		t.Fatalf("status volume = %d want 40", st.Volume)
	}
	if err := h.srv.SetVolume(nodeID, 150); err != nil {
		t.Fatalf("SetVolume clamp: %v", err)
	}
	ev = waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if ev.volume.Volume != 100 {
		t.Fatalf("volume not clamped: %+v", ev.volume)
	}
}

// TestOutputFallbackDisclosure pins T3①: an OK SetupAck whose detail carries the
// alsa_plug_fallback token surfaces the fallback device in status, and the
// disclosure ends with the session.
func TestOutputFallbackDisclosure(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-fallback", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:           zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "plug:hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}},
		setupAckDetail: zat.SetupFallbackDetail("plug:hw:0,0", "snd_pcm_open(hw:0,0): Device or resource busy"),
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.OutputFallback == "plug:hw:0,0"
	}, "output_fallback")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, err := h.srv.Status(nodeID)
		if err != nil {
			t.Fatal(err)
		}
		if st.OutputFallback == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("output_fallback not cleared after stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMQAPlaybackStrictPath(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready

	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("SETUP did not request MQA: %+v", su.setup)
	}
	// MQA/BitPerfect are learned from the terminal's SETUP_ACK in the
	// background tail now; poll until the status carries them.
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && st.MQACapable
	}, "mqa/bitperfect")
	// Bit-perfect no longer locks the slider: moving the volume off unity takes
	// this play off the passthrough (after the drag debounce) and renegotiates
	// it as degraded PCM, which the same terminal then scales in software.
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatalf("SetVolume during MQA = %v want unlocked", err)
	}
	su2 := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if su2.setup.MQA {
		t.Fatalf("degrade restart still requests the strict path: %+v", su2.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.MQADegraded && st.Volume == 40 && !st.BitPerfect
	}, "mqa degraded after volume")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestHWVolumeStrictSession covers the hardware volume path: a DAC declaring a
// writable UAC2 master volume keeps a strict session on the passthrough when the
// listener turns the gain down — the VOLUME frame rides to the endpoint to
// program the DAC instead of renegotiating onto the software chain, at play start
// and mid-play alike, and the badge keeps its bit-perfect claim.
func TestHWVolumeStrictSession(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa-hwvol", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	// Below unity before the play: the strict path is chosen anyway, and the
	// settled session receives the frame the old code skipped for passthroughs.
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatalf("SetVolume before play: %v", err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("SETUP did not request MQA despite the DAC volume: %+v", su.setup)
	}
	vol := waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if vol.volume.Volume != 40 {
		t.Fatalf("start volume frame = %d want 40", vol.volume.Volume)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && !st.MQADegraded
	}, "strict with dac volume at start")
	// Mid-play: no debounced restart follows, only the hardware frame.
	if err := h.srv.SetVolume(nodeID, 60); err != nil {
		t.Fatalf("SetVolume mid-play: %v", err)
	}
	vol = waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if vol.volume.Volume != 60 {
		t.Fatalf("mid-play volume frame = %d want 60", vol.volume.Volume)
	}
	expectNoEvent(t, events, zat.TypeSetup, 900*time.Millisecond)
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.Volume == 60 && st.BitPerfect && !st.MQADegraded
	}, "strict survives hardware volume change")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestHWVolumeAckFallback covers the honest-ack path: the caps advertised a
// writable master the endpoint could not arm (SETUP_ACK answers hw_volume
// false). The strict session must install at unity without the VOLUME frame and
// then renegotiate onto the software chain, so the console's 40 actually
// applies instead of being silently dropped.
func TestHWVolumeAckFallback(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa-hwvol-fail", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	noHw := false
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, ackHwVolume: &noHw, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatalf("SetVolume before play: %v", err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("SETUP did not request MQA: %+v", su.setup)
	}
	// The frame the caps promised is withheld: the terminal cannot honour it.
	expectNoEvent(t, events, zat.TypeVolume, 300*time.Millisecond)
	// The settled degrade restarts the play on the software chain.
	su2 := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if su2.setup.MQA {
		t.Fatalf("degrade restart still requests the strict path: %+v", su2.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.MQADegraded && st.Volume == 40 && !st.BitPerfect
	}, "degraded after failed hw volume arm")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestEQEnableDegradesStrictMQA covers the other half of the unlock: turning the
// EQ on during a strict MQA play moves that track to the software chain too —
// an enabled curve that the passthrough would silently bypass is a lock by
// another name. Unity volume keeps the claim, so the badge has to fall to
// not-bit-perfect through the dspApplied leg of the verdict.
func TestEQEnableDegradesStrictMQA(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa-eq", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("SETUP did not request MQA: %+v", su.setup)
	}
	if err := h.srv.SetDeviceDSP(nodeID, nodeID+"::hw:0,0", dsp.Config{Enabled: true, Preset: "flat"}); err != nil {
		t.Fatalf("SetDeviceDSP: %v", err)
	}
	su2 := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if su2.setup.MQA {
		t.Fatalf("EQ enable restart still requests the strict path: %+v", su2.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.MQADegraded && st.Volume == 100 && !st.BitPerfect
	}, "mqa degraded after EQ enable")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

func TestMQARequiresCapabilityAndHW(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa-2", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); !errors.Is(err, ErrMQACapability) {
		t.Fatalf("StartPlay without MQA cap = %v want ErrMQACapability", err)
	}
}

func TestMQADeviceRequiresHW(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-mqa-3", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='default' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0", "usb:test"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}, {HW: "usb:test", Name: "USB DAC"}}}, bitPerfect: true}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); !errors.Is(err, ErrMQADevice) {
		t.Fatalf("StartPlay on default device = %v want ErrMQADevice", err)
	}
	// The endpoint's raw usbfs claim is the second untouched bit path: an
	// MQA-whitelisted DAC must play, not fall back.
	if err := h.nodes.SetDeviceEnabled(nodeID, "usb:test", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='usb:test' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay on usb exclusive device = %v want success", err)
	}
}

func TestDSDDoPStrictPath(t *testing.T) {
	testDSDDoPStrictPath(t, "hw:0,0")
}

func TestDSDDoPUSBStrictPath(t *testing.T) {
	testDSDDoPStrictPath(t, "usb:test")
}

func testDSDDoPStrictPath(t *testing.T, device string) {
	t.Helper()
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dop", true)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device=? WHERE node_id=?`, device, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, device, true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, device, "dop"); err != nil {
		t.Fatal(err)
	}
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(target, "DSD")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestDSF(t, filepath.Join(dir, "song.dsf"))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("scan dsd: %v len=%d", err, len(tracks))
	}
	if !tracks[0].Decodable || tracks[0].Codec != "dsd" {
		t.Fatalf("dsd track = %+v", tracks[0])
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, DoP: true, ALSADevices: []string{device}, ALSADeviceInfo: []zat.ALSADevice{{HW: device, Name: "Test DAC"}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, tracks[0].ID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.DoP || su.setup.DSDRate != 2822400 || su.setup.Rate != 176400 || su.setup.Format != zat.S24LE {
		t.Fatalf("DoP setup = %+v", su.setup)
	}
	// The play POST returns at the install; the DoP resolution lands in the
	// status when the background tail takes the terminal's SETUP_ACK.
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.DoP && st.DSDRate == 2822400 && st.BitPerfect && st.DoPCapable
	}, "DoP status")
	// The DoP lock is gone the same way: turning the volume down re-negotiates
	// the track as server-side converted PCM, honest about losing DSD. That
	// half needs the ffmpeg conversion seam, so hosts without it stop here.
	if !decode.FFmpegAvailable() {
		t.Skip("this host has no ffmpeg; DoP degrade converts through it")
	}
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatalf("SetVolume during DoP = %v want unlocked", err)
	}
	su2 := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if su2.setup.DoP {
		t.Fatalf("degrade restart still requests DoP: %+v", su2.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.Converted && !st.DoP && st.Volume == 40 && !st.BitPerfect
	}, "DoP converted after volume")
	_ = h.srv.Stop(nodeID)
}

// A queued DSD album must stay on the DoP path when the server advances to the
// next track on its own: an auto-advance that silently renegotiates the track as
// converted PCM loses bit-perfect playback without telling anyone.
func TestDSDDoPSurvivesQueueAutoAdvance(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dop-advance", true)
	const device = "hw:0,0"
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device=? WHERE node_id=?`, device, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, device, true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, device, "dop"); err != nil {
		t.Fatal(err)
	}
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(target, "DSD")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestDSF(t, filepath.Join(dir, "one.dsf"))
	writeTestDSF(t, filepath.Join(dir, "two.dsf"))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("scan dsd pair: %v len=%d", err, len(tracks))
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, DoP: true, ALSADevices: []string{device}, ALSADeviceInfo: []zat.ALSADevice{{HW: device, Name: "Test DAC"}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetQueue(nodeID, []string{tracks[0].ID, tracks[1].ID}, 0); err != nil {
		t.Fatalf("set queue: %v", err)
	}
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 0); err != nil {
		t.Fatalf("jump: %v", err)
	}
	// CI runners schedule goroutines and I/O with more jitter than a local box,
	// so the first setup event — which should arrive within milliseconds of
	// QueueJump — is given 15 s rather than 5 s. The second setup waits 20 s
	// because it also covers the simulated playback of the first track.
	first := waitEvent(t, events, zat.TypeSetup, 15*time.Second)
	if first.setup.TrackID != tracks[0].ID || !first.setup.DoP {
		t.Fatalf("first setup = %+v", first.setup)
	}
	second := waitEvent(t, events, zat.TypeSetup, 20*time.Second)
	if second.setup.TrackID != tracks[1].ID {
		t.Fatalf("auto-advance played %s want %s", second.setup.TrackID, tracks[1].ID)
	}
	if !second.setup.DoP || second.setup.DSDRate != 2822400 || second.setup.Rate != 176400 {
		t.Fatalf("auto-advance lost DoP: %+v", second.setup)
	}
	// The status carries DoP from the running session, so wait for this session's
	// PLAY rather than reading one that is set up but not started.
	started := false
	startDeadline := time.After(5 * time.Second)
	for !started {
		select {
		case ev := <-events:
			started = ev.typ == zat.TypePlay && ev.play.SessionID == second.setup.SessionID
		case <-startDeadline:
			t.Fatal("auto-advance set up the second track but never played it")
		}
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.DoP && !st.Converted && st.SessionID == second.setup.SessionID
	}, "DoP status after auto-advance")
	_ = h.srv.Stop(nodeID)
}

func TestDSDRequiresDoPCapability(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dop-2", true)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(target, "DSD"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestDSF(t, filepath.Join(target, "DSD", "song.dsf"))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, _ := h.lib.ListTracks(m.ID)
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, tracks[0].ID); !errors.Is(err, ErrDoPCapability) {
		t.Fatalf("StartPlay without DoP cap = %v want ErrDoPCapability", err)
	}
}

type fakePCMDecoder struct {
	format decode.PCMFormat
	total  uint64
}

func (f *fakePCMDecoder) Read([]byte) (int, error) { return 0, io.EOF }
func (f *fakePCMDecoder) Close() error             { return nil }
func (f *fakePCMDecoder) Format() decode.PCMFormat { return f.format }
func (f *fakePCMDecoder) TotalSamples() uint64     { return f.total }

func TestPlaybackDeviceTargetValidation(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-targets", true)
	otherID, _ := h.register(t, "ep-other", true)
	defaultKey := makeDeviceKey(nodeID, "default")
	dacKey := makeDeviceKey(nodeID, "hw:1,0")
	for _, key := range []string{"missing", "::hw:1,0", makeDeviceKey(otherID, "hw:1,0"), makeDeviceKey(nodeID, ""), nodeID + "::hw:1,0\n"} {
		if _, err := parseDeviceKey(nodeID, key); !errors.Is(err, ErrInvalidDeviceKey) {
			t.Fatalf("parseDeviceKey(%q) = %v", key, err)
		}
	}
	if _, err := h.srv.resolveTarget(nodeID, defaultKey); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("offline explicit target = %v", err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:9,9", true); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 32)
	updates := make(chan []zat.ALSADevice, 1)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"},
			ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "板载"}, {HW: "hw:1,0", Name: "AUDIO"}}},
		persistent: true, deviceUpdates: updates,
	}, ready, events)
	<-ready
	n, err := h.nodes.Get(nodeID)
	if err != nil || n.Status != "online" {
		t.Fatalf("HELLO did not mark node online: %+v %v", n, err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device=? WHERE node_id=?`, "hw:1,0", nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, ""); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("legacy target bypassed activation: %v", err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='default' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, dacKey); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("inactive DAC = %v", err)
	}
	if _, err := h.srv.resolveTarget(nodeID, makeDeviceKey(nodeID, "hw:9,9")); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("absent DAC = %v", err)
	}
	if _, err := h.srv.resolveTarget(nodeID, defaultKey); err != nil {
		t.Fatalf("default target: %v", err)
	}
	if err := h.nodes.RenameDevice(nodeID, "hw:1,0", "客厅 DAC"); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	if got, err := h.srv.resolveTarget(nodeID, dacKey); err != nil || got.HW != "hw:1,0" {
		t.Fatalf("active DAC = %+v %v", got, err)
	}
	devs := h.srv.ActiveDevices()
	var remote []PlayDevice
	for _, d := range devs {
		if !d.Local {
			remote = append(remote, d)
		}
	}
	if len(remote) != 2 {
		t.Fatalf("remote active devices = %+v", remote)
	}
	var dac *PlayDevice
	for i := range remote {
		if remote[i].DeviceKey == dacKey {
			dac = &remote[i]
		}
	}
	if dac == nil || dac.Name != "客厅 DAC" || !dac.Present || !dac.Online || dac.NodeID != nodeID {
		t.Fatalf("active DAC metadata = %+v", dac)
	}
	if dac.DSPEnabled {
		t.Fatalf("activated device reported EQ on before it was enabled: %+v", dac)
	}
	if err := h.srv.SetDeviceDSP(nodeID, dacKey, dsp.Config{Enabled: true, Preset: "flat"}); err != nil {
		t.Fatal(err)
	}
	dspSeen := 0
	for _, d := range h.srv.ActiveDevices() {
		switch {
		case d.DeviceKey == dacKey && !d.DSPEnabled:
			t.Fatalf("device list dropped the EQ switch: %+v", d)
		case d.DeviceKey == dacKey:
			dspSeen++
		case !d.Local && d.DSPEnabled:
			t.Fatalf("EQ switch leaked to device %v: %+v", d.DeviceKey, d)
		}
	}
	if dspSeen != 1 {
		t.Fatalf("activated DAC with EQ state in list = %d", dspSeen)
	}
	updates <- []zat.ALSADevice{{HW: "hw:0,0", Name: "板载"}}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		devs = h.srv.ActiveDevices()
		remote = remote[:0]
		for _, d := range devs {
			if !d.Local {
				remote = append(remote, d)
			}
		}
		if len(remote) == 1 && remote[0].HW == "default" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(remote) != 1 || remote[0].HW != "default" {
		t.Fatalf("unplugged DAC remained selectable: %+v", remote)
	}
	if _, err := h.srv.resolveTarget(nodeID, dacKey); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("unplugged DAC target = %v", err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device=? WHERE node_id=?`, "hw:9,9", nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, ""); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("legacy target bypassed presence: %v", err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET build_flavor='management' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, ""); !errors.Is(err, ErrAudioBackendUnavailable) {
		t.Fatalf("management target reached playback validation: %v", err)
	}
	for _, d := range h.srv.ActiveDevices() {
		if !d.Local && d.NodeID == nodeID {
			t.Fatalf("management endpoint offered for playback: %+v", d)
		}
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET build_flavor='' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, defaultKey); err != nil {
		t.Fatalf("legacy endpoint without flavor was blocked: %v", err)
	}
}

func TestPlaybackDeviceSwitchVolumeQueueAndSleepIsolation(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-isolation", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	key0 := makeDeviceKey(nodeID, "hw:0,0")
	key1 := makeDeviceKey(nodeID, "hw:1,0")
	for _, hw := range []string{"hw:0,0", "hw:1,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.nodes.SetDeviceVolume(nodeID, "hw:0,0", 25); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolume(nodeID, "hw:1,0", 70); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"}},
		persistent: true,
	}, ready, events)
	<-ready
	if err := h.srv.SetQueueDevice(nodeID, key0, []string{trackID}, 0); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetQueueDevice(nodeID, key1, []string{trackID}, 0); err != nil {
		t.Fatal(err)
	}
	stop0, err := h.srv.SetSleepTimerDevice(nodeID, key0, 15)
	if err != nil {
		t.Fatal(err)
	}
	stop1, err := h.srv.SetSleepTimerDevice(nodeID, key1, 30)
	if err != nil {
		t.Fatal(err)
	}
	if stop0 == 0 || stop1 == 0 || h.srv.SleepStopAtDevice(nodeID, key0) != stop0 || h.srv.SleepStopAtDevice(nodeID, key1) != stop1 {
		t.Fatalf("sleep timers not isolated: %d %d", stop0, stop1)
	}
	if err := h.srv.CancelSleepTimerDevice(nodeID, key0); err != nil {
		t.Fatal(err)
	}
	if h.srv.SleepStopAtDevice(nodeID, key0) != 0 || h.srv.SleepStopAtDevice(nodeID, key1) != stop1 {
		t.Fatal("canceling one device timer affected the other")
	}

	sid, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, key0)
	if err != nil {
		t.Fatal(err)
	}
	setup := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:0,0" || !setup.setup.LockDevice || setup.setup.SessionID != sid {
		t.Fatalf("first device SETUP = %+v", setup.setup)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	vol := waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if vol.volume.Volume != 25 || vol.volume.SessionID != sid {
		t.Fatalf("persisted volume not applied: %+v", vol.volume)
	}
	waitPlaying(t, h.nodes, nodeID, true)
	idle, err := h.srv.StatusDevice(nodeID, key1)
	if err != nil || idle.State != string(zat.StateIdle) || idle.Playing || idle.Volume != 70 || idle.TrackID != "" || idle.DeviceKey != key1 {
		t.Fatalf("other device inherited active state: %+v %v", idle, err)
	}
	drainEvents(events, 150*time.Millisecond)
	if err := h.srv.SetVolumeDevice(nodeID, key1, 80); err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, events, zat.TypeVolume, 250*time.Millisecond)
	active, err := h.srv.StatusDevice(nodeID, key0)
	if err != nil || active.Volume != 25 || !active.Playing {
		t.Fatalf("idle volume change affected active device: %+v %v", active, err)
	}
	if idle, err = h.srv.StatusDevice(nodeID, key1); err != nil || idle.Volume != 80 {
		t.Fatalf("idle volume not persisted: %+v %v", idle, err)
	}
	if err := h.srv.SetVolumeDevice(nodeID, key0, 30); err != nil {
		t.Fatal(err)
	}
	vol = waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if vol.volume.Volume != 30 || vol.volume.SessionID != sid {
		t.Fatalf("active volume frame = %+v", vol.volume)
	}
	if err := h.srv.PauseDevice(nodeID, key1); !errors.Is(err, ErrNoSession) {
		t.Fatalf("pause other device = %v", err)
	}
	if err := h.srv.SeekDevice(nodeID, key1, 1000); !errors.Is(err, ErrNoSession) {
		t.Fatalf("seek other device = %v", err)
	}
	if err := h.srv.StopDevice(nodeID, key1); err != nil {
		t.Fatalf("stop other device: %v", err)
	}
	expectNoEvent(t, events, zat.TypeStop, 250*time.Millisecond)
	waitPlaying(t, h.nodes, nodeID, true)
	if err := h.srv.StopDevice(nodeID, key0); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	waitPlaying(t, h.nodes, nodeID, false)

	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, key1); err != nil {
		t.Fatal(err)
	}
	setup = waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:1,0" || !setup.setup.LockDevice {
		t.Fatalf("switched device SETUP = %+v", setup.setup)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	vol = waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if vol.volume.Volume != 80 {
		t.Fatalf("switched device volume = %+v", vol.volume)
	}
	waitPlaying(t, h.nodes, nodeID, true)
	if err := h.srv.StopDevice(nodeID, key1); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	waitPlaying(t, h.nodes, nodeID, false)
}

func TestPlaybackDeviceSeekLockAndHotplugStop(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-hotplug-stop", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	key := makeDeviceKey(nodeID, "hw:0,0")
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	updates := make(chan []zat.ALSADevice, 1)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true, deviceUpdates: updates,
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, key); err != nil {
		t.Fatal(err)
	}
	setup := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !setup.setup.LockDevice || setup.setup.ALSADevice != "hw:0,0" {
		t.Fatalf("initial SETUP = %+v", setup.setup)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	if err := h.srv.PauseDevice(nodeID, key); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypePause, 3*time.Second)
	drainEvents(events, 150*time.Millisecond)
	if err := h.srv.SeekDevice(nodeID, key, 100000); err != nil {
		t.Fatal(err)
	}
	evs := collectEvents(events, 600*time.Millisecond)
	seekSetup, i := findEvent(evs, zat.TypeSetup)
	if i < 0 || !seekSetup.setup.LockDevice || seekSetup.setup.ALSADevice != "hw:0,0" || seekSetup.setup.TotalSamples != 200000 {
		t.Fatalf("seek SETUP lost lock or device: %+v", evs)
	}
	updates <- []zat.ALSADevice{}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := h.srv.Status(nodeID)
		if len(st.Devices) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st, _ := h.srv.Status(nodeID); len(st.Devices) != 0 {
		t.Fatalf("unplugged devices still reported: %v", st.Devices)
	}
	if _, err := h.srv.resolveTarget(nodeID, key); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("unplugged target still resolves: %v", err)
	}
	if err := h.srv.StopDevice(nodeID, key); err != nil {
		t.Fatalf("stop after unplug: %v", err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	waitPlaying(t, h.nodes, nodeID, false)
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, key); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("play on unplugged device = %v", err)
	}
}

func TestPlaybackDeviceStopAfterDeactivation(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-deactivated-stop", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	key := makeDeviceKey(nodeID, "hw:0,0")
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 128)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true,
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, key); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.resolveTarget(nodeID, key); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("deactivated target still resolves: %v", err)
	}
	if err := h.srv.StopDevice(nodeID, key); err != nil {
		t.Fatalf("stop after deactivation: %v", err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	waitPlaying(t, h.nodes, nodeID, false)
}

func TestPlaybackDeviceAutoAdvanceAndLegacyWrapper(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-auto-device", true)
	track1, _ := h.addWAVTrack(t, 1000)
	track2 := track1
	key0 := makeDeviceKey(nodeID, "hw:0,0")
	key1 := makeDeviceKey(nodeID, "hw:1,0")
	for _, hw := range []string{"hw:0,0", "hw:1,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"}}, persistent: true,
	}, ready, events)
	<-ready
	for _, key := range []string{key0, key1} {
		if err := h.srv.SetQueueDevice(nodeID, key, []string{track1, track2}, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := h.srv.SetQueueModeDevice(nodeID, key, QueueModeLoopAll); err != nil {
			t.Fatal(err)
		}
	}
	go h.srv.autoAdvance(key1, track1)
	setup := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:1,0" || !setup.setup.LockDevice || setup.setup.TrackID != track2 {
		t.Fatalf("auto-advance changed device: %+v", setup.setup)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	q0, err := h.srv.QueueDevice(nodeID, key0)
	if err != nil || q0.Position != 0 {
		t.Fatalf("other queue advanced: %+v %v", q0, err)
	}
	q1, err := h.srv.QueueDevice(nodeID, key1)
	if err != nil || q1.Position != 1 {
		t.Fatalf("device queue did not advance: %+v %v", q1, err)
	}
	if err := h.srv.StopDevice(nodeID, key1); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
	if err := h.srv.SetDevice(nodeID, "hw:1,0"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, track1); err != nil {
		t.Fatal(err)
	}
	setup = waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:1,0" || setup.setup.LockDevice {
		t.Fatalf("legacy wrapper SETUP = %+v", setup.setup)
	}
	// The tail sends PLAY and starts the pump in the background; the STOP below
	// belongs to the stream, so the session must be fully live first.
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

func TestDSDDefaultsToPCMConversion(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dsd-pcm", true)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(target, "DSD"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestDSF(t, filepath.Join(target, "DSD", "song.dsf"))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, _ := h.lib.ListTracks(m.ID)
	old := openFallbackPCM
	defer func() { openFallbackPCM = old }()
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(rate)}, nil
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, DoP: true, ALSADevices: []string{"hw:0,0"}}}, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, tracks[0].ID); err != nil {
		t.Fatalf("StartPlay default pcm: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if su.setup.DoP {
		t.Fatalf("default DSD must not use DoP: %+v", su.setup)
	}
	if su.setup.Rate != 176400 && su.setup.Rate != 88200 {
		t.Fatalf("converted PCM rate = %d", su.setup.Rate)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.Converted && !st.DoP
	}, "default pcm status")
	_ = h.srv.Stop(nodeID)
}

func TestDSDFallbackToPCM(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dop-pcm", true)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(target, "DSD"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestDSF(t, filepath.Join(target, "DSD", "song.dsf"))
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, _ := h.lib.ListTracks(m.ID)

	old := openFallbackPCM
	defer func() { openFallbackPCM = old }()
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(rate)}, nil
	}

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	// DoP capability present, but the ACK never confirms bit-perfect, which is
	// exactly the case that must fall back to ffmpeg PCM.
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, DoP: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}}, bitPerfect: false}, ready, events)
	<-ready
	deviceKey := makeDeviceKey(nodeID, "hw:0,0")
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, tracks[0].ID, deviceKey); err != nil {
		t.Fatalf("StartPlay fallback: %v", err)
	}
	evs := collectEvents(events, 500*time.Millisecond)
	var setups []zat.Setup
	for _, ev := range evs {
		if ev.typ == zat.TypeSetup {
			setups = append(setups, ev.setup)
		}
	}
	if len(setups) != 2 || !setups[0].DoP || setups[1].DoP || setups[1].Rate != 176400 || setups[1].Format != zat.S24LE {
		t.Fatalf("setups = %+v", setups)
	}
	for _, su := range setups {
		if !su.LockDevice || su.ALSADevice != "hw:0,0" {
			t.Fatalf("fallback SETUP lost device lock: %+v", su)
		}
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.Converted && !st.DoP && st.DSDRate == 2822400
	}, "fallback status")
	if err := h.srv.SetVolumeDevice(nodeID, deviceKey, 40); err != nil {
		t.Fatalf("volume after PCM fallback should work: %v", err)
	}
	if err := h.srv.StopDevice(nodeID, deviceKey); err != nil {
		t.Fatal(err)
	}
}

// TestVolumeModeSoftware pins the "software" policy: even a DAC with a
// writable master volume plays MQA through the processed chain, so the slider
// is live from the first sample and the bit-perfect claim is honestly gone.
func TestVolumeModeSoftware(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-volmode-soft", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolumeMode(nodeID, "hw:0,0", "software"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if su.setup.MQA {
		t.Fatalf("software mode still requested the strict path: %+v", su.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.MQADegraded && st.Volume == 40 && !st.BitPerfect &&
			st.VolumeMode == "software" && !st.VolumeFixed
	}, "software mode degraded from the start")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestVolumeModeFixed pins the "fixed" policy: a bit-perfect track below
// unity keeps its passthrough, neither the start nor a mid-play slider move
// sends a VOLUME frame, no degrade restart follows, and the badge stays
// bit-perfect because the console gain does not touch this stream.
func TestVolumeModeFixed(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-volmode-fixed", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolumeMode(nodeID, "hw:0,0", "fixed"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("fixed mode lost the strict path: %+v", su.setup)
	}
	// The DAC's own volume stays out of it too: fixed hands gain downstream.
	expectNoEvent(t, events, zat.TypeVolume, 500*time.Millisecond)
	// A fixed session renders at unity, so the play status honestly reports
	// 100 as the applied gain while the slider value lives on the device row.
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && !st.MQADegraded && st.Volume == 100 && storedVolume(st, "hw:0,0") == 40 &&
			st.VolumeMode == "fixed" && st.VolumeFixed && !st.DSPApplied
	}, "fixed mode keeps passthrough below unity")
	if err := h.srv.SetVolume(nodeID, 60); err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, events, zat.TypeVolume, 500*time.Millisecond)
	expectNoEvent(t, events, zat.TypeSetup, 900*time.Millisecond)
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.BitPerfect && st.Volume == 100 && storedVolume(st, "hw:0,0") == 60
	}, "fixed mode survives slider moves")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// storedVolume reads one output's persisted slider value from the device rows
// carried by a play status, or -1 when the row is absent.
func storedVolume(st PlayStatus, hw string) int {
	for _, d := range st.PlayDevices {
		if d.HW == hw {
			return d.Volume
		}
	}
	return -1
}

// TestVolumeModeStrictRefuse pins the core "strict" promise: a play that could
// only run processed is refused with ErrStrictRefused instead of being silently
// degraded, and the very same output plays untouched once the blocker is gone.
func TestVolumeModeStrictRefuse(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-volmode-strict-refuse", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolumeMode(nodeID, "hw:0,0", "strict"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	// No host-writable master volume: below unity the only lever left is software
	// gain, which strict refuses outright.
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); !errors.Is(err, ErrStrictRefused) {
		t.Fatalf("strict below unity without hw volume: want ErrStrictRefused, got %v", err)
	}
	expectNoEvent(t, events, zat.TypeSetup, 500*time.Millisecond)
	// Back at unity the same strict output negotiates a clean passthrough.
	if err := h.srv.SetVolume(nodeID, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("strict at unity should play: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("strict passthrough lost the strict path: %+v", su.setup)
	}
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && !st.MQADegraded && st.VolumeMode == "strict" && !st.VolumeFixed
	}, "strict mode at unity")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestVolumeModeStrictPassthrough pins the hardware-volume rescue: a strict
// output whose DAC owns the master volume plays below unity with exact bits,
// the slider programs the hardware once at start, and a mid-flight move is
// refused (stored for the next session) instead of renegotiating the stream.
func TestVolumeModeStrictPassthrough(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-volmode-strict-pass", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolumeMode(nodeID, "hw:0,0", "strict"); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	if err := h.srv.SetVolume(nodeID, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("hw volume should rescue the strict play: %v", err)
	}
	su := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if !su.setup.MQA {
		t.Fatalf("strict mode lost the strict path: %+v", su.setup)
	}
	// The DAC's master volume is programmed once, exactly like an auto session.
	ev := waitEvent(t, events, zat.TypeVolume, 3*time.Second)
	if ev.volume.Volume != 40 {
		t.Fatalf("initial hardware volume frame: want 40, got %+v", ev)
	}
	// The stream itself renders at unity: the console reports the applied gain
	// there while the slider value lives on the device row.
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && !st.MQADegraded && st.Volume == 100 && storedVolume(st, "hw:0,0") == 40 &&
			st.VolumeMode == "strict" && !st.VolumeFixed && st.HwVolume && !st.DSPApplied
	}, "strict hw-volume passthrough")
	// A mid-flight move on a strict output is stored, not applied: no further
	// VOLUME frame, no renegotiation, the bits keep flowing untouched.
	if err := h.srv.SetVolume(nodeID, 60); err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, events, zat.TypeVolume, 500*time.Millisecond)
	expectNoEvent(t, events, zat.TypeSetup, 900*time.Millisecond)
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.BitPerfect && st.Volume == 100 && storedVolume(st, "hw:0,0") == 60
	}, "strict session survives slider moves untouched")
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestVolumeModeStrictEQRefuse pins the EQ half of the contract: a strict
// output with a live curve refuses the play, and enabling a curve mid-flight is
// refused too — with the curve left unsaved so the output stays strict after
// the session ends.
func TestVolumeModeStrictEQRefuse(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-volmode-strict-eq", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1, mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceVolumeMode(nodeID, "hw:0,0", "strict"); err != nil {
		t.Fatal(err)
	}
	dacKey := nodeID + "::hw:0,0"
	if err := h.srv.SetDeviceDSP(nodeID, dacKey, dsp.Config{Enabled: true, Preset: "flat"}); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{caps: zat.Caps{MaxChannels: 2, MQA: true, ALSADevices: []string{"hw:0,0"}, ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC", HwVolume: true}}}, bitPerfect: true, persistent: true}, ready, events)
	<-ready
	// A biquad cannot ride a passthrough, so the curve voids the strict play.
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); !errors.Is(err, ErrStrictRefused) {
		t.Fatalf("strict with a live EQ curve: want ErrStrictRefused, got %v", err)
	}
	expectNoEvent(t, events, zat.TypeSetup, 500*time.Millisecond)
	// With the curve off, the strict play starts and the hardware owns the gain.
	if err := h.srv.SetDeviceDSP(nodeID, dacKey, dsp.Config{Enabled: false, Preset: "flat"}); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetVolume(nodeID, 55); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("strict play with EQ off should start: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	// Let the SETUP_ACK land so the session is fully installed as strict before
	// touching the curve (st.HwVolume is written by the same ack handler).
	waitStatus(t, h.srv, nodeID, func(st PlayStatus) bool {
		return st.MQA && st.BitPerfect && st.HwVolume && st.VolumeMode == "strict"
	}, "strict session installed")
	// Turning EQ on mid-flight is refused, not silently honoured.
	if err := h.srv.SetDeviceDSP(nodeID, dacKey, dsp.Config{Enabled: true, Preset: "flat"}); !errors.Is(err, ErrStrictRefused) {
		t.Fatalf("mid-play EQ enable on a strict session: want ErrStrictRefused, got %v", err)
	}
	expectNoEvent(t, events, zat.TypeSetup, 900*time.Millisecond)
	if cfg, _, err := h.srv.DeviceDSP(nodeID, dacKey); err != nil || cfg.Enabled {
		t.Fatalf("refused EQ edit must not persist: %+v err=%v", cfg, err)
	}
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeStop, 5*time.Second)
}

// TestActiveDevicesCarryLiveSessionState pins the console focus contract: the row
// for the output holding the terminal's live session carries play_state
// ("playing"/"paused") and no other row does; the badge clears with the session.
func TestActiveDevicesCarryLiveSessionState(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-focus-state", true)
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 64)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret,
		ctrlOpts{caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"}}, persistent: true}, ready, events)
	<-ready
	e := h.srv.endpoint(nodeID)
	if e == nil {
		t.Fatal("fake terminal never connected")
	}
	states := func() map[string]string {
		m := map[string]string{}
		for _, d := range h.srv.ActiveDevices() {
			if d.NodeID == nodeID {
				m[d.HW] = d.PlayState
			}
		}
		return m
	}
	// The inventory converges asynchronously; wait for both outputs before pinning anything.
	waitFor(t, 5*time.Second, func() bool {
		m := states()
		_, a := m["hw:0,0"]
		_, b := m["hw:1,0"]
		return a && b
	})
	e.mu.Lock()
	e.play = &playState{sessionID: "focus-1", deviceKey: makeDeviceKey(nodeID, "hw:1,0"), rate: 44100}
	e.state = zat.StatePlaying
	e.mu.Unlock()
	t.Cleanup(func() {
		e.mu.Lock()
		e.play, e.state = nil, zat.StateIdle
		e.mu.Unlock()
	})
	if m := states(); m["hw:1,0"] != "playing" || m["hw:0,0"] != "" {
		t.Fatalf("live session badge = %+v, want only the holding output marked", m)
	}
	e.mu.Lock()
	e.state = zat.StatePaused
	e.mu.Unlock()
	if m := states(); m["hw:1,0"] != "paused" || m["hw:0,0"] != "" {
		t.Fatalf("paused badge = %+v", m)
	}
	e.mu.Lock()
	e.play, e.state = nil, zat.StateIdle
	e.mu.Unlock()
	if m := states(); m["hw:1,0"] != "" || m["hw:0,0"] != "" {
		t.Fatalf("badge survived the session: %+v", m)
	}
}

// A paused session resumes without consulting the library, so it must not queue behind a
// maintenance write lock (organize / restore / cleanup / mount-delete). The pause twin never
// took the gate; this pins the asymmetry away for good.
func TestResumeBypassesLibraryMaintenance(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-resume-gate", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if err := h.srv.Pause(nodeID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitEvent(t, events, zat.TypePause, 3*time.Second)

	held := make(chan struct{})
	release := make(chan struct{})
	go func() { h.srv.WithLibraryMaintenance(func() { close(held); <-release }) }()
	<-held
	t.Cleanup(func() { close(release) })

	done := make(chan error, 1)
	go func() { done <- h.srv.ResumeDevice(nodeID, "") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("resume under maintenance lock: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume queued behind library maintenance")
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
}

// TestPlayChangesWatch pins the hub contract the console SSE loop rides: snapshots
// are stable until a change, a change closes every held channel exactly once, and the
// next snapshot re-arms a fresh one. The setStateLocked leg proves the change test —
// without it the ~100ms STATUS loop would bump the watch per report and the event
// hint would degrade into a heartbeat.
func TestPlayChangesWatch(t *testing.T) {
	h := setup(t)
	rev0, ch0 := h.srv.PlayChanges()
	if _, again := h.srv.PlayChanges(); again != ch0 {
		t.Fatal("snapshot must be stable until a change")
	}
	e := &endpoint{srv: h.srv, state: zat.StatePlaying}
	e.mu.Lock()
	e.setStateLocked(zat.StatePlaying)
	e.mu.Unlock()
	select {
	case <-ch0:
		t.Fatal("an unchanged state flip must not bump the watch")
	default:
	}
	e.mu.Lock()
	e.setStateLocked(zat.StatePaused)
	e.mu.Unlock()
	select {
	case <-ch0:
	case <-time.After(2 * time.Second):
		t.Fatal("state change did not bump the playback watch")
	}
	rev1, ch1 := h.srv.PlayChanges()
	if rev1 <= rev0 {
		t.Fatalf("revision did not move: %d -> %d", rev0, rev1)
	}
	if ch1 == ch0 {
		t.Fatal("watch must re-arm a fresh channel")
	}
	select {
	case <-ch1:
		t.Fatal("fresh channel arrives already closed")
	default:
	}
}

// TestTransportWritesBumpPlaybackWatch proves the pause/resume choke sections feed the
// watch end to end: the console's icon convergence depends on the hint arriving the
// moment the write lands, not on the next status poll.
func TestTransportWritesBumpPlaybackWatch(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-play-watch", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpoint(t, h.srv.Addr(), nodeID, secret, ready, events)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)

	_, ch := h.srv.PlayChanges()
	if err := h.srv.PauseDevice(nodeID, ""); err != nil {
		t.Fatalf("pause: %v", err)
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("pause did not bump the playback watch")
	}
	_, ch = h.srv.PlayChanges()
	if err := h.srv.ResumeDevice(nodeID, ""); err != nil {
		t.Fatalf("resume: %v", err)
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("resume did not bump the playback watch")
	}
}
