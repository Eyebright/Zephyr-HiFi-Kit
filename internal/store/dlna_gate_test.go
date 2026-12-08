package store

import (
	"path/filepath"
	"strings"
	"testing"
)

// The upgrade rule this file guards is a product promise: an operator who had approved a UPnP
// speaker on an older server must hear music from it after the upgrade, and one who had switched
// it off must not. Both readings come out of the same two columns, so the mapping has to be
// written down somewhere a mistake shows up as a failure.

// dlnaGateFixture lays out one database with a renderer in each state an upgrade can meet.
func dlnaGateFixture(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "gate.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO dlna_renderers(node_id,udn,name,address,approved_at,last_seen) VALUES
		('n-legacy','uuid:legacy','客厅功放','192.168.0.50:49152',1000,1000),
		('n-switched-off','uuid:switched-off','书房音箱','192.168.0.51:49152',1000,1000),
		('n-orphan','uuid:orphan','卧室音箱','192.168.0.52:49152',1000,1000),
		('n-unapproved','uuid:unapproved','新发现的','192.168.0.53:49152',0,1000)`); err != nil {
		t.Fatal(err)
	}
	// An old approval wrote the output row switched on and marked the switch as touched. The
	// second is the same device after the operator switched it off. The third is a renderer row
	// with no output row at all, which is what a half-written upgrade looks like. The fourth is
	// this version's discovery: a row that exists because a search found it, never switched.
	if _, err := st.DB.Exec(`INSERT INTO node_devices
		(node_id,hw,name,enabled,enabled_set,sort,volume,transport) VALUES
		('n-legacy','upnp','',1,1,0,100,'dlna'),
		('n-switched-off','upnp','',0,1,0,100,'dlna'),
		('n-unapproved','upnp','',0,0,0,100,'dlna'),
		('n-legacy','hw:1,0','',0,0,0,100,'alsa'),
		('n-nothing','hw:2,0','',0,0,0,100,'alsa')`); err != nil {
		t.Fatal(err)
	}
	// The columns the older rows were written without.
	if _, err := st.DB.Exec(`UPDATE node_devices SET reported_name='' WHERE hw='upnp'`); err != nil {
		t.Fatal(err)
	}
	return st
}

func readGate(t *testing.T, st *Store, nodeID, hw string) (enabled, enabledSet int, transport, reported string) {
	t.Helper()
	err := st.DB.QueryRow(`SELECT enabled,enabled_set,COALESCE(transport,''),COALESCE(reported_name,'')
		FROM node_devices WHERE node_id=? AND hw=?`, nodeID, hw).Scan(&enabled, &enabledSet, &transport, &reported)
	if err != nil {
		t.Fatalf("read %s::%s: %v", nodeID, hw, err)
	}
	return
}

func TestDLNADeviceGateMigration(t *testing.T) {
	st := dlnaGateFixture(t)
	// Opening a current database records the marker, so a fresh install never runs the mapping
	// again — and a device this version discovered cannot be mistaken for an old approval.
	var marked int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM server_state WHERE key='dlna_device_gate_v1'`).Scan(&marked); err != nil || marked != 1 {
		t.Fatalf("marker after open = %d %v", marked, err)
	}
	if err := st.migrate(); err != nil {
		t.Fatal(err)
	}
	if enabled, set, _, _ := readGate(t, st, "n-legacy", "upnp"); enabled != 1 || set != 1 {
		t.Fatalf("approved renderer switched off by a repeat run: %d %d", enabled, set)
	}
	// Simulate the upgrade path: the marker is what a database written before this version lacks.
	if _, err := st.DB.Exec(`DELETE FROM server_state WHERE key='dlna_device_gate_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err != nil {
		t.Fatal(err)
	}
	if enabled, set, transport, _ := readGate(t, st, "n-switched-off", "upnp"); enabled != 0 || set != 1 || transport != "dlna" {
		t.Fatalf("a manual switch-off was reopened: %d %d %s", enabled, set, transport)
	}
	if enabled, set, transport, reported := readGate(t, st, "n-orphan", "upnp"); enabled != 1 || set != 1 || transport != "dlna" || reported != "卧室音箱" {
		t.Fatalf("approved renderer with no output row = %d %d %s %q", enabled, set, transport, reported)
	}
	// Nothing was ever approved about this one: a search found it, and only the operator decides.
	if enabled, set, _, _ := readGate(t, st, "n-unapproved", "upnp"); enabled != 0 || set != 0 {
		t.Fatalf("a never-approved discovery was switched on: %d %d", enabled, set)
	}
	// A sound card is not a renderer, however much its row looks like one that was never switched.
	if enabled, set, transport, _ := readGate(t, st, "n-legacy", "hw:1,0"); enabled != 0 || set != 0 || transport != "alsa" {
		t.Fatalf("alsa output touched by the renderer migration: %d %d %s", enabled, set, transport)
	}
	// The node with no renderer row keeps its outputs untouched, and gains none.
	var upnp int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM node_devices WHERE node_id='n-nothing' AND hw='upnp'`).Scan(&upnp); err != nil || upnp != 0 {
		t.Fatalf("invented a renderer for a node that has none: %d %v", upnp, err)
	}
	// And the mapping is one-time: a speaker switched off after the upgrade stays off through
	// every restart, because the operator's later decision is the one that stands.
	if _, err := st.DB.Exec(`UPDATE node_devices SET enabled=0 WHERE node_id='n-legacy' AND hw='upnp'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`DELETE FROM server_state WHERE key='dlna_device_gate_v1'`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err != nil {
		t.Fatal(err)
	}
	if enabled, _, _, _ := readGate(t, st, "n-legacy", "upnp"); enabled != 0 {
		t.Fatal("re-running the mapping overrode a switch the operator moved afterwards")
	}
}

func TestDLNADeviceGateMigrationRollback(t *testing.T) {
	st := dlnaGateFixture(t)
	if _, err := st.DB.Exec(`DELETE FROM server_state WHERE key='dlna_device_gate_v1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_gate_marker BEFORE INSERT ON server_state
		WHEN NEW.key='dlna_device_gate_v1'
		BEGIN SELECT RAISE(ABORT, 'gate marker failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateDLNADeviceGate(); err == nil || !strings.Contains(err.Error(), "gate marker failure") {
		t.Fatalf("expected marker failure, got %v", err)
	}
	// The mapping either lands whole or not at all: half-applied rows would leave a speaker
	// selectable with no output behind it.
	var count int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM node_devices WHERE node_id='n-orphan'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed mapping committed a device row: %d %v", count, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM server_state WHERE key='dlna_device_gate_v1'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed mapping left its marker: %d %v", count, err)
	}
	if _, err := st.DB.Exec(`DROP TRIGGER reject_gate_marker`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateDLNADeviceGate(); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
	if enabled, _, _, _ := readGate(t, st, "n-orphan", "upnp"); enabled != 1 {
		t.Fatal("retry did not create the missing output row")
	}
}
