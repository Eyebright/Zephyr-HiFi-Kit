package zatserver

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/node"
	"hifihub/zat"
)

// discoveryRenderer is one sighting handed to the registry: rows exist, the device is switched
// off. Tests that need to actually play enable it first, because that is the product rule.
func discoveryRenderer(t *testing.T, h *harness) node.DLNARenderer {
	t.Helper()
	reg, err := h.nodes.RegisterDLNA(node.DLNARenderer{
		NodeID:  "dlna-a1b2c3d4e5f60718",
		UDN:     "uuid:11112222-3333-4444-5555-666677778888",
		Name:    "书房音箱",
		Address: "192.168.0.60:49152",
		AVTURL:  "http://192.168.0.60:49152/AVTransport/control",
		RCURL:   "http://192.168.0.60:49152/RenderingControl/control",
		Caps:    node.DLNACaps{Formats: []string{"lpcm"}, MaxRate: 96000},
	})
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// enableRenderer is the operator's half: the 播放设备管理 switch, then the endpoint refresh that
// switch triggers. A test that calls it is asserting about a device somebody chose.
func enableRenderer(t *testing.T, h *harness, reg node.DLNARenderer) node.DLNARenderer {
	t.Helper()
	if err := h.nodes.SetDeviceEnabled(reg.NodeID, node.DLNADeviceHW, true); err != nil {
		t.Fatal(err)
	}
	fresh, ok := h.nodes.FindDLNA(reg.UDN)
	if !ok {
		t.Fatal("renderer row vanished")
	}
	return fresh
}

func approvedRenderer(t *testing.T, h *harness) node.DLNARenderer {
	t.Helper()
	reg := discoveryRenderer(t, h)
	if reg.Enabled {
		t.Fatal("discovery switched the device on")
	}
	return enableRenderer(t, h, reg)
}

// An approved renderer must behave like an output the operator picked, in every place the
// playback machinery looks one up — and must refuse to play rather than report success with
// nothing making a sound.
func TestDLNARendererIsSelectable(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	h.srv.SyncDLNA(reg)

	st, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Connected {
		t.Fatal("approved renderer is not connected")
	}
	if zat.State(st.State) != zat.StateIdle {
		t.Fatalf("state = %q", st.State)
	}
	found := false
	for _, d := range h.srv.ActiveDevices() {
		if d.DeviceKey == reg.DeviceKey {
			found = true
			if d.Transport != "dlna" || !d.Present || !d.Online {
				t.Fatalf("device row = %+v", d)
			}
		}
	}
	if !found {
		t.Fatal("renderer absent from the active device list")
	}

	// Playback refuses, and refuses before a decoder opens: an unknown track id would be
	// the earlier error on every other path, and a renderer with no audio pull listener has
	// no URL to hand out — reporting success there is a console showing a track while the
	// speaker stays silent.
	if _, err := h.srv.StartPlayDevice(context.Background(), reg.NodeID, "trk-does-not-exist", reg.DeviceKey); err == nil {
		t.Fatal("an unknown track played")
	}
	trackID, _ := h.addWAVTrack(t, 4410)
	if _, err := h.srv.StartPlayDevice(context.Background(), reg.NodeID, trackID, reg.DeviceKey); !errors.Is(err, ErrRendererNotPlayable) {
		t.Fatalf("play = %v", err)
	}
	if err := h.srv.PauseDevice(reg.NodeID, reg.DeviceKey); !errors.Is(err, ErrNoSession) {
		t.Fatalf("pause = %v", err)
	}
	if err := h.srv.StopDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("stop on a silent device = %v", err)
	}
	// Volume has nowhere to go yet, but the choice is the operator's and is kept.
	if err := h.srv.SetVolumeDevice(reg.NodeID, reg.DeviceKey, 42); err != nil {
		t.Fatalf("volume = %v", err)
	}
	st, err = h.srv.StatusDevice(reg.NodeID, reg.DeviceKey)
	if err != nil || st.Volume != 42 {
		t.Fatalf("volume not remembered: %+v %v", st, err)
	}
	rows, err := h.nodes.Devices(reg.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Volume != 42 {
		t.Fatalf("device rows = %+v", rows)
	}

	// Revoking the approval takes the device out of circulation.
	h.srv.ForgetDLNA(reg.NodeID)
	if _, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("status after revocation = %v", err)
	}
	for _, d := range h.srv.ActiveDevices() {
		if d.DeviceKey == reg.DeviceKey {
			t.Fatal("revoked renderer still offered")
		}
	}
}

