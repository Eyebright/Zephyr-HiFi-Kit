package zatclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/zat"
)

// T10 phase one: an advance STOP (the source's EOF + auto-advance promise) parks
// the output handle, and the next SETUP may reuse it instead of a full
// close/reopen. These tests pin the two halves of the contract: a same-format
// SETUP must NOT close or reopen the device, and any change to the negotiated
// output (rate, format, channels, PCM/DoP/MQA boundary, device) must fall back
// to the old full-reopen path.

// driveFirstTrack runs one fake-source connection through SETUP/PLAY and renders
// the whole (short) track, so a following STOP sees EOF and drains. It returns
// once the session's PTS reached total_samples.
func driveFirstTrack(t *testing.T, f *fakeSource, sessionID string, su zat.Setup) {
	t.Helper()
	f.accept()
	fr := f.read()
	if fr.Type != zat.TypeHello {
		t.Fatalf("expected HELLO, got %s", fr.Type)
	}
	f.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	su.SessionID = sessionID
	f.send(zat.TypeSetup, su)
	for {
		fr = f.read()
		if fr.Type == zat.TypeSetupAck {
			break
		}
	}
	f.send(zat.TypePlay, zat.Play{SessionID: sessionID})
	f.sendAudio(0, rampPCM(int(su.TotalSamples), su.Channels, su.Format.BytesPerSample()))
}

// waitRendered blocks until the render loop has pushed the whole track into the
// player, so stopPlayback takes the drain path like a real EOF.
func waitRendered(t *testing.T, c *Client, samples uint64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c.Snapshot().PTS >= samples {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the first track never rendered to its end")
}

// waitSetupAck reads frames until the next SETUP_ACK arrives (the connection's
// 5s read deadline bounds the wait; STATUS frames in between are skipped).
func waitSetupAck(t *testing.T, f *fakeSource) zat.SetupAck {
	t.Helper()
	for {
		fr := f.read()
		if fr.Type == zat.TypeSetupAck {
			var sa zat.SetupAck
			if err := json.Unmarshal(fr.Payload, &sa); err != nil {
				t.Fatalf("setup ack decode: %v", err)
			}
			return sa
		}
		if fr.Type == zat.TypeError {
			t.Fatalf("unexpected ERROR while waiting for SETUP_ACK: %s", fr.Payload)
		}
	}
}

func reuseSetup(sessionID, trackID string) zat.Setup {
	return zat.Setup{SessionID: sessionID, TrackID: trackID, Format: zat.S16LE,
		Rate: 44100, Channels: 2, TotalSamples: 882, ALSADevice: "default"}
}

// newReuseFixture wires a client whose factory always returns the same counting
// player, so open/close totals across track changes are directly observable.
func newReuseFixture(t *testing.T, f *fakeSource) (*Client, *testPlayer) {
	t.Helper()
	fp := &testPlayer{}
	c := New(f.addr(), "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "default"}} })
	c.WithPlayerFactory(func() player.Player { return fp })
	return c, fp
}

func playFirstTrack(t *testing.T, f *fakeSource, c *Client) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
	t.Cleanup(func() { cutLive(f) })
	driveFirstTrack(t, f, "s-1", reuseSetup("s-1", "trk-1"))
	waitRendered(t, c, 882)
	f.send(zat.TypeStop, zat.Stop{SessionID: "s-1", Advance: true})
}

// TestAdvanceStopSameFormatReusesHandle is the core gapless pin: the second
// same-format SETUP must acknowledge without ever closing or reopening the
// player, and it must reset the position bookkeeping.
func TestAdvanceStopSameFormatReusesHandle(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	c, fp := newReuseFixture(t, f)
	playFirstTrack(t, f, c)

	// Wait until the parked handle exists: the stop was acked once the next
	// SETUP's handling proceeds, so give the loop a beat to settle.
	time.Sleep(150 * time.Millisecond)
	f.send(zat.TypeSetup, reuseSetup("s-2", "trk-2"))
	ack := waitSetupAck(t, f)
	if !ack.OK {
		t.Fatalf("reuse SETUP was not acknowledged: %+v", ack)
	}
	if ack.Opened.Format != zat.S16LE || ack.Opened.Rate != 44100 || ack.Opened.Channels != 2 {
		t.Fatalf("reuse ack lost the opened params: %+v", ack.Opened)
	}
	opens, drains, drops, closes := fp.counts()
	if opens != 1 {
		t.Fatalf("same-format reuse reopened the device: opens=%d", opens)
	}
	if closes != 0 {
		t.Fatalf("advance STOP closed the handle: closes=%d", closes)
	}
	if drains != 1 || drops != 0 {
		t.Fatalf("EOF stop must drain without dropping: drains=%d drops=%d", drains, drops)
	}
	// Same format ≠ same track: the new session starts from a clean position.
	snap := c.Snapshot()
	if snap.PTS != 0 || snap.SessionID != "s-2" || snap.TrackID != "trk-2" {
		t.Fatalf("reuse kept the old track position/identity: %+v", snap)
	}

	// Volume and metadata still apply per the new track on the reused path.
	f.send(zat.TypeTrackMeta, zat.TrackMeta{TrackID: "trk-2", Title: "Next", Artist: "Band"})
	f.send(zat.TypeVolume, zat.Volume{SessionID: "s-2", Volume: 60})
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap = c.Snapshot()
		if snap.Title == "Next" && snap.Volume == 60 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metadata/volume did not apply on the reuse path: %+v", snap)
		}
		time.Sleep(20 * time.Millisecond)
	}
	opens, _, _, closes = fp.counts()
	if opens != 1 || closes != 0 {
		t.Fatalf("meta/volume disturbed the reused handle: opens=%d closes=%d", opens, closes)
	}
	if got := fp.reactivationCount(); got != 1 {
		t.Fatalf("reuse did not reactivate the drained handle: reactivations=%d", got)
	}

	// The reused handle must actually render the next track: a drain leaves the
	// backend inactive, so writing audio after reuse has to reach the device and
	// advance PTS instead of failing with a stale-handle write error.
	f.send(zat.TypePlay, zat.Play{SessionID: "s-2"})
	next := rampPCM(882, 2, 2)
	f.sendAudio(0, next)
	deadline = time.Now().Add(3 * time.Second)
	for {
		snap = c.Snapshot()
		_, writes, _, _ := fp.snapshot()
		if snap.PTS >= 882 && writes >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reused handle did not render the next track: snap=%+v writes=%d", snap, writes)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _, _, _ := fp.snapshot()
	if len(got) != 2*len(next) {
		t.Fatalf("next track PCM missing from reused handle: got %d bytes want %d", len(got), 2*len(next))
	}
	opens, _, _, closes = fp.counts()
	if opens != 1 || closes != 0 {
		t.Fatalf("next track audio reopened the reused handle: opens=%d closes=%d", opens, closes)
	}
}

