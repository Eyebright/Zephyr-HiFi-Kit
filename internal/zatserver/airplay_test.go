package zatserver

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
)

// airPlaySpeaker is one browse answer with everything the sidecar command line is built from.
func airPlaySpeaker() airplay.Speaker {
	return airplay.Speaker{
		ID: "airplay:00:11:32:0a:1b:2c", Name: "客厅 HomePod", Address: "192.168.0.31", Port: 7000,
		Host: "mm0011320a1b2c.local", Model: "AudioAccessory5,1", AirPlay2: true,
		Text:    []string{"deviceid=00:11:32:0a:1b:2c", "features=0,4"},
		RAOP:    airplay.RAOPFields{ET: "raw,rsa", MD: "0,1", AM: "AudioAccessory5,1", CN: "0,1"},
		MaxRate: 44100, Formats: []string{"pcm_s16le"},
	}
}

// sidecarStub writes an executable that passes the version check, which is the only way a test can get
// past the platform refusal without a real cliairplay release.
func sidecarStub(t *testing.T, dir, body string) string {
	t.Helper()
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

// enableAirPlay turns the feature on against that stub. The remote output table is process-global, so the
// cleanup unregisters whatever this test's syncs published.
func enableAirPlay(t *testing.T, h *harness, body string) {
	t.Helper()
	if !localaudio.RemoteSupported {
		t.Skip("AirPlay output is Linux-only, and the stub sidecar is a POSIX script")
	}
	dir := t.TempDir()
	t.Cleanup(localaudio.ForgetRemotes)
	if _, err := h.srv.EnableAirPlay(AirPlayConfig{
		Interval:     time.Hour,
		IgnorePath:   filepath.Join(dir, "airplay-ignored.json"),
		SidecarDir:   sidecarStub(t, dir, body),
		IdentitySeed: "test-server",
		ClientName:   "Zephyr HiFi Kit",
	}); err != nil {
		t.Fatal(err)
	}
}

// sightAirPlay files a speaker the way a browse pass would and returns the row as the registry reads it.
func sightAirPlay(t *testing.T, h *harness, sp airplay.Speaker) node.AirPlaySpeaker {
	t.Helper()
	if err := h.nodes.RegisterAirPlay(sp); err != nil {
		t.Fatal(err)
	}
	fresh, ok := h.nodes.FindAirPlay(sp.ID)
	if !ok {
		t.Fatal("registered speaker has no row")
	}
	return fresh
}

// switchAirPlayOn is the operator's half of the product rule: 播放设备管理, not discovery.
func switchAirPlayOn(t *testing.T, h *harness, hw string) node.AirPlaySpeaker {
	t.Helper()
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, hw, true); err != nil {
		t.Fatal(err)
	}
	fresh, ok := h.nodes.FindAirPlay(hw)
	if !ok {
		t.Fatal("speaker row vanished when its switch was moved")
	}
	if !fresh.Enabled {
		t.Fatal("the switch did not reach the row")
	}
	return fresh
}

// syncedSpec reads the fingerprint of one registered output, which is the only view this package keeps of
// what was handed to the audio layer.
func syncedSpec(h *harness, hw string) string {
	h.srv.airplayMu.Lock()
	defer h.srv.airplayMu.Unlock()
	return h.srv.airplaySpecs[hw]
}

// registeredRemotes reads which speakers this server handed to the audio layer, in a stable order.
func registeredRemotes(h *harness) []string {
	h.srv.airplayMu.Lock()
	defer h.srv.airplayMu.Unlock()
	out := make([]string, 0, len(h.srv.airplaySpecs))
	for hw := range h.srv.airplaySpecs {
		out = append(out, hw)
	}
	sort.Strings(out)
	return out
}

