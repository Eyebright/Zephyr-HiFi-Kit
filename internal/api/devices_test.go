package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
)

func readDeviceEvent(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	var frame strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("event stream read: %v", err)
		}
		frame.WriteString(line)
		if line == "\n" {
			return frame.String()
		}
	}
}

func TestDeviceEventsRevisionAndReconnect(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	open := func(last string) (*http.Response, *bufio.Reader) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, "GET", base+"/devices/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Last-Event-ID", last)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("stream headers: %d %v", resp.StatusCode, resp.Header)
		}
		return resp, bufio.NewReader(resp.Body)
	}
	resp, reader := open("")
	first := readDeviceEvent(t, reader)
	if !strings.Contains(first, "event: devices\ndata: {}\n") {
		t.Fatalf("unexpected initial event: %q", first)
	}
	a.nodes.NotifyChanges()
	next := readDeviceEvent(t, reader)
	if next == first || !strings.Contains(next, "event: devices\ndata: {}\n") {
		t.Fatalf("revision did not change: %q", next)
	}
	last := strings.TrimPrefix(strings.Split(next, "\n")[0], "id: ")
	resp.Body.Close()
	resume, resumed := open(last)
	if frame := readDeviceEvent(t, resumed); frame != ": keepalive\n\n" {
		t.Fatalf("unchanged reconnect sent inventory invalidation: %q", frame)
	}
	resume.Body.Close()
	_, restarted := open("previous-process:0")
	if frame := readDeviceEvent(t, restarted); !strings.HasPrefix(frame, "id: "+a.deviceEpoch+":") {
		t.Fatalf("server restart did not reset revision: %q", frame)
	}
}

func TestDeviceEventsRequireScopeAndCloseOnRevocation(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	pairingGate(a)
	client := newLANClient(t, a)
	if w := client.call("GET", "/devices/events", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous stream = %d", w.Code)
	}
	if w := client.send("GET", "/devices/events", "", func(r *http.Request) { r.Header.Set("Origin", "https://foreign.invalid") }); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin stream = %d", w.Code)
	}
	pairAndApprove(t, base, client)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.10.30:50000"
		a.Handler().ServeHTTP(w, r)
	}))
	defer proxy.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", proxy.URL+"/api/v1/devices/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range client.cookies {
		req.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("paired stream = %d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	readDeviceEvent(t, reader)
	grants, _ := a.play.views()
	if len(grants) != 1 || !a.play.revokeGrant(grants[0].ID) {
		t.Fatal("revoke failed")
	}
	if frame := readDeviceEvent(t, reader); frame != "event: access\ndata: {}\n\n" {
		t.Fatalf("revoked stream did not stop: %q", frame)
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		t.Fatalf("revoked stream remains open: %v", err)
	}
}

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
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid+"/devices/hw:2,0/volume-mode", map[string]any{"mode": "fixed"}); s != 200 {
		t.Fatalf("volume mode fixed: %d %s", s, b)
	}
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid+"/devices/hw:2,0/volume-mode", map[string]any{"mode": "strict"}); s != 200 {
		t.Fatalf("volume mode strict: %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/nodes/"+nid+"/devices", nil)
	for _, d := range mustJSON(t, b)["devices"].([]any) {
		m := d.(map[string]any)
		if m["hw"] == "hw:2,0" && m["volume_mode"] != "strict" {
			t.Fatalf("volume_mode not persisted: %s", b)
		}
	}
	if s, b := doJSON(t, "PATCH", base+"/nodes/"+nid+"/devices/hw:2,0/volume-mode", map[string]any{"mode": "loud"}); s != 400 {
		t.Fatalf("unknown volume mode expected 400, got %d %s", s, b)
	}
}

