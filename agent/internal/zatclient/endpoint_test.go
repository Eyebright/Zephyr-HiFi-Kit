package zatclient

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"hifihub/zat"
)

// waitConnected polls until the sink reports an established session or the deadline
// passes, so tests do not sleep a fixed amount before touching live state.
func waitConnected(t *testing.T, c *Client, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if c.Snapshot().Connected {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("session never reached Connected")
}

// A run of connection-level failures past the threshold trips the stuck handler once;
// any successful dial (or a non-dial failure) resets the run so a flaky-but-reachable
// address never accumulates toward a restart.
func TestRecordDialOutcomeStuckThreshold(t *testing.T) {
	c := newTestClient("127.0.0.1:0", &testPlayer{})
	var fired int
	c.SetStuckHandler(func() { fired++ })
	dialErr := fmt.Errorf("dial x: %w: %v", errDialFailed, errors.New("connection refused"))

	for i := 0; i < dialStuckThreshold-1; i++ {
		fire, hook := c.recordDialOutcome(dialErr)
		if fire {
			t.Fatalf("stuck fired early at attempt %d", i+1)
		}
		if hook == nil {
			t.Fatal("handler not returned")
		}
	}
	fire, hook := c.recordDialOutcome(dialErr)
	if !fire || hook == nil {
		t.Fatal("stuck did not fire at the threshold")
	}
	hook()
	if fired != 1 {
		t.Fatalf("stuck handler fired %d times, want 1", fired)
	}
	// A healthy link resets the count, so the next single failure does not fire.
	if fire, _ := c.recordDialOutcome(nil); fire {
		t.Fatal("counter not reset by a successful dial")
	}
	if fire, _ := c.recordDialOutcome(dialErr); fire {
		t.Fatal("counter did not reset after success")
	}
}

// Reconnect must tear down the session that is on the wire so the loop redials.
func TestReconnectDropsLiveSession(t *testing.T) {
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), &testPlayer{})
	done := runClient(c)
	src.accept()
	if fr := src.read(); fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 100})
	waitConnected(t, c, 3*time.Second)

	c.Reconnect()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Reconnect did not tear down the live session")
	}
	if c.Snapshot().Connected {
		t.Fatal("snapshot still reports Connected after Reconnect")
	}
}

// Reconnect with no session on the wire is a harmless no-op.
func TestReconnectWithoutSession(t *testing.T) {
	c := newTestClient("127.0.0.1:0", &testPlayer{})
	c.Reconnect() // must not panic or block
}

// Switching the endpoint then reconnecting makes the loop dial the NEW address; this is
// the whole point of T11 — a moved server is adopted without restarting the agent.
func TestReconnectRedialsNewEndpoint(t *testing.T) {
	src1 := newFakeSource(t)
	defer src1.close()
	src2 := newFakeSource(t)
	defer src2.close()

	c := newTestClient(src1.addr(), &testPlayer{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	src1.accept()
	src1.read() // HELLO to old address
	src1.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 100})
	waitConnected(t, c, 3*time.Second)

	// Serve the new address: accept blocks until the client actually dials src2.
	gotHello := make(chan struct{})
	go func() {
		src2.accept()
		if fr := src2.read(); fr.Type == zat.TypeHello {
			src2.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 100})
			close(gotHello)
		}
	}()

	c.SetEndpoint(src2.addr(), "off", "", nil)
	c.Reconnect()

	select {
	case <-gotHello:
	case <-time.After(6 * time.Second):
		t.Fatal("client never dialed the new endpoint after Reconnect")
	}
	if addr, _, _ := c.Endpoint(); addr != src2.addr() {
		t.Fatalf("endpoint addr = %s, want %s", addr, src2.addr())
	}
}

// SetEndpoint replaces the address atomically; Endpoint reflects it for the next dial.
func TestSetEndpointSwitchesAddress(t *testing.T) {
	c := newTestClient("127.0.0.1:7800", &testPlayer{})
	c.SetEndpoint("10.0.0.9:7801", "require", "sha256/abc", nil)
	addr, policy, pin := c.Endpoint()
	if addr != "10.0.0.9:7801" || policy != zat.TLSRequire || pin == "" {
		t.Fatalf("endpoint not switched: addr=%s policy=%s pin=%q", addr, policy, pin)
	}
}