// TestAdvanceStopFormatChangeReopens pins the fallback: any negotiated-output
// difference must close the held handle and reopen the device the old way.
func TestAdvanceStopFormatChangeReopens(t *testing.T) {
	cases := []struct {
		name  string
		tweak func(su *zat.Setup)
	}{
		{"rate", func(su *zat.Setup) { su.Rate = 48000 }},
		{"format", func(su *zat.Setup) { su.Format = zat.S24LE }},
		{"channels", func(su *zat.Setup) { su.Channels = 1 }},
		{"dop", func(su *zat.Setup) { su.DoP = true; su.DSDRate = 2822400 }},
		{"mqa", func(su *zat.Setup) { su.MQA = true }},
		{"device", func(su *zat.Setup) { su.ALSADevice = "hw:1,0"; su.LockDevice = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeSource(t)
			defer f.close()
			c, fp := newReuseFixture(t, f)
			// Open the first track as DoP/MQA-free PCM, then park on advance.
			first := reuseSetup("s-1", "trk-1")
			if tc.name == "device" {
				first.ALSADevice = "default"
			}
			done := make(chan error, 1)
			go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
			t.Cleanup(func() { cutLive(f) })
			driveFirstTrack(t, f, "s-1", first)
			waitRendered(t, c, 882)
			f.send(zat.TypeStop, zat.Stop{SessionID: "s-1", Advance: true})
			time.Sleep(150 * time.Millisecond)

			second := reuseSetup("s-2", "trk-2")
			tc.tweak(&second)
			f.send(zat.TypeSetup, second)
			ack := waitSetupAck(t, f)
			if !ack.OK {
				t.Fatalf("reopen after format change was not acknowledged: %+v", ack)
			}
			opens, _, _, closes := fp.counts()
			if opens != 2 || closes != 1 {
				t.Fatalf("output change %q must close+reopen: opens=%d closes=%d", tc.name, opens, closes)
			}
		})
	}
}

