package api

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/server/internal/zatserver"
)

// apiSpeaker is one browse answer the registry accepts: an address, a port, and the advertised fields
// the sidecar command line is later built from.
func apiSpeaker() airplay.Speaker {
	return airplay.Speaker{
		ID: "airplay:00:11:32:0a:1b:2c", Name: "客厅 HomePod", Address: "192.168.0.31", Port: 7000,
		Host: "mm0011320a1b2c.local", Model: "AudioAccessory5,1", AirPlay2: true,
		Text:    []string{"deviceid=00:11:32:0a:1b:2c", "features=0,4"},
		RAOP:    airplay.RAOPFields{ET: "raw,rsa", MD: "0,1", AM: "AudioAccessory5,1", CN: "0,1"},
		MaxRate: 44100, Formats: []string{"pcm_s16le"},
	}
}

// apiSecuredSpeaker is the other receiver the console needs words for: a legacy RAOP device that asks for
// a passcode, which is why pairing state and password state are two separate columns.
func apiSecuredSpeaker() airplay.Speaker {
	sp := apiSpeaker()
	sp.ID = "airplay:00:11:32:00:00:09"
	sp.Name = "书房 Soundbar"
	sp.Host = "mm001132000009.local"
	sp.Address = "192.168.0.9"
	sp.Model = "Soundbar"
	sp.AirPlay2 = false
	sp.Text = nil
	sp.RAOP = airplay.RAOPFields{ET: "raw", MD: "0", AM: "Soundbar", CN: "1", PW: "1"}
	return sp
}

// registerSpeakers files rows the way a browse pass would, without needing a network: what these tests
// cover is the registry-to-console contract, and discovery has its own suite.
func registerSpeakers(t *testing.T, a *API, list ...airplay.Speaker) {
	t.Helper()
	for _, sp := range list {
		if err := a.nodes.RegisterAirPlay(sp); err != nil {
			t.Fatal(err)
		}
	}
}

// airPlayPayload reads the device-management list, returning the body as well because several assertions
// are about what the body must not contain.
func airPlayPayload(t *testing.T, base string) (map[string]any, []byte) {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/airplay/devices", nil)
	if s != http.StatusOK {
		t.Fatalf("airplay list = %d %s", s, b)
	}
	return mustJSON(t, b), b
}

// networkPayload reads the merged 播放设备管理 list.
func networkPayload(t *testing.T, base string) (map[string]any, []byte) {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/devices/network", nil)
	if s != http.StatusOK {
		t.Fatalf("network devices = %d %s", s, b)
	}
	return mustJSON(t, b), b
}

// rowFor picks one row out of a device array by its hw column, which is the speaker id in both lists.
func rowFor(t *testing.T, body []byte, key, hw string) map[string]any {
	t.Helper()
	list, ok := mustJSON(t, body)[key].([]any)
	if !ok {
		t.Fatalf("no %q array in %s", key, body)
	}
	for _, item := range list {
		if row, ok := item.(map[string]any); ok && row["hw"] == hw {
			return row
		}
	}
	t.Fatalf("no %s row for %s in %s", key, hw, body)
	return nil
}

// networkHas reports whether the merged list still carries one speaker, which is what a removal and a
// dismissal both have to change.
func networkHas(t *testing.T, base, hw string) bool {
	t.Helper()
	s, b := doJSON(t, "GET", base+"/devices/network", nil)
	if s != http.StatusOK {
		t.Fatalf("network devices = %d %s", s, b)
	}
	for _, item := range mustJSON(t, b)["devices"].([]any) {
		if row, ok := item.(map[string]any); ok && row["hw"] == hw {
			return true
		}
	}
	return false
}

// assertNoSecret is the check the whole sealing design exists for: pairing material that reaches a console
// response ends up in every access log and browser cache between here and the operator.
func assertNoSecret(t *testing.T, body []byte, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if bytes.Contains(body, []byte(secret)) || bytes.Contains(body, []byte(strings.ToLower(secret))) {
			t.Fatalf("response leaked credential material: %s", body)
		}
	}
}

