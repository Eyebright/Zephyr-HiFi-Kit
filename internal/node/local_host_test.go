package node

import (
	"errors"
	"testing"

	"hifihub/server/internal/domain"
)

// The host row replaces the synthetic local node, so the state that node used to
// carry has to arrive in the row: the saved output choice lives in server_state
// on every install that predates this change.
func TestEnsureLocalHostMigratesTheSavedDevice(t *testing.T) {
	s := newSvc(t)
	if _, err := s.db.Exec(`INSERT INTO server_state(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "local_dac_device", "hw:1,0"); err != nil {
		t.Fatal(err)
	}
	n, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64", Distro: "Debian GNU/Linux 13", Kernel: "6.12.9", ServerVersion: "0.94"})
	if err != nil {
		t.Fatal(err)
	}
	if n.DacDevice != "hw:1,0" {
		t.Fatalf("saved choice lost: %+v", n)
	}
	if n.Kind != domain.NodeKindLocal || !n.Local || !n.Authorized || n.Status != domain.NodeOnline {
		t.Fatalf("host row = %+v", n)
	}
	if n.Alias != LocalNodeAlias || n.OSWindow != DefaultOSWindow || n.OfflineAfter != 90 {
		t.Fatalf("host defaults = %+v", n)
	}
	if n.AgentVersion != "0.94" || n.Distro != "Debian GNU/Linux 13" || n.Kernel != "6.12.9" {
		t.Fatalf("host identity = %+v", n)
	}
}

// Startup runs on every boot, so nothing the operator set may be reset by it —
// the same rule a terminal's heartbeat follows.
func TestEnsureLocalHostKeepsOperatorEdits(t *testing.T) {
	s := newSvc(t)
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64", ServerVersion: "0.94"}); err != nil {
		t.Fatal(err)
	}
	alias, note := "客厅主机", "接 USB DAC"
	window, offline := "01:00–02:00", 300
	if _, err := s.Patch(LocalNodeID, Patch{Alias: &alias, Note: &note, OSWindow: &window, OfflineAfter: &offline}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Patch(LocalNodeID, Patch{DacDevice: strPtr("hw:2,0")}); err != nil {
		t.Fatal(err)
	}
	got, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64", ServerVersion: "0.95"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Alias != alias || got.Note != note || got.OSWindow != window || got.OfflineAfter != offline {
		t.Fatalf("restart reset the operator's edits: %+v", got)
	}
	if got.DacDevice != "hw:2,0" {
		t.Fatalf("restart reset the chosen output: %q", got.DacDevice)
	}
	if got.AgentVersion != "0.95" {
		t.Fatalf("version not refreshed: %+v", got)
	}
	listed, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].NodeID != LocalNodeID {
		t.Fatalf("host row duplicated: %+v", listed)
	}
}

// The host row is written by the server. A terminal must not be able to claim it
// over the wire, and the console must not be able to unregister the machine it is
// running on.
func TestLocalHostRowStaysServerOwned(t *testing.T) {
	s := newSvc(t)
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(LocalNodeID); !errors.Is(err, ErrLocalNode) {
		t.Fatalf("delete host = %v", err)
	}
	if _, err := s.Restore(domain.Node{NodeID: LocalNodeID, Alias: "squatter"}); !errors.Is(err, ErrLocalNode) {
		t.Fatalf("restore as host = %v", err)
	}
	if ok, err := s.Authenticate(LocalNodeID, "anything"); ok || err != nil {
		t.Fatalf("authenticate as host = %v %v", ok, err)
	}
	if err := s.SetAuthorized(LocalNodeID, false); !errors.Is(err, ErrLocalNode) {
		t.Fatalf("revoke host = %v", err)
	}
}

// Enumeration is the host's version of what an agent reports: the outputs the
// machine is presenting now. Registering one does not choose it, so a host row
// starts switched off until an operator turns it on.
func TestSyncDevicesRegistersHostOutputsSwitchedOff(t *testing.T) {
	s := newSvc(t)
	term, _ := registeredNode(t, s, "192.168.1.61")
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDevices(LocalNodeID, map[string]string{"hw:0,0": "Built-in"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDevices(term.NodeID, map[string]string{"hw:0,0": "USB DAC"}); err != nil {
		t.Fatal(err)
	}
	hostRows, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hostRows) != 1 || hostRows[0].HW != "hw:0,0" || hostRows[0].Enabled || hostRows[0].DSDMode != "pcm" {
		t.Fatalf("host outputs = %+v", hostRows)
	}
	termRows, err := s.Devices(term.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	// A terminal keeps its seeded machine default and waits for the operator to
	// activate a reported output; the host's list needs the same switch.
	if len(termRows) != 2 {
		t.Fatalf("terminal outputs = %+v", termRows)
	}
	for _, d := range termRows {
		if d.HW == "hw:0,0" && d.Enabled {
			t.Fatalf("reported terminal output auto-activated: %+v", d)
		}
	}
	// The switch the operator moved is what carries through a rescan, and the
	// output that appears with it still starts off.
	if err := s.SetDeviceEnabled(LocalNodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameDevice(LocalNodeID, "hw:0,0", "书房音箱"); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDevices(LocalNodeID, map[string]string{"hw:0,0": "Built-in", "hw:1,0": "DAC"}); err != nil {
		t.Fatal(err)
	}
	after, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 {
		t.Fatalf("hotplugged output missing: %+v", after)
	}
	for _, d := range after {
		switch d.HW {
		case "hw:0,0":
			if !d.Enabled {
				t.Fatalf("rescan switched off what the operator switched on: %+v", d)
			}
			if d.Name != "书房音箱" {
				t.Fatalf("rescan lost the label: %+v", d)
			}
		case "hw:1,0":
			if d.Enabled {
				t.Fatalf("newly detected output came up switched on: %+v", d)
			}
		}
	}
}

// A host output can reach the registry through a label or volume write before
// enumeration ever saw it, which leaves the row on the column default. Neither
// that row nor one a previous build switched on by itself plays until an operator
// says so, so the next sync returns anything nobody touched to the off default and
// leaves every deliberate choice, on or off, exactly where it was.
func TestSyncDevicesKeepsOnlyOperatorSwitches(t *testing.T) {
	s := newSvc(t)
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameDevice(LocalNodeID, "hw:0,0", "客厅 DAC"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceVolume(LocalNodeID, "hw:1,0", 40); err != nil {
		t.Fatal(err)
	}
	before, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 {
		t.Fatalf("side-path writes created no rows: %+v", before)
	}
	for _, d := range before {
		if d.Enabled {
			t.Fatalf("an output nobody switched is already active: %+v", d)
		}
	}
	// hw:0,0 stands for a row an older build forced on; hw:1,0 for one the
	// operator switched on and later rescans must not revisit.
	if _, err := s.db.Exec(`UPDATE node_devices SET enabled=1 WHERE node_id=? AND hw='hw:0,0'`, LocalNodeID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeviceEnabled(LocalNodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	reported := map[string]string{"hw:0,0": "Built-in", "hw:1,0": "USB DAC"}
	if err := s.SyncDevices(LocalNodeID, reported); err != nil {
		t.Fatal(err)
	}
	after, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range after {
		switch d.HW {
		case "hw:0,0":
			if d.Enabled {
				t.Fatalf("a switch nobody moved stayed on: %+v", d)
			}
			if d.Name != "客厅 DAC" || d.Volume != 100 {
				t.Fatalf("the repair clobbered the operator's label: %+v", d)
			}
		case "hw:1,0":
			if !d.Enabled {
				t.Fatalf("rescan overwrote the operator's choice: %+v", d)
			}
			if d.Volume != 40 {
				t.Fatalf("rescan clobbered the stored volume: %+v", d)
			}
		}
	}
	// Switching it back off is a choice too, and survives the same way.
	if err := s.SetDeviceEnabled(LocalNodeID, "hw:1,0", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDevices(LocalNodeID, reported); err != nil {
		t.Fatal(err)
	}
	final, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range final {
		if d.Enabled {
			t.Fatalf("rescan re-activated what the operator switched off: %+v", final)
		}
	}
}

// "default" is a real sink on a terminal — the agent's machine default — but on
// the host it is only the alias the cards resolve to. The host's row keeps its
// settings so an unset preference still works; it just stops being listed.
func TestHostAliasRowIsListedOnlyOnTerminals(t *testing.T) {
	s := newSvc(t)
	term, _ := registeredNode(t, s, "192.168.1.62")
	if _, err := s.EnsureLocalHost(LocalHostInfo{Arch: "amd64"}); err != nil {
		t.Fatal(err)
	}
	reported := map[string]string{LocalDeviceHW: "默认输出", "hw:0,0": "Built-in"}
	if err := s.SyncDevices(LocalNodeID, reported); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncDevices(term.NodeID, reported); err != nil {
		t.Fatal(err)
	}
	hostRows, err := s.Devices(LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hostRows) != 1 || hostRows[0].HW != "hw:0,0" {
		t.Fatalf("host lists the alias as an output: %+v", hostRows)
	}
	var kept int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM node_devices WHERE node_id=? AND hw=?`, LocalNodeID, LocalDeviceHW).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Fatalf("the alias row vanished, so its volume and saved choice have nowhere to live")
	}
	termRows, err := s.Devices(term.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	var alias bool
	for _, d := range termRows {
		if d.HW == LocalDeviceHW {
			alias = true
		}
	}
	if !alias {
		t.Fatalf("terminal lost its machine default: %+v", termRows)
	}
}

