package zatclient

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/zat"
)

// gatedPlayer blocks every Write until its gate opens, and announces the first
// attempt, so a test can freeze the render loop mid-sample exactly like a DAC
// whose clock is backed up.
type gatedPlayer struct {
	*testPlayer
	gate    chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (g *gatedPlayer) Write(pcm []byte) error {
	g.once.Do(func() { close(g.entered) })
	<-g.gate
	return g.testPlayer.Write(pcm)
}

func newGatedPlayer() *gatedPlayer {
	return &gatedPlayer{testPlayer: &testPlayer{}, gate: make(chan struct{}), entered: make(chan struct{})}
}

// --- helpers used by the hold tests ---

// driveToPlaying runs one fake-source connection to the point where the agent is
// rendering: after this returns, the first PCM write is parked in the gate and
// count audio chunks sit in the software queue.
func driveToPlaying(t *testing.T, f *fakeSource, g *gatedPlayer, chunks int) {
	t.Helper()
	f.accept()
	fr := f.read()
	if fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	f.send(zat.TypeSetup, zat.Setup{SessionID: "s-hold", TrackID: "trk-1", Format: zat.S16LE, Rate: 44100, Channels: 2, TotalSamples: 441000})
	for {
		fr = f.read()
		if fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-hold"})
	pcm := rampPCM(882, 2, 2)
	for i := 0; i < chunks; i++ {
		f.sendAudio(uint64(i*882), pcm)
	}
	select {
	case <-g.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("player never received the first write")
	}
}

// cutLive closes the source side of the connection, like a network going dark.
func cutLive(f *fakeSource) {
	_ = f.conn.Close()
}

func waitConnDone(t *testing.T, done chan error) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("connectAndServe did not return after the outage")
	}
}

// TestDisconnectHoldsPipelineUntilReconnect is the T12 agent-side contract: when
// the source link drops mid-playback the session parks (device stays open, no
// further writes), and the next authenticated connection releases the parked
// session so the reconnecting source can re-command the terminal.
func TestDisconnectHoldsPipelineUntilReconnect(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	g := newGatedPlayer()
	c := New(f.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "default"}} })
	c.WithPlayerFactory(func() player.Player { return g })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	driveToPlaying(t, f, g, 8)

	cutLive(f)
	waitConnDone(t, done)

	// Unfreeze the render loop: with the hold active it must stop consuming the
	// queued chunks instead of draining them into a stale device session.
	close(g.gate)
	time.Sleep(400 * time.Millisecond)
	written, _, _, _ := g.snapshot()
	opens, drains, drops, closes := g.counts()
	if written == nil || len(written) != 882*2*2 || drops != 0 || closes != 0 || drains != 0 {
		t.Fatalf("disconnect dropped or closed the live pipeline: bytes=%d drops=%d closes=%d drains=%d", len(written), drops, closes, drains)
	}
	if opens != 1 {
		t.Fatalf("unexpected player opens during hold: %d", opens)
	}

	// Reconnect: authenticating the new session must retire the parked one.
	done2 := make(chan error, 1)
	go func() { done2 <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	f.accept()
	fr := f.read()
	if fr.Type != zat.TypeHello {
		t.Fatalf("reconnect: expected HELLO, got %s", fr.Type)
	}
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, _, _, closes := g.counts(); closes > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("reconnect did not release the parked session")
		}
		time.Sleep(50 * time.Millisecond)
	}
	cutLive(f)
	<-done2
}

// TestDisconnectHoldExpiresWithoutReconnect pins the window itself: an outage
// that outlives disconnectHoldWindow hands the DAC back even with no reconnect.
func TestDisconnectHoldExpiresWithoutReconnect(t *testing.T) {
	restore := disconnectHoldWindow
	disconnectHoldWindow = 150 * time.Millisecond
	defer func() { disconnectHoldWindow = restore }()

	f := newFakeSource(t)
	defer f.close()
	g := newGatedPlayer()
	c := New(f.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "default"}} })
	c.WithPlayerFactory(func() player.Player { return g })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	driveToPlaying(t, f, g, 8)
	cutLive(f)
	waitConnDone(t, done)
	close(g.gate)

	deadline := time.Now().Add(3 * time.Second)
	for {
		_, _, _, closes := g.counts()
		if closes > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the expired hold never released the device")
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.mu.Lock()
	held := c.held
	c.mu.Unlock()
	if held != nil {
		t.Fatal("released session stayed parked on the client")
	}
}

// TestStopReleasesHeldSessionWithoutWaitingForTheWindow pins the T13 STOP
// refinement: a source that abandons the resume (or just stops the terminal)
// files an ordinary STOP, and the parked outage session must hand the device
// back on that frame — not at disconnectHoldWindow expiry. The second
// connection is driven straight through readLoop (no HELLO_ACK path), which is
// what isolates the STOP hook from the reconnect release.
func TestStopReleasesHeldSessionWithoutWaitingForTheWindow(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	g := newGatedPlayer()
	c := New(f.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "default"}} })
	c.WithPlayerFactory(func() player.Player { return g })
	// Keep the expiry timer out of the picture: the window is a real 30s here,
	// so only the STOP frame can release the hold within the test deadline.

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	driveToPlaying(t, f, g, 8)
	cutLive(f)
	waitConnDone(t, done)
	close(g.gate)
	opens, _, _, closes := g.counts()
	if opens != 1 || closes != 0 {
		t.Fatalf("parked hold state before the stop: opens=%d closes=%d", opens, closes)
	}

	conn, err := net.Dial("tcp", f.addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	f.accept()
	s2 := newSession(c, conn, "n-1")
	s2.start()
	go s2.readLoop(ctx, 0)
	f.send(zat.TypeStop, zat.Stop{SessionID: "s-live"})

	deadline := time.Now().Add(3 * time.Second)
	for {
		c.mu.Lock()
		held := c.held
		c.mu.Unlock()
		if held == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the STOP did not release the parked session early")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, _, _, closes := g.counts(); closes != 1 {
		t.Fatalf("released hold closed the device %d times, want 1", closes)
	}
}

// TestNoHoldWhenNotPlaying: an idle connection drop must keep the old behaviour
// (nothing to preserve), so the client does not leak a held session.
func TestNoHoldWhenNotPlaying(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	fp := &testPlayer{}
	c := New(f.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" }, nil)
	c.WithPlayerFactory(func() player.Player { return fp })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(ctx, "n-1", "secret-1") }()
	f.accept()
	f.read() // HELLO
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1"})
	cutLive(f)
	waitConnDone(t, done)
	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	held := c.held
	c.mu.Unlock()
	if held != nil {
		t.Fatal("an idle drop was held despite nothing playing")
	}
}
