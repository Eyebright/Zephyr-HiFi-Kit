package zatserver

// T13 acceptance tests: a non-fatal device_gone ERROR re-aims the interrupted
// stream on the node's fallback output — muted first, volume restored only
// once the new stream proves live — while the connection stays up. The fake
// terminal keeps reporting STATUS playing/bufferMS=100, so the settle wait is
// bounded by the status cadence, not by real hardware.

import (
	"context"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/node"
	"hifihub/zat"
)

// awaitEventsUntil drains ctrlEvent until pred accepts the collected prefix,
// failing the test on timeout. Order-sensitive assertions run on the slice.
func awaitEventsUntil(t *testing.T, ch chan ctrlEvent, within time.Duration, pred func([]ctrlEvent) bool) []ctrlEvent {
	t.Helper()
	deadline := time.After(within)
	var out []ctrlEvent
	for {
		if pred(out) {
			return out
		}
		select {
		case ev := <-ch:
			out = append(out, ev)
		case <-deadline:
			t.Fatalf("events did not satisfy the check within %v: %+v", within, out)
		}
	}
}

// awaitNotice polls the console status read until the device notice carries
// the wanted text.
func awaitNotice(t *testing.T, h *harness, nodeID, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := h.srv.Status(nodeID)
		if err != nil {
			t.Fatalf("status: %v", err)
		}
		if strings.Contains(st.Notice, want) {
			return st.Notice
		}
		if time.Now().After(deadline) {
			t.Fatalf("notice %q never carried %q (last: %q)", st.Notice, want, st.Notice)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// TestDeviceGoneDemotesToMachineDefault is the full acceptance path: an
// explicit DAC play, the terminal reporting the card gone, and the server
// re-aiming the same track on "default" — muted before the first SETUP,
// resumed at the breakpoint, volume restored only after the stream reports
// live, all over the still-open connection.
func TestDeviceGoneDemotesToMachineDefault(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-gone-default", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	rt := newResumeTerm(t, h, nodeID, secret)
	// Like a real agent (audio.ListDevices), the report only carries hw cards;
	// "default" exists on the machine but is never listed.
	rt.caps = zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:1,0"}}
	rt.connect()
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, makeDeviceKey(nodeID, "hw:1,0")); err != nil {
		t.Fatalf("start on the doomed DAC: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio before the removal")
	}
	rt.statusPTS.Store(22050) // terminal reports having rendered 0.5s
	time.Sleep(300 * time.Millisecond)
	// A stale breakpoint for the gone output must not survive the demotion.
	goneKey := makeDeviceKey(nodeID, "hw:1,0")
	h.srv.resumeMu.Lock()
	if h.srv.resumeMarks == nil {
		h.srv.resumeMarks = make(map[string]*resumeMark, 1)
	}
	h.srv.resumeMarks[goneKey] = &resumeMark{nodeID: nodeID, deviceKey: goneKey, trackID: trackID}
	h.srv.resumeMu.Unlock()

	rt.sendError(zat.ErrDeviceGone, zat.DeviceGoneDetail(zat.DeviceGoneUSB, "card 1 vanished"), false)

	evs := awaitEventsUntil(t, rt.events, 10*time.Second, func(evs []ctrlEvent) bool {
		for _, ev := range evs {
			if ev.typ == zat.TypeVolume && ev.volume.SessionID != "" && ev.volume.Volume == 100 {
				return true
			}
		}
		return false
	})
	// Mute first: a session-less VOLUME 0 must precede the demoted SETUP, and
	// the re-asserted VOLUME 0 for the new session must sit between PLAY and
	// the restore.
	muteIdx, setupIdx, playIdx, reassertIdx, restoreIdx := -1, -1, -1, -1, -1
	var demotedSID string
	for i, ev := range evs {
		switch {
		case ev.typ == zat.TypeVolume && ev.volume.SessionID == "" && ev.volume.Volume == 0 && muteIdx < 0:
			muteIdx = i
		case ev.typ == zat.TypeSetup && ev.setup.ALSADevice == "default" && setupIdx < 0:
			setupIdx, demotedSID = i, ev.setup.SessionID
		case ev.typ == zat.TypePlay && demotedSID != "" && ev.play.SessionID == demotedSID && playIdx < 0:
			playIdx = i
		case ev.typ == zat.TypeVolume && ev.volume.SessionID == demotedSID && ev.volume.Volume == 0 && reassertIdx < 0:
			reassertIdx = i
		case ev.typ == zat.TypeVolume && ev.volume.SessionID == demotedSID && ev.volume.Volume == 100 && restoreIdx < 0:
			restoreIdx = i
		}
	}
	if muteIdx < 0 || setupIdx < 0 || playIdx < 0 || reassertIdx < 0 || restoreIdx < 0 {
		t.Fatalf("demotion frames incomplete: mute=%d setup=%d play=%d remute=%d restore=%d",
			muteIdx, setupIdx, playIdx, reassertIdx, restoreIdx)
	}
	if muteIdx > setupIdx {
		t.Fatal("the demoted SETUP was not muted first")
	}
	if reassertIdx > restoreIdx || reassertIdx < playIdx {
		t.Fatal("the new session was not muted between PLAY and the volume restore")
	}
	if evs[playIdx].play.StartPTS != 22050 {
		t.Fatalf("demoted resume PLAY StartPTS = %d, want the 0.5s breakpoint", evs[playIdx].play.StartPTS)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypeAudio && ev.audioPTS >= 22050
	}); !ok {
		t.Fatal("no audio streamed from the demoted breakpoint")
	}
	if !h.srv.Connected(nodeID) {
		t.Fatal("device_gone dropped the connection")
	}
	notice := awaitNotice(t, h, nodeID, "hw:1,0")
	if !strings.Contains(notice, zat.DeviceGoneUSB) || !strings.Contains(notice, "default") {
		t.Fatalf("notice does not name the reason and the fallback: %q", notice)
	}
	if n := lenMarks(h.srv); n != 0 {
		t.Fatalf("the gone output kept a resume mark: %d", n)
	}
	h.srv.demoteMu.Lock()
	demoting := len(h.srv.demoting)
	h.srv.demoteMu.Unlock()
	if demoting != 0 {
		t.Fatalf("demotion guard left %d outputs in flight", demoting)
	}
	rt.drop()
}

