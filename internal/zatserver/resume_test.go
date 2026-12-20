package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/decode"
	"hifihub/zat"
)

// resumeTerm is a reconnect-capable fake terminal for the T12 tests: it
// authenticates, auto-ACKs SETUP, forwards observed frames as ctrlEvent and
// reports STATUS at a test-controlled PTS. drop() simulates a network cut
// (abrupt socket close, no TEARDOWN), and connect() may run again to bring the
// same node back — the exact event sequence the auto-resume path consumes.
type resumeTerm struct {
	t         *testing.T
	addr      string
	nodeID    string
	secret    string
	caps      zat.Caps // HELLO capability override; zero value keeps the test default
	events    chan ctrlEvent
	statusPTS atomic.Uint64

	mu         sync.Mutex
	conn       net.Conn
	stop       chan struct{}
	connClosed chan struct{}
}

func newResumeTerm(t *testing.T, h *harness, nodeID, secret string) *resumeTerm {
	t.Helper()
	return &resumeTerm{
		t: t, addr: h.srv.Addr(), nodeID: nodeID, secret: secret,
		events: make(chan ctrlEvent, 512),
	}
}

// helloCaps lets the T13 demotion tests advertise ALSA outputs while the T12
// tests keep the original minimal capability set untouched.
func (rt *resumeTerm) helloCaps() zat.Caps {
	if rt.caps.MaxChannels == 0 && len(rt.caps.ALSADevices) == 0 {
		return zat.Caps{MaxChannels: 2}
	}
	return rt.caps
}

// sendError delivers an ERROR frame from the terminal, mirroring the agent's
// T13 device-gone report (non-fatal, machine-readable detail).
func (rt *resumeTerm) sendError(code, detail string, fatal bool) {
	rt.mu.Lock()
	conn := rt.conn
	rt.mu.Unlock()
	if conn == nil {
		rt.t.Fatal("sendError on an unconnected terminal")
	}
	f, _ := zat.ControlFrame(zat.TypeError, 9, zat.Error{Code: code, Detail: detail, Fatal: fatal})
	if err := zat.WriteFrame(conn, f); err != nil {
		rt.t.Fatalf("send error frame: %v", err)
	}
}

func (rt *resumeTerm) connect() {
	conn, err := net.Dial("tcp", rt.addr)
	if err != nil {
		rt.t.Fatalf("resume terminal dial: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	hello := zat.Hello{NodeID: rt.nodeID, SecretSHA256: hash(rt.secret), AgentVersion: "test", Caps: rt.helloCaps()}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		rt.t.Fatalf("resume terminal hello: %v", err)
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil || ack.Type != zat.TypeHelloAck {
		rt.t.Fatalf("resume terminal hello ack: %v %s", err, ack.Type)
	}
	rt.mu.Lock()
	rt.conn = conn
	rt.stop = make(chan struct{})
	rt.connClosed = make(chan struct{})
	stop, connClosed := rt.stop, rt.connClosed
	rt.mu.Unlock()
	var wmu sync.Mutex
	var sid string
	setSID := func(id string) {
		wmu.Lock()
		sid = id
		wmu.Unlock()
	}
	getSID := func() string {
		wmu.Lock()
		defer wmu.Unlock()
		return sid
	}
	go func() {
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				st := zat.Status{SessionID: getSID(), State: "playing", PTS: rt.statusPTS.Load(), BufferMS: 100}
				sf, _ := zat.ControlFrame(zat.TypeStatus, 3, st)
				wmu.Lock()
				err := zat.WriteFrame(conn, sf)
				wmu.Unlock()
				if err != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer close(connClosed)
		for {
			fr, err := zat.ReadFrame(conn)
			if err != nil {
				return
			}
			switch fr.Type {
			case zat.TypeSetup:
				var su zat.Setup
				_ = json.Unmarshal(fr.Payload, &su)
				setSID(su.SessionID)
				sa := zat.SetupAck{SessionID: su.SessionID, OK: true, BufferFrames: 1024,
					Opened: zat.OpenedParams{Format: su.Format, Rate: su.Rate, Channels: su.Channels}}
				sf, _ := zat.ControlFrame(zat.TypeSetupAck, 2, sa)
				wmu.Lock()
				_ = zat.WriteFrame(conn, sf)
				wmu.Unlock()
				rt.events <- ctrlEvent{typ: zat.TypeSetup, setup: su}
			case zat.TypePlay:
				var pl zat.Play
				_ = json.Unmarshal(fr.Payload, &pl)
				rt.events <- ctrlEvent{typ: zat.TypePlay, play: pl}
			case zat.TypeSeek:
				var sk zat.Seek
				_ = json.Unmarshal(fr.Payload, &sk)
				rt.events <- ctrlEvent{typ: zat.TypeSeek, seek: sk}
			case zat.TypeAudio:
				ap, err := zat.DecodeAudio(fr.Payload)
				if err != nil {
					return
				}
				rt.events <- ctrlEvent{typ: zat.TypeAudio, audioPTS: ap.PTS, audioLen: len(ap.PCM)}
			case zat.TypeStop:
				var st zat.Stop
				_ = json.Unmarshal(fr.Payload, &st)
				rt.events <- ctrlEvent{typ: zat.TypeStop, stop: st}
			case zat.TypePause:
				rt.events <- ctrlEvent{typ: zat.TypePause}
			case zat.TypeVolume:
				var v zat.Volume
				_ = json.Unmarshal(fr.Payload, &v)
				rt.events <- ctrlEvent{typ: zat.TypeVolume, volume: v}
			case zat.TypeTrackMeta:
				// observed, not asserted
			}
		}
	}()
}

// drop severs the socket without goodbye frames, like a network outage.
func (rt *resumeTerm) drop() {
	rt.mu.Lock()
	conn, connClosed, stop := rt.conn, rt.connClosed, rt.stop
	rt.mu.Unlock()
	if conn == nil {
		return
	}
	select {
	case <-stop:
	default:
		close(stop)
	}
	_ = conn.Close()
	select {
	case <-connClosed:
	case <-time.After(3 * time.Second):
		rt.t.Fatal("dropped terminal connection did not settle")
	}
}

// awaitEvent pulls frames until pred matches or the deadline passes.
func awaitEvent(t *testing.T, ch chan ctrlEvent, within time.Duration, pred func(ctrlEvent) bool) (ctrlEvent, bool) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-ch:
			if pred(ev) {
				return ev, true
			}
		case <-deadline:
			return ctrlEvent{}, false
		}
	}
}

