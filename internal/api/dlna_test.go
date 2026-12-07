package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"hifihub/server/internal/node"
)

func TestDLNAAPIRequiresTheDiscoveryLoop(t *testing.T) {
	base, _, _, _ := setupFullAPI(t, "dev")
	s, b := doJSON(t, "GET", base+"/dlna/devices", nil)
	if s != http.StatusOK {
		t.Fatalf("list = %d %s", s, b)
	}
	got := mustJSON(t, b)
	if got["enabled"] != false {
		t.Fatalf("enabled = %v with discovery off", got["enabled"])
	}
	if list := got["devices"].([]any); len(list) != 0 {
		t.Fatalf("devices = %v", list)
	}
	s, b = doJSON(t, "POST", base+"/dlna/search", map[string]any{})
	if s != http.StatusServiceUnavailable {
		t.Fatalf("search with discovery off = %d %s", s, b)
	}
	// Approving a device nothing discovered must not create a node out of a guess.
	s, _ = doJSON(t, "POST", base+"/dlna/devices/uuid:nope/approve", map[string]any{})
	if s != http.StatusServiceUnavailable {
		t.Fatalf("approve with discovery off = %d", s)
	}
}

func TestDLNAAPIListsAndRevokesApprovedRenderers(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	reg, err := a.nodes.ApproveDLNA(node.DLNARenderer{
		NodeID:  "dlna-0f1e2d3c4b5a6978",
		UDN:     "uuid:deadbeef-0000-4000-8000-aaaabbbbcccc",
		Name:    "客厅功放",
		Address: "192.168.0.50:49152",
		AVTURL:  "http://192.168.0.50:49152/AVTransport/control",
		RCURL:   "http://192.168.0.50:49152/RenderingControl/control",
		Caps:    node.DLNACaps{Formats: []string{"lpcm"}, MaxRate: 192000, Gapless: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.zat.SyncDLNA(reg)

	s, b := doJSON(t, "GET", base+"/dlna/devices", nil)
	if s != http.StatusOK {
		t.Fatalf("list = %d %s", s, b)
	}
	got := mustJSON(t, b)
	if got["enabled"] != true {
		t.Fatalf("enabled = %v", got["enabled"])
	}
	devices := got["devices"].([]any)
	if len(devices) != 1 {
		t.Fatalf("devices = %v", devices)
	}
	row := devices[0].(map[string]any)
	if row["node_id"] != reg.NodeID || row["device_key"] != reg.DeviceKey || row["udn"] != reg.UDN {
		t.Fatalf("row = %v", row)
	}
	// The control URLs identify a device on the LAN; the console has no use for them and
	// there is no reason to hand them to a browser.
	if _, found := row["avt_url"]; found {
		t.Fatalf("control url leaked to the console: %v", row)
	}
	if row["online"] != true {
		t.Fatalf("online = %v", row["online"])
	}
	caps := row["caps"].(map[string]any)
	if caps["max_rate"] != float64(192000) || caps["gapless"] != true {
		t.Fatalf("caps = %v", caps)
	}

	// The renderer is a playable output of the ordinary device list.
	s, b = doJSON(t, "GET", base+"/playback/devices", nil)
	if s != http.StatusOK {
		t.Fatalf("playback devices = %d %s", s, b)
	}
	found := false
	for _, dm := range jsonArray(t, b) {
		if dm["device_key"] == reg.DeviceKey {
			found = true
			if dm["transport"] != "dlna" {
				t.Fatalf("device = %v", dm)
			}
		}
	}
	if !found {
		t.Fatal("approved renderer absent from /playback/devices")
	}

	s, b = doJSON(t, "DELETE", base+"/dlna/devices/"+reg.NodeID, nil)
	if s != http.StatusOK {
		t.Fatalf("revoke = %d %s", s, b)
	}
	if _, err := a.nodes.Get(reg.NodeID); err == nil {
		t.Fatal("node row survived the revoke")
	}
	s, _ = doJSON(t, "DELETE", base+"/dlna/devices/"+reg.NodeID, nil)
	if s < http.StatusBadRequest {
		t.Fatalf("revoking twice = %d", s)
	}
	// Approval is a trust decision about a device on the network, so the log has to say
	// who revoked it.
	s, b = doJSON(t, "GET", base+"/audit?limit=50", nil)
	if s != http.StatusOK {
		t.Fatalf("audit = %d %s", s, b)
	}
	matched, rejected := false, false
	for _, e := range jsonArray(t, b) {
		if e["detail"] != "DELETE /api/v1/dlna/devices/"+reg.NodeID {
			continue
		}
		if e["result"] == "ok" {
			matched = true
		} else {
			rejected = true
		}
	}
	if !matched {
		t.Fatal("no audit row for the revocation")
	}
	if !rejected {
		t.Fatal("the failed second revoke was not audited")
	}
	if _, err := a.zat.StatusDevice(reg.NodeID, reg.DeviceKey); err == nil {
		t.Fatal("endpoint still registered after revocation")
	}
}

// jsonArray reads the list-shaped endpoints, which answer with a bare array.
func jsonArray(t *testing.T, b []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decode list: %v (%s)", err, b)
	}
	return out
}

func TestDLNAApproveUnknownRendererIsNotFound(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	s, b := doJSON(t, "POST", base+"/dlna/devices/uuid-never-seen/approve", map[string]any{})
	if s != http.StatusNotFound {
		t.Fatalf("approve = %d %s", s, b)
	}
	s, _ = doJSON(t, "POST", base+"/dlna/devices/uuid-never-seen/ignore", map[string]any{})
	if s != http.StatusOK {
		t.Fatalf("dismissal of an unseen device = %d", s)
	}
}