// hostSeesRemotes makes the enumeration fixture list remote outputs the way the Linux enumeration does,
// beside the cards setup() gives it. The fixed fixture would hide a registered speaker from the host's
// own device list, and then an assertion about the switch would really be an assertion about the test.
func hostSeesRemotes(t *testing.T, h *harness) {
	t.Helper()
	localDeviceFixture.Lock()
	original := localDeviceFixture.enumerate
	localDeviceFixture.enumerate = func() ([]localaudio.Device, string) {
		list, detail := original()
		for _, hw := range registeredRemotes(h) {
			name := hw
			if sp, ok := h.nodes.FindAirPlay(hw); ok && sp.Name != "" {
				name = sp.Name
			}
			list = append(list, localaudio.Device{ID: hw, Name: name, Transport: "airplay"})
		}
		return list, detail
	}
	localDeviceFixture.Unlock()
	t.Cleanup(func() {
		localDeviceFixture.Lock()
		localDeviceFixture.enumerate = original
		localDeviceFixture.Unlock()
	})
}

func TestAirPlayProbeAnswersBeforeAnythingIsEnabled(t *testing.T) {
	h := setup(t)
	if h.srv.AirPlay() != nil || h.srv.AirPlayPairer() != nil {
		t.Fatal("a server that never enabled AirPlay has one wired up")
	}
	if h.srv.AirPlaySupported() != localaudio.RemoteSupported {
		t.Fatalf("platform answer = %v, remote output supported = %v", h.srv.AirPlaySupported(), localaudio.RemoteSupported)
	}
	if h.srv.AirPlayReady() {
		t.Fatal("a build with the feature off reports itself ready")
	}
	probe := h.srv.AirPlayProbe()
	if probe.Usable() {
		t.Fatalf("an unwired server probes as usable: %+v", probe)
	}
	if !localaudio.RemoteSupported {
		// The console shows this sentence instead of a switch, so it has to name the platform rather
		// than a missing package nobody can install.
		if probe.Reason != airplay.ReasonPlatform || !strings.Contains(probe.Detail, "Linux") {
			t.Fatalf("platform probe = %+v", probe)
		}
		return
	}
	if probe.Reason != airplay.ReasonDisabled || probe.Detail == "" {
		t.Fatalf("Linux probe with the feature off = %+v", probe)
	}
}

// TestEnableAirPlayNamesThePlatform is the refusal a Windows or Android build answers with. The reason has
// to survive the wrapping because it is what the console prints in place of the switch.
func TestEnableAirPlayNamesThePlatform(t *testing.T) {
	if localaudio.RemoteSupported {
		t.Skip("this platform has a sidecar to find, so enable is not supposed to refuse")
	}
	h := setup(t)
	_, err := h.srv.EnableAirPlay(AirPlayConfig{Interval: time.Hour, IgnorePath: filepath.Join(t.TempDir(), "ignored.json")})
	if !errors.Is(err, airplay.ErrSidecarUnavailable) {
		t.Fatalf("enable err = %v", err)
	}
	if !strings.Contains(err.Error(), "Linux") {
		t.Fatalf("refusal does not name the platform: %v", err)
	}
	if h.srv.AirPlay() != nil {
		t.Fatal("a refused enable still started the loop")
	}
}

