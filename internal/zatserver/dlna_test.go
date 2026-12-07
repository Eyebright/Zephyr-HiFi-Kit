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

func approvedRenderer(t *testing.T, h *harness) node.DLNARenderer {
	t.Helper()
	reg, err := h.nodes.ApproveDLNA(node.DLNARenderer{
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
