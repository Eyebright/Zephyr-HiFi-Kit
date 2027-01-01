package zatserver

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The home card asks radio for a batch it can look at before it agrees to hear it: draft,
// optionally swap the batch, then confirm. These tests hold the three promises that make that
// honest — a draft writes nothing, a swap never repeats a row the listener already refused, and
// a confirm queues the very rows it showed and opens the session behind them.

func TestRadioDraftTouchesNoQueue(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-draft", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	before := queueIDs(mustQueue(t, h, nodeID))

	rows, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	if len(rows) != radioBatch {
		t.Fatalf("draft served %d rows, want a full batch of %d", len(rows), radioBatch)
	}
	for _, row := range rows {
		// A preview the listener cannot read is not a preview: the candidate row a scorer sees
		// carries no title, so the draft has to resolve it before showing it.
		if !strings.HasPrefix(row.Title, "Track ") || row.TrackID == "" {
			t.Fatalf("drafted row has no display name: %+v", row)
		}
		if !containsID(before, row.TrackID) {
			continue
		}
		t.Fatalf("draft offered %s, which the queue already holds", row.TrackID)
	}
	if got := queueIDs(mustQueue(t, h, nodeID)); len(got) != len(before) {
		t.Fatalf("a draft moved the queue: %v -> %v", before, got)
	}
	if h.srv.RadioSnapshot(radioKey(t, h, nodeID)) != nil {
		t.Fatal("a draft opened a session; only a confirm may do that")
	}

	// 换一批: the batch on screen is excluded, so the next read moves on instead of showing the
	// same five rows in a different order.
	again, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5)
	if err != nil {
		t.Fatalf("second draft: %v", err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.TrackID] = true
	}
	for _, row := range again {
		if seen[row.TrackID] {
			t.Fatalf("the swapped batch repeated %s from the previous one", row.TrackID)
		}
	}
}

func TestRadioCommitQueuesTheDraftAndOpensTheSession(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-commit", true)
	a, _, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	rows, err := h.srv.RadioDraft(context.Background(), nodeID, "", "rot000", RadioScope{}, 5)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	key := radioKey(t, h, nodeID)
	if got := h.srv.RadioDraftRows(key); len(got) != len(rows) {
		t.Fatalf("the drafted batch is not what the queue poll would show: %d vs %d", len(got), len(rows))
	}

	sess, q, err := h.srv.RadioCommit(context.Background(), nodeID, "")
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	want := make([]string, 0, len(rows))
	for _, row := range rows {
		want = append(want, row.TrackID)
	}
	got := queueIDs(q)
	if len(got) != len(want)+1 {
		t.Fatalf("commit queued %d rows over the spent one, want %d", len(got)-1, len(want))
	}
	// The batch keeps the order the listener confirmed, in the same order it was shown, and lands
	// behind what was already there.
	for i, id := range want {
		if got[i+1] != id {
			t.Fatalf("row %d after the spent one is %s, want the drafted %s", i+1, got[i+1], id)
		}
	}
	if sess == nil || sess.Served != len(want) {
		t.Fatalf("session after commit: %+v", sess)
	}
	if sess.AnchorID != "rot000" {
		t.Fatalf("commit dropped the preview's anchor %q", sess.AnchorID)
	}
	// The disclosures the listener read are the ones the queue rows carry afterwards, so the
	// sub-line under a confirmed row does not change under their feet.
	shown := map[string]string{}
	for _, row := range rows {
		if row.Reason != "" {
			shown[row.TrackID] = row.Reason
		}
	}
	if len(shown) == 0 {
		t.Fatal("a genre-anchored preview showed no disclosure at all; the fixture stopped testing anything")
	}
	stored := h.srv.RadioReasons(key)
	for id, reason := range shown {
		if stored[id] != reason {
			t.Fatalf("row %s was previewed as %q and served as %q", id, reason, stored[id])
		}
	}
	if len(sess.LastArtists) == 0 {
		t.Fatal("commit did not roll the confirmed batch into the anti-cluster tail")
	}
	if h.srv.RadioDraftRows(key) != nil {
		t.Fatal("the confirmed batch is still waiting to be confirmed")
	}
	// A live session has nothing left to preview: the tail fills by itself from here.
	if _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5); !errors.Is(err, ErrRadioActive) {
		t.Fatalf("draft while on: %v, want %v", err, ErrRadioActive)
	}
}