// assertQuiet fails if any SETUP or PLAY lands on the wire within the window:
// the negative acceptance cases assert the server keeps its hands off.
func assertQuiet(t *testing.T, ch chan ctrlEvent, within time.Duration) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-ch:
			if ev.typ == zat.TypeSetup || ev.typ == zat.TypePlay {
				t.Fatalf("server started playback unasked: %+v", ev)
			}
		case <-deadline:
			return
		}
	}
}

// lenMarks reads the breakpoint table size (consumption is what the tests assert).
func lenMarks(s *Server) int {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	return len(s.resumeMarks)
}

// assertNoCommands fails if any SETUP/PLAY/STOP reaches the terminal inside the
// window. It is the strict sibling of assertQuiet for paths that must stay
// completely silent — assertQuiet tolerates the release STOP the T13 abandon
// path files, this one does not.
func assertNoCommands(t *testing.T, ch chan ctrlEvent, within time.Duration) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-ch:
			if ev.typ == zat.TypeSetup || ev.typ == zat.TypePlay || ev.typ == zat.TypeStop {
				t.Fatalf("server filed %s unasked: %+v", ev.typ, ev)
			}
		case <-deadline:
			return
		}
	}
}

// firstIndexOf returns the index of the first event of typ, or -1.
func firstIndexOf(evs []ctrlEvent, typ zat.Type) int {
	for i, ev := range evs {
		if ev.typ == typ {
			return i
		}
	}
	return -1
}

