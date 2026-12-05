package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/zat"
)

// These tests cover what happens when several play requests for one terminal
// overlap — the console's play tap, the queue starting because it was idle, and
// a queue auto-advance can all land within a few milliseconds of each other.
// The invariant they protect is that a terminal only ever runs one render
// session: two overlapping sessions is what the user hears as tracks crossing.

// ctlTerminal is a fake terminal that answers SETUP after a configurable delay,
// the way a real DAC taking a beat to open its slot does. The delay is what
// makes overlapping requests collide on purpose.
type ctlTerminal struct {
	conn     net.Conn
	ackDelay time.Duration

	wmu   sync.Mutex
	seqMu sync.Mutex
	seq   uint32

	mu          sync.Mutex
	setups      []zat.Setup
	plays       []zat.Play
	stops       []zat.Stop
	audioTracks map[string]int
	firstPlay   time.Time
	setupsAfter map[string]bool // sessions SETUPped after the terminal started playing
}

func (t *ctlTerminal) send(typ zat.Type, v any) {
	f, err := zat.ControlFrame(typ, t.nextSeq(), v)
	if err != nil {
		return
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	_ = zat.WriteFrame(t.conn, f)
}

// nextSeq is called before wmu is taken so concurrent ack writers cannot collide
// on a sequence number; the counter keeps its own lock.
func (t *ctlTerminal) nextSeq() uint32 {
	t.seqMu.Lock()
	defer t.seqMu.Unlock()
	t.seq++
	return t.seq
}

// connectCtlTerminal performs HELLO/HELLO_ACK and starts consuming frames. It
// returns once the endpoint is registered server-side.
func connectCtlTerminal(t *testing.T, srv *Server, nodeID, secret string, ackDelay time.Duration) *ctlTerminal {
	t.Helper()
	conn, err := net.Dial("tcp", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	term := &ctlTerminal{conn: conn, ackDelay: ackDelay, audioTracks: map[string]int{}, setupsAfter: map[string]bool{}}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: zat.Caps{MaxChannels: 2}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Fatal(err)
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	if ack.Type != zat.TypeHelloAck {
		t.Fatalf("hello ack: got %v", ack.Type)
	}
	go term.readLoop(t)
	for i := 0; i < 300 && !srv.Connected(nodeID); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.Connected(nodeID) {
		t.Fatal("endpoint never registered")
	}
	return term
}

func (c *ctlTerminal) readLoop(t *testing.T) {
	var curSession string
	for {
		fr, err := zat.ReadFrame(c.conn)
		if err != nil {
			return
		}
		switch fr.Type {
		case zat.TypeSetup:
			var s zat.Setup
			if json.Unmarshal(fr.Payload, &s) != nil {
				continue
			}
			c.mu.Lock()
			c.setups = append(c.setups, s)
			started := !c.firstPlay.IsZero()
			if started && curSession != "" && s.SessionID != curSession {
				c.setupsAfter[s.SessionID] = true
			}
			c.mu.Unlock()
			curSession = s.SessionID
			delay := c.ackDelay
			go func(sessionID string, rate int) {
				if delay > 0 {
					time.Sleep(delay)
				}
				c.send(zat.TypeSetupAck, zat.SetupAck{SessionID: sessionID, OK: true,
					Opened:       zat.OpenedParams{Format: zat.S16LE, Rate: rate, Channels: 2},
					BufferFrames: 1024})
			}(s.SessionID, s.Rate)
		case zat.TypePlay:
			var p zat.Play
			_ = json.Unmarshal(fr.Payload, &p)
			c.mu.Lock()
			c.plays = append(c.plays, p)
			if c.firstPlay.IsZero() {
				c.firstPlay = time.Now()
			}
			c.mu.Unlock()
		case zat.TypeStop:
			var s zat.Stop
			_ = json.Unmarshal(fr.Payload, &s)
			c.mu.Lock()
			c.stops = append(c.stops, s)
			c.mu.Unlock()
		case zat.TypeTrackMeta, zat.TypeVolume, zat.TypePause:
			// Recorded nowhere: these are not what these tests assert on.
		case zat.TypeAudio:
			ap, err := zat.DecodeAudio(fr.Payload)
			if err != nil {
				return
			}
			c.mu.Lock()
			c.audioTracks[ap.TrackID]++
			c.mu.Unlock()
			c.send(zat.TypeStatus, zat.Status{SessionID: curSession, State: "playing",
				PTS: ap.PTS + uint64(len(ap.PCM)/4), BufferMS: 100})
		}
	}
}

func (c *ctlTerminal) counts() (setups, plays, stops int, audio int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range c.audioTracks {
		audio += n
	}
	return len(c.setups), len(c.plays), len(c.stops), audio
}

func (c *ctlTerminal) distinctAudioTracks() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.audioTracks))
	for id, n := range c.audioTracks {
		if n > 0 {
			out = append(out, id)
		}
	}
	return out
}

// addTwoWAVTracks mounts one share with two short tracks and scans them.
func (h *harness) addTwoWAVTracks(t *testing.T, frames int) []string {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	pcm := rampPCM(frames, 2, 2)
	for _, name := range []string{"one.wav", "two.wav"} {
		writeWAV(t, filepath.Join(album, name), 44100, 2, 16, pcm)
	}
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	return []string{tracks[0].ID, tracks[1].ID}
}

type burstResult struct {
	sessionID string
	err       error
	elapsed   time.Duration
}

