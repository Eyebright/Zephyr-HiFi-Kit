package node

import (
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/domain"
)

// registeredNode creates a node the way the console wizard does, with the address
// seen at registration.
func registeredNode(t *testing.T, s *Service, ip string) (domain.Node, string) {
	t.Helper()
	tok, _, err := s.IssueToken(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	n, secret, err := s.Register(RegisterRequest{Token: tok, Alias: "living-pi", Arch: "arm64", MachineID: "mid-" + ip}, ip)
	if err != nil {
		t.Fatal(err)
	}
	return n, secret
}

// The address shown for a terminal must follow its own traffic: a DHCP lease change
// repoints the record without minting a new device.
func TestHeartbeatRepointsMovedNode(t *testing.T) {
	s := newSvc(t)
	n, secret := registeredNode(t, s, "192.168.1.31")
	if _, err := s.db.Exec(`INSERT INTO node_queue(node_id,track_ids) VALUES(?,'["t-1"]')`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO playback_queue(device_key,track_ids) VALUES(?,?)`, n.NodeID+"::hw:0", `["t-1"]`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "0.89"}, "192.168.1.77"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(n.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if got.IP != "192.168.1.77" {
		t.Fatalf("ip after move = %q", got.IP)
	}
	// Same device: identity, secret and the queues bound to them survive the move.
	if got.NodeID != n.NodeID || got.Alias != n.Alias || got.RegisteredAt != n.RegisteredAt {
		t.Fatalf("node identity changed: %+v", got)
	}
	if ok, err := s.Authenticate(got.NodeID, secret); err != nil || !ok {
		t.Fatalf("secret no longer authenticates after move: %v %v", ok, err)
	}
	var nodeTracks, deviceTracks string
	if err := s.db.QueryRow(`SELECT track_ids FROM node_queue WHERE node_id=?`, got.NodeID).Scan(&nodeTracks); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT track_ids FROM playback_queue WHERE device_key=?`, got.NodeID+"::hw:0").Scan(&deviceTracks); err != nil {
		t.Fatal(err)
	}
	if nodeTracks != `["t-1"]` || deviceTracks != `["t-1"]` {
		t.Fatalf("queues changed on move: %q %q", nodeTracks, deviceTracks)
	}
	nodes, err := s.List()
	if err != nil || len(nodes) != 1 {
		t.Fatalf("move created a device: %d %v", len(nodes), err)
	}
}

// Loopback and unspecified addresses describe the server hearing itself, so they must
// leave a reachable address in place.
func TestHeartbeatKeepsAddressOnUnusablePeer(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.31")
	for _, peer := range []string{"127.0.0.1", "::1", "0.0.0.0", "::", "unknown", ""} {
		if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "0.89"}, peer); err != nil {
			t.Fatalf("peer %q: %v", peer, err)
		}
		if got, err := s.Get(n.NodeID); err != nil || got.IP != "192.168.1.31" {
			t.Fatalf("peer %q overwrote the address: %+v %v", peer, got, err)
		}
	}
	// A link-local or IPv6 lease is still a real address and is adopted.
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{}, "fd00::12"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(n.NodeID); got.IP != "fd00::12" {
		t.Fatalf("ipv6 lease ignored: %+v", got)
	}
}

