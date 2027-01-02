package zatserver

import (
	"context"
	"errors"
	"fmt"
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

	_, rows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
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
	_, again, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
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
	_, rows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "rot000", RadioScope{}, 5, "track", 0)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	key := radioKey(t, h, nodeID)
	if got, _, _ := h.srv.RadioDraftRows(key); len(got) != len(rows) {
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
	if got, _, albums := h.srv.RadioDraftRows(key); got != nil || albums != nil {
		t.Fatal("the confirmed batch is still waiting to be confirmed")
	}
	// A live session no longer blocks the preview: the panel keeps offering a swappable list
	// while radio runs, and a confirm there queues behind the tail instead of opening twice.
	if _, onRows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil || len(onRows) != radioBatch {
		t.Fatalf("draft while on: %d rows, err %v", len(onRows), err)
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
	_, rows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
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

	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
		t.Fatalf("draft: %v", err)
	}
	h.srv.radio.mu.Lock()
	h.srv.radio.drafts[key].CreatedAt -= radioDraftKeep + 1
	h.srv.radio.mu.Unlock()

	if got, _, _ := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("an aged draft is still being shown: %d rows", len(got))
	}
	if _, _, err := h.srv.RadioCommit(context.Background(), nodeID, ""); !errors.Is(err, ErrRadioNoDraft) {
		t.Fatalf("commit of an aged draft: %v, want %v", err, ErrRadioNoDraft)
	}

	// A fresh preview can still be set aside: 先不播 is the same stop the live session uses, and
	// it must not leave a batch behind for the next visitor to confirm by accident.
	_, fresh, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
	if err != nil {
		t.Fatalf("re-draft: %v", err)
	}
	if len(fresh) != radioBatch {
		t.Fatalf("re-draft served %d rows, want %d", len(fresh), radioBatch)
	}
	if stopped, err := h.srv.RadioStop(nodeID, ""); err != nil || stopped {
		t.Fatalf("stop with only a preview: stopped=%v err=%v, want false and no error", stopped, err)
	}
	if got, _, _ := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("stop left %d drafted rows behind", len(got))
	}
}

func TestRadioStartDropsAPreviewedBatch(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-start-over", true)
	radioSeedRows(t, h.st, 40)
	key := radioKey(t, h, nodeID)

	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
		t.Fatalf("draft: %v", err)
	}
	if _, _, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 0); err != nil {
		t.Fatalf("start over a preview: %v", err)
	}
	if got, _, _ := h.srv.RadioDraftRows(key); got != nil {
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
	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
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
	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
		t.Fatalf("re-draft: %v", err)
	}
	if err := h.srv.SetQueue(nodeID, nil, 0); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := h.srv.RadioDraftRows(key); got != nil {
		t.Fatalf("clearing the queue left a %d-row preview behind", len(got))
	}
}

