package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"hifihub/server/internal/localaudio"
)

func TestPlaybackDeviceAPIValidation(t *testing.T) {
	base := setup(t, "dev")
	nid := registerNode(t, base, "dev-api-target")
	otherID := registerNode(t, base, "dev-api-other")
	deviceKey := nid + "::default"

	s, b := doJSON(t, "GET", base+"/playback/devices", nil)
	if s != 200 {
		t.Fatalf("list playback devices: %d %s", s, b)
	}
	var devs []map[string]any
	if err := json.Unmarshal(b, &devs); err != nil {
		t.Fatalf("bad playback devices json: %s (%v)", b, err)
	}
	var local map[string]any
	remote := devs[:0]
	for _, d := range devs {
		if d["local"] == true {
			local = d
		} else {
			remote = append(remote, d)
		}
	}
	if len(remote) != 0 {
		t.Fatalf("offline registry must be an empty array: %s", b)
	}
	// The server's own outputs are the enumerated ones, so what this asserts
	// depends on the test host's audio: an empty enumeration must offer nothing, and
	// a machine that has outputs offers none of them until an operator switches one
	// on. Detecting a card is not choosing it.
	list, _ := localaudio.Devices()
	if len(list) == 0 {
		if local != nil {
			t.Fatalf("local device must be absent when nothing enumerated: %s", b)
		}
	} else {
		if local != nil {
			t.Fatalf("an output nobody activated is offered: %s", b)
		}
		hw := url.PathEscape(list[0].ID)
		if s, b := doJSON(t, "POST", base+"/nodes/local/devices/"+hw+"/activate", map[string]any{"enabled": true}); s != 200 {
			t.Fatalf("activate %q: %d %s", list[0].ID, s, b)
		}
		s, b = doJSON(t, "GET", base+"/playback/devices", nil)
		if s != 200 {
			t.Fatalf("list after activating: %d %s", s, b)
		}
		local = nil
		if err := json.Unmarshal(b, &devs); err != nil {
			t.Fatalf("bad playback devices json: %s (%v)", b, err)
		}
		for _, d := range devs {
			if d["local"] == true {
				local = d
			}
		}
		if local == nil || local["node_id"] != "local" || local["online"] != true || local["present"] != true {
			t.Fatalf("activated local device missing: %s", b)
		}
		if local["hw"] != list[0].ID {
			t.Fatalf("activated device = %v, want the enumerated %q", local["hw"], list[0].ID)
		}
	}

	invalid := "not-a-device-key"
	crossNode := otherID + "::default"
	cases := []struct {
		method, path string
		body         any
		wantStatus   int
		wantCode     string
	}{
		{"GET", "/nodes/" + nid + "/queue?device_key=" + url.QueryEscape(invalid), nil, 400, "invalid_playback_device"},
		{"GET", "/nodes/" + nid + "/queue?device_key=" + url.QueryEscape(crossNode), nil, 400, "invalid_playback_device"},
		{"GET", "/nodes/" + nid + "/queue?device_key=" + url.QueryEscape(deviceKey), nil, 409, "zat_not_connected"},
		{"POST", "/nodes/" + nid + "/play", map[string]any{"track_id": "missing", "device_key": invalid}, 400, "invalid_playback_device"},
		{"POST", "/nodes/" + nid + "/play", map[string]any{"track_id": "missing", "device_key": deviceKey}, 409, "zat_not_connected"},
		{"POST", "/nodes/" + nid + "/stop?device_key=" + url.QueryEscape(invalid), nil, 400, "invalid_playback_device"},
		{"POST", "/nodes/" + nid + "/pause?device_key=" + url.QueryEscape(invalid), nil, 400, "invalid_playback_device"},
		{"POST", "/nodes/" + nid + "/volume", map[string]any{"volume": 40, "device_key": invalid}, 400, "invalid_playback_device"},
		{"PUT", "/nodes/" + nid + "/queue", map[string]any{"track_ids": []string{}, "device_key": invalid}, 400, "invalid_playback_device"},
		{"PUT", "/nodes/" + nid + "/sleep", map[string]any{"minutes": 15, "device_key": invalid}, 400, "invalid_playback_device"},
		{"DELETE", "/nodes/" + nid + "/sleep?device_key=" + url.QueryEscape(invalid), nil, 400, "invalid_playback_device"},
		{"POST", "/nodes/" + nid + "/device", map[string]any{"device": "default", "device_key": invalid}, 400, "invalid_playback_device"},
	}
	for _, tc := range cases {
		s, b := doJSON(t, tc.method, base+tc.path, tc.body)
		if s != tc.wantStatus {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, s, b)
		}
		if got := mustJSON(t, b)["code"]; got != tc.wantCode {
			t.Fatalf("%s %s code=%v want %s: %s", tc.method, tc.path, got, tc.wantCode, b)
		}
	}
}

// TestNodeDeviceRegistry covers seeding, admin gating and rename validation.
func TestNodeDeviceRegistry(t *testing.T) {
	base := setup(t, "dev")
	nid := registerNode(t, base, "dev-reg")

	s, b := doJSON(t, "GET", base+"/nodes/"+nid+"/devices", nil)
	if s != 200 {
		t.Fatalf("list devices: %d %s", s, b)
	}
	devs := mustJSON(t, b)["devices"].([]any)
	if len(devs) != 1 || devs[0].(map[string]any)["hw"] != "default" || devs[0].(map[string]any)["enabled"] != true {
		t.Fatalf("expected seeded enabled default device: %s", b)
	}

	origin := strings.TrimSuffix(base, "/api/v1")
	fresh := &http.Client{}
	req, _ := http.NewRequest("POST", base+"/nodes/"+nid+"/devices/hw:2,0/activate", strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	resp, err := fresh.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("activate without admin expected 401, got %d", resp.StatusCode)
	}

	if s, b := doJSON(t, "POST", base+"/nodes/"+nid+"/devices/hw:2,0/activate", map[string]any{"enabled": true}); s != 200 {
		t.Fatalf("activate: %d %s", s, b)
	}
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid+"/devices/hw:2,0", map[string]any{"name": "客厅 DAC"}); s != 200 {
		t.Fatalf("rename: %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/nodes/"+nid+"/devices", nil)
	devs = mustJSON(t, b)["devices"].([]any)
	var renamed map[string]any
	for _, d := range devs {
		m := d.(map[string]any)
		if m["hw"] == "hw:2,0" {
			renamed = m
		}
	}
	if renamed == nil || renamed["name"] != "客厅 DAC" || renamed["enabled"] != true || renamed["present"] != false {
		t.Fatalf("renamed device wrong: %s", b)
	}
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid+"/devices/hw:2,0", map[string]any{"name": strings.Repeat("x", 41)}); s != 400 {
		t.Fatalf("overlong name expected 400, got %d %s", s, b)
	}
	if s, b := doJSON(t, "POST", base+"/nodes/"+nid+"/devices/hw:2,0/activate", map[string]any{"enabled": false}); s != 200 {
		t.Fatalf("deactivate: %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/nodes/"+nid+"/devices", nil)
	for _, d := range mustJSON(t, b)["devices"].([]any) {
		m := d.(map[string]any)
		if m["hw"] == "hw:2,0" && m["enabled"] != false {
			t.Fatalf("deactivate not persisted: %s", b)
		}
	}
}
