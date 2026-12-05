package zatserver

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/decode"
	"hifihub/server/internal/library"
	"hifihub/zat"
)

// An unanswered SETUP used to be read as "this terminal cannot do it", which sent
// the track straight into the PCM fallback ladder. At a queue boundary the terminal
// is usually still finishing the previous session, so the silence says nothing: the
// play path now re-sends the identical SETUP once before the ladder is allowed to
// touch the format.

// shortSetupWait pulls the server-side SETUP deadline down so a silent terminal is
// reproducible in milliseconds instead of the production 8s per attempt.
func shortSetupWait(t *testing.T) {
	t.Helper()
	old := setupWait
	setupWait = 250 * time.Millisecond
	t.Cleanup(func() { setupWait = old })
}

// registerDoPNode registers a node whose DAC is enabled and set to DoP.
func registerDoPNode(t *testing.T, h *harness, alias string) (string, string) {
	t.Helper()
	nodeID, secret := h.register(t, alias, true)
	if _, err := h.st.DB.Exec(`UPDATE nodes SET dac_device='hw:0,0' WHERE node_id=?`, nodeID); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SetDeviceDSDMode(nodeID, "hw:0,0", "dop"); err != nil {
		t.Fatal(err)
	}
	return nodeID, secret
}

func dopCaps() zat.Caps {
	return zat.Caps{MaxChannels: 2, DoP: true, ALSADevices: []string{"hw:0,0"},
		ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "Test DAC"}}}
}

// mountScanned mounts a temp share, lets the test lay down fixtures and returns the
// tracks the scan found.
func mountScanned(t *testing.T, h *harness, write func(target string)) []library.Track {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	write(target)
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) == 0 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	return tracks
}

func dsdTrack(t *testing.T, tracks []library.Track) library.Track {
	t.Helper()
	for _, tr := range tracks {
		if strings.EqualFold(filepath.Ext(tr.Path), ".dsf") {
			return tr
		}
	}
	t.Fatalf("no dsf track in %+v", tracks)
	return library.Track{}
}

func pcmTrack(t *testing.T, tracks []library.Track) library.Track {
	t.Helper()
	for _, tr := range tracks {
		if strings.EqualFold(filepath.Ext(tr.Path), ".wav") {
			return tr
		}
	}
	t.Fatalf("no wav track in %+v", tracks)
	return library.Track{}
}

func setupsOf(evs []ctrlEvent) []zat.Setup {
	var out []zat.Setup
	for _, ev := range evs {
		if ev.typ == zat.TypeSetup {
			out = append(out, ev.setup)
		}
	}
	return out
}

// logCollector collects server logs behind a mutex: endpoint goroutines from a
// session can still log after the default logger has been restored.
type logCollector struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	quit bool
}

func (l *logCollector) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.quit {
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *logCollector) lineContaining(marker string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range strings.Split(l.buf.String(), "\n") {
		if strings.Contains(line, marker) {
			return line
		}
	}
	return ""
}

// captureLogs points the default slog logger at a collector for the test's duration.
func captureLogs(t *testing.T) *logCollector {
	t.Helper()
	c := &logCollector{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(c, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		c.mu.Lock()
		c.quit = true
		c.mu.Unlock()
		slog.SetDefault(old)
	})
	return c
}

// TestSetupTimeoutRetryKeepsDoP is the production symptom: the acknowledgement of a
// DSD track's SETUP arrives after the deadline, and the track must stay on DoP once
// the identical SETUP goes out again instead of being converted to PCM.
func TestSetupTimeoutRetryKeepsDoP(t *testing.T) {
	shortSetupWait(t)
	h := setup(t)
	nodeID, secret := registerDoPNode(t, h, "ep-setup-retry")
	tracks := mountScanned(t, h, func(target string) {
		dir := filepath.Join(target, "DSD")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestDSF(t, filepath.Join(dir, "one.dsf"))
	})
	dsd := dsdTrack(t, tracks)
	var seen int
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       dopCaps(),
		bitPerfect: true,
		persistent: true,
		silentSetup: func(zat.Setup) bool {
			seen++
			return seen == 1
		},
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, dsd.ID, makeDeviceKey(nodeID, "hw:0,0")); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	first := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	second := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if !first.setup.DoP || !second.setup.DoP {
		t.Fatalf("setups = %+v / %+v", first.setup, second.setup)
	}
	if first.setup != second.setup {
		t.Fatalf("the retry changed the request: first=%+v retry=%+v", first.setup, second.setup)
	}
	if extra := setupsOf(collectEvents(events, 500*time.Millisecond)); len(extra) != 0 {
		t.Fatalf("only one retry is allowed, got %+v", extra)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil || !st.DoP || st.Converted || st.DSDRate != 2822400 {
		t.Fatalf("status after retry = %+v err=%v", st, err)
	}
	_ = h.srv.Stop(nodeID)
}