// Album-granular drafts stand for whole records: the card carries the album's full
// membership minus what the queue already holds, one album per artist, and 换一批
// moves to different albums rather than re-slicing the same records.
func TestRadioDraftAlbumsAreWholeRecords(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-album", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	// Ten more artists so the swap has somewhere to go: the seeded four albums alone
	// would exhaust the batch before the second press.
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("alb%03d", i)
		artist := fmt.Sprintf("Act%02d", i%10)
		if _, err := h.st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album_artist,album,genre,duration_ms,year,scanned_at,decodable)
			VALUES(?,'rsrc',?,?,?,?,?,?,?,180000,2001,1,1)`,
			id, "/radio/"+id+".flac", id+".flac", "Track "+id, artist, artist, artist+" LP", "Electronic;Ambient"); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}

	unit, rows, albums, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "album", 0)
	if err != nil {
		t.Fatalf("album draft: %v", err)
	}
	if unit != "album" || rows != nil {
		t.Fatalf("album draft answered in track shape: unit=%q rows=%d", unit, len(rows))
	}
	if len(albums) != radioBatch {
		t.Fatalf("album batch of %d, want %d", len(albums), radioBatch)
	}
	seenAlbums := map[string]bool{}
	seenArtists := map[string]bool{}
	for _, al := range albums {
		key := radioAlbumKey(al.Artist, al.Album)
		if seenAlbums[key] || seenArtists[al.Artist] {
			t.Fatalf("the batch repeated %s / %s", al.Artist, al.Album)
		}
		seenAlbums[key] = true
		seenArtists[al.Artist] = true
		if al.TrackCount != len(al.TrackIDs) || al.TrackCount == 0 || al.DurationMS <= 0 || al.Reason == "" {
			t.Fatalf("an album card is not whole: %+v", al)
		}
		for _, id := range al.TrackIDs {
			if id == a || id == b {
				t.Fatalf("queued %s reappeared inside the album card", id)
			}
		}
	}

	_, _, swapped, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "album", 0)
	if err != nil {
		t.Fatalf("second album draft: %v", err)
	}
	for _, al := range swapped {
		if seenAlbums[radioAlbumKey(al.Artist, al.Album)] {
			t.Fatalf("the swapped batch returned %s / %s", al.Artist, al.Album)
		}
	}
}

// A confirm behind a running session is a tail push: no second session, the batch
// lands at the end, and the served count follows the pushed rows.
func TestRadioCommitWhileOnPushesToTheTail(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-on-commit", true)
	radioSeedRows(t, h.st, 40)

	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
		t.Fatalf("first draft: %v", err)
	}
	sess, q, err := h.srv.RadioCommit(context.Background(), nodeID, "")
	if err != nil {
		t.Fatalf("first commit: %v", err)
	}
	first := len(queueIDs(q))
	key := radioKey(t, h, nodeID)

	if _, _, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0); err != nil {
		t.Fatalf("draft while on: %v", err)
	}
	sess2, q2, err := h.srv.RadioCommit(context.Background(), nodeID, "")
	if err != nil {
		t.Fatalf("tail commit: %v", err)
	}
	got := queueIDs(q2)
	if len(got) != first+radioBatch {
		t.Fatalf("the tail push left the queue at %d rows, want %d", len(got), first+radioBatch)
	}
	if sess2 == nil || sess.CreatedAt != sess2.CreatedAt || sess2.Served != first+radioBatch {
		t.Fatalf("the tail push replaced or miscounted the session: %+v vs %+v", sess2, sess)
	}
	if h.srv.RadioSnapshot(key) == nil {
		t.Fatal("the tail push stopped the running session")
	}
	if d, _, _ := h.srv.RadioDraftRows(key); d != nil {
		t.Fatal("the tail push did not consume the drafted batch")
	}
}

// draftRowIDs projects a preview's rows onto their track ids.
func draftRowIDs(rows []QueueTrack) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.TrackID)
	}
	return out
}

// The row-level veto of 「不再推荐」: the refused row leaves the board, the same face backfills
// the batch in its place's stead, and the veto stands across every later batch — swaps included.
// Undo lifts the veto without resurrecting the row on screen.
func TestRadioBlockVetoesTheRowAndStandsAcrossBatches(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-block", true)
	a, _, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	_, rows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
	if err != nil {
		t.Fatalf("draft: %v", err)
	}
	vetoed, rest := rows[0].TrackID, rows[1:]

	unit, after, _, err := h.srv.RadioBlock(nodeID, "", []string{vetoed}, false)
	if err != nil {
		t.Fatalf("block: %v", err)
	}
	if unit != "track" || len(after) != radioBatch {
		t.Fatalf("the veto returned unit %q with %d rows, want a full track batch", unit, len(after))
	}
	if containsID(draftRowIDs(after), vetoed) {
		t.Fatal("the vetoed row is still on the board")
	}
	for i, old := range rest {
		if after[i].TrackID != old.TrackID {
			t.Fatalf("row %d moved under the veto: %s -> %s", i, old.TrackID, after[i].TrackID)
		}
	}
	// The veto stands through every swap the listener presses afterwards.
	for i := 0; i < 4; i++ {
		_, again, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 0)
		if err != nil {
			t.Fatalf("swap %d: %v", i, err)
		}
		if containsID(draftRowIDs(again), vetoed) {
			t.Fatalf("swap %d re-served the vetoed row", i)
		}
	}
	// The veto list rides the persisted marker: a restart must not forget refusals.
	var raw string
	if err := h.st.DB.QueryRow(`SELECT value FROM server_state WHERE key=?`, radioStateKey).Scan(&raw); err != nil || !strings.Contains(raw, vetoed) {
		t.Fatalf("the veto list never persisted: %q err=%v", raw, err)
	}
	if _, _, _, err := h.srv.RadioBlock(nodeID, "", []string{vetoed}, true); err != nil {
		t.Fatalf("undo: %v", err)
	}
	h.srv.radio.mu.Lock()
	_, stood := h.srv.radio.blocked[vetoed]
	h.srv.radio.mu.Unlock()
	if stood {
		t.Fatal("the undo left the veto standing")
	}
}

// The veto list is capped, evicting the oldest refusals: an uncapped marker would join every
// backup and the feature promises bounded storage, not a growing tombstone pile.
func TestRadioBlockListIsCappedAtItsCeiling(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-block-cap", true)
	radioSeedRows(t, h.st, radioBlockMax+10)
	ids := make([]string, 0, radioBlockMax+10)
	for i := 0; i < radioBlockMax+10; i++ {
		ids = append(ids, fmt.Sprintf("vx%04d", i))
	}
	if _, _, _, err := h.srv.RadioBlock(nodeID, "", ids, false); err != nil {
		t.Fatalf("block: %v", err)
	}
	h.srv.radio.mu.Lock()
	n := len(h.srv.radio.blocked)
	h.srv.radio.mu.Unlock()
	if n != radioBlockMax {
		t.Fatalf("the veto list holds %d ids, want the cap of %d", n, radioBlockMax)
	}
}

// An album card is whole-record semantics: vetoing it drops the card, backfills another record,
// and the refused album is gone from every later batch because its full membership is vetoed.
func TestRadioBlockAlbumCardDropsTheRecord(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-block-album", true)
	a, b, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("blk%03d", i)
		artist := fmt.Sprintf("Act%02d", i%10)
		if _, err := h.st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album_artist,album,genre,duration_ms,year,scanned_at,decodable)
			VALUES(?,'rsrc',?,?,?,?,?,?,?,180000,2001,1,1)`,
			id, "/radio/"+id+".flac", id+".flac", "Track "+id, artist, artist, artist+" LP", "Electronic;Ambient"); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	_, _, albums, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "album", 0)
	if err != nil {
		t.Fatalf("album draft: %v", err)
	}
	vetoed := albums[0]
	rest := albums[1:]

	unit, _, after, err := h.srv.RadioBlock(nodeID, "", vetoed.TrackIDs, false)
	if err != nil {
		t.Fatalf("album block: %v", err)
	}
	if unit != "album" || len(after) != radioBatch {
		t.Fatalf("the veto returned unit %q with %d cards, want a full album batch", unit, len(after))
	}
	vetoKey := radioAlbumKey(vetoed.Artist, vetoed.Album)
	for _, al := range after {
		if radioAlbumKey(al.Artist, al.Album) == vetoKey {
			t.Fatal("the vetoed album is still on the board")
		}
		if containsID(al.TrackIDs, vetoed.TrackIDs[0]) {
			t.Fatal("the vetoed record's tracks leaked into a kept card")
		}
	}
	for i, old := range rest {
		if radioAlbumKey(after[i].Artist, after[i].Album) != radioAlbumKey(old.Artist, old.Album) {
			t.Fatalf("card %d moved under the veto", i)
		}
	}
	for i := 0; i < 3; i++ {
		_, _, again, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "album", 0)
		if err != nil {
			t.Fatalf("album swap %d: %v", i, err)
		}
		for _, al := range again {
			if radioAlbumKey(al.Artist, al.Album) == vetoKey {
				t.Fatalf("album swap %d returned the vetoed record", i)
			}
		}
	}
}

