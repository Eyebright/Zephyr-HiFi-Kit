package core

import (
	"context"
	"testing"

	"hifihub/agent/internal/config"
	"hifihub/agent/internal/serverclient"
	"hifihub/zat"
)

// A pushed address change must be adopted live — every address-aware client repointed
// and no service restart — because a restart would interrupt the audio in play.
func TestSetServerEndpointHotSwitchesWithoutRestart(t *testing.T) {
	old, next := newEndpointServer(), newEndpointServer()
	defer old.Close()
	defer next.Close()
	c := testCore(t, config.Config{ServerURL: old.URL, ZATAddr: "192.168.1.5:7800",
		ZATTLS: zat.TLSAuto})
	var restarts int
	c.restartFn = func() error { restarts++; return nil }

	changed, err := c.SetServerEndpoint(next.URL, "192.168.1.9:7801", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("address change must report changed")
	}
	if c.ServerURL() != next.URL {
		t.Fatalf("ServerURL = %s, want %s", c.ServerURL(), next.URL)
	}
	if addr, _, _ := c.zat.Endpoint(); addr != "192.168.1.9:7801" {
		t.Fatalf("zat endpoint = %s, want 192.168.1.9:7801", addr)
	}
	if got := c.cmdExec.ServerURL(); got != next.URL {
		t.Fatalf("cmdExec server URL = %s, want %s", got, next.URL)
	}
	// The management client must now talk to the new server, not the old one.
	if _, err := c.client.Heartbeat(context.Background(), "n-1", serverclient.Heartbeat{}); err != nil {
		t.Fatal(err)
	}
	if next.hits() == 0 {
		t.Fatal("heartbeat did not reach the new server after hot switch")
	}
	if old.hits() != 0 {
		t.Fatalf("old server still receives traffic after switch: %d hit(s)", old.hits())
	}
	if restarts != 0 {
		t.Fatalf("hot switch triggered %d restart(s), want 0", restarts)
	}
}

// When the moved address proves unreachable, the sink's stuck handler must fall back to
// a full restart so config on disk and any component without a live path recover.
func TestEndpointStuckFallsBackToRestart(t *testing.T) {
	c := testCore(t, config.Config{ServerURL: newEndpointServer().URL, ZATAddr: "192.168.1.5:7800"})
	var called int
	c.restartFn = func() error { called++; return nil }
	// restartAgent is the exact callback newCore wires to the sink's stuck handler.
	c.restartAgent()
	if called != 1 {
		t.Fatalf("restart fallback fired %d times, want 1", called)
	}
}

// A transport-only change for the address already in use stays live and must not restart.
func TestSetServerEndpointTransportOnlyNoRestart(t *testing.T) {
	old := newEndpointServer()
	defer old.Close()
	c := testCore(t, config.Config{ServerURL: old.URL, ZATAddr: "192.168.1.5:7800",
		ZATTLS: zat.TLSAuto})
	var restarts int
	c.restartFn = func() error { restarts++; return nil }
	changed, err := c.SetServerEndpoint(old.URL, "192.168.1.5:7800", zat.TLSRequire, "")
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("same address must not report changed")
	}
	if policy, _, _ := c.zat.Transport(); policy != zat.TLSRequire {
		t.Fatalf("transport not applied live: policy=%s", policy)
	}
	if restarts != 0 {
		t.Fatalf("transport-only change triggered %d restart(s)", restarts)
	}
}