// A terminal that only shares the server's machine has no other address to show, so
// loopback is recorded when nothing usable is stored, then replaced as soon as the
// node is seen from the network.
func TestHeartbeatRecordsLoopbackOnlyWhenAddressEmpty(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "")
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(n.NodeID)
	if got.IP != "127.0.0.1" {
		t.Fatalf("same-machine node kept an empty address: %+v", got)
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{}, "192.168.1.9"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Get(n.NodeID); got.IP != "192.168.1.9" {
		t.Fatalf("loopback kept over a reachable address: %+v", got)
	}
	// Nothing usable and nothing recorded stays empty instead of storing noise.
	if _, err := s.db.Exec(`UPDATE nodes SET ip='' WHERE node_id=?`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	for _, peer := range []string{"0.0.0.0", "::", "dhcp", ""} {
		if _, err := s.Heartbeat(n.NodeID, Heartbeat{}, peer); err != nil {
			t.Fatalf("peer %q: %v", peer, err)
		}
		if got, _ := s.Get(n.NodeID); got.IP != "" {
			t.Fatalf("peer %q recorded on an empty node: %+v", peer, got)
		}
	}
}

// Legacy rows keep the value captured at registration or enrollment until the terminal
// itself reports in.
func TestNodeWithoutHeartbeatKeepsStoredAddress(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.31")
	if err := s.Snapshot(n.NodeID, Snapshot{Arch: "arm64", Distro: "debian13"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPlaying(n.NodeID, true, "airplay", 0); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(n.NodeID)
	if got.IP != "192.168.1.31" {
		t.Fatalf("non-heartbeat write changed the record: %+v", got)
	}
}

func TestHostRowSurvivesHeartbeatAndSweep(t *testing.T) {
	s := newSvc(t)
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Heartbeat(LocalNodeID, Heartbeat{AgentVersion: "0.94", CPU: 1.5, MemMB: 42}, "127.0.0.1"); err != nil {
		t.Fatalf("host heartbeat: %v", err)
	}
	got, err := s.Get(LocalNodeID)
	if err != nil || got.Kind != domain.NodeKindLocal || !got.Local {
		t.Fatalf("host row after heartbeat: %+v (%v)", got, err)
	}
	if got.IP != "127.0.0.1" {
		t.Fatalf("host address = %q, want loopback", got.IP)
	}
	// A quiet console must not make the server's own machine look unreachable:
	// the row is only as alive as this process, and this process is asking.
	if _, err := s.db.Exec(`UPDATE nodes SET last_seen=0 WHERE node_id=?`, LocalNodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepOffline(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(LocalNodeID); err != nil || got.Status != domain.NodeOnline {
		t.Fatalf("host swept offline: %+v (%v)", got, err)
	}
	// The host is authorized without holding a licence seat.
	if n, err := s.AuthorizedCount(); err != nil || n != 0 {
		t.Fatalf("host holds a seat: %d (%v)", n, err)
	}
	// The fleet table leads with this machine, the way the console's map does.
	remote, _ := registeredNode(t, s, "192.168.1.50")
	listed, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].NodeID != LocalNodeID || listed[1].NodeID != remote.NodeID {
		t.Fatalf("fleet order = %+v", listed)
	}
}

func TestLoopbackAddress(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "127.5.5.5", "::1", " 127.0.0.1 "} {
		if got := loopbackAddress(ip); got != strings.TrimSpace(ip) {
			t.Fatalf("loopbackAddress(%q) = %q", ip, got)
		}
	}
	for _, ip := range []string{"", "0.0.0.0", "::", "192.168.1.9", "localhost", "fe80::1"} {
		if loopbackAddress(ip) != "" {
			t.Fatalf("loopbackAddress(%q) should be empty", ip)
		}
	}
}

func TestHeartbeatOnlyNotifiesStateChanges(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.31")
	hb := Heartbeat{AgentVersion: "1", BuildFlavor: "full"}
	peer := n.IP
	beat := func() error { _, err := s.Heartbeat(n.NodeID, hb, peer); return err }
	checkChange(t, s, true, beat)
	for i := 0; i < 3; i++ {
		if _, err := s.db.Exec(`UPDATE nodes SET last_seen=1 WHERE node_id=?`, n.NodeID); err != nil {
			t.Fatal(err)
		}
		hb.CPU, hb.MemMB, hb.TempC = float64(i+1), float64(i+2), float64(i+3)
		checkChange(t, s, false, beat)
		got, err := s.Get(n.NodeID)
		if err != nil || got.LastSeen <= 1 || got.CPU != hb.CPU || got.MemMB != hb.MemMB || got.TempC != hb.TempC {
			t.Fatalf("quiet heartbeat did not persist telemetry: %+v, %v", got, err)
		}
	}
	hb.BuildFlavor = ""
	peer = "127.0.0.1"
	checkChange(t, s, false, beat)
	for _, change := range []func(){
		func() { hb.AgentVersion = "2" },
		func() { hb.BuildFlavor = "minimal" },
		func() { hb.BomID = "bom" },
		func() { hb.BomVersion = 2 },
		func() { hb.Playing = true },
		func() { hb.ActiveProto = "zat" },
		func() { hb.DacHolderPID = 42 },
		func() { peer = "192.168.1.32" },
	} {
		change()
		checkChange(t, s, true, beat)
		checkChange(t, s, false, beat)
	}
	checkChange(t, s, false, func() error {
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := beat(); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		return nil
	})
}

func TestOfflineTransportAndAuthorizationChanges(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.31")
	for _, mode := range []string{"tls", "plain", "unsupported"} {
		checkChange(t, s, true, func() error { return s.SetTransport(n.NodeID, mode) })
		checkChange(t, s, false, func() error { return s.SetTransport(n.NodeID, mode) })
	}
	checkChange(t, s, false, func() error { return s.SetTransport(n.NodeID, "") })
	checkChange(t, s, false, func() error { return s.SetAuthorized(n.NodeID, false) })
	checkChange(t, s, true, func() error { return s.SetAuthorized(n.NodeID, true) })
	if _, err := s.db.Exec(`UPDATE nodes SET authorized_at=1 WHERE node_id=?`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error { return s.SetAuthorized(n.NodeID, true) })
	if got, err := s.Get(n.NodeID); err != nil || got.AuthorizedAt != 1 {
		t.Fatal("repeated authorization changed its timestamp")
	}
	checkChange(t, s, true, func() error { return s.SetAuthorized(n.NodeID, false) })
	checkChange(t, s, false, func() error { return s.SetAuthorized(n.NodeID, false) })
	if _, err := s.db.Exec(`UPDATE nodes SET last_seen=1 WHERE node_id=?`, n.NodeID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, true, func() error {
		count, err := s.SweepOffline()
		if count != 1 {
			t.Fatalf("offline count = %d", count)
		}
		return err
	})
	checkChange(t, s, false, func() error { _, err := s.SweepOffline(); return err })
	checkChange(t, s, true, func() error { _, err := s.Heartbeat(n.NodeID, Heartbeat{}, n.IP); return err })
	checkChange(t, s, false, func() error { _, err := s.Heartbeat(n.NodeID, Heartbeat{}, n.IP); return err })
	checkChange(t, s, true, func() error { return s.SetPlaying(n.NodeID, true, "zat", 42) })
	checkChange(t, s, false, func() error { return s.SetPlaying(n.NodeID, true, "zat", 42) })
	for _, write := range []func() error{
		func() error { return s.SetTransport("missing", "tls") },
		func() error { return s.SetAuthorized("missing", true) },
		func() error { return s.SetPlaying("missing", true, "zat", 42) },
		func() error { _, err := s.Heartbeat("missing", Heartbeat{}, ""); return err },
	} {
		checkChange(t, s, false, func() error {
			if err := write(); err == nil {
				t.Fatal("unknown node write succeeded")
			}
			return nil
		})
	}
}

func TestHeartbeatPersistsUpgradeFormat(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.31")
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "1", UpgradeFormat: "tar.gz"}, n.IP); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(n.NodeID)
	if err != nil || got.UpgradeFormat != "tar.gz" {
		t.Fatalf("upgrade format after heartbeat = %q (%v)", got.UpgradeFormat, err)
	}
	// A legacy agent that omits upgrade_format must not clear what was reported.
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "1"}, n.IP); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(n.NodeID)
	if got.UpgradeFormat != "tar.gz" {
		t.Fatalf("empty heartbeat cleared upgrade format: %q", got.UpgradeFormat)
	}
	if _, err := s.Heartbeat(n.NodeID, Heartbeat{AgentVersion: "2", UpgradeFormat: "deb"}, n.IP); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(n.NodeID)
	if got.UpgradeFormat != "deb" {
		t.Fatalf("upgrade format change not applied: %q", got.UpgradeFormat)
	}
}

func TestReachableAddress(t *testing.T) {
	for _, usable := range []string{"192.168.1.31", "10.0.0.5", "203.0.113.9", "fd00::1", "fe80::1%eth0"} {
		if !reachableAddress(usable) {
			t.Fatalf("%q should be usable", usable)
		}
	}
	for _, unusable := range []string{"", "127.0.0.1", "127.5.5.5", "::1", "0.0.0.0", "::", "localhost", "999.1.1.1"} {
		if reachableAddress(unusable) {
			t.Fatalf("%q should not be usable", unusable)
		}
	}
}