// TestAirPlayCandidateNeedsASighting covers what pairing is offered a speaker for: a row that never got an
// address is listed but cannot be paired, and a row that is not there is not a speaker at all.
func TestAirPlayCandidateNeedsASighting(t *testing.T) {
	h := setup(t)
	if _, err := h.srv.AirPlayCandidate("airplay:00:11:32:ff:ff:ff"); !errors.Is(err, node.ErrNotAirPlay) {
		t.Fatalf("unknown speaker err = %v", err)
	}
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	candidate, err := h.srv.AirPlayCandidate(sp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Address != sp.Address || candidate.Port != sp.Port || !candidate.Playable() {
		t.Fatalf("candidate = %+v", candidate)
	}
	if candidate.MaxRate != sp.MaxRate {
		t.Fatalf("rate ceiling lost on the way to the pairing: %+v", candidate)
	}

	// A receiver seen only by name — the A record had not arrived yet — has a row and no way to be
	// reached. Pairing against it would start a process with no address on its command line.
	quiet := airPlaySpeaker()
	quiet.ID = "airplay:00:11:32:00:00:77"
	quiet.Address = ""
	quiet.Port = 0
	sightAirPlay(t, h, quiet)
	if _, err := h.srv.AirPlayCandidate(quiet.ID); !errors.Is(err, airplay.ErrNotFound) {
		t.Fatalf("unreachable speaker err = %v, want not drivable", err)
	}
	if _, err := h.srv.AirPlayCandidate(""); !errors.Is(err, node.ErrNotAirPlay) {
		t.Fatalf("empty id err = %v", err)
	}
}

// TestSyncAirPlaySpeakersFollowsTheOperatorSwitch is the gate end to end inside the server: being found
// registers nothing, being switched on registers one output, and switching back off takes it away.
func TestSyncAirPlaySpeakersFollowsTheOperatorSwitch(t *testing.T) {
	h := setup(t)
	enableAirPlay(t, h, `echo "nothing"`)
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	h.srv.SyncAirPlaySpeakers()
	if fingerprint := syncedSpec(h, sp.ID); fingerprint != "" {
		t.Fatalf("a speaker nobody switched on registered an output: %q", fingerprint)
	}
	if rate := localaudio.RemoteRate(sp.ID); rate != 0 {
		t.Fatalf("rate ceiling for an unswitched speaker = %d", rate)
	}

	switchAirPlayOn(t, h, sp.ID)
	h.srv.SyncAirPlaySpeakers()
	fingerprint := syncedSpec(h, sp.ID)
	if fingerprint == "" {
		t.Fatal("a switched-on speaker got no output")
	}
	if !strings.Contains(fingerprint, sp.Address) {
		t.Fatalf("output does not name where the speaker was seen: %q", fingerprint)
	}
	if rate := localaudio.RemoteRate(sp.ID); rate <= 0 || rate > sp.MaxRate {
		t.Fatalf("rate ceiling = %d, speaker takes at most %d", rate, sp.MaxRate)
	}

	// A browse pass that saw the same device the same way must not move the table: this is what keeps a
	// scheduled pass from churning the registration a live session is playing through.
	h.srv.SyncAirPlaySpeakers()
	if got := syncedSpec(h, sp.ID); got != fingerprint {
		t.Fatalf("a repeat pass re-registered the output: %q vs %q", got, fingerprint)
	}

	// Roaming is a change: the address on the command line has to follow the lease, or the next session
	// dials a box that is no longer there.
	moved := airPlaySpeaker()
	moved.Address = "192.168.0.77"
	if err := h.nodes.AirPlayPresence(moved); err != nil {
		t.Fatal(err)
	}
	h.srv.SyncAirPlaySpeakers()
	if fingerprint = syncedSpec(h, sp.ID); !strings.Contains(fingerprint, moved.Address) {
		t.Fatalf("output still names the old address: %q", fingerprint)
	}

	// Switching off removes the output rather than only hiding it, so a play request arriving afterwards
	// cannot reach the speaker.
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, sp.ID, false); err != nil {
		t.Fatal(err)
	}
	h.srv.SyncAirPlaySpeakers()
	if fingerprint = syncedSpec(h, sp.ID); fingerprint != "" {
		t.Fatalf("a switched-off speaker kept its output: %q", fingerprint)
	}
	if rate := localaudio.RemoteRate(sp.ID); rate != 0 {
		t.Fatalf("switched-off speaker still reports a ceiling: %d", rate)
	}
}