func TestAirPlayAPIWithoutTheDiscoveryLoop(t *testing.T) {
	base, _, _, _ := setupFullAPI(t, "dev")
	got, body := airPlayPayload(t, base)
	if got["enabled"] != false {
		t.Fatalf("enabled = %v with the loop off", got["enabled"])
	}
	// An empty list is not an answer a Windows operator can act on; the reason is, and it travels in the
	// same payload so the card that would hold the switch can explain the missing switch.
	if got["reason"] == "" || got["reason"] == nil {
		t.Fatalf("no reason for an unusable AirPlay: %s", body)
	}
	if got["supported"] != localaudio.RemoteSupported {
		t.Fatalf("supported = %v, platform supports a remote output = %v", got["supported"], localaudio.RemoteSupported)
	}
	if len(got["candidates"].([]any)) != 0 || len(got["devices"].([]any)) != 0 {
		t.Fatalf("loop-off lists = %s", body)
	}
	if got["last_pass"] != float64(0) {
		t.Fatalf("last_pass = %v before any browse", got["last_pass"])
	}
	// A search and a dismissal both belong to the loop, so they refuse rather than answering with an
	// empty list that reads as "nobody is home".
	s, b := doJSON(t, "POST", base+"/airplay/search", map[string]any{})
	if s != http.StatusServiceUnavailable {
		t.Fatalf("search with the loop off = %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/airplay/devices/airplay:00:11:32:0a:1b:2c/ignore", map[string]any{})
	if s != http.StatusServiceUnavailable {
		t.Fatalf("ignore with the loop off = %d %s", s, b)
	}
}

// TestAirPlayAPIListsRegisteredSpeakersWithTheLoopOff covers the case the switch exists for: rows outlive
// the discovery loop, and the console keeps showing them — switched off, and with no secret in the body —
// even on a build that cannot drive one.
func TestAirPlayAPIListsRegisteredSpeakersWithTheLoopOff(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	open, secured := apiSpeaker(), apiSecuredSpeaker()
	registerSpeakers(t, a, open, secured)
	blob := strings.Repeat("AB", 96)
	if err := a.nodes.SetAirPlayCredential(secured.ID, airplay.CredentialAuth, blob); err != nil {
		t.Fatal(err)
	}
	if err := a.nodes.SetAirPlayPassword(secured.ID, "9F2A4821q"); err != nil {
		t.Fatal(err)
	}

	got, body := airPlayPayload(t, base)
	if got["enabled"] != false || len(got["candidates"].([]any)) != 0 {
		t.Fatalf("loop-off list = %s", body)
	}
	if len(got["devices"].([]any)) != 2 {
		t.Fatalf("devices = %v", got["devices"])
	}
	row := rowFor(t, body, "devices", open.ID)
	if row["enabled"] != false || row["online"] != true {
		t.Fatalf("a discovered speaker registered itself as playable: %v", row)
	}
	if row["device_key"] != node.LocalNodeID+"::"+open.ID || row["reported_name"] != open.Name {
		t.Fatalf("identity = %v", row)
	}
	if row["address"] != open.Address || row["port"] != float64(open.Port) || row["airplay2"] != true {
		t.Fatalf("sighting = %v", row)
	}
	if row["max_rate"] != float64(44100) || len(row["formats"].([]any)) != 1 {
		t.Fatalf("capabilities = %v", row)
	}
	if _, found := row["secured"]; found {
		t.Fatalf("an open receiver reports a passcode demand: %v", row)
	}
	paired := rowFor(t, body, "devices", secured.ID)
	if paired["secured"] != true || paired["has_credential"] != true ||
		paired["credential_kind"] != airplay.CredentialAuth || paired["has_password"] != true {
		t.Fatalf("pairing state did not reach the console: %v", paired)
	}
	assertNoSecret(t, body, blob, "9F2A4821q")

	// The merged list is what 播放设备管理 renders, and a speaker has to appear there with the same switch
	// semantics as a sound card: the host's node id, the speaker id as hw.
	net, netBody := networkPayload(t, base)
	if net["airplay"] != false || net["dlna"] != false {
		t.Fatalf("discovery flags = %v", net)
	}
	if net["airplay_reason"] != got["reason"] {
		t.Fatalf("merged list lost the probe verdict: %v vs %v", net["airplay_reason"], got["reason"])
	}
	view := rowFor(t, netBody, "devices", secured.ID)
	if view["kind"] != "airplay" || view["registered"] != true || view["node_id"] != node.LocalNodeID ||
		view["id"] != secured.ID || view["enabled"] != false {
		t.Fatalf("merged row = %v", view)
	}
	if view["has_credential"] != true || view["credential_kind"] != airplay.CredentialAuth ||
		view["has_password"] != true {
		t.Fatalf("merged row dropped the pairing state: %v", view)
	}
	assertNoSecret(t, netBody, blob, "9F2A4821q")

	// Found is not chosen: the picker must not offer it, and playing to it must name the switch.
	key := node.LocalNodeID + "::" + secured.ID
	if playbackHas(t, base, key) {
		t.Fatal("unenabled speaker offered as a playback target")
	}
	s, b := doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/play",
		map[string]any{"track_id": "trk-1", "device_key": key})
	if s == http.StatusOK {
		t.Fatalf("play to a switched-off speaker was accepted: %s", b)
	}
	if code := mustJSON(t, b)["code"]; code != "device_not_activated" {
		t.Fatalf("error code = %v, body %s", code, b)
	}
}

