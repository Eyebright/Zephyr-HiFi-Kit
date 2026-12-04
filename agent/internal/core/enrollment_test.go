package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/agent/internal/config"
	"hifihub/agent/internal/enrollment"
	"hifihub/agent/internal/serveraddr"
	"hifihub/agent/internal/serverclient"
	wire "hifihub/zat/enrollment"

	"hifihub/zat"
)

func enrollmentClaim(serverURL, zatAddr string) wire.Claim {
	return wire.Claim{
		Metadata: wire.Metadata{Protocol: wire.Protocol, MachineID: "1f2e3d4c5f607182", Arch: "arm64",
			Version: "0.89", Fingerprint: zat.SPKIPin([]byte("enrollment key")), Port: 44321},
		NodeID: "n-enrolled", Secret: strings.Repeat("k", 32),
		ServerURL: serverURL, ZATAddr: zatAddr, ZATTLS: zat.TLSRequire, ZATSPKI: zat.SPKIPin([]byte("server key")),
	}
}

// endpointServer records which address a terminal actually talks to, so endpoint
// adoption is proven by traffic rather than by a field that might be dead.
type endpointServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func newEndpointServer() *endpointServer {
	s := &endpointServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.URL.Path)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	return s
}

func (s *endpointServer) hits() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func testCore(t *testing.T, cfg config.Config) *Core {
	t.Helper()
	if cfg.DataDir == "" {
		cfg.DataDir = t.TempDir()
	}
	cfg.AgentVersion = "0.89"
	if cfg.Alias == "" {
		cfg.Alias = "书房"
	}
	c, err := newCore(cfg, "1f2e3d4c5f607182")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAcceptEnrollmentRegistersAndAdoptsTheEndpoint(t *testing.T) {
	old, next := newEndpointServer(), newEndpointServer()
	defer old.Close()
	defer next.Close()
	c := testCore(t, config.Config{ServerURL: old.URL, ZATAddr: "192.168.1.5:7800",
		MDNS: true, Discovery: true, ZATTLS: zat.TLSAuto})
	claim := enrollmentClaim(next.URL, "192.168.1.30:7800")
	if err := c.acceptEnrollment(claim); err != nil {
		t.Fatal(err)
	}
	s := c.st.Snapshot()
	if !s.Registered || s.NodeID != claim.NodeID || s.Secret != claim.Secret ||
		s.Alias != "书房" || s.Arch != c.arch {
		t.Fatalf("registration state = %+v", s)
	}
	// Every client has to follow the server the claim named, and nothing may report
	// liveness yet: enrollment is not a heartbeat.
	if c.ServerURL() != claim.ServerURL || c.cfg.ServerURL != claim.ServerURL {
		t.Fatalf("management address = %q want %q", c.ServerURL(), claim.ServerURL)
	}
	if got := c.cmdExec.ServerURL(); got != claim.ServerURL {
		t.Fatalf("command polling address = %q", got)
	}
	if addr, policy, pin := c.zat.Endpoint(); addr != claim.ZATAddr || policy != zat.TLSRequire || pin != claim.ZATSPKI {
		t.Fatalf("zat endpoint = %q %q %q", addr, policy, pin)
	}
	if old.hits() != 0 {
		t.Fatalf("the abandoned server was contacted %d times", old.hits())
	}
	if _, err := c.client.Heartbeat(context.Background(), claim.NodeID, serverclient.Heartbeat{}); err != nil {
		t.Fatal(err)
	}
	if next.hits() != 1 {
		t.Fatalf("management traffic reached the adopted server %d times", next.hits())
	}
	st, ok := serveraddr.Load(c.cfg.DataDir)
	if !ok || st.ServerURL != claim.ServerURL || st.ZATAddr != claim.ZATAddr ||
		st.ZATTLS != zat.TLSRequire || st.ZATSPKI != claim.ZATSPKI {
		t.Fatalf("persisted endpoint = %+v (%v)", st, ok)
	}

	// A lost acknowledgement may be retried with the very same claim, and only that.
	if err := c.acceptEnrollment(claim); err != nil {
		t.Fatalf("identical retry refused: %v", err)
	}
	if err := c.acceptEnrollment(enrollmentClaim(next.URL, "192.168.1.31:7800")); !errors.Is(err, enrollment.ErrRegistered) {
		t.Fatalf("a second identity took over: %v", err)
	}
	if c.cfg.ZATAddr != claim.ZATAddr || c.st.Snapshot().NodeID != claim.NodeID {
		t.Fatal("a refused claim changed the enrolled identity")
	}
}

// A restart must come back enrolled against the claimed server, with no
// re-registration and no re-pinning.
func TestAcceptEnrollmentSurvivesRestart(t *testing.T) {
	next := newEndpointServer()
	defer next.Close()
	dir := t.TempDir()
	c := testCore(t, config.Config{DataDir: dir, ServerURL: "http://127.0.0.1:1"})
	claim := enrollmentClaim(next.URL, "192.168.1.30:7800")
	if err := c.acceptEnrollment(claim); err != nil {
		t.Fatal(err)
	}
	restored, err := newCore(config.Config{DataDir: dir, AgentVersion: "0.89", MDNS: true,
		Discovery: true, Alias: "书房"}, "1f2e3d4c5f607182")
	if err != nil {
		t.Fatal(err)
	}
	s := restored.st.Snapshot()
	if !s.Registered || s.NodeID != claim.NodeID || s.Secret != claim.Secret {
		t.Fatalf("registration did not survive the restart: %+v", s)
	}
	// config.Load rebuilds the live address from this file, so an enrollment that
	// vanished from it would strand the terminal on the address it came from.
	if st, ok := serveraddr.Load(dir); !ok || st.ServerURL != next.URL || st.ZATAddr != claim.ZATAddr ||
		st.ZATTLS != zat.TLSRequire || st.ZATSPKI != claim.ZATSPKI {
		t.Fatalf("persisted endpoint for the restart = %+v (%v)", st, ok)
	}
	done := make(chan struct{})
	go func() { defer close(done); restored.RunEnrollment(context.Background()) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a registered terminal reopened the claim endpoint")
	}
}

func TestAcceptEnrollmentKeepsAnEarnedPin(t *testing.T) {
	c := testCore(t, config.Config{ServerURL: "http://192.168.1.30:8080",
		ZATAddr: "192.168.1.30:7800", ZATTLS: zat.TLSRequire, ZATSPKI: zat.SPKIPin([]byte("earned key")),
		MDNS: true, Discovery: true})
	earned := c.cfg.ZATSPKI
	claim := enrollmentClaim("http://192.168.1.30:8080", "192.168.1.30:7800")
	claim.ZATSPKI = zat.SPKIPin([]byte("replacement key"))
	if err := c.acceptEnrollment(claim); err == nil {
		t.Fatal("a replacement key overwrote the pin this address earned")
	}
	if c.st.Snapshot().Registered {
		t.Fatal("a conflicting claim registered the terminal")
	}
	if c.cfg.ZATSPKI != earned {
		t.Fatalf("pin = %q want the earned %q", c.cfg.ZATSPKI, earned)
	}
	if c.acceptedClaim != nil {
		t.Fatal("a rejected claim became the retry identity")
	}
	if _, err := os.Stat(filepath.Join(c.cfg.DataDir, "state.json")); !os.IsNotExist(err) {
		t.Fatalf("state written for a rejected claim: %v", err)
	}
}

// Registration is published only once it is safely on disk; if that write fails the
// endpoint has to go back to exactly what it was.
func TestAcceptEnrollmentRollsBackWhenStateCannotBeWritten(t *testing.T) {
	next := newEndpointServer()
	defer next.Close()
	c := testCore(t, config.Config{ServerURL: "http://192.168.1.5:8080",
		ZATAddr: "192.168.1.5:7800", ZATTLS: zat.TLSAuto, MDNS: true, Discovery: true})
	prev := serveraddr.State{ServerURL: "http://192.168.1.5:8080", ZATAddr: "192.168.1.5:7800", ZATTLS: zat.TLSAuto}
	if err := serveraddr.Save(c.cfg.DataDir, prev); err != nil {
		t.Fatal(err)
	}
	// A directory in the state file's place makes the identity write fail.
	if err := os.Mkdir(filepath.Join(c.cfg.DataDir, "state.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.acceptEnrollment(enrollmentClaim(next.URL, "192.168.1.30:7800")); err == nil {
		t.Fatal("a claim was accepted without persisting the identity")
	}
	if c.st.Snapshot().Registered {
		t.Fatal("state was published although the write failed")
	}
	if c.ServerURL() != prev.ServerURL || c.cfg.ZATAddr != prev.ZATAddr ||
		c.cfg.ZATTLS != prev.ZATTLS || c.cfg.ZATSPKI != prev.ZATSPKI {
		t.Fatalf("endpoints stayed adopted: %+v", c.cfg)
	}
	if got, ok := serveraddr.Load(c.cfg.DataDir); !ok || got != prev {
		t.Fatalf("endpoint file = %+v (%v), want the previous one", got, ok)
	}
	if addr, _, pin := c.zat.Endpoint(); addr != prev.ZATAddr || pin != prev.ZATSPKI {
		t.Fatalf("zat client kept the failed endpoint: %q %q", addr, pin)
	}
	if got := c.cmdExec.ServerURL(); got != prev.ServerURL {
		t.Fatalf("command polling kept the failed endpoint: %q", got)
	}
	if c.acceptedClaim != nil {
		t.Fatal("a rolled-back claim became the retry identity")
	}
	if next.hits() != 0 {
		t.Fatal("a rolled-back enrollment still talked to the claimed server")
	}
}

// Turning either discovery switch off keeps the unregistered claim API closed: the
// console and the legacy recovery path stay the only ways in.
func TestRunEnrollmentGatesOnBothDiscoverySwitches(t *testing.T) {
	for _, tc := range []struct {
		name            string
		mdns, discovery bool
	}{
		{"mdns off", false, true},
		{"discovery off", true, false},
		{"both off", false, false},
	} {
		c := testCore(t, config.Config{ServerURL: "http://127.0.0.1:1", ListenAddr: "127.0.0.1:0",
			MDNS: tc.mdns, Discovery: tc.discovery})
		done := make(chan struct{})
		go func() { defer close(done); c.RunEnrollment(context.Background()) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: an enrollment listener was opened", tc.name)
		}
	}
}
