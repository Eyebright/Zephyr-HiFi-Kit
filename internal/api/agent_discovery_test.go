package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"hifihub/server/internal/discovery"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/node"
	"hifihub/zat"
	"hifihub/zat/enrollment"
	"hifihub/zat/mdns"
)

// fakeAgent stands in for the terminal-side listener: the claim path is exercised
// without opening a second enrollment port on a lab address. The real pinned-TLS
// handshake is covered in internal/discovery.
type fakeAgent struct {
	probe enrollment.Probe
	ip    string
	err   error
	claim error
	got   enrollment.Claim
	calls int
}

func (f *fakeAgent) Probe() enrollment.Probe { return f.probe }
func (f *fakeAgent) LocalIP() string         { return f.ip }
func (f *fakeAgent) Close()                  {}

func (f *fakeAgent) Claim(_ context.Context, c enrollment.Claim) error {
	f.calls++
	f.got = c
	return f.claim
}

func setupDiscoveryAPI(t *testing.T) (string, *API, *discovery.Service, string) {
	t.Helper()
	base, _, dir, a := setupFullAPI(t, "dev")
	svc, err := discovery.New(filepath.Join(dir, "discovery-ignored.json"))
	if err != nil {
		t.Fatal(err)
	}
	a.discovery = svc
	a.cfg.ListenAddr = "127.0.0.1:18080"
	a.cfg.ZATAddr = "127.0.0.1:7800"
	return base, a, svc, dir
}

func discoverableAgent() (enrollment.Metadata, string) {
	m := enrollment.Metadata{Protocol: enrollment.Protocol, MachineID: "1f2e3d4c5f607182",
		Arch: "arm64", Version: "0.89", Fingerprint: zat.SPKIPin([]byte("enrollment-key")), Port: 44321}
	return m, "192.168.1.50"
}

func advertise(t *testing.T, svc *discovery.Service, m enrollment.Metadata, ip string) string {
	t.Helper()
	if !svc.Observe(mdns.Entry{Addr: net.ParseIP(ip), ZATPort: m.Port, Text: m.TXT()}) {
		t.Fatal("advertisement was not admitted")
	}
	return svc.List()[0].ID
}

func pendingList(t *testing.T, base string) []map[string]any {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/discovery/agents", nil)
	if s != 200 {
		t.Fatalf("list: %d %s", s, b)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("list body: %v (%s)", err, b)
	}
	return out
}

func TestDiscoveryRoutesRequireAdmin(t *testing.T) {
	_, a, _, _ := setupDiscoveryAPI(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/discovery/agents", ""},
		{"POST", "/discovery/agents/whatever/claim", "{}"},
		{"POST", "/discovery/agents/whatever/ignore", "{}"},
	} {
		if s := remoteGateCall(t, a, c.method, c.path, c.body); s != 401 {
			t.Fatalf("%s %s expected 401, got %d", c.method, c.path, s)
		}
	}
}

// The console card needs the whole identity to display, and must never receive a
// credential.
func TestPendingAgentsListsAdvertisedTerminals(t *testing.T) {
	base, _, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	advertise(t, svc, m, ip)
	items := pendingList(t, base)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	got := items[0]
	for key, want := range map[string]any{"machine_id": m.MachineID, "arch": m.Arch, "version": m.Version,
		"fingerprint": m.Fingerprint, "ip": ip, "port": float64(m.Port), "protocol": m.Protocol} {
		if got[key] != want {
			t.Fatalf("%s = %v want %v", key, got[key], want)
		}
	}
	if _, has := got["id"]; !has {
		t.Fatal("no claim handle returned")
	}
	if body, err := json.Marshal(got); err != nil || bytes.Contains(body, []byte("secret")) {
		t.Fatalf("listing leaked credentials: %s %v", body, err)
	}
	if len(listNodes(t, base)) != 0 {
		t.Fatalf("listing advertised a node: %v", listNodes(t, base))
	}
}

