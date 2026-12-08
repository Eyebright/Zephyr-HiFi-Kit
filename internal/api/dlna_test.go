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

// waitTrue gives the device-gate goroutine a bounded moment to land: the activate call answers
// as soon as the flag is written, and stopping a session or building an endpoint happens after.
func waitTrue(t *testing.T, fn func() bool) bool {
	t.Helper()
	for i := 0; i < 100; i++ {
		if fn() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestDLNAAPIListsAndRevokesRegisteredRenderers(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	reg, err := a.nodes.RegisterDLNA(node.DLNARenderer{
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
	if row["enabled"] != false {
		t.Fatalf("a device nobody switched on reads as enabled: %v", row)
	}
	caps := row["caps"].(map[string]any)
	if caps["max_rate"] != float64(192000) || caps["gapless"] != true {
		t.Fatalf("caps = %v", caps)
	}

	// A registered output the operator has not switched on is not a playback target. This is the
	// product rule: found is not chosen, and the picker shows only what may be pushed to.
	if playbackHas(t, base, reg.DeviceKey) {
		t.Fatal("unenabled renderer offered as a playback target")
	}
	// The same device through the merged network list, which is what 播放设备管理 renders now.
	s, b = doJSON(t, "GET", base+"/devices/network", nil)
	if s != http.StatusOK {
		t.Fatalf("network devices = %d %s", s, b)
	}
	net := mustJSON(t, b)
	if net["dlna"] != true || net["airplay"] != false {
		t.Fatalf("discovery flags = %v", net)
	}
	rows := net["devices"].([]any)
	if len(rows) != 1 {
		t.Fatalf("network devices = %v", rows)
	}
	view := rows[0].(map[string]any)
	if view["kind"] != "dlna" || view["id"] != reg.UDN || view["device_key"] != reg.DeviceKey ||
		view["hw"] != node.DLNADeviceHW || view["enabled"] != false || view["online"] != true {
		t.Fatalf("network row = %v", view)
	}
	// Switching it on is the ordinary device activate call, the same one an ALSA card uses.
	s, b = doJSON(t, "POST", base+"/nodes/"+reg.NodeID+"/devices/"+node.DLNADeviceHW+"/activate",
		map[string]any{"enabled": true})
	if s != http.StatusOK {
		t.Fatalf("activate = %d %s", s, b)
	}
	if !waitTrue(t, func() bool { return playbackHas(t, base, reg.DeviceKey) }) {
		t.Fatal("enabled renderer never became a playback target")
	}
	if s, b = doJSON(t, "GET", base+"/devices/network", nil); s != http.StatusOK {
		t.Fatalf("network devices = %d %s", s, b)
	}
	net = mustJSON(t, b)
	if got := net["devices"].([]any)[0].(map[string]any); got["enabled"] != true {
		t.Fatalf("switch not reflected in the network list: %v", got)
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
	if playbackHas(t, base, reg.DeviceKey) {
		t.Fatal("revoked renderer still offered as a playback target")
	}
	// Revoking a device on the network is a trust decision, so the log has to say who did it.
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

// playbackHas reports whether the picker endpoint lists one device key.
func playbackHas(t *testing.T, base, deviceKey string) bool {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/playback/devices", nil)
	if s != http.StatusOK {
		t.Fatalf("playback devices = %d %s", s, b)
	}
	for _, dm := range jsonArray(t, b) {
		if dm["device_key"] == deviceKey {
			return true
		}
	}
	return false
}

// Playing to an output nobody enabled has to fail before anything is sent to the device, which
// is the difference between a refusal an operator can read and a silent speaker.
func TestDLNAPlayToUnenabledRendererIsRefused(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	if _, err := a.zat.EnableDLNA(time.Hour, t.TempDir()+"/dlna-ignored.json"); err != nil {
		t.Fatal(err)
	}
	reg, err := a.nodes.RegisterDLNA(node.DLNARenderer{
		NodeID:  "dlna-0f1e2d3c4b5a6978",
		UDN:     "uuid:deadbeef-0000-4000-8000-aaaabbbbcccc",
		Name:    "客厅功放",
		Address: "192.168.0.50:49152",
		AVTURL:  "http://192.168.0.50:49152/AVTransport/control",
		RCURL:   "http://192.168.0.50:49152/RenderingControl/control",
		Caps:    node.DLNACaps{Formats: []string{"lpcm"}, MaxRate: 192000},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.zat.SyncDLNA(reg)
	s, b := doJSON(t, "POST", base+"/nodes/"+reg.NodeID+"/play",
		map[string]any{"track_id": "trk-1", "device_key": reg.DeviceKey})
	if s == http.StatusOK {
		t.Fatalf("play to a disabled output was accepted: %d %s", s, b)
	}
	if code := mustJSON(t, b)["code"]; code != "device_not_activated" {
		t.Fatalf("error code = %v, body %s", code, b)
	}
}