// fireBurst starts the given plays from separate goroutines behind one barrier so
// they overlap in the prepare path, and waits for every call to return.
func fireBurst(srv *Server, nodeID string, trackIDs []string) []burstResult {
	start := make(chan struct{})
	out := make([]burstResult, len(trackIDs))
	var wg sync.WaitGroup
	for i, trackID := range trackIDs {
		wg.Add(1)
		go func(i int, trackID string) {
			defer wg.Done()
			<-start
			t0 := time.Now()
			s, err := srv.StartPlayDevice(context.Background(), nodeID, trackID, "")
			out[i] = burstResult{sessionID: s, err: err, elapsed: time.Since(t0)}
		}(i, trackID)
	}
	close(start)
	wg.Wait()
	return out
}

func describe(results []burstResult) string {
	parts := make([]string, 0, len(results))
	for _, r := range results {
		if r.err != nil {
			parts = append(parts, fmt.Sprintf("err=%v@%dms", r.err, r.elapsed.Milliseconds()))
		} else {
			parts = append(parts, fmt.Sprintf("session=%s@%dms", r.sessionID, r.elapsed.Milliseconds()))
		}
	}
	return fmt.Sprint(parts)
}

// TestBurstPlaysKeepOneTerminalSession is the regression test for the crossed
// audio: four play requests for one terminal inside a few milliseconds must
// collapse to one session on the wire, and the losers must report the supersede
// quickly instead of retrying SETUP behind the winner's back.
func TestBurstPlaysKeepOneTerminalSession(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-burst", true)
	ids := h.addTwoWAVTracks(t, 30000)
	term := connectCtlTerminal(t, h.srv, nodeID, secret, 120*time.Millisecond)

	results := fireBurst(h.srv, nodeID, []string{ids[0], ids[1], ids[0], ids[1]})
	t.Logf("burst results: %s", describe(results))

	var winners = map[string]bool{}
	var superseded int
	for _, r := range results {
		if r.elapsed > 5*time.Second {
			t.Fatalf("a play request took %v; superseded plays must not wait out the SETUP timeout", r.elapsed)
		}
		if r.err == nil {
			winners[r.sessionID] = true
			continue
		}
		if r.sessionID != "" {
			t.Fatalf("failed play returned a session id: %+v", r)
		}
		if !errors.Is(r.err, errSuperseded) {
			t.Fatalf("play failed with %q, want a plain superseded error: %s", r.err, describe(results))
		}
		superseded++
	}
	if len(winners) != 1 {
		t.Fatalf("distinct accepted sessions=%d want 1 (%s)", len(winners), describe(results))
	}

	// The stream pump starts after StartPlay returns, so give it a moment, plus a
	// window in which a resurrected loser could still slip a SETUP onto the wire.
	deadline := time.Now().Add(5 * time.Second)
	setups, plays, _, audio := term.counts()
	for audio == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		setups, plays, _, audio = term.counts()
	}
	time.Sleep(400 * time.Millisecond)
	setups, plays, _, audio = term.counts()
	if audio == 0 {
		t.Fatalf("the surviving play sent no PCM: setups=%d plays=%d", setups, plays)
	}
	if plays != 1 {
		t.Fatalf("terminal got %d PLAY frames, want exactly 1 (setups=%d)", plays, setups)
	}
	if tracks := term.distinctAudioTracks(); len(tracks) != 1 {
		t.Fatalf("PCM interleaved across %d tracks %v, want 1", len(tracks), tracks)
	}
	term.mu.Lock()
	late := len(term.setupsAfter)
	term.mu.Unlock()
	if late != 0 {
		t.Fatalf("%d SETUP frames reached the terminal after it had started playing", late)
	}
	if superseded == 0 {
		t.Fatalf("nothing reported the supersede: %s", describe(results))
	}
}

// TestDuplicatePlayRequestsShareOneSetup proves the coalescing: repeated requests
// for the same track and terminal are one execution, not four SETUP frames.
func TestDuplicatePlayRequestsShareOneSetup(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dup", true)
	ids := h.addTwoWAVTracks(t, 20000)
	term := connectCtlTerminal(t, h.srv, nodeID, secret, 120*time.Millisecond)

	results := fireBurst(h.srv, nodeID, []string{ids[0], ids[0], ids[0], ids[0]})
	t.Logf("duplicate results: %s", describe(results))
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("request %d failed: %v", i, r.err)
		}
		if r.sessionID != results[0].sessionID {
			t.Fatalf("request %d got a different session (%s != %s); the terminal reopened its DAC",
				i, r.sessionID, results[0].sessionID)
		}
	}
	// The terminal's reader goroutine lags the server's writes by a frame, so
	// settle before counting what it saw.
	deadline := time.Now().Add(5 * time.Second)
	setups, plays, _, _ := term.counts()
	for plays == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		setups, plays, _, _ = term.counts()
	}
	time.Sleep(300 * time.Millisecond)
	setups, plays, _, _ = term.counts()
	if setups != 1 {
		t.Fatalf("terminal got %d SETUP frames for one repeated request, want 1", setups)
	}
	if plays != 1 {
		t.Fatalf("terminal got %d PLAY frames, want 1", plays)
	}
}

// TestAdvanceSingleFlight checks the guard that keeps several end-of-stream
// notifications from each queueing an auto-advance for the same device.
func TestAdvanceSingleFlight(t *testing.T) {
	h := setup(t)
	if !h.srv.beginAdvance("dev-a") {
		t.Fatal("first claim of dev-a refused")
	}
	if h.srv.beginAdvance("dev-a") {
		t.Fatal("dev-a claimed twice; concurrent EOFs would both start the next track")
	}
	if !h.srv.beginAdvance("dev-b") {
		t.Fatal("a second device must advance independently")
	}
	h.srv.endAdvance("dev-a")
	if !h.srv.beginAdvance("dev-a") {
		t.Fatal("dev-a still claimed after endAdvance")
	}
	h.srv.endAdvance("dev-a")
	h.srv.endAdvance("dev-b")
}