// awaitMarks waits for the breakpoint bookkeeping to reach the wanted size;
// recording runs in the old endpoint's teardown goroutine, so it is not
// synchronous with the socket close.
func awaitMarks(t *testing.T, s *Server, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.resumeMu.Lock()
		n := len(s.resumeMarks)
		s.resumeMu.Unlock()
		if n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("resume marks = %d, want %d", n, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// addSecondWAVTrack appends a second file to the share mounted by addWAVTrack
// and rescans, returning the new track's id.
func (h *harness) addSecondWAVTrack(t *testing.T) (string, error) {
	t.Helper()
	var id, target string
	err := h.st.DB.QueryRow(`SELECT id,target FROM mounts LIMIT 1`).Scan(&id, &target)
	if err != nil {
		return "", err
	}
	writeWAV(t, filepath.Join(target, "Artist", "Album", "song2.wav"), 44100, 2, 16, rampPCM(10000, 2, 2))
	if _, err := h.lib.Scan(context.Background(), id); err != nil {
		return "", err
	}
	tracks, err := h.lib.ListTracks(id)
	if err != nil {
		return "", err
	}
	for _, tr := range tracks {
		if tr.Title == "song2" {
			return tr.ID, nil
		}
	}
	return "", errors.New("song2 not found after rescan")
}

// TestResumeAfterBriefOutage is the acceptance case: a track playing at ~0.5s
// loses its ZAT connection briefly; the reconnecting terminal must be re-driven
// through SETUP + PLAY(StartPTS=breakpoint) with audio continuing from the cut,
// without any user action.
func TestResumeAfterBriefOutage(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-resume", true)
	trackID, _ := h.addWAVTrack(t, 200000) // ~4.5s at 44100 Hz

	rt := newResumeTerm(t, h, nodeID, secret)
	rt.connect()
	if !h.srv.Connected(nodeID) {
		t.Fatal("terminal not registered")
	}
	if _, _, err := h.srv.Enqueue(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio reached the terminal before the outage")
	}
	rt.statusPTS.Store(22050) // terminal reports having rendered 0.5s
	time.Sleep(300 * time.Millisecond)

	rt.drop()
	awaitMarks(t, h.srv, 1)

	rt2 := newResumeTerm(t, h, nodeID, secret)
	rt2.statusPTS.Store(22050)
	rt2.connect()
	evs := awaitEventsUntil(t, rt2.events, 5*time.Second, func(evs []ctrlEvent) bool {
		for _, ev := range evs {
			if ev.typ == zat.TypePlay && ev.play.StartPTS == 22050 {
				return true
			}
		}
		return false
	})
	if evs[0].typ == zat.TypeStop {
		t.Fatal("the resume path filed a STOP before re-arming the stream")
	}
	if idx := firstIndexOf(evs, zat.TypeStop); idx >= 0 {
		t.Fatalf("a resumed play was preceded/accompanied by a STOP frame at index %d", idx)
	}
	for _, ev := range evs {
		if ev.typ == zat.TypePlay && ev.play.StartPTS == 22050 {
			if ev.play.SessionID == "" {
				t.Fatal("resume play carries no session")
			}
			break
		}
	}
	if _, ok := awaitEvent(t, rt2.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypeAudio && ev.audioPTS >= 22050
	}); !ok {
		t.Fatal("no audio streamed from the breakpoint")
	}
	if n := lenMarks(h.srv); n != 0 {
		t.Fatalf("resume marks not consumed: %d", n)
	}
	rt2.drop()
}

// TestResumeSkippedAfterLongOutage pins the fraud gate: an outage longer than
// the flash window leaves the terminal idle after reconnect, even though the
// queue cursor still names the interrupted track.
func TestResumeSkippedAfterLongOutage(t *testing.T) {
	restore := flashResumeWindow
	flashResumeWindow = 80 * time.Millisecond
	defer func() { flashResumeWindow = restore }()

	h := setup(t)
	nodeID, secret := h.register(t, "ep-resume-long", true)
	trackID, _ := h.addWAVTrack(t, 200000)

	rt := newResumeTerm(t, h, nodeID, secret)
	rt.connect()
	if _, _, err := h.srv.Enqueue(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio before the outage")
	}
	rt.statusPTS.Store(22050)
	time.Sleep(300 * time.Millisecond)
	rt.drop()
	awaitMarks(t, h.srv, 1)
	time.Sleep(200 * time.Millisecond) // the outage now outlives the (shrunk) window

	rt2 := newResumeTerm(t, h, nodeID, secret)
	rt2.connect()
	// The >window discard must stay silent: the terminal's own hold timer has
	// already released the device, and a belated STOP could collide with a
	// play the user started in the meantime.
	assertNoCommands(t, rt2.events, 700*time.Millisecond)
	if n := lenMarks(h.srv); n != 0 {
		t.Fatalf("the stale breakpoint was not dropped: %d", n)
	}
	rt2.drop()
}

// TestResumeSkippedWhenQueueMoved: queue edits during the outage win over the
// old breakpoint (cursor jump to another track and queue clear both covered).
func TestResumeSkippedWhenQueueMoved(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-resume-queue", true)
	trackA, _ := h.addWAVTrack(t, 200000)
	trackB, err := h.addSecondWAVTrack(t)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		edit func() error
	}{
		{"cursor moved to another track", func() error { return h.srv.SetQueue(nodeID, []string{trackB}, 0) }},
		{"queue cleared", func() error { return h.srv.SetQueue(nodeID, nil, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newResumeTerm(t, h, nodeID, secret)
			rt.connect()
			if _, _, err := h.srv.Enqueue(context.Background(), nodeID, trackA); err != nil {
				t.Fatalf("enqueue: %v", err)
			}
			if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
				t.Fatal("no audio before the outage")
			}
			rt.statusPTS.Store(11025)
			time.Sleep(300 * time.Millisecond)
			rt.drop()
			awaitMarks(t, h.srv, 1)
			if err := tc.edit(); err != nil {
				t.Fatalf("queue edit: %v", err)
			}
			rt2 := newResumeTerm(t, h, nodeID, secret)
			rt2.connect()
			// The queue moved, so the breakpoint is abandoned — but the terminal is
			// back online and parked its output for a resume that will not come:
			// the abandonment must file a STOP to release the hold now instead of
			// letting it idle out its 30s window on the DAC.
			if _, ok := awaitEvent(t, rt2.events, 3*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeStop }); !ok {
				t.Fatal("the abandoned resume never filed a STOP for the parked session")
			}
			assertQuiet(t, rt2.events, 500*time.Millisecond)
			if n := lenMarks(h.srv); n != 0 {
				t.Fatalf("the rejected breakpoint was not dropped: %d", n)
			}
			rt2.drop()
		})
	}
}