// TestCompatSwitchRebuildsTheOutput pins the fingerprint covering the operator's RAOP
// compatibility switch: flipping it changes the sidecar command line, so the registered output
// has to move even when nothing else about the speaker did — and moving back restores the
// original registration rather than leaving a third shape behind.
func TestCompatSwitchRebuildsTheOutput(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("AirPlay output is Linux-only")
	}
	h := setup(t)
	enableAirPlay(t, h, `echo "nothing"`)
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	switchAirPlayOn(t, h, sp.ID)
	h.srv.SyncAirPlaySpeakers()
	before := syncedSpec(h, sp.ID)
	if before == "" {
		t.Fatal("a switched-on speaker got no output")
	}
	if err := h.nodes.SetAirPlayCompat(sp.ID, true); err != nil {
		t.Fatal(err)
	}
	h.srv.SyncAirPlaySpeakers()
	after := syncedSpec(h, sp.ID)
	if after == "" || after == before {
		t.Fatalf("the compatibility switch did not move the output: %q -> %q", before, after)
	}
	if err := h.nodes.SetAirPlayCompat(sp.ID, false); err != nil {
		t.Fatal(err)
	}
	h.srv.SyncAirPlaySpeakers()
	if got := syncedSpec(h, sp.ID); got != before {
		t.Fatalf("switching off did not restore the original output: %q vs %q", got, before)
	}
}

// TestAirPlayNeedsAUsableSidecar says what happens when the binary disappears: the speaker keeps its rows
// and its switch, and stops being an output.
func TestAirPlayNeedsAUsableSidecar(t *testing.T) {
	if !localaudio.RemoteSupported {
		t.Skip("AirPlay output is Linux-only")
	}
	h := setup(t)
	dir := t.TempDir()
	t.Cleanup(localaudio.ForgetRemotes)
	binDir := sidecarStub(t, dir, `echo "nothing"`)
	bin := filepath.Join(binDir, airplay.BinaryName)
	svc, err := h.srv.EnableAirPlay(AirPlayConfig{
		Interval: time.Hour, IgnorePath: filepath.Join(dir, "ignored.json"), SidecarDir: binDir,
		IdentitySeed: "test-server", ClientName: "Zephyr",
	})
	if err != nil {
		t.Fatal(err)
	}
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	switchAirPlayOn(t, h, sp.ID)
	h.srv.SyncAirPlaySpeakers()
	if syncedSpec(h, sp.ID) == "" {
		t.Fatal("a usable sidecar registered nothing")
	}
	if !svc.Available() {
		t.Fatal("the loop lost its sidecar while the binary was there")
	}
	// An upgrade that removes the package is the operator-visible case: the console has to be able to say
	// why a switched-on speaker is not in the picker.
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	h.srv.airplaySidecar.Invalidate()
	h.srv.SyncAirPlaySpeakers()
	if syncedSpec(h, sp.ID) != "" {
		t.Fatal("a missing sidecar left the output registered")
	}
	probe := h.srv.AirPlayProbe()
	if probe.Usable() || probe.Reason != airplay.ReasonNotFound {
		t.Fatalf("probe after removal = %+v", probe)
	}
	if h.srv.AirPlayReady() {
		t.Fatal("AirPlayReady ignored the missing binary")
	}
}

// TestPairingWriteBackRegistersTheOutput covers the step a pairing has to finish: the credential is
// half of the command line, so storing it has to re-derive the output the operator already switched on.
func TestPairingWriteBackRegistersTheOutput(t *testing.T) {
	h := setup(t)
	enableAirPlay(t, h, `echo "nothing"`)
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	switchAirPlayOn(t, h, sp.ID)
	h.srv.SyncAirPlaySpeakers()
	before := syncedSpec(h, sp.ID)
	blob := strings.Repeat("ab", 96)

	if err := h.srv.saveAirPlayCredential(sp.ID, airplay.CredentialAuth, blob); err != nil {
		t.Fatal(err)
	}
	row, ok := h.nodes.FindAirPlay(sp.ID)
	if !ok || !row.HasCredential || row.CredentialKind != airplay.CredentialAuth {
		t.Fatalf("pairing result did not reach the row: %+v", row)
	}
	fingerprint := syncedSpec(h, sp.ID)
	if fingerprint == before {
		t.Fatal("the credential was stored and the output was left as it was")
	}
	if strings.Contains(fingerprint, blob) {
		t.Fatalf("the pairing material is in a value this package compares and logs: %q", fingerprint)
	}
	// A credential for a speaker the operator removed mid-ceremony is discarded rather than failed, or
	// the pairing run reports an error about a device that is already gone.
	if err := h.srv.saveAirPlayCredential("airplay:00:11:32:00:00:ee", airplay.CredentialSecret, strings.Repeat("cd", 20)); err != nil {
		t.Fatalf("discarded credential err = %v", err)
	}
}