// TestNodeDeviceListHidesNetworkOutputs pins the console's 输出设备 presentation rule: a node's
// own list is its local sound cards. AirPlay speakers and registered DLNA renderers share
// node_devices with the cards — the playback router, the per-hw activate switch and the network
// devices page all read those rows directly — so the filter is presentation-only: the rows must
// stay in storage, the switches must keep working, and GET /devices/network must keep listing them.
func TestNodeDeviceListHidesNetworkOutputs(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)
	if err := a.nodes.SyncDevices(node.LocalNodeID, map[string]string{
		"hw:0,0": "Built-in DAC", "hw:0,3": "HDMI",
	}); err != nil {
		t.Fatal(err)
	}
	reg, err := a.nodes.RegisterDLNA(node.DLNARenderer{
		NodeID:  "dlna-0f1e2d3c4b5a0001",
		UDN:     "uuid:deadbeef-0000-4000-8000-aaaabbbb0001",
		Name:    "客厅功放",
		Address: "192.168.0.51:49152",
		AVTURL:  "http://192.168.0.51:49152/AVTransport/control",
		RCURL:   "http://192.168.0.51:49152/RenderingControl/control",
		Caps:    node.DLNACaps{Formats: []string{"lpcm"}, MaxRate: 192000, Gapless: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	listed := func(id string) map[string]bool {
		t.Helper()
		s, b := doJSON(t, "GET", base+"/nodes/"+id+"/devices", nil)
		if s != http.StatusOK {
			t.Fatalf("devices for %s = %d %s", id, s, b)
		}
		got := map[string]bool{}
		for _, item := range mustJSON(t, b)["devices"].([]any) {
			got[item.(map[string]any)["hw"].(string)] = true
		}
		return got
	}
	stored := func(id string) map[string]bool {
		t.Helper()
		rows, err := a.nodes.Devices(id)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, d := range rows {
			got[d.HW] = d.Enabled
		}
		return got
	}

	local := listed(node.LocalNodeID)
	if local[sp.ID] {
		t.Fatalf("the AirPlay speaker is still in the local 输出设备 list: %v", local)
	}
	if !local["hw:0,0"] || !local["hw:0,3"] {
		t.Fatalf("a local sound card was filtered away: %v", local)
	}
	renderer := listed(reg.NodeID)
	if renderer[node.DLNADeviceHW] {
		t.Fatalf("the renderer's upnp row is still in its 输出设备 list: %v", renderer)
	}
	rows := stored(node.LocalNodeID)
	if _, ok := rows[sp.ID]; !ok {
		t.Fatal("the speaker row is gone from node_devices: the filter must be presentation-only")
	}
	if _, ok := stored(reg.NodeID)[node.DLNADeviceHW]; !ok {
		t.Fatal("the renderer's device row is gone from node_devices")
	}

	// The per-hw switch is what the network page and the playback router act through, and it
	// addresses the storage rather than the list, so a filtered-away row must still flip.
	s, b := doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/devices/"+sp.ID+"/activate",
		map[string]any{"enabled": true})
	if s != http.StatusOK {
		t.Fatalf("activate speaker = %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/nodes/"+reg.NodeID+"/devices/"+node.DLNADeviceHW+"/activate",
		map[string]any{"enabled": true})
	if s != http.StatusOK {
		t.Fatalf("activate renderer = %d %s", s, b)
	}
	if rows := stored(node.LocalNodeID); !rows[sp.ID] {
		t.Fatalf("the switch did not flip the speaker row: %v", rows)
	}
	if rows := stored(reg.NodeID); !rows[node.DLNADeviceHW] {
		t.Fatalf("the switch did not flip the renderer row: %v", rows)
	}
	// And the 播放设备管理 page, which reads the same rows, still lists both.
	if !networkHas(t, base, sp.ID) || !networkHas(t, base, node.DLNADeviceHW) {
		t.Fatal("the network devices page lost a filtered output")
	}
}

// TestDeviceEventsPlaybackHint proves the transport hint rides the inventory trunk:
// a queue write bumps the playback watch and the open stream emits an "event: playback"
// frame (payload-less, un-idenced), and a reconnect into the same generation resyncs
// once with that hint instead of sitting on keepalives — while the untouched-reconnect
// keepalive contract stays pinned by TestDeviceEventsRevisionAndReconnect.
func TestDeviceEventsPlaybackHint(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "pb-ep")
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('pbsrc','localhost','PB','/pb',1,'local')`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"pa", "pb"} {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable)
			VALUES(?,'pbsrc',?,?,?,?,?,2000,1,1)`, id, "/pb/"+id+".wav", id+".wav", id, "Band", "Album"); err != nil {
			t.Fatal(err)
		}
	}
	open := func(last string) (*http.Response, *bufio.Reader) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		req, err := http.NewRequestWithContext(ctx, "GET", base+"/devices/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Last-Event-ID", last)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		if resp.StatusCode != 200 {
			t.Fatalf("stream status: %d", resp.StatusCode)
		}
		return resp, bufio.NewReader(resp.Body)
	}
	_, reader := open("")
	first := readDeviceEvent(t, reader)
	if !strings.Contains(first, "event: devices") {
		t.Fatalf("unexpected initial event: %q", first)
	}
	lastDev := strings.TrimPrefix(strings.Split(first, "\n")[0], "id: ")
	if s, b := doJSON(t, "PUT", base+"/nodes/"+nodeID+"/queue", map[string]any{"track_ids": []string{"pa", "pb"}, "position": 1}); s != http.StatusOK {
		t.Fatalf("queue write: %d %s", s, b)
	}
	// The queue write may ride the inventory revision too, and devices frames
	// outrank hints in the same pass: read until the first id-less playback hint.
	var hint string
	for i := 0; i < 4; i++ {
		hint = readDeviceEvent(t, reader)
		if strings.Contains(hint, "event: playback") {
			break
		}
		if !strings.Contains(hint, "event: devices") {
			t.Fatalf("neither hint nor expected resync: %q", hint)
		}
		lastDev = strings.TrimPrefix(strings.Split(hint, "\n")[0], "id: ")
	}
	if !strings.Contains(hint, "event: playback") {
		t.Fatalf("queue write did not surface a playback hint: %q", hint)
	}
	if strings.Contains(hint, "id: ") {
		t.Fatalf("transport hint must not carry a resumable id: %q", hint)
	}
	// Resuming at the current revision skips the devices resync and opens straight on
	// the catch-up hint: the console's bar re-reads once the trunk reopens, instead of
	// waiting out the fallback poll.
	_, resumed := open(lastDev)
	if frame := readDeviceEvent(t, resumed); !strings.Contains(frame, "event: playback") {
		t.Fatalf("reconnect after real transport movement must resync: %q", frame)
	}
}