// TestSetupTimeoutRetryFallsBackWithWarning is the other half: a terminal that stays
// silent twice must still reach the existing ladder, and losing the DSD session has
// to show up in the log as a warning carrying the reason.
func TestSetupTimeoutRetryFallsBackWithWarning(t *testing.T) {
	shortSetupWait(t)
	logs := captureLogs(t)
	h := setup(t)
	nodeID, secret := registerDoPNode(t, h, "ep-setup-retry-fallback")
	tracks := mountScanned(t, h, func(target string) {
		dir := filepath.Join(target, "DSD")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestDSF(t, filepath.Join(dir, "one.dsf"))
	})
	dsd := dsdTrack(t, tracks)
	oldOpen := openFallbackPCM
	defer func() { openFallbackPCM = oldOpen }()
	openFallbackPCM = func(path string, rate, channels, durationMS int) (decode.Decoder, error) {
		return &fakePCMDecoder{format: decode.PCMFormat{Format: zat.S24LE, Rate: rate, Channels: channels}, total: uint64(rate)}, nil
	}
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:        dopCaps(),
		bitPerfect:  true,
		silentSetup: func(su zat.Setup) bool { return su.DoP },
	}, ready, events)
	<-ready
	if _, err := h.srv.StartPlayDevice(context.Background(), nodeID, dsd.ID, makeDeviceKey(nodeID, "hw:0,0")); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	setups := setupsOf(collectEvents(events, 2*time.Second))
	if len(setups) != 3 {
		t.Fatalf("want two DoP attempts plus one PCM fallback, got %+v", setups)
	}
	if !setups[0].DoP || setups[0] != setups[1] || setups[2].DoP {
		t.Fatalf("setup sequence = %+v", setups)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil || !st.Converted || st.DoP {
		t.Fatalf("fallback status = %+v err=%v", st, err)
	}
	line := logs.lineContaining("zat pcm fallback ready")
	if line == "" {
		t.Fatalf("no fallback log captured")
	}
	if !strings.Contains(line, "level=WARN") {
		t.Errorf("a DSD session lost to PCM must be a warning: %s", line)
	}
	if !strings.Contains(line, "终端 SETUP 超时") {
		t.Errorf("the fallback log must carry the reason: %s", line)
	}
	_ = h.srv.Stop(nodeID)
}

// TestMixedQueueTimeoutRetryKeepsEachFormat covers the boundary the field hit: a
// queue that crosses DSD into PCM. The timed-out SETUP at the hand-off must not
// resample the 48kHz track, which is what the ladder did to it before.
func TestMixedQueueTimeoutRetryKeepsEachFormat(t *testing.T) {
	shortSetupWait(t)
	h := setup(t)
	nodeID, secret := registerDoPNode(t, h, "ep-mixed-retry")
	tracks := mountScanned(t, h, func(target string) {
		dsd := filepath.Join(target, "DSD")
		pcm := filepath.Join(target, "Artist", "Album")
		for _, dir := range []string{dsd, pcm} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeTestDSF(t, filepath.Join(dsd, "one.dsf"))
		writeWAV(t, filepath.Join(pcm, "song.wav"), 48000, 2, 16, rampPCM(2000, 2, 2))
	})
	dsd, wav := dsdTrack(t, tracks), pcmTrack(t, tracks)
	var seen int
	ready := make(chan struct{}, 1)
	events := make(chan ctrlEvent, 512)
	go runCtrlEndpointOpts(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       dopCaps(),
		bitPerfect: true,
		persistent: true,
		// the auto-advance into the PCM track is the one that races the teardown
		silentSetup: func(zat.Setup) bool {
			seen++
			return seen == 2
		},
	}, ready, events)
	<-ready
	if err := h.srv.SetQueue(nodeID, []string{dsd.ID, wav.ID}, 0); err != nil {
		t.Fatalf("set queue: %v", err)
	}
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 0); err != nil {
		t.Fatalf("jump: %v", err)
	}
	first := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if first.setup.TrackID != dsd.ID || !first.setup.DoP {
		t.Fatalf("dsf setup = %+v", first.setup)
	}
	second := waitEvent(t, events, zat.TypeSetup, 30*time.Second)
	if second.setup.TrackID != wav.ID || second.setup.DoP || second.setup.Rate != 48000 {
		t.Fatalf("pcm setup = %+v", second.setup)
	}
	third := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if third.setup != second.setup {
		t.Fatalf("retry changed the request: first=%+v retry=%+v", second.setup, third.setup)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil || st.Converted || st.DoP {
		t.Fatalf("mixed status = %+v err=%v", st, err)
	}
	if st.TrackID != wav.ID {
		t.Fatalf("status track = %s want %s", st.TrackID, wav.ID)
	}
	_ = h.srv.Stop(nodeID)
}