// TestAirPlayAPIRefusesPairingWithoutAService is the platform answer in its most useful shape: every
// control the ceremony needs says the same thing, and none of them starts a process.
func TestAirPlayAPIRefusesPairingWithoutAService(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)

	s, b := doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair", map[string]any{})
	if s != http.StatusServiceUnavailable {
		t.Fatalf("pair with no pairer = %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/airplay/devices/"+sp.ID+"/pair", nil)
	if s != http.StatusOK {
		t.Fatalf("pairing status = %d %s", s, b)
	}
	got := mustJSON(t, b)
	if got["job"] != nil {
		t.Fatalf("a server that never paired reports a job: %v", got["job"])
	}
	if got["has_credential"] != false {
		t.Fatalf("unpaired speaker reads as paired: %v", got)
	}
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair/pin", map[string]any{"pin": "1234"})
	if s != http.StatusNotFound {
		t.Fatalf("PIN with no job = %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair/cancel", map[string]any{})
	if s != http.StatusOK {
		t.Fatalf("cancel with no job = %d %s", s, b)
	}
	if mustJSON(t, b)["cancelled"] != false {
		t.Fatalf("cancel claimed to stop a job that did not exist: %s", b)
	}
}

func TestAirPlayAPISecrets(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSecuredSpeaker()
	registerSpeakers(t, a, sp)

	// Surrounding spaces are what a paste off a receiver's display looks like.
	s, b := doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/password", map[string]any{"password": "  9F2A4821q  "})
	if s != http.StatusOK {
		t.Fatalf("set password = %d %s", s, b)
	}
	got := mustJSON(t, b)
	if got["ok"] != true || got["has_password"] != true {
		t.Fatalf("set answer = %v", got)
	}
	_, body := airPlayPayload(t, base)
	if rowFor(t, body, "devices", sp.ID)["has_password"] != true {
		t.Fatalf("badge did not follow the save: %s", body)
	}
	assertNoSecret(t, body, "9F2A4821q")

	// The bounds are the ones a command line needs, and they read as the operator's mistake rather than a
	// server fault.
	for _, tc := range []struct{ name, value string }{
		{"over-long", strings.Repeat("长", 60)},
		{"control-characters", "1234\nACTION=STOP"},
	} {
		s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/password", map[string]any{"password": tc.value})
		if s != http.StatusBadRequest {
			t.Errorf("%s = %d %s", tc.name, s, b)
			continue
		}
		if code := mustJSON(t, b)["code"]; code != "airplay_password_invalid" {
			t.Errorf("%s code = %v, body %s", tc.name, code, b)
		}
	}

	s, b = doJSON(t, "POST", base+"/airplay/devices/airplay:00:11:32:ff:ff:ff/password",
		map[string]any{"password": "1234"})
	if s != http.StatusNotFound {
		t.Fatalf("password for an unknown speaker = %d %s", s, b)
	}
	msg, _ := mustJSON(t, b)["message"].(string)
	if !strings.Contains(msg, "该音箱不在设备列表中") {
		t.Fatalf("unknown speaker wording = %q", msg)
	}

	// An empty value clears, which is what a receiver whose passcode was removed needs: the next session
	// must not keep offering a code the device no longer accepts.
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/password", map[string]any{"password": ""})
	if s != http.StatusOK || mustJSON(t, b)["has_password"] != false {
		t.Fatalf("clear password = %d %s", s, b)
	}
	_, body = airPlayPayload(t, base)
	if _, found := rowFor(t, body, "devices", sp.ID)["has_password"]; found {
		t.Fatalf("cleared passcode still shows: %s", body)
	}

	if err := a.nodes.SetAirPlayCredential(sp.ID, airplay.CredentialSecret, strings.Repeat("9e", 24)); err != nil {
		t.Fatal(err)
	}
	s, b = doJSON(t, "DELETE", base+"/airplay/devices/"+sp.ID+"/credential", nil)
	if s != http.StatusOK {
		t.Fatalf("clear credential = %d %s", s, b)
	}
	_, body = airPlayPayload(t, base)
	row := rowFor(t, body, "devices", sp.ID)
	if row["has_credential"] == true {
		t.Fatalf("the 已配对 badge survived the clearing: %v", row)
	}
	if kind, ok := row["credential_kind"]; ok && kind != "" {
		t.Fatalf("a cleared credential kept its kind: %v", row)
	}
	s, b = doJSON(t, "DELETE", base+"/airplay/devices/airplay:00:11:32:ff:ff:ff/credential", nil)
	if s != http.StatusNotFound {
		t.Fatalf("clearing an unknown speaker = %d %s", s, b)
	}
}

// TestAirPlayAPICompatSwitch covers the operator path of compatibility mode: the console flips
// the stored choice, both device lists show it, a browse pass cannot reset it, and an unknown
// speaker is refused exactly like the passcode endpoint refuses one.
func TestAirPlayAPICompatSwitch(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)

	s, b := doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/compat", map[string]any{"enabled": true})
	if s != http.StatusOK || mustJSON(t, b)["compat"] != true {
		t.Fatalf("enable compat = %d %s", s, b)
	}
	_, body := networkPayload(t, base)
	view := rowFor(t, body, "devices", sp.ID)
	if view["compat"] != true {
		t.Fatalf("merged row did not follow the switch: %v", view)
	}
	// The native flag the console uses to refuse the button travels on the same row.
	if view["airplay2"] != true {
		t.Fatalf("merged row lost the service-class flag: %v", view)
	}
	if _, body = airPlayPayload(t, base); rowFor(t, body, "devices", sp.ID)["compat"] != true {
		t.Fatalf("speaker list did not follow: %s", body)
	}
	// A sighting of the same speaker must not release the operator's choice.
	registerSpeakers(t, a, sp)
	_, body = networkPayload(t, base)
	if rowFor(t, body, "devices", sp.ID)["compat"] != true {
		t.Fatal("discovery reset the compatibility switch")
	}

	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/compat", map[string]any{"enabled": false})
	if s != http.StatusOK || mustJSON(t, b)["compat"] != false {
		t.Fatalf("disable compat = %d %s", s, b)
	}
	_, body = networkPayload(t, base)
	if rowFor(t, body, "devices", sp.ID)["compat"] == true {
		t.Fatal("the badge survived the switch-off")
	}

	s, b = doJSON(t, "POST", base+"/airplay/devices/airplay:00:11:32:ff:ff:ff/compat", map[string]any{"enabled": true})
	if s != http.StatusNotFound {
		t.Fatalf("compat for an unknown speaker = %d %s", s, b)
	}
}