// TestForgetAirPlayDropsTheOutput is the removal half: rows, output and nothing left to dial.
func TestForgetAirPlayDropsTheOutput(t *testing.T) {
	h := setup(t)
	enableAirPlay(t, h, `echo "nothing"`)
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	switchAirPlayOn(t, h, sp.ID)
	h.srv.SyncAirPlaySpeakers()
	if syncedSpec(h, sp.ID) == "" {
		t.Fatal("nothing was registered to forget")
	}
	assertInventoryRevision(t, h.nodes, true, func() { h.srv.ForgetAirPlay(sp.ID) })
	if syncedSpec(h, sp.ID) != "" {
		t.Fatal("output survived the removal")
	}
	if rate := localaudio.RemoteRate(sp.ID); rate != 0 {
		t.Fatalf("forgotten speaker still reports a ceiling: %d", rate)
	}
	// An empty id is a page that forgot what it was acting on, not a fault.
	h.srv.ForgetAirPlay("")
}

// TestHostSpeakerHitsTheActivationGate is the Phase A invariant seen from the server: a speaker row on the
// host node is answered by the device gate, so "not connected" never sends an operator looking for a cable
// when the answer is the switch.
func TestHostSpeakerHitsTheActivationGate(t *testing.T) {
	// setupLocal, not setup: the gate answers for a device of the *host node*, and on a Linux machine
	// without a sound-card player that row only exists once an output path registers it (local audio at
	// startup, or AirPlay when the feature is switched on). A host that never registered one would make
	// every assertion below about node lookup rather than about the switch, which is a different — and
	// platform-dependent — question.
	h := setupLocal(t)
	sp := airPlaySpeaker()
	sightAirPlay(t, h, sp)
	if err := h.srv.disabledDeviceReason(node.LocalNodeID, sp.ID); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("switched-off speaker err = %v", err)
	}
	if _, err := h.srv.resolveTarget(node.LocalNodeID, node.LocalNodeID+"::"+sp.ID); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("resolveTarget err = %v", err)
	}
	switchAirPlayOn(t, h, sp.ID)
	// The gate stands down: the switch was the whole answer, and a speaker the operator chose is no
	// longer refused for not having been chosen.
	if err := h.srv.disabledDeviceReason(node.LocalNodeID, sp.ID); err != nil {
		t.Fatalf("enabled speaker still gated: %v", err)
	}
	// Nothing has been registered with the audio layer — the feature was never enabled here — so the
	// caller gets a refusal about an output this machine does not have, not one about a switch nobody
	// left down. Mixing the two up is what sends an operator to 播放设备管理 for a speaker that is
	// already switched on.
	if _, err := h.srv.resolveTarget(node.LocalNodeID, node.LocalNodeID+"::"+sp.ID); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("enabled speaker with no output err = %v", err)
	}
	if localaudio.RemoteSupported {
		// A registered output is the other half of the story: the host enumerates remote outputs the
		// way it enumerates cards, so a switched-on speaker resolves to a target it can be played
		// through, and switching it back off puts the gate in front again.
		hostSeesRemotes(t, h)
		enableAirPlay(t, h, `echo "nothing"`)
		h.srv.SyncAirPlaySpeakers()
		target, err := h.srv.resolveTarget(node.LocalNodeID, node.LocalNodeID+"::"+sp.ID)
		if err != nil {
			t.Fatalf("switched-on speaker with a registered output = %v", err)
		}
		if target.HW != sp.ID || target.DeviceKey != node.LocalNodeID+"::"+sp.ID {
			t.Fatalf("target = %+v", target)
		}
		if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, sp.ID, false); err != nil {
			t.Fatal(err)
		}
		h.srv.SyncAirPlaySpeakers()
		if _, err := h.srv.resolveTarget(node.LocalNodeID, node.LocalNodeID+"::"+sp.ID); !errors.Is(err, ErrDeviceNotActivated) {
			t.Fatalf("speaker switched off again = %v", err)
		}
	}
	// A row that does not exist is not gated: the gate only answers for a device the operator has seen in
	// 播放设备管理 and left switched off, and inventing one would send them to a switch that is not there.
	if err := h.srv.disabledDeviceReason(node.LocalNodeID, "hw:9,9"); err != nil {
		t.Fatalf("unknown card err = %v", err)
	}
	// A play request naming that same key is still refused, and by the activation check rather than the
	// enumeration one: nothing has ever registered a row for it, so nothing about it is activated. The
	// two answers differ on purpose — the first is what a not-connected node says, the second what a
	// connected one says about a device it cannot bring itself to play through.
	if _, err := h.srv.resolveTarget(node.LocalNodeID, node.LocalNodeID+"::hw:9,9"); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("unknown card resolve err = %v", err)
	}
}