// 每批条数是随意听偏好里的第四档：草稿按它铺行，超限夹到闭集上界，确认后的会话照这一档续排；
// 重调只动旋钮不重置别的档——没带批数的那一路维持会话原样。
func TestRadioBatchDialSizesTheBoardAndSession(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "radio-batch", true)
	a, _, _, _ := h.addTwoTracks(t)
	radioSeedRows(t, h.st, 40)
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	_, rows, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 8)
	if err != nil {
		t.Fatalf("draft(8): %v", err)
	}
	if len(rows) != 8 {
		t.Fatalf("a batch of 8 drafted %d rows", len(rows))
	}
	// 否决之后补位补回同一档，不是退回引擎默认的五。
	vetoed := rows[0].TrackID
	_, after, _, err := h.srv.RadioBlock(nodeID, "", []string{vetoed}, false)
	if err != nil {
		t.Fatalf("block: %v", err)
	}
	if len(after) != 8 || containsID(draftRowIDs(after), vetoed) {
		t.Fatalf("the veto refilled to %d rows on a batch of 8", len(after))
	}
	// 越界夹到闭集上界，0 与负数回引擎默认。
	_, clamped, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", radioCountMax+50)
	if err != nil {
		t.Fatalf("draft(clamp): %v", err)
	}
	if len(clamped) != radioCountMax {
		t.Fatalf("an oversized batch drafted %d rows, want the cap of %d", len(clamped), radioCountMax)
	}

	sess, _, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 3)
	if err != nil {
		t.Fatalf("start(3): %v", err)
	}
	if sess.Batch != 3 {
		t.Fatalf("the session runs on batch %d, want 3", sess.Batch)
	}
	if got := len(mustQueue(t, h, nodeID).Tracks); got != 4 {
		t.Fatalf("a batch of 3 topped the queue up to %d rows, want one queued plus three", got)
	}
	// 台开着时预览随会话那档走：设置里改批数之前，板上行数对的就是续排用的数。
	if _, behind, _, err := h.srv.RadioDraft(context.Background(), nodeID, "", "", RadioScope{}, 5, "track", 8); err != nil {
		t.Fatalf("draft behind session: %v", err)
	} else if len(behind) != 3 {
		t.Fatalf("a preview behind a batch-3 session served %d rows, want 3", len(behind))
	}
	if sess, err = h.srv.RadioSetPrefs(context.Background(), nodeID, "", RadioScope{}, 5, 0); err != nil {
		t.Fatalf("retune(keep): %v", err)
	}
	if sess.Batch != 3 {
		t.Fatalf("a retune without a batch reset it to %d", sess.Batch)
	}
	if sess, err = h.srv.RadioSetPrefs(context.Background(), nodeID, "", RadioScope{}, 5, 10); err != nil {
		t.Fatalf("retune(10): %v", err)
	}
	if sess.Batch != 10 {
		t.Fatalf("the retuned session runs on batch %d, want 10", sess.Batch)
	}
	// 批数随会话落盘：重启后仍按这一档续排，不回默认。
	var raw string
	if err := h.st.DB.QueryRow(`SELECT value FROM server_state WHERE key=?`, radioStateKey).Scan(&raw); err != nil || !strings.Contains(raw, `"batch":10`) {
		t.Fatalf("the batch never persisted: %q err=%v", raw, err)
	}
}
