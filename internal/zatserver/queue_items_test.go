package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// queueIDs lives in queue_test.go; these edits reuse it.

func TestQueueRemoveItemBasics(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "rm-basic", true)
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, list, 1); err != nil {
		t.Fatal(err)
	}

	// Removing a row before the cursor shifts it; the current track stays put.
	q, session, err := h.srv.RemoveQueueItemDevice(context.Background(), nodeID, 0, "")
	if err != nil || session != "" {
		t.Fatalf("remove head: %v %q", err, session)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["c"]}) || q.Position != 0 ||
		q.Tracks[0].TrackID != ids["b"] {
		t.Fatalf("remove head state: %+v", q)
	}

	// Out-of-range indexes never touch the stored queue.
	if _, _, err := h.srv.RemoveQueueItemDevice(context.Background(), nodeID, 9, ""); !errors.Is(err, ErrQueueIndex) {
		t.Fatalf("remove past end: %v", err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(context.Background(), nodeID, -1, ""); !errors.Is(err, ErrQueueIndex) {
		t.Fatalf("remove before head: %v", err)
	}

	// Removing a row after the cursor leaves it alone.
	q, _, err = h.srv.RemoveQueueItemDevice(context.Background(), nodeID, 1, "")
	if err != nil || !equalStrings(queueIDs(q), []string{ids["b"]}) || q.Position != 0 {
		t.Fatalf("remove tail: %+v %v", q, err)
	}

	// Emptying the queue removes it and clears the cursor.
	q, _, err = h.srv.RemoveQueueItemDevice(context.Background(), nodeID, 0, "")
	if err != nil || len(q.Tracks) != 0 || q.Position != 0 {
		t.Fatalf("remove last: %+v %v", q, err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(context.Background(), nodeID, 0, ""); !errors.Is(err, ErrQueueEmpty) {
		t.Fatalf("remove from empty: %v", err)
	}
}

func TestQueueRemoveCurrentStepsLikeAutoAdvance(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "rm-step", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	ctx := context.Background()

	// Sequence with a successor: the entry after the deleted one takes the cursor.
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, 0, ""); err != nil {
		t.Fatal(err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["b"] {
		t.Fatalf("sequence remove current: pos=%d track=%s", pos, tr)
	}

	// Sequence at the end: no successor exists, so the cursor clamps onto the
	// last remaining entry (and playback would stop — same as EOF at the tail).
	if err := h.srv.SetQueue(nodeID, list, 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, 2, ""); err != nil {
		t.Fatal(err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("sequence remove at end: pos=%d track=%s", pos, tr)
	}

	// loop_all wraps, matching its auto-advance branch.
	if err := h.srv.SetQueue(nodeID, list, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeLoopAll); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, 2, ""); err != nil {
		t.Fatal(err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] {
		t.Fatalf("loop_all remove current at tail should wrap: pos=%d track=%s", pos, tr)
	}

	// The playback mode survives the edit.
	if mode, _, _ := storedQueueMeta(t, h, devKey); mode != QueueModeLoopAll {
		t.Fatalf("mode dropped by remove: %q", mode)
	}
}

func TestQueueRemoveItemShuffleRows(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "rm-shuffle", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	ctx := context.Background()

	// A 0.97 row: the materialised track_ids ARE the playback order and
	// shuffle_order is empty. Editing one index must remove exactly that entry
	// and keep the anchored cursor.
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.ShuffleOrder) != 0 || q.Position != 0 || q.Tracks[0].TrackID != ids["a"] {
		t.Fatalf("shuffle did not materialise anchored: %+v", q)
	}
	shuffled := queueIDs(q)
	q, _, err = h.srv.RemoveQueueItemDevice(ctx, nodeID, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{}, shuffled[:1]...), shuffled[2:]...)
	if !equalStrings(queueIDs(q), want) || q.Position != 0 || q.Tracks[0].TrackID != ids["a"] {
		t.Fatalf("remove from materialised row: got %v pos=%d, want %v anchored on %s",
			queueIDs(q), q.Position, want, ids["a"])
	}
	if _, err := h.st.DB.Exec(`DELETE FROM playback_queue WHERE device_key=?`, devKey); err != nil {
		t.Fatal(err)
	}

	// A legacy row: track_ids and shuffle_order disagree. The edit folds the
	// frozen order first (idempotent) — the played prefix [a,b] and the cursor
	// on b (index 1) stay put and only the unplayed suffix follows the frozen
	// order, giving [a,b,c] — then removes the entry the client's index named
	// (b, the current row), which advances through the folded order.
	idsJSON, _ := json.Marshal(list)
	orderJSON, _ := json.Marshal([]string{ids["c"], ids["b"], ids["a"]})
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)`,
		devKey, string(idsJSON), 1, 9, QueueModeShuffle, string(orderJSON)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, 1, ""); err != nil { // remove b (display AND current)
		t.Fatal(err)
	}
	mode, order, pos := storedQueueMeta(t, h, devKey)
	if mode != QueueModeShuffle || len(order) != 0 {
		t.Fatalf("legacy row after remove: mode=%q order=%v", mode, order)
	}
	got := storedQueueIDs(t, h, devKey)
	if !equalStrings(got, []string{ids["a"], ids["c"]}) {
		t.Fatalf("legacy remove dropped the wrong entries: %v", got)
	}
	// b sat at folded index 1; with it gone the successor c takes index 1.
	if pos != 1 {
		t.Fatalf("legacy remove cursor not folded: pos=%d", pos)
	}
}

func TestQueueMoveItemAnchors(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "mv-item", true)
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}

	// Dragging the current row moves the cursor with it.
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.MoveQueueItemDevice(nodeID, 0, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["c"], ids["a"]}) || q.Position != 2 {
		t.Fatalf("move current: %+v", q)
	}

	// A move that does not cross the cursor leaves it on the same track.
	q, err = h.srv.MoveQueueItemDevice(nodeID, 2, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), list) || q.Position != 0 {
		t.Fatalf("move back: %+v", q)
	}

	// The destination clamps into range instead of failing.
	if q, err = h.srv.MoveQueueItemDevice(nodeID, 0, 99, ""); err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["c"], ids["a"]}) || q.Position != 2 {
		t.Fatalf("clamped tail move: %+v", q)
	}
	if q, err = h.srv.MoveQueueItemDevice(nodeID, 2, -5, ""); err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), list) || q.Position != 0 {
		t.Fatalf("clamped head move: %+v", q)
	}

	// Out-of-range source and an empty queue use the shared queue sentinels.
	if _, err := h.srv.MoveQueueItemDevice(nodeID, 5, 0, ""); !errors.Is(err, ErrQueueIndex) {
		t.Fatalf("move past end: %v", err)
	}
	if err := h.srv.SetQueue(nodeID, nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.MoveQueueItemDevice(nodeID, 0, 0, ""); !errors.Is(err, ErrQueueEmpty) {
		t.Fatalf("move on empty: %v", err)
	}
}

func TestQueueMoveItemMaterialisedShuffleKeepsMode(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "mv-shuffle-live", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	shuffled := []string{ids["a"], ids["c"], ids["b"]}
	if !equalStrings(queueIDs(q), shuffled) {
		t.Fatalf("materialised shuffle = %v", queueIDs(q))
	}
	// A drag on a materialised shuffle row is just the user naming the new
	// playback order: the move persists, shuffle stays on and the cursor rides
	// the dragged current track.
	q, err = h.srv.MoveQueueItemDevice(nodeID, 0, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	moved := []string{ids["c"], ids["b"], ids["a"]}
	if q.Mode != QueueModeShuffle || q.Position != 2 || !equalStrings(queueIDs(q), moved) || len(q.ShuffleOrder) != 0 {
		t.Fatalf("shuffle move = %v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
	if mode, order, _ := storedQueueMeta(t, h, devKey); mode != QueueModeShuffle || len(order) != 0 {
		t.Fatalf("stored after move: mode=%q order=%v", mode, order)
	}
	// The whole-table PUT path agrees with the single-item verb: same mode,
	// same user order, stale shuffle order gone.
	reordered := []string{ids["b"], ids["a"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, reordered, 1); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.Queue(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if q.Mode != QueueModeShuffle || q.Position != 1 || !equalStrings(queueIDs(q), reordered) || len(q.ShuffleOrder) != 0 {
		t.Fatalf("shuffle set queue = %v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
	if mode, order, _ := storedQueueMeta(t, h, devKey); mode != QueueModeShuffle || len(order) != 0 {
		t.Fatalf("stored after whole-table edit: mode=%q order=%v", mode, order)
	}
}

func TestQueueMoveItemLegacyShuffleRow(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "mv-shuffle", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	idsJSON, _ := json.Marshal(list)
	orderJSON, _ := json.Marshal([]string{ids["c"], ids["b"], ids["a"]})
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)`,
		devKey, string(idsJSON), 1, 9, QueueModeShuffle, string(orderJSON)); err != nil {
		t.Fatal(err)
	}

	// Moving display row 0 (a) to the slot held by display row 2 (c): the fold
	// keeps the played prefix [a,b] and the cursor on b, arranging only the
	// unplayed suffix per the frozen order — which materialises [a,b,c] — then
	// the move is anchored on the track ids: a lands after c and the cursor
	// rides b to index 0. The frozen order itself is dropped: naming slots
	// while shuffling is a rewrite, exactly as the whole-table PUT treats it.
	q, err := h.srv.MoveQueueItemDevice(nodeID, 0, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["c"], ids["a"]}) {
		t.Fatalf("legacy move folded result: %v", queueIDs(q))
	}
	if q.Position != 0 || q.Tracks[q.Position].TrackID != ids["b"] {
		t.Fatalf("legacy move lost the cursor anchor: %+v", q)
	}
	if _, order, _ := storedQueueMeta(t, h, devKey); len(order) != 0 {
		t.Fatalf("legacy move kept the frozen order: %v", order)
	}
}