func TestAdvanceStopReuseFallsBackToReopenWhenReactivateFails(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	c, fp := newReuseFixture(t, f)
	fp.reactivateErr = errors.New("reactivate failed")
	playFirstTrack(t, f, c)
	time.Sleep(150 * time.Millisecond)

	f.send(zat.TypeSetup, reuseSetup("s-2", "trk-2"))
	ack := waitSetupAck(t, f)
	if !ack.OK {
		t.Fatalf("fallback reopen was not acknowledged: %+v", ack)
	}
	opens, drains, drops, closes := fp.counts()
	if opens != 2 || closes != 1 || drains != 1 || drops != 1 {
		t.Fatalf("failed reactivate did not close+reopen: opens=%d drains=%d drops=%d closes=%d",
			opens, drains, drops, closes)
	}
	f.send(zat.TypePlay, zat.Play{SessionID: "s-2"})
	f.sendAudio(0, rampPCM(882, 2, 2))
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap := c.Snapshot()
		_, writes, _, _ := fp.snapshot()
		if snap.PTS >= 882 && writes >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reopened fallback handle did not render: snap=%+v writes=%d", snap, writes)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestWriteFailureRebuildsAndRetriesChunk: a backend write error on a live
// handle must rebuild the output and replay the same chunk, not just report a
// non-fatal underrun and drop it.
func TestWriteFailureRebuildsAndRetriesChunk(t *testing.T) {
	src := newFakeSource(t)
	defer src.close()
	fp := &testPlayer{}
	c := newTestClient(src.addr(), fp)
	runClient(c)
	src.accept()
	src.read() // HELLO
	src.send(zat.TypeHelloAck, zat.HelloAck{ServerVersion: "test/0.1", Caps: zat.Caps{MaxChannels: 2}})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-heal", TrackID: "trk-1",
		Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	for {
		if fr := src.read(); fr.Type == zat.TypeSetupAck {
			break
		}
	}
	src.send(zat.TypePlay, zat.Play{SessionID: "s-heal"})
	fp.mu.Lock()
	fp.writeFails = 1
	fp.mu.Unlock()
	pcm := rampPCM(882, 2, 2)
	src.sendAudio(0, pcm)
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap := c.Snapshot()
		if snap.PTS >= 882 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("write failure was not recovered: snap=%+v", snap)
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, writes, _, _ := fp.snapshot()
	if writes != 1 || !bytes.Equal(got, pcm) {
		t.Fatalf("retried chunk missing: writes=%d bytes=%d want %d", writes, len(got), len(pcm))
	}
	opens, _, _, closes := fp.counts()
	if opens != 2 || closes != 1 {
		t.Fatalf("write failure did not rebuild the output: opens=%d closes=%d", opens, closes)
	}
}

// TestPlainStopClosesWithoutReuse: a STOP without the advance hint keeps the old
// behaviour — the device is released immediately even at EOF.
func TestPlainStopClosesWithoutReuse(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	c, fp := newReuseFixture(t, f)
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
	t.Cleanup(func() { cutLive(f) })
	driveFirstTrack(t, f, "s-1", reuseSetup("s-1", "trk-1"))
	waitRendered(t, c, 882)
	f.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, _, _, closes := fp.counts(); closes == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a plain EOF stop never closed the handle")
		}
		time.Sleep(20 * time.Millisecond)
	}
	opens, _, _, _ := fp.counts()
	if opens != 1 {
		t.Fatalf("plain stop must not reopen anything: opens=%d", opens)
	}
}

// TestReuseHoldExpiresWithoutNextSetup pins the lease: if the promised
// auto-advance SETUP never arrives, the parked handle is released on its own.
func TestReuseHoldExpiresWithoutNextSetup(t *testing.T) {
	restore := trackReuseWindow
	trackReuseWindow = 150 * time.Millisecond
	defer func() { trackReuseWindow = restore }()

	f := newFakeSource(t)
	defer f.close()
	c, fp := newReuseFixture(t, f)
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
	t.Cleanup(func() { cutLive(f) })
	driveFirstTrack(t, f, "s-1", reuseSetup("s-1", "trk-1"))
	waitRendered(t, c, 882)
	f.send(zat.TypeStop, zat.Stop{SessionID: "s-1", Advance: true})
	time.Sleep(60 * time.Millisecond)
	if _, _, _, closes := fp.counts(); closes != 0 {
		t.Fatal("the advance stop closed the handle instead of parking it")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, _, _, closes := fp.counts(); closes == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the expired reuse hold never released the device")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestReuseHoldSurvivesThenReconnectReplaces: the T12 interaction — after an
// advance stop the session is STOPPED, so a connection drop must NOT park it in
// the disconnect hold (nothing is rendering); the handle is released instead.
func TestReuseHoldDropDoesNotEnterDisconnectHold(t *testing.T) {
	f := newFakeSource(t)
	defer f.close()
	c, fp := newReuseFixture(t, f)
	done := make(chan error, 1)
	go func() { done <- c.connectAndServe(context.Background(), "n-1", "secret-1") }()
	driveFirstTrack(t, f, "s-1", reuseSetup("s-1", "trk-1"))
	waitRendered(t, c, 882)
	f.send(zat.TypeStop, zat.Stop{SessionID: "s-1", Advance: true})
	time.Sleep(60 * time.Millisecond)
	cutLive(f)
	waitConnDone(t, done)
	c.mu.Lock()
	held := c.held
	c.mu.Unlock()
	if held != nil {
		t.Fatal("a stopped-for-reuse session must not enter the disconnect hold")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, _, _, closes := fp.counts(); closes > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("dropping a parked reuse handle never closed it")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
