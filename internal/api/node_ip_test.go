package api

import (
	"context"
	"net/http"
	"testing"

	"hifihub/server/internal/discovery"
	"hifihub/zat/enrollment"
)

// heartbeatFromAddr posts a heartbeat as if it arrived on the given TCP peer address,
// which is the only thing the server may trust as the terminal's location.
func heartbeatFromAddr(t *testing.T, a *API, nodeID, remote string) int {
	t.Helper()
	raw, ok := apiTestNodeSecrets.Load(nodeID)
	if !ok {
		t.Fatal("missing test node credential")
	}
	route := nodeAuthRoute{"heartbeat", "POST", "/nodes/" + nodeID + "/heartbeat", `{"agent_version":"0.89"}`}
	w := nodeAuthCall(a, route, []string{raw.(string)}, func(r *http.Request) { r.RemoteAddr = remote })
	if w.Code != 200 {
		t.Fatalf("heartbeat from %s: %d %s", remote, w.Code, w.Body)
	}
	return w.Code
}

func listedIP(t *testing.T, base, nodeID string) string {
	t.Helper()
	for _, n := range listNodes(t, base) {
		if n["node_id"] == nodeID {
			ip, _ := n["ip"].(string)
			return ip
		}
	}
	t.Fatalf("node %s missing from the audio-device list", nodeID)
	return ""
}

// The settings audio-device list must show where the terminal actually is, so the
// address of the connection it just made wins over the one captured at registration.
func TestNodeIPFollowsTheHeartbeatPeer(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "dhcp-pi")
	heartbeatFromAddr(t, a, nodeID, "192.0.2.77:40000")
	if got, err := a.nodes.Get(nodeID); err != nil || got.IP != "192.0.2.77" {
		t.Fatalf("stored address after move = %+v %v", got, err)
	}
	if ip := listedIP(t, base, nodeID); ip != "192.0.2.77" {
		t.Fatalf("listed address = %q, want the peer address", ip)
	}

	// A loopback heartbeat is the server hearing itself and must not erase a reachable
	// address; the same credential still authenticates, so the device was not reissued.
	heartbeatFromAddr(t, a, nodeID, "127.0.0.1:51000")
	if ip := listedIP(t, base, nodeID); ip != "192.0.2.77" {
		t.Fatalf("loopback overwrote the address: %q", ip)
	}

	// A second lease change keeps the same node rather than adding a device.
	heartbeatFromAddr(t, a, nodeID, "192.0.2.88:52000")
	if ip := listedIP(t, base, nodeID); ip != "192.0.2.88" {
		t.Fatalf("address after second move = %q", ip)
	}
	if nodes := listNodes(t, base); len(nodes) != 1 || nodes[0]["node_id"] != nodeID {
		t.Fatalf("move changed the device list: %v", nodes)
	}
}

// Traffic that is not a heartbeat must leave the recorded address alone.
func TestNodeSnapshotKeepsRegisteredIP(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "quiet-pi")
	before, err := a.nodes.Get(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if s, b := doNodeJSON(t, nodeID, "POST", base+"/nodes/"+nodeID+"/snapshot",
		map[string]any{"arch": "arm64", "distro": "debian13"}); s != 200 {
		t.Fatalf("snapshot: %d %s", s, b)
	}
	if got, err := a.nodes.Get(nodeID); err != nil || got.IP != before.IP || got.NodeID != nodeID {
		t.Fatalf("snapshot repointed the node: %+v %v", got, err)
	}
	if ip := listedIP(t, base, nodeID); ip != before.IP {
		t.Fatalf("listed address changed without a heartbeat: %q vs %q", ip, before.IP)
	}
}

// A claimed terminal is stored with the address it announced itself from; only its own
// first heartbeat proves reachability and repoints the record.
func TestClaimedNodeIPFollowsFirstHeartbeat(t *testing.T) {
	base, a, svc, _ := setupDiscoveryAPI(t)
	m, discoveredIP := discoverableAgent()
	pendingID := advertise(t, svc, m, discoveredIP)
	peer := &fakeAgent{probe: enrollment.Probe{Metadata: m, Alias: "客厅"}, ip: "192.168.1.5"}
	a.connectAgent = func(context.Context, discovery.Pending) (agentPeer, error) { return peer, nil }
	s, b := doJSON(t, "POST", base+"/discovery/agents/"+pendingID+"/claim", map[string]any{})
	if s != 201 {
		t.Fatalf("claim: %d %s", s, b)
	}
	nodeID := mustJSON(t, b)["node_id"].(string)
	if got, err := a.nodes.Get(nodeID); err != nil || got.IP != discoveredIP {
		t.Fatalf("claimed address = %+v %v", got, err)
	}
	apiTestNodeSecrets.Store(nodeID, peer.got.Secret)
	t.Cleanup(func() { apiTestNodeSecrets.Delete(nodeID) })

	heartbeatFromAddr(t, a, nodeID, "192.0.2.91:44000")
	got, err := a.nodes.Get(nodeID)
	if err != nil || got.IP != "192.0.2.91" || got.NodeID != nodeID {
		t.Fatalf("node after first heartbeat = %+v %v", got, err)
	}
	if ip := listedIP(t, base, nodeID); ip != "192.0.2.91" {
		t.Fatalf("listed claimed address = %q", ip)
	}
}
