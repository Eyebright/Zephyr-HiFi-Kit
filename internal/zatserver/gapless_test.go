package zatserver

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/zat"
)

// T10 phase one (server half): a stream that ends at EOF hands the terminal the
// advance hint on STOP — the queue auto-advance follows with a fresh SETUP that
// a gapless sink may answer by reusing its open output handle. Stops that are
// not an EOF (user stop) must stay plain releases.

func TestEofStopCarriesAdvanceHint(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "gapless-advance", true)
	key := makeDeviceKey(nodeID, "hw:0,0")
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:0,0", true); err != nil {
		t.Fatal(err)
	}
	var pts atomic.Uint64
	events := runHandoffEndpoint(t, h.srv.Addr(), nodeID, secret, ctrlOpts{
		caps:       zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"}},
		persistent: true, statusPTS: &pts,
	})
	ids := addHandoffTracks(t, h, "one", "two")
	if err := h.srv.SetQueueDevice(nodeID, key, []string{ids["one"], ids["two"]}, 0); err != nil {
		t.Fatal(err)
	}
	first, err := h.srv.StartPlayDevice(context.Background(), nodeID, ids["one"], key)
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, zat.TypeSetup, 3*time.Second)
	waitEvent(t, events, zat.TypePlay, 3*time.Second)

	// The terminal reports the whole track rendered: awaitPlaybackEnd returns
	// "eof", the stream sends STOP and autoAdvance takes over.
	pts.Store(250000)
	stop := waitEvent(t, events, zat.TypeStop, 5*time.Second)
	if stop.stop.SessionID != first {
		t.Fatalf("EOF stop targets session %q want %q", stop.stop.SessionID, first)
	}
	if !stop.stop.Advance {
		t.Fatal("EOF stop must carry the advance hint for gapless reuse")
	}

	// The hint is only truthful while the follow-up actually comes: the queued
	// next track must arrive as a SETUP on the same connection.
	next := waitEvent(t, events, zat.TypeSetup, 5*time.Second)
	if next.setup.SessionID == first || next.setup.SessionID == "" {
		t.Fatalf("auto-advance SETUP reused the finished session id: %+v", next.setup)
	}

	// A later user stop is a plain release, never a reuse promise.
	pts.Store(0)
	drainEvents(events, 200*time.Millisecond)
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatal(err)
	}
	stop = waitEvent(t, events, zat.TypeStop, 5*time.Second)
	if stop.stop.Advance {
		t.Fatal("user stop must not advertise an advance follow-up")
	}
}