// TestAirPlayAPIForgetRunsThroughTheOrdinarySwitch checks the claim this design rests on: an AirPlay
// speaker is a device of the host node, so the same activate endpoint that switches on an ALSA card
// switches it on, and removal takes both rows with it.
func TestAirPlayAPIForgetRunsThroughTheOrdinarySwitch(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)
	key := node.LocalNodeID + "::" + sp.ID

	s, b := doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/devices/"+sp.ID+"/activate",
		map[string]any{"enabled": true})
	if s != http.StatusOK {
		t.Fatalf("activate = %d %s", s, b)
	}
	_, body := networkPayload(t, base)
	if rowFor(t, body, "devices", sp.ID)["enabled"] != true {
		t.Fatalf("the switch did not reach the speaker row: %s", body)
	}
	// With no usable sidecar the output is never registered, so the picker does not offer the speaker on
	// any platform. A device that can be listed but not fed must not look selectable.
	if !localaudio.RemoteSupported && playbackHas(t, base, key) {
		t.Fatal("an unsupported platform offered an AirPlay output")
	}

	s, b = doJSON(t, "DELETE", base+"/airplay/devices/"+sp.ID, nil)
	if s != http.StatusOK {
		t.Fatalf("forget = %d %s", s, b)
	}
	if mustJSON(t, b)["removed"] != true {
		t.Fatalf("forget answer = %s", b)
	}
	if _, err := a.nodes.GetAirPlay(sp.ID); err == nil {
		t.Fatal("speaker row survived the removal")
	}
	rows, err := a.nodes.Devices(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rows {
		if d.HW == sp.ID {
			t.Fatal("output row survived the removal")
		}
	}
	if networkHas(t, base, sp.ID) {
		t.Fatal("a removed speaker is still listed")
	}
	// Removal is idempotent in the operator's words: the second delete says the device is not there
	// rather than reporting a server fault for a page that was open twice.
	s, b = doJSON(t, "DELETE", base+"/airplay/devices/"+sp.ID, nil)
	if s != http.StatusNotFound {
		t.Fatalf("second forget = %d %s", s, b)
	}
}