// The renderer's node row outlives the process that discovered it, so a restart registers the
// approved devices from the database without waiting for the first search.
func TestEnableDLNARegistersApprovedRenderers(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	svc, err := h.srv.EnableDLNA(time.Second, t.TempDir()+"/dlna-ignored.json")
	if err != nil {
		t.Fatal(err)
	}
	if h.srv.DLNA() != svc {
		t.Fatal("discovery service not published")
	}
	st, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey)
	if err != nil || !st.Connected {
		t.Fatalf("renderer not registered at startup: %+v %v", st, err)
	}
}

func TestDLNAInventoryRevisions(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	assertInventoryRevision(t, h.nodes, true, func() { h.srv.SyncDLNA(reg) })
	e := h.srv.endpoint(reg.NodeID)
	reg.LastSeen++
	assertInventoryRevision(t, h.nodes, false, func() { h.srv.SyncDLNA(reg) })
	for _, tt := range []struct {
		name   string
		update func()
	}{
		{"address", func() { reg.Address = "192.168.0.61:49152" }},
		{"AVTransport URL", func() { reg.AVTURL += "/new" }},
		{"RenderingControl URL", func() { reg.RCURL += "/new" }},
		{"ConnectionManager URL", func() { reg.CMURL = "http://192.168.0.61/cm" }},
		{"rate", func() { reg.Caps.MaxRate = 192000 }},
		{"formats", func() { reg.Caps.Formats = []string{"lpcm", "flac"} }},
		{"gapless", func() { reg.Caps.Gapless = true }},
		{"name", func() { reg.Name = "Renamed renderer" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.update()
			assertInventoryRevision(t, h.nodes, true, func() { h.srv.SyncDLNA(reg) })
			assertInventoryRevision(t, h.nodes, false, func() { h.srv.SyncDLNA(reg) })
			if h.srv.endpoint(reg.NodeID) != e {
				t.Fatal("inventory refresh replaced the endpoint")
			}
		})
	}
	e.mu.Lock()
	name := e.caps.ALSADeviceInfo[0].Name
	e.mu.Unlock()
	if name != reg.Name {
		t.Fatalf("renderer output name not refreshed: %q", name)
	}
	assertInventoryRevision(t, h.nodes, true, func() { h.srv.ForgetDLNA(reg.NodeID) })
	assertInventoryRevision(t, h.nodes, false, func() { h.srv.ForgetDLNA(reg.NodeID) })
}

func TestConcurrentSyncDLNAInsertsOnce(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	before, _ := h.nodes.Changes()
	var workers sync.WaitGroup
	for i := 0; i < 12; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			h.srv.SyncDLNA(reg)
		}()
	}
	workers.Wait()
	after, _ := h.nodes.Changes()
	if after != before+1 {
		t.Fatalf("identical concurrent sightings produced %d revisions, want one insertion", after-before)
	}
}

// A renderer that changed address keeps its session and gets new control URLs; replacing the
// endpoint instead would cancel the play state that is not there to be replaced.
func TestSyncDLNAKeepsEndpointAndRefreshesTargets(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	h.srv.SyncDLNA(reg)
	e := h.srv.endpoint(reg.NodeID)
	if e == nil || e.dlna == nil {
		t.Fatal("no renderer endpoint")
	}
	reg.AVTURL = "http://192.168.0.61:49152/AVTransport/control"
	h.srv.SyncDLNA(reg)
	again := h.srv.endpoint(reg.NodeID)
	if again != e {
		t.Fatal("sync replaced the endpoint, which would drop the session")
	}
	avt, _, _ := e.dlna.targets()
	if avt != reg.AVTURL {
		t.Fatalf("control url not refreshed: %q", avt)
	}
}