func TestRadioCommitLeavesQueuedRunwayFirst(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "radio-commit-runway", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 64)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	// a is the row being heard, b still waits: confirming a batch must not spend b's turn, which
	// is exactly the complaint the draft flow cannot be allowed to reintroduce.
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	rows, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	_, q, err := h.srv.RadioCommit(context.Background(), nodeID, "")
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if q.Position != 1 || q.Tracks[1].TrackID != b {
		t.Fatalf("commit put the cursor at %d (%s), want the queued %s at 1",
			q.Position, q.Tracks[q.Position].TrackID, b)
	}
	got := queueIDs(q)
	if got[0] != a || got[1] != b {
		t.Fatalf("the confirmed batch landed in front of the queued rows: %v", got)
	}
	res := nextResult(t, results)
	if res.setup.TrackID != b {
		t.Fatalf("commit played %s, want the queued %s first", res.setup.TrackID, b)
	}
	for _, row := range rows {
		if !containsID(got, row.TrackID) {
			t.Fatalf("confirmed row %s never reached the queue: %v", row.TrackID, got)
		}
	}
	waitQuiet(t, h, nodeID)
}

func TestRadioDraftExpiresAndStopDropsIt(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-draft-age", true)
	radioSeedRows(t, h.st, 40)
	key := radioKey(t, h, nodeID)

	if _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5); err != nil {
		t.Fatalf("draft: %v", err)
	}
	h.srv.radio.mu.Lock()
	h.srv.radio.drafts[key].CreatedAt -= radioDraftKeep + 1
	h.srv.radio.mu.Unlock()

	if got := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("an aged draft is still being shown: %d rows", len(got))
	}
	if _, _, err := h.srv.RadioCommit(context.Background(), nodeID, ""); !errors.Is(err, ErrRadioNoDraft) {
		t.Fatalf("commit of an aged draft: %v, want %v", err, ErrRadioNoDraft)
	}

	// A fresh preview can still be set aside: 先不播 is the same stop the live session uses, and
	// it must not leave a batch behind for the next visitor to confirm by accident.
	fresh, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5)
	if err != nil {
		t.Fatalf("re-draft: %v", err)
	}
	if len(fresh) != radioBatch {
		t.Fatalf("re-draft served %d rows, want %d", len(fresh), radioBatch)
	}
	if stopped, err := h.srv.RadioStop(nodeID, ""); err != nil || stopped {
		t.Fatalf("stop with only a preview: stopped=%v err=%v, want false and no error", stopped, err)
	}
	if got := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("stop left %d drafted rows behind", len(got))
	}
}

func TestRadioStartDropsAPreviewedBatch(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-start-over", true)
	radioSeedRows(t, h.st, 40)
	key := radioKey(t, h, nodeID)

	if _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5); err != nil {
		t.Fatalf("draft: %v", err)
	}
	if _, _, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5); err != nil {
		t.Fatalf("start over a preview: %v", err)
	}
	if got := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("starting radio left a %d-row preview on screen", len(got))
	}
}

// radioKey resolves the device key a draft or session is filed under, which is what the poll
// reads back. Tests take it instead of assuming the empty string survives resolution.
func radioKey(t *testing.T, h *harness, nodeID string) string {
	t.Helper()
	target, err := h.srv.resolveTarget(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	return target.DeviceKey
}

func mustQueue(t *testing.T, h *harness, nodeID string) QueueState {
	t.Helper()
	q, err := h.srv.QueueDevice(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// 清空全部 is the listener saying they are done with this string, so the session has to leave
// with the rows: a live session tops the queue back up on the next step, which makes the clear
// look broken. A non-empty rewrite is not that signal, so only the empty write stops it.
func TestQueueClearStopsRadio(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-clear", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	key := radioKey(t, h, nodeID)

	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5); err != nil {
		t.Fatalf("draft: %v", err)
	}
	if _, _, err := h.srv.RadioCommit(context.Background(), nodeID, ""); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if h.srv.RadioSnapshot(key) == nil {
		t.Fatal("commit opened no session")
	}

	if err := h.srv.SetQueue(nodeID, []string{b}, 0); err != nil {
		t.Fatal(err)
	}
	if h.srv.RadioSnapshot(key) == nil {
		t.Fatal("a non-empty queue edit stopped radio")
	}

	if err := h.srv.SetQueue(nodeID, nil, 0); err != nil {
		t.Fatal(err)
	}
	if sess := h.srv.RadioSnapshot(key); sess != nil {
		t.Fatalf("clearing the queue left radio on: %+v", sess)
	}
	if got := queueIDs(mustQueue(t, h, nodeID)); len(got) != 0 {
		t.Fatalf("the cleared queue holds %v after radio stopped", got)
	}

	// A preview leaves with the clear too: the batch it describes was meant for rows that no
	// longer exist, and the next visitor must not confirm it by accident.
	if _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5); err != nil {
		t.Fatalf("re-draft: %v", err)
	}
	if err := h.srv.SetQueue(nodeID, nil, 0); err != nil {
		t.Fatal(err)
	}
	if got := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("clearing the queue left a %d-row preview behind", len(got))
	}
}