// writeCLIAirPlayStub drops an executable that answers the version check with the pinned release and then
// runs body, which is how one test covers enable → probe → pair → store without a real receiver.
func writeCLIAirPlayStub(t *testing.T, dir, body string) string {
	t.Helper()
	if !localaudio.RemoteSupported {
		t.Skip("the sidecar is a POSIX script, and this platform refuses AirPlay whatever it finds")
	}
	binDir := filepath.Join(dir, "sidecar")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$1\" = \"--check\" ]; then echo \"cliairplay v" + airplay.MinVersion +
		" check\"; exit 0; fi\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(binDir, airplay.BinaryName), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir
}

// enableAirPlay turns the feature on against a stub that prints one credential line, which is the only way
// past the 503 refusals at this layer.
func enableAirPlay(t *testing.T, a *API, dir string) {
	t.Helper()
	script := `echo "Enter PIN: "; echo "Credentials: ` + strings.Repeat("EF", 96) + `"`
	if _, err := a.zat.EnableAirPlay(zatserver.AirPlayConfig{
		Interval:     time.Hour,
		IgnorePath:   filepath.Join(dir, "airplay-ignored.json"),
		SidecarDir:   writeCLIAirPlayStub(t, dir, script),
		IdentitySeed: "test-server",
		ClientName:   "Zephyr HiFi Kit",
	}); err != nil {
		t.Fatal(err)
	}
}

// TestAirPlayAPIWithASidecar covers the half of the surface the platform gate hides: once a usable binary
// is found, the switch makes the speaker selectable and switching it back off takes that away again.
func TestAirPlayAPIWithASidecar(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	enableAirPlay(t, a, dir)
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)

	got, body := airPlayPayload(t, base)
	if got["enabled"] != true || got["supported"] != true {
		t.Fatalf("enabled list = %s", body)
	}
	// A usable sidecar has nothing to complain about, and the key is omitempty: the absence of a
	// reason is the clean verdict, the same way the console reads it.
	if reason, found := got["reason"]; found && reason != "" {
		t.Fatalf("probe verdict on a usable binary = %v / %v", reason, got["version"])
	}
	if got["version"] != airplay.MinVersion {
		t.Fatalf("probe version = %v, want %v", got["version"], airplay.MinVersion)
	}

	// A search is accepted at once (202) and the round runs in the background — the two-stage
	// handshake. The completion timestamp, not the request having waited, is the proof the round
	// landed; the console reads it from the merged list once the devices event announces it.
	s, b := doJSON(t, "POST", base+"/airplay/search", map[string]any{})
	if s != http.StatusAccepted {
		t.Fatalf("search = %d %s", s, b)
	}
	deadline := time.Now().Add(15 * time.Second)
	for a.airPlayService().LastPass() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if a.airPlayService().LastPass() == 0 {
		t.Fatal("the accepted search never completed its round")
	}

	key := node.LocalNodeID + "::" + sp.ID
	s, b = doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/devices/"+sp.ID+"/activate",
		map[string]any{"enabled": true})
	if s != http.StatusOK {
		t.Fatalf("activate = %d %s", s, b)
	}
	if !waitTrue(t, func() bool { return playbackHas(t, base, key) }) {
		t.Fatal("a switched-on speaker with a usable sidecar never became a playback target")
	}
	s, b = doJSON(t, "POST", base+"/nodes/"+node.LocalNodeID+"/devices/"+sp.ID+"/activate",
		map[string]any{"enabled": false})
	if s != http.StatusOK {
		t.Fatalf("deactivate = %d %s", s, b)
	}
	if !waitTrue(t, func() bool { return !playbackHas(t, base, key) }) {
		t.Fatal("switching a speaker off left it selectable")
	}
}

