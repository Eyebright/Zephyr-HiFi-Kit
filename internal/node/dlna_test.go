package node

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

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

func approvedRenderer(s *Service) (DLNARenderer, error) {
	return s.ApproveDLNA(DLNARenderer{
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

func TestApproveDLNARegistersOneOutput(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	reg, err := approvedRenderer(s)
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
	if d.HW != DLNADeviceHW || !d.Enabled || d.Transport != "dlna" {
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
	if len(renderers) != 1 || !renderers[0].Online {
		t.Fatalf("renderers = %+v", renderers)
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

func TestApproveDLNAKeepsIdentityAndUserChoices(t *testing.T) {
	h := newDLNAHarness(t)
	s := h.svc
	first, err := approvedRenderer(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceVolume(first.NodeID, DLNADeviceHW, 37); err != nil {
		t.Fatal(err)
	}
	// The device rebooted and DHCP handed it another address, and its firmware now
	// advertises a different friendly name.
	second, err := s.ApproveDLNA(DLNARenderer{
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
		t.Fatalf("re-approval minted a new node: %q vs %q", second.NodeID, first.NodeID)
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
	if len(devices) != 1 || devices[0].Volume != 37 {
		t.Fatalf("volume lost on re-approval: %+v", devices)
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
	reg, err := approvedRenderer(s)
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
	checkChange(t, s, true, func() error { var err error; r, err = approvedRenderer(s); return err })
	approve := func() error { _, err := s.ApproveDLNA(r); return err }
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
	checkChange(t, s, true, func() error { return s.SetDeviceEnabled(r.NodeID, DLNADeviceHW, false) })
	checkChange(t, s, true, approve)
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
		if _, err := approvedRenderer(s); err == nil {
			t.Fatal("approval succeeded despite rejected output")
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
	r, err := approvedRenderer(s)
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
	reg, err := approvedRenderer(s)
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