// 播放设备管理 is the only thing between a device and sound. A renderer that discovery found has
// no endpoint, is not offered as a target, and every push entry refuses it with the message that
// names the switch — including the compatibility paths a script might still call.
func TestDisabledRendererIsNotAPlaybackTarget(t *testing.T) {
	h := setup(t)
	reg := discoveryRenderer(t, h)
	h.srv.SyncDLNA(reg)
	if h.srv.endpoint(reg.NodeID) != nil {
		t.Fatal("discovery built an endpoint for a device nobody enabled")
	}
	if _, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey); err == nil {
		t.Fatal("a disabled renderer answers a status read")
	}
	if deviceOffered(h, reg.DeviceKey) {
		t.Fatal("a disabled renderer is offered as a playback target")
	}
	trackID, _ := h.addWAVTrack(t, 4410)
	if _, err := h.srv.StartPlayDevice(context.Background(), reg.NodeID, trackID, reg.DeviceKey); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("play on a disabled renderer = %v, want the device-gate error", err)
	}
	if err := h.srv.SetQueueDevice(reg.NodeID, reg.DeviceKey, []string{trackID}, 0); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("queue on a disabled renderer = %v", err)
	}
	if err := h.srv.SetDeviceKey(reg.NodeID, reg.DeviceKey, ""); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("choosing a disabled renderer as the default = %v", err)
	}

	// Switching it on is the only step that changes any of this, and it needs no new search:
	// the rows already exist, so the endpoint is rebuilt from the database.
	h.srv.SyncDLNA(enableRenderer(t, h, reg))
	if e := h.srv.endpoint(reg.NodeID); e == nil || e.dlna == nil {
		t.Fatal("the switch did not create the endpoint")
	}
	if _, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("status after enabling = %v", err)
	}
	if !deviceOffered(h, reg.DeviceKey) {
		t.Fatal("enabled renderer still absent from the target list")
	}
}

// The switch has to reach the speaker: a device that keeps making noise after its switch went
// down is what turns a device list into decoration, and the endpoint that polls and repushes it
// has to go with it.
func TestSwitchingOffStopsRendererPlayback(t *testing.T) {
	h, dev, reg, trackID, _ := rendererHarness(t, 44100*60)
	playRenderer(t, h, reg, trackID)
	if dev.count("Play") != 1 {
		t.Fatalf("device saw %v", dev.calls)
	}
	if err := h.nodes.SetDeviceEnabled(reg.NodeID, node.DLNADeviceHW, false); err != nil {
		t.Fatal(err)
	}
	// The row is what the push paths read, so the refusal begins the moment the switch moves —
	// before the endpoint that still exists has been refreshed away.
	if _, err := h.srv.resolveTarget(reg.NodeID, reg.DeviceKey); !errors.Is(err, ErrDeviceNotActivated) {
		t.Fatalf("target after the switch = %v", err)
	}
	h.srv.DeviceEnabledChanged(reg.NodeID, node.DLNADeviceHW, false)
	waitFor(t, 5*time.Second, func() bool { return h.srv.endpoint(reg.NodeID) == nil })
	if h.srv.endpoint(reg.NodeID) != nil {
		t.Fatal("the endpoint survived its switch")
	}
	waitFor(t, 5*time.Second, func() bool { return dev.count("Stop") == 1 })
	if dev.count("Stop") != 1 {
		t.Fatalf("the speaker was never told to stop: %v", dev.calls)
	}
	if deviceOffered(h, reg.DeviceKey) {
		t.Fatal("a switched-off renderer is still offered as a target")
	}
	// Back on, it is playable again without waiting for the next discovery pass.
	h.srv.SyncDLNA(enableRenderer(t, h, reg))
	if _, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("status after switching back on = %v", err)
	}
}

// deviceOffered reports whether the playback target list contains one device key.
func deviceOffered(h *harness, deviceKey string) bool {
	for _, d := range h.srv.ActiveDevices() {
		if d.DeviceKey == deviceKey {
			return true
		}
	}
	return false
}

// TestOfflineRendererLeavesTheActiveList is the renderer half of the same product rule as the
// sleeping speaker: the picker only offers devices that can answer right now. The verdict comes
// from the node row the presence-biased sweep drives, and losing it must cost the renderer its
// picker entry and nothing else — the registry row and the operator's switch outlive the silence,
// so the device returns to the list by itself once it answers a search again.
func TestOfflineRendererLeavesTheActiveList(t *testing.T) {
	h := setup(t)
	reg := approvedRenderer(t, h)
	h.srv.SyncDLNA(reg)
	if !deviceOffered(h, reg.DeviceKey) {
		t.Fatal("an approved online renderer is absent from the picker")
	}
	if _, err := h.st.DB.Exec(`UPDATE nodes SET status='offline' WHERE node_id=?`, reg.NodeID); err != nil {
		t.Fatal(err)
	}
	if deviceOffered(h, reg.DeviceKey) {
		t.Fatal("an offline renderer is still selectable")
	}
	fresh, ok := h.nodes.FindDLNA(reg.UDN)
	if !ok || !fresh.Enabled || fresh.Online {
		t.Fatalf("offline renderer row = %+v %v, want kept, switched on and offline", fresh, ok)
	}
}