func TestClaimAgentIssuesSecretForFirstHeartbeat(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	id := advertise(t, svc, m, ip)
	probe := enrollment.Probe{Metadata: m, Alias: "客厅"}
	peer := &fakeAgent{probe: probe, ip: "192.168.1.5"}
	a.connectAgent = func(context.Context, discovery.Pending) (agentPeer, error) { return peer, nil }

	s, b := doJSON(t, "POST", base+"/discovery/agents/"+id+"/claim", map[string]any{})
	if s != 201 {
		t.Fatalf("claim: %d %s", s, b)
	}
	issued := mustJSON(t, b)
	if issued["status"] != domain.NodeOffline || issued["alias"] != "客厅" || issued["arch"] != "arm64" ||
		issued["authorized"] != false || issued["ip"] != ip {
		t.Fatalf("claimed node = %v", issued)
	}
	if strings.Contains(string(b), `"secret"`) {
		t.Fatalf("claim response leaked a credential: %s", b)
	}
	nodeID, _ := issued["node_id"].(string)
	if nodeID == "" || peer.calls != 1 {
		t.Fatalf("nodeID=%q calls=%d", nodeID, peer.calls)
	}
	claim := peer.got
	if claim.NodeID != nodeID || len(claim.Secret) < 16 || claim.Metadata != m {
		t.Fatalf("delivered claim = %+v", claim)
	}
	if claim.ServerURL != "http://192.168.1.5:18080" || claim.ZATAddr != "192.168.1.5:7800" {
		t.Fatalf("delivered endpoints = %q %q", claim.ServerURL, claim.ZATAddr)
	}
	if len(svc.List()) != 0 {
		t.Fatal("a claimed terminal stayed in the prompt list")
	}

	// The secret the terminal was handed authenticates its first heartbeat, which is
	// the only thing that may mark it online.
	s, b = doJSON(t, "GET", base+"/nodes/"+nodeID, nil)
	if s != 200 || mustJSON(t, b)["status"] != domain.NodeOffline {
		t.Fatalf("node before heartbeat = %d %s", s, b)
	}
	apiTestNodeSecrets.Store(nodeID, claim.Secret)
	t.Cleanup(func() { apiTestNodeSecrets.Delete(nodeID) })
	if s, b := doNodeJSON(t, nodeID, "POST", base+"/nodes/"+nodeID+"/heartbeat", map[string]any{"agent_version": "0.89"}); s != 200 {
		t.Fatalf("heartbeat: %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/nodes/"+nodeID, nil)
	if s != 200 || mustJSON(t, b)["status"] != domain.NodeOnline {
		t.Fatalf("node after heartbeat = %d %s", s, b)
	}
	if !auditContains(t, a, "agent_claim", "ok", "claimed_waiting_heartbeat") {
		t.Fatal("successful claim was not audited")
	}
}

// A mismatch between the advertisement and what the terminal proves must stop the
// claim before anything is persisted.
func TestClaimAgentRejectsMismatchedProbe(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	id := advertise(t, svc, m, ip)
	changed := enrollment.Probe{Metadata: m, Alias: "客厅"}
	changed.Fingerprint = zat.SPKIPin([]byte("reissued key"))
	peer := &fakeAgent{probe: changed, ip: "192.168.1.5"}
	a.connectAgent = func(context.Context, discovery.Pending) (agentPeer, error) { return peer, nil }

	s, b := doJSON(t, "POST", base+"/discovery/agents/"+id+"/claim", map[string]any{})
	if s != 409 {
		t.Fatalf("mismatched claim: %d %s", s, b)
	}
	if peer.calls != 0 {
		t.Fatal("a secret was delivered despite the mismatch")
	}
	if nodes := listNodes(t, base); len(nodes) != 0 {
		t.Fatalf("mismatched claim persisted nodes: %v", nodes)
	}
	if !auditContains(t, a, "agent_claim", "denied", "probe_mismatch") {
		t.Fatal("mismatched claim was not audited")
	}
}

func TestClaimAgentUnreachableTerminalKeepsRetry(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	id := advertise(t, svc, m, ip)
	a.connectAgent = func(context.Context, discovery.Pending) (agentPeer, error) {
		return nil, errors.New("connection refused")
	}
	s, b := doJSON(t, "POST", base+"/discovery/agents/"+id+"/claim", map[string]any{})
	if s != 502 {
		t.Fatalf("unreachable terminal: %d %s", s, b)
	}
	if len(listNodes(t, base)) != 0 {
		t.Fatal("a node was created for a terminal we never reached")
	}
	if !auditContains(t, a, "agent_claim", "denied", "probe_failed") {
		t.Fatal("failed probe was not audited")
	}
}

// Losing the acknowledgement must not orphan a terminal that kept the secret, and
// a retry has to hand out the same identity.
func TestClaimAgentDeliveryFailureRetriesSameIdentity(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	id := advertise(t, svc, m, ip)
	probe := enrollment.Probe{Metadata: m, Alias: "客厅"}
	peer := &fakeAgent{probe: probe, ip: "192.168.1.5", claim: errors.New("terminal did not acknowledge enrollment")}
	a.connectAgent = func(context.Context, discovery.Pending) (agentPeer, error) { return peer, nil }

	s, b := doJSON(t, "POST", base+"/discovery/agents/"+id+"/claim", map[string]any{})
	if s != 502 {
		t.Fatalf("delivery failure: %d %s", s, b)
	}
	if len(svc.List()) != 1 {
		t.Fatal("the prompt vanished while delivery was unconfirmed")
	}
	nodes := listNodes(t, base)
	if len(nodes) != 1 || nodes[0]["status"] != domain.NodeOffline {
		t.Fatalf("nodes after unconfirmed delivery = %v", nodes)
	}
	if !auditContains(t, a, "agent_claim", "err", "delivery_unconfirmed") {
		t.Fatal("unconfirmed delivery was not audited")
	}

	first := peer.got.Secret
	peer.claim = nil
	s, b = doJSON(t, "POST", base+"/discovery/agents/"+id+"/claim", map[string]any{})
	if s != 201 {
		t.Fatalf("retry: %d %s", s, b)
	}
	if retry := mustJSON(t, b); retry["node_id"] != nodes[0]["node_id"] {
		t.Fatalf("retry issued a new node: %v vs %v", retry, nodes[0])
	}
	if peer.calls != 2 || peer.got.Secret != first {
		t.Fatalf("retry reissued the credential: calls = %d", peer.calls)
	}
	if len(svc.List()) != 0 {
		t.Fatal("the retried claim left a prompt behind")
	}
}

func TestIgnoreAgentSuppressesFor24Hours(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, ip := discoverableAgent()
	id := advertise(t, svc, m, ip)
	s, b := doJSON(t, "POST", base+"/discovery/agents/"+id+"/ignore", map[string]any{})
	if s != 200 || mustJSON(t, b)["ok"] != true {
		t.Fatalf("ignore: %d %s", s, b)
	}
	if len(svc.List()) != 0 || svc.Observe(mdns.Entry{Addr: net.ParseIP(ip), ZATPort: m.Port, Text: m.TXT()}) {
		t.Fatal("an ignored terminal came straight back")
	}
	if s := remoteGateCall(t, a, "POST", "/discovery/agents/"+id+"/ignore", "{}"); s != 401 {
		t.Fatalf("ignore gate: %d", s)
	}
	// A missing or expired handle is reported as gone, not as a server failure.
	if s, _ := doJSON(t, "POST", base+"/discovery/agents/"+id+"/ignore", map[string]any{}); s != 404 {
		t.Fatalf("repeat ignore: %d", s)
	}
	if s, _ := doJSON(t, "POST", base+"/discovery/agents/none/claim", map[string]any{}); s != 404 {
		t.Fatalf("unknown claim handle: %d", s)
	}
}

func TestPendingAgentsWithoutDiscoveryService(t *testing.T) {
	base, a, _, _ := setupDiscoveryAPI(t)
	a.discovery = nil
	s, b := doJSON(t, "GET", base+"/discovery/agents", nil)
	if s != 200 || strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("disabled discovery listing = %d %s", s, b)
	}
	a.discovery = nil
	if s, b := doJSON(t, "POST", base+"/discovery/agents/x/claim", map[string]any{}); s != 503 {
		t.Fatalf("claim with no services = %d %s", s, b)
	}
}

func listNodes(t *testing.T, base string) []map[string]any {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/nodes", nil)
	if s != 200 {
		t.Fatalf("nodes: %d %s", s, b)
	}
	var list []map[string]any
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatalf("nodes payload: %v (%s)", err, b)
	}
	entries := make([]map[string]any, 0, len(list))
	for _, n := range list {
		if n["node_id"] != node.LocalNodeID {
			entries = append(entries, n)
		}
	}
	return entries
}

func auditContains(t *testing.T, a *API, action, result, detail string) bool {
	t.Helper()
	entries, err := a.aud.List(200)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Action == action && e.Result == result && strings.Contains(e.Detail, detail) {
			return true
		}
	}
	return false
}
