package zatserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/zat"
)

func TestHandoffPlaybackPausedAcrossNodes(t *testing.T) {
	h := setup(t)
	sourceNode, sourceSecret := h.register(t, "handoff-source", true)
	targetNode, targetSecret := h.register(t, "handoff-target", true)
	sourceKey := makeDeviceKey(sourceNode, "hw:0,0")
	targetKey := makeDeviceKey(targetNode, "hw:0,0")
	for nodeID, hw := range map[string]string{sourceNode: "hw:0,0", targetNode: "hw:0,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.nodes.SetDeviceVolume(targetNode, "hw:0,0", 70); err != nil {
		t.Fatal(err)
	}
	var sourcePTS atomic.Uint64
	sourceEvents := runHandoffEndpoint(t, h.srv.Addr(), sourceNode, sourceSecret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true, statusPTS: &sourcePTS,
	})
	targetEvents := runHandoffEndpoint(t, h.srv.Addr(), targetNode, targetSecret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true,
	})
	ids := addHandoffTracks(t, h, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	if err := h.srv.SetQueueDevice(sourceNode, sourceKey, list, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueModeDevice(sourceNode, sourceKey, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetQueueDevice(targetNode, targetKey, []string{ids["c"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueModeDevice(targetNode, targetKey, QueueModeLoopAll); err != nil {
		t.Fatal(err)
	}
	sourceRow, err := h.srv.loadQueue(sourceKey)
	if err != nil {
		t.Fatal(err)
	}
	oldSession, err := h.srv.StartPlayDevice(context.Background(), sourceNode, ids["b"], sourceKey)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, sourceEvents, zat.TypeSetup, 3*time.Second)
	waitEvent(t, sourceEvents, zat.TypePlay, 3*time.Second)
	if err := h.srv.PauseDevice(sourceNode, sourceKey); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, sourceEvents, zat.TypePause, 3*time.Second)
	drainEvents(sourceEvents, 100*time.Millisecond)
	if err := h.srv.SeekDevice(sourceNode, sourceKey, 44100); err != nil {
		t.Fatal(err)
	}
	sourcePTS.Store(44100)
	waitEvent(t, sourceEvents, zat.TypeSetup, 3*time.Second)
	seekPlay := waitEvent(t, sourceEvents, zat.TypePlay, 3*time.Second)
	if seekPlay.play.StartPTS != 44100 {
		t.Fatalf("source seek StartPTS = %d", seekPlay.play.StartPTS)
	}
	waitEvent(t, sourceEvents, zat.TypePause, 3*time.Second)
	drainEvents(targetEvents, 100*time.Millisecond)

	result, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, oldSession, true)
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID == "" || result.SessionID == oldSession || result.TargetDeviceKey != targetKey {
		t.Fatalf("handoff result = %+v", result)
	}
	assertHandoffQueue(t, sourceRow, mustHandoffQueue(t, h.srv, targetKey))
	setup := waitEvent(t, targetEvents, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:0,0" || !setup.setup.LockDevice || setup.setup.SessionID != result.SessionID {
		t.Fatalf("target SETUP = %+v", setup.setup)
	}
	play := waitEvent(t, targetEvents, zat.TypePlay, 3*time.Second)
	if play.play.SessionID != result.SessionID || play.play.StartPTS != 44100 {
		t.Fatalf("target PLAY = %+v", play.play)
	}
	waitEvent(t, targetEvents, zat.TypePause, 3*time.Second)
	targetStatus, err := h.srv.StatusDevice(targetNode, targetKey)
	if err != nil || targetStatus.State != string(zat.StatePaused) || targetStatus.Playing || targetStatus.SessionID != result.SessionID || targetStatus.Volume != 70 {
		t.Fatalf("target status = %+v %v", targetStatus, err)
	}
	sourceStatus, err := h.srv.StatusDevice(sourceNode, sourceKey)
	if err != nil || sourceStatus.SessionID != "" || sourceStatus.Playing {
		t.Fatalf("source was not stopped = %+v %v", sourceStatus, err)
	}
	sourceAfter, err := h.srv.loadQueue(sourceKey)
	if err != nil || !reflect.DeepEqual(sourceAfter, sourceRow) {
		t.Fatalf("source queue was not preserved = %+v want %+v err %v", sourceAfter, sourceRow, err)
	}
}

func TestHandoffPlaybackRollbackRestoresBothSessionsAndQueues(t *testing.T) {
	h := setup(t)
	sourceNode, sourceSecret := h.register(t, "handoff-rollback-source", true)
	targetNode, targetSecret := h.register(t, "handoff-rollback-target", true)
	sourceKey := makeDeviceKey(sourceNode, "hw:0,0")
	targetKey := makeDeviceKey(targetNode, "hw:0,0")
	for nodeID, hw := range map[string]string{sourceNode: "hw:0,0", targetNode: "hw:0,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	var rejectTarget atomic.Bool
	var rejectedTrack atomic.Value
	sourceEvents := runHandoffEndpoint(t, h.srv.Addr(), sourceNode, sourceSecret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true,
	})
	runHandoffEndpoint(t, h.srv.Addr(), targetNode, targetSecret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}}, persistent: true,
		rejectSetup: func(su zat.Setup) bool {
			return rejectTarget.Load() && su.TrackID == rejectedTrack.Load().(string)
		},
	})
	ids := addHandoffTracks(t, h, "a", "b", "c")
	rejectedTrack.Store(ids["b"])
	if err := h.srv.SetQueueDevice(sourceNode, sourceKey, []string{ids["a"], ids["b"], ids["c"]}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueModeDevice(sourceNode, sourceKey, QueueModeLoopOne); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetQueueDevice(targetNode, targetKey, []string{ids["c"], ids["a"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueModeDevice(targetNode, targetKey, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	sourceRow := mustHandoffQueue(t, h.srv, sourceKey)
	targetRow := mustHandoffQueue(t, h.srv, targetKey)
	sourceSession, err := h.srv.StartPlayDevice(context.Background(), sourceNode, ids["b"], sourceKey)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, sourceEvents, zat.TypeSetup, 3*time.Second)
	waitEvent(t, sourceEvents, zat.TypePlay, 3*time.Second)
	targetSession, err := h.srv.StartPlayDevice(context.Background(), targetNode, ids["c"], targetKey)
	if err != nil {
		t.Fatal(err)
	}
	waitPlaying(t, h.nodes, targetNode, true)
	rejectTarget.Store(true)

	if _, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, sourceSession, true); err == nil {
		t.Fatal("handoff unexpectedly succeeded after target SETUP rejection")
	}
	if got := mustHandoffQueue(t, h.srv, sourceKey); !reflect.DeepEqual(got, sourceRow) {
		t.Fatalf("source queue not restored: got %+v want %+v", got, sourceRow)
	}
	if got := mustHandoffQueue(t, h.srv, targetKey); !reflect.DeepEqual(got, targetRow) {
		t.Fatalf("target queue not restored: got %+v want %+v", got, targetRow)
	}
	sourceStatus, err := h.srv.StatusDevice(sourceNode, sourceKey)
	if err != nil || !sourceStatus.Playing || sourceStatus.SessionID == "" || sourceStatus.TrackID != ids["b"] {
		t.Fatalf("source playback not restored = %+v %v", sourceStatus, err)
	}
	targetStatus, err := h.srv.StatusDevice(targetNode, targetKey)
	if err != nil || !targetStatus.Playing || targetStatus.SessionID == "" || targetStatus.SessionID == targetSession || targetStatus.TrackID != ids["c"] {
		t.Fatalf("target playback not restored = %+v %v", targetStatus, err)
	}
}

func TestHandoffIdleQueueAndValidation(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "handoff-idle", true)
	sourceKey := makeDeviceKey(nodeID, "hw:0,0")
	targetKey := makeDeviceKey(nodeID, "hw:1,0")
	for _, hw := range []string{"hw:0,0", "hw:1,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	events := runHandoffEndpoint(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"}}, persistent: true,
	})
	ids := addHandoffTracks(t, h, "a", "b")
	if err := h.srv.SetQueueDevice(nodeID, sourceKey, []string{ids["a"], ids["b"]}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueModeDevice(nodeID, sourceKey, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	sourceRow := mustHandoffQueue(t, h.srv, sourceKey)
	if _, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, "stale-session", false); !errors.Is(err, ErrPlaybackHandoffSession) {
		t.Fatalf("stale session = %v", err)
	}
	if err := h.srv.SetQueueDevice(nodeID, targetKey, []string{ids["b"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, "", false); !errors.Is(err, ErrPlaybackHandoffTargetBusy) {
		t.Fatalf("busy target = %v", err)
	}
	drainEvents(events, 100*time.Millisecond)
	result, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "" || result.Status.State != string(zat.StateIdle) || result.Status.Playing {
		t.Fatalf("idle handoff started playback = %+v", result)
	}
	assertHandoffQueue(t, sourceRow, mustHandoffQueue(t, h.srv, targetKey))
	if got := mustHandoffQueue(t, h.srv, sourceKey); !reflect.DeepEqual(got, sourceRow) {
		t.Fatalf("idle source queue not preserved = %+v want %+v", got, sourceRow)
	}
	expectNoEvent(t, events, zat.TypeSetup, 200*time.Millisecond)
	expectNoEvent(t, events, zat.TypePlay, 200*time.Millisecond)
}

func TestHandoffAcrossDACsOnSameEndpoint(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "handoff-same-endpoint", true)
	sourceKey := makeDeviceKey(nodeID, "hw:0,0")
	targetKey := makeDeviceKey(nodeID, "hw:1,0")
	for _, hw := range []string{"hw:0,0", "hw:1,0"} {
		if err := h.nodes.SetDeviceEnabled(nodeID, hw, true); err != nil {
			t.Fatal(err)
		}
	}
	events := runHandoffEndpoint(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"}}, persistent: true,
	})
	ids := addHandoffTracks(t, h, "a", "b")
	if err := h.srv.SetQueueDevice(nodeID, sourceKey, []string{ids["a"], ids["b"]}, 0); err != nil {
		t.Fatal(err)
	}
	sourceRow := mustHandoffQueue(t, h.srv, sourceKey)
	sessionID, err := h.srv.StartPlayDevice(context.Background(), nodeID, ids["a"], sourceKey)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	drainEvents(events, 100*time.Millisecond)
	result, err := h.srv.HandoffPlayback(context.Background(), sourceKey, targetKey, sessionID, false)
	if err != nil {
		t.Fatal(err)
	}
	setup := waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	if setup.setup.ALSADevice != "hw:1,0" || !setup.setup.LockDevice || setup.setup.SessionID != result.SessionID {
		t.Fatalf("same-endpoint target SETUP = %+v", setup.setup)
	}
	waitEvent(t, events, zat.TypePlay, 3*time.Second)
	assertHandoffQueue(t, sourceRow, mustHandoffQueue(t, h.srv, targetKey))
	sourceStatus, err := h.srv.StatusDevice(nodeID, sourceKey)
	if err != nil || sourceStatus.SessionID != "" {
		t.Fatalf("old DAC session survived = %+v %v", sourceStatus, err)
	}
	targetStatus, err := h.srv.StatusDevice(nodeID, targetKey)
	if err != nil || targetStatus.SessionID != result.SessionID || !targetStatus.Playing {
		t.Fatalf("new DAC session missing = %+v %v", targetStatus, err)
	}
}