// TestDeviceGoneDemotesToConfiguredDefault: the node's chosen output wins over
// the machine default, matching the "降级到该节点默认设备" wording.
func TestDeviceGoneDemotesToConfiguredDefault(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-gone-dac", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	dac := "hw:2,0"
	if _, err := h.nodes.Patch(nodeID, node.Patch{DacDevice: &dac}); err != nil {
		t.Fatal(err)
	}
	rt := newResumeTerm(t, h, nodeID, secret)
	rt.caps = zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:1,0", "hw:2,0"}}
	rt.connect()
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	// The operator gate works with the choice: a configured default that is
	// not activated would be unplayable, exactly like 播放设备管理 intends.
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:2,0", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, makeDeviceKey(nodeID, "hw:1,0")); err != nil {
		t.Fatalf("start on the doomed DAC: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio before the removal")
	}
	rt.sendError(zat.ErrDeviceGone, zat.DeviceGoneDetail(zat.DeviceGoneAlsa, "snd_pcm_writei: No such device"), false)

	ev, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool {
		return ev.typ == zat.TypeSetup && ev.setup.ALSADevice == "hw:2,0"
	})
	if !ok {
		t.Fatal("the demotion never targeted the configured default")
	}
	if !ev.setup.LockDevice {
		t.Fatal("demotion SETUP did not lock the fallback output")
	}
	awaitNotice(t, h, nodeID, "hw:2,0")
	rt.drop()
}

// TestDeviceGoneNoFallbackKeepsIdle: when the vanished device is already the
// machine default and no node default is configured, nothing restarts and the
// console gets the reason.
func TestDeviceGoneNoFallbackKeepsIdle(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-gone-none", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	rt := newResumeTerm(t, h, nodeID, secret)
	rt.connect()
	if _, _, err := h.srv.Enqueue(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio before the removal")
	}
	rt.sendError(zat.ErrDeviceGone, zat.DeviceGoneDetail(zat.DeviceGoneWaveOut, "waveOut 0 disappeared"), false)

	awaitNotice(t, h, nodeID, "没有可用的默认设备")
	assertQuiet(t, rt.events, 700*time.Millisecond)
	if !h.srv.Connected(nodeID) {
		t.Fatal("the refused demotion dropped the connection")
	}
	rt.drop()
}

// TestDeviceGoneDemoteGuardSkipsWhileActive pins the single-flight rule: a
// report arriving while the same output is already demoting neither starts a
// second fallback stream nor overwrites the console notice.
func TestDeviceGoneDemoteGuardSkipsWhileActive(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-gone-guard", true)
	trackID, _ := h.addWAVTrack(t, 200000)
	rt := newResumeTerm(t, h, nodeID, secret)
	rt.caps = zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:1,0"}}
	rt.connect()
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, trackID, makeDeviceKey(nodeID, "hw:1,0")); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, ok := awaitEvent(t, rt.events, 5*time.Second, func(ev ctrlEvent) bool { return ev.typ == zat.TypeAudio }); !ok {
		t.Fatal("no audio before the removal")
	}
	key := makeDeviceKey(nodeID, "hw:1,0")
	if !h.srv.beginDemote(key) {
		t.Fatal("the guard started busy")
	}
	rt.sendError(zat.ErrDeviceGone, zat.DeviceGoneDetail(zat.DeviceGoneUSB, "duplicate report"), false)
	assertQuiet(t, rt.events, 700*time.Millisecond)
	if st, err := h.srv.Status(nodeID); err != nil || st.Notice != "" {
		t.Fatalf("the guarded report left a notice: %+v %v", st, err)
	}
	h.srv.endDemote(key)
	rt.drop()
}

// TestDeviceGoneFatalReportStillDropsEndpoint: the non-fatal demotion branch
// must not swallow legacy fatal errors — an ordinary fatal ERROR still tears
// the read loop down.
func TestDeviceGoneFatalReportStillDropsEndpoint(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-gone-fatal", true)
	rt := newResumeTerm(t, h, nodeID, secret)
	rt.connect()
	rt.sendError(zat.ErrDeviceGone, zat.DeviceGoneDetail(zat.DeviceGoneUSB, "old agent sent it fatal"), true)
	deadline := time.Now().Add(3 * time.Second)
	for h.srv.Connected(nodeID) {
		if time.Now().After(deadline) {
			t.Fatal("a fatal device_gone kept the endpoint registered")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