// seekFailDecoder stands in for an ffmpeg-transcoded chain: StreamFramesFrom
// asks it to seek to the resume breakpoint and it refuses the target, while
// plain reads from zero would work (the real WAV does in the fallback round).
type seekFailDecoder struct {
	format decode.PCMFormat
	total  uint64
}

func (f *seekFailDecoder) Read([]byte) (int, error) { return 0, io.EOF }
func (f *seekFailDecoder) Close() error             { return nil }
func (f *seekFailDecoder) Format() decode.PCMFormat { return f.format }
func (f *seekFailDecoder) TotalSamples() uint64     { return f.total }
func (f *seekFailDecoder) SeekSample(uint64) error {
	return errors.New("decode: target is earlier than the consumed position")
}

// TestResumeSeekFallbackRestartsAtTrackStart drives the stream pump directly:
// an auto-resumed play whose decoder cannot reach the breakpoint must reopen at
// sample zero on the same session — no STOP teardown, no fatal error, and the
// playState stays installed on the endpoint.
func TestResumeSeekFallbackRestartsAtTrackStart(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-resume-fallback", true)
	trackID, _ := h.addWAVTrack(t, 40000)
	track, err := h.lib.GetTrack(trackID)
	if err != nil {
		t.Fatal(err)
	}
	rt := newResumeTerm(t, h, nodeID, secret)
	rt.connect()
	e := h.srv.endpoint(nodeID)
	if e == nil {
		t.Fatal("endpoint missing")
	}
	psCtx, psCancel := context.WithCancel(context.Background())
	defer psCancel()
	ps := &playState{
		ctx: psCtx, cancel: psCancel, done: make(chan struct{}), sessionID: "zat-fallback-1",
		trackID: trackID, deviceKey: makeDeviceKey(nodeID, "default"), device: "default",
		format: zat.S16LE, channels: 2, rate: 44100, totalSamples: 40000,
		resumeCh: make(chan struct{}), seekWake: make(chan struct{}), resumeFallback: true,
	}
	e.mu.Lock()
	e.play = ps
	e.state = zat.StatePlaying
	e.mu.Unlock()

	// startSample > 0 = resuming at a breakpoint the fake chain refuses.
	go h.srv.stream(e, ps, &seekFailDecoder{
		format: decode.PCMFormat{Format: zat.S16LE, Rate: 44100, Channels: 2}, total: 40000,
	}, track, 17640)

	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypeSetup && ev.setup.SessionID == ps.sessionID
	}); !ok {
		t.Fatal("the fallback never re-sent SETUP on the live session")
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypePlay && ev.play.StartPTS == 0
	}); !ok {
		t.Fatal("the fallback never re-issued PLAY from the track start")
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypeAudio && ev.audioPTS == 0
	}); !ok {
		t.Fatal("the reopened decoder did not stream from sample zero")
	}
	e.mu.Lock()
	playing := e.play == ps
	e.mu.Unlock()
	if !playing {
		t.Fatal("the seek failure tore the session down")
	}
	rt.drop()
	// The drop already unregistered the endpoint, which cancels the play ctx and
	// ends the stream. StopDevice is only a belt-and-braces cleanup here, so the
	// ErrNotConnected it returns once the async unregister settles is fine.
	if err := h.srv.StopDevice(nodeID, ""); err != nil && !errors.Is(err, ErrNotConnected) {
		t.Fatalf("stop after fallback: %v", err)
	}
}