func runHandoffEndpoint(t *testing.T, addr, nodeID, secret string, opts ctrlOpts) chan ctrlEvent {
	t.Helper()
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, addr, nodeID, secret, opts, ready, events)
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("endpoint did not connect")
	}
	return events
}

func addHandoffTracks(t *testing.T, h *harness, names ...string) map[string]string {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "handoff-music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		writeWAV(t, filepath.Join(album, name+".wav"), 44100, 2, 16, rampPCM(200000, 2, 2))
	}
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != len(names) {
		t.Fatalf("scan handoff tracks: %v len=%d", err, len(tracks))
	}
	out := make(map[string]string, len(tracks))
	for _, tr := range tracks {
		out[tr.Title] = tr.ID
	}
	for _, name := range names {
		if out[name] == "" {
			t.Fatalf("track %q not indexed: %+v", name, tracks)
		}
	}
	return out
}

func mustHandoffQueue(t *testing.T, srv *Server, deviceKey string) queueRow {
	t.Helper()
	row, err := srv.loadQueue(deviceKey)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func assertHandoffQueue(t *testing.T, want, got queueRow) {
	t.Helper()
	if !reflect.DeepEqual(got.IDs, want.IDs) || got.Position != want.Position || got.Mode != want.Mode || !reflect.DeepEqual(got.ShuffleOrder, want.ShuffleOrder) || !reflect.DeepEqual(got.SequenceOrder, want.SequenceOrder) {
		t.Fatalf("queue mismatch: got %+v want %+v", got, want)
	}
}
