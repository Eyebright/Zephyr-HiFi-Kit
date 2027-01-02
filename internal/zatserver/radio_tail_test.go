package zatserver

import (
	"context"
	"testing"
)

// Radio extends a queue; it does not get to replace what the listener already put in it.
// A real-device run showed the opposite: turning radio on with an idle device and a track
// still waiting moved the cursor onto the first radio pick and played it, so the last queued
// track never came up and the panel read as though it had been swapped out. The append was
// never the problem — radioTopUp inserts at the tail — the cursor rule inside the batch
// enqueue was.
func TestRadioStartLeavesQueuedRunwayFirst(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "radio-runway", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 64)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	// a is spent, b is still queued and unplayed, so the tail is one row: under the low-water
	// mark, and the row that must keep its turn.
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	_, q, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 0)
	if err != nil {
		t.Fatalf("radio start: %v", err)
	}
	if q.Position != 1 || q.Tracks[1].TrackID != b {
		t.Fatalf("start put the cursor at %d (%s), want the queued row %s at 1",
			q.Position, q.Tracks[q.Position].TrackID, b)
	}
	if got := queueIDs(q); len(got) < 3 || got[0] != a || got[1] != b {
		t.Fatalf("radio entries landed in front of the queued rows: %v", got)
	}
	res := nextResult(t, results)
	if res.setup.TrackID != b {
		t.Fatalf("radio start played %s, want the queued %s first", res.setup.TrackID, b)
	}
	waitQuiet(t, h, nodeID)
}

// The other half of the rule: once nothing is waiting, starting radio must still take over the
// cursor, otherwise the button looks dead on a queue that ran to its end. The seeded pool rows
// exist only in the index, so no SETUP reaches the endpoint here — the assertion is about where
// the cursor lands, which is decided before the track is opened.
func TestRadioStartOnDrainedQueuePlaysFirstPick(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "radio-drained", true)
	a, _, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 64)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	// Cursor on the last row: the tail is empty, so the batch's own head is next in line.
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	_, q, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 0)
	if err != nil {
		t.Fatalf("radio start: %v", err)
	}
	if len(q.Tracks) < 2 || q.Tracks[1].TrackID == a {
		t.Fatalf("no batch landed behind the spent row: %v", queueIDs(q))
	}
	if q.Position != 1 {
		t.Fatalf("drained queue left the cursor at %d, want the first radio entry at 1", q.Position)
	}
}

// Shuffle mode adds a second way to lie about what is playing: the batch re-rolls the unplayed
// suffix after the cursor moves, so a start that names a track instead of the cursor row can
// play something several rows away from the highlighted one.
func TestRadioStartInShufflePlaysItsOwnCursorRow(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, secret := h.register(t, "radio-shuffle", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 64)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	_, q, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 0)
	if err != nil {
		t.Fatalf("radio start in shuffle: %v", err)
	}
	if q.Mode != QueueModeShuffle {
		t.Fatalf("mode after start: %s", q.Mode)
	}
	if q.Position < 0 || q.Position >= len(q.Tracks) {
		t.Fatalf("cursor outside the queue: %d of %d rows", q.Position, len(q.Tracks))
	}
	cur := q.Tracks[q.Position].TrackID
	if cur != b {
		t.Fatalf("cursor row is %s, want the queued %s ahead of the batch", cur, b)
	}
	res := nextResult(t, results)
	if res.setup.TrackID != cur {
		t.Fatalf("shuffle start played %s while the cursor row is %s", res.setup.TrackID, cur)
	}
	if !containsID(queueIDs(q), a) || !containsID(queueIDs(q), b) {
		t.Fatalf("queued rows lost to the re-roll: %v", queueIDs(q))
	}
	waitQuiet(t, h, nodeID)
}

func containsID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