// TestAirPlayAPIPairingStoresWhatTheConsoleCanSee is the ceremony end to end against the stub: the job is
// polled, the credential lands on the row, and no response along the way carries the material.
func TestAirPlayAPIPairingStoresWhatTheConsoleCanSee(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	enableAirPlay(t, a, dir)
	sp := apiSpeaker()
	registerSpeakers(t, a, sp)
	blob := strings.Repeat("EF", 96)

	s, b := doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair", map[string]any{"mode": airplay.PairHomeKit})
	if s != http.StatusAccepted {
		t.Fatalf("pair = %d %s", s, b)
	}
	if job := mustJSON(t, b); job["speaker"] != sp.ID || job["mode"] != airplay.PairHomeKit {
		t.Fatalf("job answer = %v", job)
	}
	assertNoSecret(t, b, blob)

	// The pairing writes back to the row, and the badge has to follow without a reload.
	if !waitTrue(t, func() bool {
		_, body := airPlayPayload(t, base)
		return rowFor(t, body, "devices", sp.ID)["has_credential"] == true
	}) {
		t.Fatal("the credential a pairing printed never reached the speaker row")
	}
	_, body := airPlayPayload(t, base)
	row := rowFor(t, body, "devices", sp.ID)
	if row["credential_kind"] != airplay.CredentialAuth {
		t.Fatalf("credential kind = %v", row["credential_kind"])
	}
	assertNoSecret(t, body, blob)
	s, b = doJSON(t, "GET", base+"/airplay/devices/"+sp.ID+"/pair", nil)
	if s != http.StatusOK || mustJSON(t, b)["has_credential"] != true {
		t.Fatalf("pairing status = %d %s", s, b)
	}
	assertNoSecret(t, b, blob)

	// A finished job no longer accepts digits: the answer is to start again, and a 500 would send the
	// operator looking for a server problem.
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair/pin", map[string]any{"pin": "1234"})
	if s != http.StatusNotFound {
		t.Fatalf("PIN after the job ended = %d %s", s, b)
	}
	// The empty field is refused before the job is even looked at.
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair/pin", map[string]any{"pin": "  "})
	if s != http.StatusBadRequest || mustJSON(t, b)["code"] != "airplay_pin_required" {
		t.Fatalf("empty PIN = %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/pair/cancel", map[string]any{})
	if s != http.StatusOK || mustJSON(t, b)["cancelled"] != true {
		t.Fatalf("cancel = %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/airplay/devices/airplay:00:11:32:ff:ff:ff/pair", map[string]any{})
	if s != http.StatusNotFound {
		t.Fatalf("pair an unknown speaker = %d %s", s, b)
	}

	// Dismissal leaves both lists: the candidate is hidden and the registered rows go with it, or the next
	// browse pass would put the speaker back.
	s, b = doJSON(t, "POST", base+"/airplay/devices/"+sp.ID+"/ignore", map[string]any{})
	if s != http.StatusOK {
		t.Fatalf("ignore = %d %s", s, b)
	}
	_, body = airPlayPayload(t, base)
	if len(mustJSON(t, body)["devices"].([]any)) != 0 || len(mustJSON(t, body)["candidates"].([]any)) != 0 {
		t.Fatalf("dismissed speaker still listed: %s", body)
	}
	if _, err := a.nodes.GetAirPlay(sp.ID); err == nil {
		t.Fatal("dismissal kept the registry rows, so the device would still be playable")
	}
}
