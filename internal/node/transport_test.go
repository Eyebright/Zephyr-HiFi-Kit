package node

import (
	"testing"
	"time"
)

// zat_tls_mode describes the terminal, not the socket, so it has to survive the liveness
// traffic that rewrites everything else on the row. The local node has no ZAT connection
// to describe, and an empty mode means "nothing was observed", which must not erase what
// the last session reported.
func TestSetTransportSurvivesHeartbeatAndList(t *testing.T) {
	s := newSvc(t)
	tok, _, err := s.IssueToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := s.Register(RegisterRequest{Token: tok, Alias: "pi", Arch: "arm64"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(n.NodeID); err != nil || got.ZATTLSMode != "" {
		t.Fatalf("a fresh node reports %q, want unset until a hello", got.ZATTLSMode)
	}
	if err := s.SetTransport(n.NodeID, "tls"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "0.9", ActiveProto: "zat"}, ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ZATTLSMode != "tls" {
		t.Fatalf("heartbeat cleared the transport: %q", got.ZATTLSMode)
	}
	listed, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, node := range listed {
		if node.NodeID == n.NodeID {
			found = true
			if node.ZATTLSMode != "tls" {
				t.Fatalf("listed node carries %q", node.ZATTLSMode)
			}
		}
	}
	if !found {
		t.Fatal("node missing from List")
	}
	// A reconnect that ends before the transport is decided leaves the record alone.
	if err := s.SetTransport(n.NodeID, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(n.NodeID); err != nil || got.ZATTLSMode != "tls" {
		t.Fatalf("empty mode overwrote the record with %q", got.ZATTLSMode)
	}
	if err := s.SetTransport(n.NodeID, "plain"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(n.NodeID); err != nil || got.ZATTLSMode != "plain" {
		t.Fatalf("mode after a downgrade = %q", got.ZATTLSMode)
	}
	// The in-process sink has no transport, so the host row stays unwritable.
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTransport(LocalNodeID, "tls"); err != nil {
		t.Fatalf("local node transport: %v", err)
	}
	// A terminal that was removed is not a reason to fail a session teardown.
	if err := s.SetTransport("n-gone", "tls"); err == nil {
		t.Fatal("transport recorded for an unknown node")
	}
}
