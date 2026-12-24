package node

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/store"
)

// dlnaHarness keeps the raw handle because a test asserting on rows the service does not
// expose has to read them somewhere.
type dlnaHarness struct {
	svc *Service
	db  *sql.DB
}

func newDLNAHarness(t *testing.T) *dlnaHarness {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &dlnaHarness{svc: New(st, 45*time.Second), db: st.DB}
}

// registeredRenderer is one sighting of the discovery loop's answer: a row exists, and nothing
// more. The device behind it starts switched off.
func registeredRenderer(s *Service) (DLNARenderer, error) {
	return s.RegisterDLNA(DLNARenderer{
		NodeID:  "dlna-0123456789abcdef",
		UDN:     "uuid:7c9a1f4b-0000-1111-2222-333344445555",
		Name:    "客厅功放",
		Address: "192.168.0.50:49152",
		AVTURL:  "http://192.168.0.50:49152/AVTransport/control",
		RCURL:   "http://192.168.0.50:49152/RenderingControl/control",
		CMURL:   "http://192.168.0.50:49152/ConnectionManager/control",
		Caps:    DLNACaps{Formats: []string{"lpcm", "mp3"}, MaxRate: 192000, Gapless: true},
	})
}

func TestRegisterDLNARegistersOneSwitchedOffOutput(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if reg.DeviceKey != reg.NodeID+"::"+DLNADeviceHW {
		t.Fatalf("device key = %q", reg.DeviceKey)
	}
	n, err := s.Get(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Kind != domain.NodeKindDLNA || !n.Authorized || n.Status != domain.NodeOnline {
		t.Fatalf("node = %+v", n)
	}
	if n.DacDevice != DLNADeviceHW || n.IP != "192.168.0.50:49152" {
		t.Fatalf("node addressing = %+v", n)
	}
	// The renderer is an output, not a machine: nothing may treat it as the server's own
	// host row, because that would let the power and update paths at it.
	if n.Local {
		t.Fatal("renderer row reads as the local host")
	}

	devices, err := s.Devices(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 {
		t.Fatalf("devices = %+v", devices)
	}
	d := devices[0]
	// Being found is not being chosen: discovery writes the row exactly like a freshly
	// detected sound card, switched off, and only 播放设备管理 can switch it on.
	if d.HW != DLNADeviceHW || d.Enabled || d.Transport != "dlna" {
		t.Fatalf("device = %+v", d)
	}
	if d.Name != "" || d.ReportedName != "客厅功放" {
		t.Fatalf("device labels = %+v", d)
	}
	if d.MaxRate != 192000 || !d.Gapless || len(d.Formats) != 2 {
		t.Fatalf("device caps = %+v", d)
	}

	// Agent machinery must not iterate it.
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range list {
		if node.NodeID == reg.NodeID {
			t.Fatal("renderer listed among agent nodes")
		}
	}
	renderers, err := s.ListDLNA()
	if err != nil {
		t.Fatal(err)
	}
	if len(renderers) != 1 || !renderers[0].Online || renderers[0].Enabled {
		t.Fatalf("renderers = %+v", renderers)
	}
	if err := s.SetDeviceEnabled(reg.NodeID, DLNADeviceHW, true); err != nil {
		t.Fatal(err)
	}
	if renderers, err = s.ListDLNA(); err != nil || len(renderers) != 1 || !renderers[0].Enabled {
		t.Fatalf("the switch did not reach the registry view: %+v %v", renderers, err)
	}
	udns, err := s.DLNAUDNs()
	if err != nil {
		t.Fatal(err)
	}
	if !udns[reg.UDN] {
		t.Fatalf("udns = %v", udns)
	}
	if _, ok := s.FindDLNA(reg.UDN); !ok {
		t.Fatal("FindDLNA lost the renderer")
	}
	if seats, err := s.AuthorizedCount(); err != nil || seats != 0 {
		t.Fatalf("a renderer must hold no licence seat: %d %v", seats, err)
	}
}

func TestRegisterDLNAKeepsIdentityAndUserChoices(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	first, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceVolume(first.NodeID, DLNADeviceHW, 37); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceEnabled(first.NodeID, DLNADeviceHW, true); err != nil {
		t.Fatal(err)
	}
	// The device rebooted and DHCP handed it another address, and its firmware now
	// advertises a different friendly name.
	second, err := s.RegisterDLNA(DLNARenderer{
		NodeID:  "dlna-ffffffffffffffff",
		UDN:     first.UDN,
		Name:    " living room",
		Address: "192.168.0.71:49152",
		AVTURL:  "http://192.168.0.71:49152/AVTransport/control",
		RCURL:   "http://192.168.0.71:49152/RenderingControl/control",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.NodeID != first.NodeID {
		t.Fatalf("a second sighting minted a new node: %q vs %q", second.NodeID, first.NodeID)
	}
	// Matching is by UDN, so the operator's decision follows the speaker across its address,
	// which is the difference between a device and a DHCP lease.
	if !second.Enabled {
		t.Fatalf("switch lost when the address moved: %+v", second)
	}
	if second.DeviceKey != first.DeviceKey {
		t.Fatal("device key changed, which would orphan the queue bound to it")
	}
	n, err := s.Get(first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if n.IP != "192.168.0.71:49152" {
		t.Fatalf("address not refreshed: %+v", n)
	}
	if n.Alias != "客厅功放" {
		t.Fatalf("the operator's rename was overwritten by the device: %q", n.Alias)
	}
	devices, err := s.Devices(first.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].Volume != 37 || !devices[0].Enabled {
		t.Fatalf("choices lost on re-registration: %+v", devices)
	}
	rows, err := h.db.Query(`SELECT node_id FROM dlna_renderers`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
	}
	if count != 1 {
		t.Fatalf("renderer rows = %d", count)
	}
}

func TestDLNAPresenceIsTheHeartbeat(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	// Approved and answering: already online, so the caller logs nothing.
	if online, err := s.DLNAPresence(reg.NodeID, "192.168.0.50:49152", DLNACaps{}); err != nil || !online {
		t.Fatalf("presence on a live renderer = %v %v", online, err)
	}
	if err := s.SetDLNAOffline(reg.NodeID); err != nil {
		t.Fatal(err)
	}
	online, err := s.DLNAPresence(reg.NodeID, "192.168.0.55:49152", DLNACaps{MaxRate: 96000})
	if err != nil {
		t.Fatal(err)
	}
	if online {
		t.Fatal("a returning renderer reported as already online")
	}
	n, err := s.Get(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != domain.NodeOnline || n.IP != "192.168.0.55:49152" {
		t.Fatalf("presence did not restore the row: %+v", n)
	}
	devices, err := s.Devices(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if devices[0].MaxRate != 96000 {
		t.Fatalf("caps not refreshed: %+v", devices)
	}

	// A renderer that stops answering a search has no other way to say it is gone, so the
	// ordinary stale-node sweep is what takes it offline.
	if _, err := h.db.Exec(`UPDATE nodes SET last_seen=? WHERE node_id=?`,
		time.Now().Unix()-600, reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepOffline(); err != nil {
		t.Fatal(err)
	}
	n, err = s.Get(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != domain.NodeOffline {
		t.Fatalf("stale renderer still online: %+v", n)
	}
	renderers, err := s.ListDLNA()
	if err != nil {
		t.Fatal(err)
	}
	if len(renderers) != 1 || renderers[0].Online {
		t.Fatalf("list lost the offline flag: %+v", renderers)
	}
}

func TestDLNAOnlyNotifiesRealChanges(t *testing.T) {
	s := newSvc(t)
	var r DLNARenderer
	checkChange(t, s, true, func() error { var err error; r, err = registeredRenderer(s); return err })
	approve := func() error { _, err := s.RegisterDLNA(r); return err }
	checkChange(t, s, false, approve)
	presence := func() error { _, err := s.DLNAPresence(r.NodeID, r.Address, r.Caps); return err }
	for i := 0; i < 3; i++ {
		if _, err := s.db.Exec(`UPDATE nodes SET last_seen=1 WHERE node_id=?`, r.NodeID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE dlna_renderers SET last_seen=1 WHERE node_id=?`, r.NodeID); err != nil {
			t.Fatal(err)
		}
		checkChange(t, s, false, presence)
		if got, err := s.GetDLNA(r.NodeID); err != nil || got.LastSeen <= 1 {
			t.Fatal("presence did not refresh its lease")
		}
	}
	checkChange(t, s, false, func() error { _, err := s.DLNAPresence(r.NodeID, "", DLNACaps{}); return err })
	checkChange(t, s, true, func() error { return s.SetDLNAOffline(r.NodeID) })
	checkChange(t, s, false, func() error { return s.SetDLNAOffline(r.NodeID) })
	checkChange(t, s, true, presence)
	checkChange(t, s, false, presence)
	r.Address = "192.168.0.71:49152"
	checkChange(t, s, true, presence)
	checkChange(t, s, false, presence)
	r.Caps.MaxRate = 96000
	checkChange(t, s, true, presence)
	checkChange(t, s, false, presence)
	r.Caps.Formats = []string{"lpcm"}
	checkChange(t, s, true, presence)
	checkChange(t, s, false, presence)
	r.Caps.Gapless = false
	checkChange(t, s, true, presence)
	checkChange(t, s, false, presence)
	r.Name = "New reported name"
	checkChange(t, s, true, approve)
	checkChange(t, s, false, approve)
	r.AVTURL = "http://192.168.0.71:49152/new-control"
	checkChange(t, s, true, approve)
	checkChange(t, s, false, approve)
	// The switch is the operator's alone, in both directions: a sighting refreshes the
	// addressing and never flips the enabled column, so the console cannot watch a device it
	// just switched off come back on by itself.
	checkChange(t, s, false, approve)
	checkChange(t, s, true, func() error { return s.SetDeviceEnabled(r.NodeID, DLNADeviceHW, true) })
	checkChange(t, s, false, approve)
	checkChange(t, s, true, func() error { return s.SetDeviceEnabled(r.NodeID, DLNADeviceHW, false) })
	checkChange(t, s, false, approve)
	checkChange(t, s, true, func() error { return s.RemoveDLNA(r.NodeID) })
	checkChange(t, s, false, func() error { return s.SetDLNAOffline(r.NodeID) })
	checkChange(t, s, false, func() error {
		if err := s.RemoveDLNA(r.NodeID); err == nil {
			t.Fatal("removed renderer removed again")
		}
		return nil
	})
}

func TestDLNAFailedWritesDoNotNotify(t *testing.T) {
	s := newSvc(t)
	if _, err := s.db.Exec(`CREATE TRIGGER reject_renderer BEFORE INSERT ON node_devices
		BEGIN SELECT RAISE(ABORT,'rejected'); END`); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error {
		if _, err := registeredRenderer(s); err == nil {
			t.Fatal("registration succeeded despite rejected output")
		}
		return nil
	})
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed approval left a node: %d, %v", count, err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM dlna_renderers`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed approval left a renderer: %d, %v", count, err)
	}
	if _, err := s.db.Exec(`DROP TRIGGER reject_renderer`); err != nil {
		t.Fatal(err)
	}
	r, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDLNAOffline(r.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_caps BEFORE UPDATE ON node_devices
		BEGIN SELECT RAISE(ABORT,'rejected'); END`); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error {
		if _, err := s.DLNAPresence(r.NodeID, "new-address", DLNACaps{MaxRate: 96000}); err == nil {
			t.Fatal("presence succeeded despite rejected capabilities")
		}
		return nil
	})
	got, err := s.GetDLNA(r.NodeID)
	if err != nil || got.Online || got.Address != r.Address || got.Caps.MaxRate != r.Caps.MaxRate {
		t.Fatalf("failed presence committed changes: %+v, %v", got, err)
	}
}

func TestRemoveDLNA(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO playback_queue(device_key,track_ids) VALUES(?,'["trk-1"]')`,
		reg.DeviceKey); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDLNA(reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(reg.NodeID); err == nil {
		t.Fatal("node row survived revocation")
	}
	if renderers, _ := s.ListDLNA(); len(renderers) != 0 {
		t.Fatalf("renderer rows = %+v", renderers)
	}
	if devices, _ := s.Devices(reg.NodeID); len(devices) != 0 {
		t.Fatalf("device rows = %+v", devices)
	}
	var q int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM playback_queue`).Scan(&q); err != nil {
		t.Fatal(err)
	}
	if q != 0 {
		t.Fatalf("queue for a revoked device left behind: %d", q)
	}
	// An agent node is not a renderer and must not be deletable through this door.
	tok, _, err := s.IssueToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := s.Register(RegisterRequest{Token: tok, Alias: "term"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveDLNA(n.NodeID); err != ErrNotDLNA {
		t.Fatalf("RemoveDLNA(agent) = %v", err)
	}
	if err := s.RemoveDLNA("nope"); err == nil {
		t.Fatal("unknown node deleted")
	}
}

// Reopening the file is what a service restart is to this package: the switch lives in the
// database, so a speaker the operator enabled has to still be enabled after the process that
// learned it is gone, and one they left off has to still be off.
func TestDLNAEnabledStateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	first, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(first, 45*time.Second)
	on, err := svc.RegisterDLNA(DLNARenderer{
		NodeID: "dlna-0123456789abcdef", UDN: "uuid:aaaa-1111", Name: "客厅功放",
		Address: "192.168.0.50:49152", AVTURL: "http://192.168.0.50/avt", RCURL: "http://192.168.0.50/rc",
	})
	if err != nil {
		t.Fatal(err)
	}
	off, err := svc.RegisterDLNA(DLNARenderer{
		NodeID: "dlna-fedcba9876543210", UDN: "uuid:bbbb-2222", Name: "书房音箱",
		Address: "192.168.0.51:49152", AVTURL: "http://192.168.0.51/avt", RCURL: "http://192.168.0.51/rc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDeviceEnabled(on.NodeID, DLNADeviceHW, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDLNAOffline(off.NodeID); err != nil {
		t.Fatal(err)
	}
	first.Close()

	second, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	svc = New(second, 45*time.Second)
	list, err := svc.ListDLNA()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("renderers after restart = %+v", list)
	}
	byUDN := map[string]DLNARenderer{}
	for _, r := range list {
		byUDN[r.UDN] = r
	}
	if !byUDN[on.UDN].Enabled {
		t.Fatalf("enabled output was forgotten over restart: %+v", byUDN[on.UDN])
	}
	if byUDN[off.UDN].Enabled {
		t.Fatalf("a device nobody switched on came back enabled: %+v", byUDN[off.UDN])
	}
	if byUDN[off.UDN].Online {
		t.Fatal("offline renderer came back online without answering a search")
	}
}

// The sweep tier for a renderer follows the discovery cadence, not the terminal heartbeat:
// a renderer that answered the last search must survive the interval between searches, while
// a terminal row of the same age is still swept on the heartbeat tier.
func TestDLNAOfflineThresholdFollowsPresenceCadence(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.Get(reg.NodeID); err != nil {
		t.Fatal(err)
	} else if n.OfflineAfter < int(dlnaPresenceOfflineAfter/time.Second) {
		t.Fatalf("renderer offline_after = %d, want >= %d", n.OfflineAfter, int(dlnaPresenceOfflineAfter/time.Second))
	}

	// One discovery pass after the last presence, with a heartbeat-derived 45s threshold
	// the row would already be swept and its play requests rejected.
	age := time.Now().Unix() - int64(dlna.DefaultInterval/time.Second) - 5
	if _, err := h.db.Exec(`UPDATE nodes SET last_seen=? WHERE node_id=?`, age, reg.NodeID); err != nil {
		t.Fatal(err)
	}
	agent, _ := registeredNode(t, s, "192.168.1.77")
	// Pin the terminal row to the same heartbeat tier the harness configures, so both rows
	// are judged on the heartbeat cadence and only the renderer escapes it.
	if _, err := h.db.Exec(`UPDATE nodes SET last_seen=?, offline_after=? WHERE node_id=?`,
		age, int64(45*time.Second/time.Second), agent.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepOffline(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(reg.NodeID); err != nil || got.Status != domain.NodeOnline {
		t.Fatalf("renderer swept between presences: %+v (%v)", got, err)
	}
	if got, err := s.Get(agent.NodeID); err != nil || got.Status != domain.NodeOffline {
		t.Fatalf("agent row of the same age not swept: %+v (%v)", got, err)
	}

	// Silence beyond the grace of three passes still takes the renderer offline.
	if _, err := h.db.Exec(`UPDATE nodes SET last_seen=? WHERE node_id=?`,
		time.Now().Unix()-int64(dlnaPresenceOfflineAfter/time.Second)-5, reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepOffline(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(reg.NodeID); err != nil || got.Status != domain.NodeOffline {
		t.Fatalf("renderer silent for three passes stayed online: %+v (%v)", got, err)
	}
}

// Rows written before the presence-tier threshold existed carry the heartbeat tier; the next
// presence — and the next registration — must raise them so the flapping stops without an
// operator step or a schema migration.
func TestDLNAPresenceAndRegisterRaiseLegacyThreshold(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := registeredRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`UPDATE nodes SET offline_after=? WHERE node_id=?`,
		int64(45*time.Second/time.Second), reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DLNAPresence(reg.NodeID, reg.Address, DLNACaps{}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Get(reg.NodeID); err != nil {
		t.Fatal(err)
	} else if n.OfflineAfter < int(dlnaPresenceOfflineAfter/time.Second) {
		t.Fatalf("presence left the legacy threshold: %d", n.OfflineAfter)
	}

	// The registration conflict path raises it too, and never lowers a larger value.
	if _, err := h.db.Exec(`UPDATE nodes SET offline_after=? WHERE node_id=?`,
		int64(45*time.Second/time.Second), reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterDLNA(reg); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Get(reg.NodeID); err != nil {
		t.Fatal(err)
	} else if n.OfflineAfter != int(dlnaPresenceOfflineAfter/time.Second) {
		t.Fatalf("re-registration offline_after = %d, want %d", n.OfflineAfter, int(dlnaPresenceOfflineAfter/time.Second))
	}
	if _, err := h.db.Exec(`UPDATE nodes SET offline_after=? WHERE node_id=?`,
		int64(time.Hour/time.Second), reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegisterDLNA(reg); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Get(reg.NodeID); err != nil {
		t.Fatal(err)
	} else if n.OfflineAfter != int(time.Hour/time.Second) {
		t.Fatalf("a larger threshold was lowered: %d", n.OfflineAfter)
	}
}