func TestLocalHostAndDeviceChanges(t *testing.T) {
	s := newSvc(t)
	info := LocalHostInfo{Arch: "amd64", Distro: "Debian", Kernel: "6", ServerVersion: "1"}
	ensure := func() error { _, err := s.EnsureLocalHost(info); return err }
	checkChange(t, s, true, ensure)
	checkChange(t, s, false, ensure)
	checkChange(t, s, true, func() error {
		_, err := s.Heartbeat(LocalNodeID, Heartbeat{AgentVersion: info.ServerVersion, CPU: 1}, "127.0.0.1")
		return err
	})
	checkChange(t, s, false, ensure)
	checkChange(t, s, false, func() error {
		_, err := s.Heartbeat(LocalNodeID, Heartbeat{AgentVersion: info.ServerVersion, CPU: 20}, "127.0.0.1")
		return err
	})
	info.ServerVersion = "2"
	checkChange(t, s, true, ensure)
	checkChange(t, s, false, ensure)
	checkChange(t, s, false, func() error { return s.SetTransport(LocalNodeID, "tls") })

	reported := map[string]string{"hw:0": "Built-in", "hw:1": "USB DAC"}
	sync := func() error { return s.SyncDevices(LocalNodeID, reported) }
	checkChange(t, s, true, sync)
	checkChange(t, s, false, sync)
	checkChange(t, s, false, func() error { return s.SetDeviceEnabled(LocalNodeID, "hw:0", false) })
	var enabledSet int
	if err := s.db.QueryRow(`SELECT enabled_set FROM node_devices WHERE node_id=? AND hw='hw:0'`, LocalNodeID).Scan(&enabledSet); err != nil || enabledSet != 1 {
		t.Fatalf("unchanged explicit switch was not remembered: %d, %v", enabledSet, err)
	}
	for _, write := range []func() error{
		func() error { return s.SetDeviceEnabled(LocalNodeID, "hw:0", true) },
		func() error { return s.RenameDevice(LocalNodeID, "hw:0", "Room DAC") },
		func() error { return s.SetDeviceVolume(LocalNodeID, "hw:0", 40) },
	} {
		checkChange(t, s, true, write)
		checkChange(t, s, false, write)
	}
	checkChange(t, s, false, func() error { return s.SetDeviceDSDMode(LocalNodeID, "hw:0", "dop") })
	checkChange(t, s, false, sync)
	reported["hw:0"] = "New reported name"
	checkChange(t, s, true, sync)
	checkChange(t, s, false, sync)
	reported["hw:0"] = ""
	checkChange(t, s, false, sync)
	delete(reported, "hw:1")
	checkChange(t, s, false, sync)
	reported["hw:2"] = "New output"
	checkChange(t, s, true, sync)
	if _, err := s.db.Exec(`UPDATE node_devices SET enabled=1 WHERE node_id=? AND hw='hw:2'`, LocalNodeID); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, true, sync)
	checkChange(t, s, false, sync)
	checkChange(t, s, false, func() error { _, err := s.Devices(LocalNodeID); return err })

	n, _ := registeredNode(t, s, "192.168.1.10")
	checkChange(t, s, true, func() error { _, err := s.Devices(n.NodeID); return err })
	checkChange(t, s, false, func() error { _, err := s.Devices(n.NodeID); return err })
	checkChange(t, s, true, func() error { return s.SyncDevices(n.NodeID, reported) })
	checkChange(t, s, false, func() error { return s.SyncDevices(n.NodeID, reported) })
	checkChange(t, s, true, func() error { return s.SetDeviceDSDMode(n.NodeID, "hw:0", "dop") })
	checkChange(t, s, false, func() error { return s.SetDeviceDSDMode(n.NodeID, "hw:0", "dop") })
	checkChange(t, s, true, func() error { return s.SetDeviceMQASoftware(n.NodeID, "hw:0", true) })
	checkChange(t, s, false, func() error { return s.SetDeviceMQASoftware(n.NodeID, "hw:0", true) })
	checkChange(t, s, true, func() error { return s.SetDeviceMQASoftware(n.NodeID, "hw:0", false) })
	checkChange(t, s, false, func() error { return s.SetDeviceMQASoftware(n.NodeID, "hw:0", false) })
	checkChange(t, s, false, func() error { return s.SetDeviceVolume(n.NodeID, "hw:0", 120) })
	checkChange(t, s, true, func() error { return s.SetDeviceVolume(n.NodeID, "hw:0", -1) })
	checkChange(t, s, false, func() error { return s.SetDeviceVolume(n.NodeID, "hw:0", -20) })
}

func TestSyncDevicesRollbackDoesNotNotify(t *testing.T) {
	s := newSvc(t)
	n, _ := registeredNode(t, s, "192.168.1.10")
	if _, err := s.db.Exec(`CREATE TRIGGER reject_device BEFORE INSERT ON node_devices
		WHEN NEW.hw='b' BEGIN SELECT RAISE(ABORT,'rejected'); END`); err != nil {
		t.Fatal(err)
	}
	checkChange(t, s, false, func() error {
		if err := s.SyncDevices(n.NodeID, map[string]string{"a": "first", "b": "rejected"}); err == nil {
			t.Fatal("sync succeeded despite rejected device")
		}
		return nil
	})
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM node_devices WHERE node_id=?`, n.NodeID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed sync committed rows: %d, %v", count, err)
	}
}

func strPtr(s string) *string { return &s }