// TestOfflineSpeakersLeaveTheActiveList is the picker half of the online window: a speaker that
// stopped answering is no longer offered, while the device-management list keeps showing it grey
// with the operator's switch and rows intact, so a browse pass that sees it again restores it
// without anyone touching anything. Sound cards must not be dragged into that removal: they have
// no presence protocol, and a sleeping speaker says nothing about them.
func TestOfflineSpeakersLeaveTheActiveList(t *testing.T) {
	h := setupLocal(t)
	sp := airPlaySpeaker()
	stubLocalDevices(t, []localaudio.Device{
		{ID: "hw:0,0", Name: "测试声卡"},
		{ID: "hw:1,0", Name: "USB DAC"},
		{ID: sp.ID, Name: sp.Name, Transport: "airplay"},
	}, "")
	sightAirPlay(t, h, sp)
	switchAirPlayOn(t, h, sp.ID)
	if err := h.nodes.SetDeviceEnabled(node.LocalNodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	speakerKey := makeDeviceKey(node.LocalNodeID, sp.ID)
	cardKey := makeDeviceKey(node.LocalNodeID, "hw:0,0")
	if !deviceOffered(h, speakerKey) {
		t.Fatal("an online switched-on speaker is absent from the picker")
	}
	// The speaker sleeps: a control attempt proved it unreachable, which is the instant
	// version of the window elapsing.
	if err := h.nodes.SetAirPlayOffline(sp.ID); err != nil {
		t.Fatal(err)
	}
	if deviceOffered(h, speakerKey) {
		t.Fatal("an offline speaker is still selectable")
	}
	if !deviceOffered(h, cardKey) {
		t.Fatal("the local card vanished with the speaker")
	}
	// The management read still lists the row: offline is shown as grey, not hidden, and the
	// switch stays where the operator left it.
	st, err := h.srv.Status(node.LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if d := localDevice(t, st, sp.ID); !d.Present {
		t.Fatalf("offline speaker dropped from the device list entirely: %+v", st.PlayDevices)
	}
	fresh, ok := h.nodes.FindAirPlay(sp.ID)
	if !ok || !fresh.Enabled || fresh.Online {
		t.Fatalf("sleeping speaker row = %+v %v", fresh, ok)
	}
	// A browse pass that saw it again is the way back: no operator action, no re-activation.
	if err := h.nodes.AirPlayPresence(sp); err != nil {
		t.Fatal(err)
	}
	if !deviceOffered(h, speakerKey) {
		t.Fatal("a re-sighted speaker did not return to the picker")
	}
}
