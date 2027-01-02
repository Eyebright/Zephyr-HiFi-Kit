package zatserver

import (
	"context"
	"fmt"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/store"
)

// The reroll is the part the pure picker tests cannot show: it needs a real candidate read
// whose slice is genuinely smaller than the pool it came from. radioPoolMax is a seam, so
// this runs on forty rows instead of twelve hundred.
func TestRadioRerollSwapsToANewFace(t *testing.T) {
	old := radioPoolMax
	radioPoolMax = 12
	t.Cleanup(func() { radioPoolMax = old })

	h := setup(t)
	radioSeedRows(t, h.st, 40)
	sess := radioSessionFor(radioAnchor{Artist: "Aurora"})
	cands, err := h.lib.RadioCandidates(sess.Seed, library.RadioScope{}, radioPoolMax)
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(cands) != radioPoolMax {
		t.Fatalf("read %d rows, want the cap %d: the slice has to be truncated to mean anything", len(cands), radioPoolMax)
	}
	queued := make([]string, 0, len(cands))
	for _, c := range cands {
		queued = append(queued, c.ID)
	}
	now := time.Now().Unix()
	scored := radioScoreAll(cands, sess, queued, now)
	if len(scored) != 0 {
		t.Fatalf("%d rows stayed servable with the whole slice queued, want 0", len(scored))
	}
	if !radioShouldRotate(len(cands), len(scored), sess, now) {
		t.Fatal("a truncated read with nothing left to serve must swap faces")
	}
	previous := sess.Seed
	fresh, ok := h.srv.radioReroll(sess, library.RadioScope{}, queued, now)
	if !ok {
		t.Fatal("reroll reported failure")
	}
	if sess.Seed == previous {
		t.Fatal("reroll kept the old seed")
	}
	if sess.RotatedAt != now {
		t.Fatalf("reroll stamped %d, want %d", sess.RotatedAt, now)
	}
	if len(fresh) == 0 {
		t.Fatal("the new face served nothing")
	}
	inOld := map[string]bool{}
	for _, id := range queued {
		inOld[id] = true
	}
	for _, p := range fresh {
		if inOld[p.ID] {
			t.Fatalf("reroll offered %s from the exhausted slice; the queue exclusion must have dropped it", p.ID)
		}
	}

	// A narrowed pool that runs dry is the listener's filter running out, not a slice to
	// swap: re-rolling would keep offering the same rows the scope already excluded.
	narrow, err := h.lib.RadioCandidates(sess.Seed, library.RadioScope{Artist: "Aurora"}, radioPoolMax)
	if err != nil {
		t.Fatalf("scoped candidates: %v", err)
	}
	if len(narrow) >= radioPoolMax {
		t.Fatalf("artist scope read %d rows, want under the cap %d", len(narrow), radioPoolMax)
	}
	if radioShouldRotate(len(narrow), 0, sess, now+int64(radioRotateHold.Seconds())) {
		t.Fatal("a scope-bounded pool must stop rather than rotate")
	}
}

// The gate and the reroll are only half of it: the fill has to serve from the face it just
// rolled. This drives radioTopUp the way a step does, so the wiring inside it is covered too.
func TestRadioTopUpServesFromTheNewFace(t *testing.T) {
	old := radioPoolMax
	radioPoolMax = 12
	t.Cleanup(func() { radioPoolMax = old })

	h := setup(t)
	nodeID, _ := h.register(t, "radio-rotate-fill", true)
	radioSeedRows(t, h.st, 40)

	sess, _, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{}, 5, 0)
	if err != nil {
		t.Fatalf("radio start: %v", err)
	}
	face, err := h.lib.RadioCandidates(sess.Seed, library.RadioScope{}, radioPoolMax)
	if err != nil {
		t.Fatal(err)
	}
	if len(face) != radioPoolMax {
		t.Fatalf("start read %d rows, want the cap %d", len(face), radioPoolMax)
	}
	queued := make([]string, 0, len(face))
	for _, c := range face {
		queued = append(queued, c.ID)
	}
	// The whole face sits in the queue with the cursor on its last row, so the tail is empty
	// and every candidate is excluded by the queue itself.
	if err := h.srv.SetQueue(nodeID, queued, len(face)-1); err != nil {
		t.Fatal(err)
	}
	target, err := h.srv.resolveTarget(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	h.srv.radioTopUp(context.Background(), target, noAutoStart)

	live := h.srv.RadioSnapshot(target.DeviceKey)
	if live == nil {
		t.Fatal("the session vanished during the top-up")
	}
	if live.Seed == sess.Seed {
		t.Fatal("a drained face was topped up without re-rolling the seed")
	}
	if live.RotatedAt == 0 {
		t.Fatal("the reroll did not stamp its time")
	}
	if live.LastErr != "" {
		t.Fatalf("top-up reported %q", live.LastErr)
	}
	q, err := h.srv.Queue(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tracks) <= len(face) {
		t.Fatalf("queue holds %d rows after a dry face, want the old %d plus new entries", len(q.Tracks), len(face))
	}
	inFace := map[string]bool{}
	for _, id := range queued {
		inFace[id] = true
	}
	for _, tr := range q.Tracks[len(face):] {
		if inFace[tr.TrackID] {
			t.Fatalf("new entry %s came from the exhausted face", tr.TrackID)
		}
	}
}

// A narrowed pool running dry is the listener's own filter used up, and widening is the only
// remedy the console can offer. A failed read or a queue at its capacity are different stops
// where that advice would be wrong, so the stop has to say which one it is.
func TestRadioStallNamesAPoolTheListenerCanWiden(t *testing.T) {
	old := radioPoolMax
	radioPoolMax = 12
	t.Cleanup(func() { radioPoolMax = old })

	h := setup(t)
	nodeID, _ := h.register(t, "radio-stall-kind", true)
	radioSeedRows(t, h.st, 40) // ten rows per artist across four artists
	sess, _, err := h.srv.RadioStart(context.Background(), nodeID, "", "", RadioScope{Artist: "Aurora"}, 5, 0)
	if err != nil {
		t.Fatalf("radio start: %v", err)
	}
	target, err := h.srv.resolveTarget(nodeID, "")
	if err != nil {
		t.Fatal(err)
	}
	face, err := h.lib.RadioCandidates(sess.Seed, library.RadioScope{Artist: "Aurora"}, radioPoolMax)
	if err != nil {
		t.Fatal(err)
	}
	if len(face) >= radioPoolMax {
		t.Fatalf("artist scope read %d rows, want a pool under the cap so rotation stays out of it", len(face))
	}
	queued := make([]string, 0, len(face))
	for _, c := range face {
		queued = append(queued, c.ID)
	}
	if err := h.srv.SetQueue(nodeID, queued, len(face)-1); err != nil {
		t.Fatal(err)
	}
	h.srv.radioTopUp(context.Background(), target, noAutoStart)

	stalled := h.srv.RadioSnapshot(target.DeviceKey)
	if stalled.LastErr == "" {
		t.Fatal("an exhausted narrowed pool must report a stop")
	}
	if stalled.Stall != radioStallPool {
		t.Fatalf("stall = %q, want %q: the console only widens the scope for a used-up pool", stalled.Stall, radioStallPool)
	}

	// Widening back to the library is the remedy the kind promises, so it must actually work,
	// and a successful fill has to clear the stop it followed.
	if _, err := h.srv.RadioSetPrefs(context.Background(), nodeID, "", RadioScope{}, 5, 0); err != nil {
		t.Fatalf("retune: %v", err)
	}
	widened := h.srv.RadioSnapshot(target.DeviceKey)
	if widened.LastErr != "" || widened.Stall != "" {
		t.Fatalf("after widening the scope the session still reports %q / %q", widened.LastErr, widened.Stall)
	}
	q, err := h.srv.Queue(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tracks) <= len(face) {
		t.Fatalf("queue holds %d rows, want the narrowed %d plus entries from the wider pool", len(q.Tracks), len(face))
	}
}

// radioSeedRows puts n playable rows across four artists on one mounted source.
func radioSeedRows(t *testing.T, st *store.Store, n int) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind,status) VALUES('rsrc','localhost','Radio','/radio',1,'local','mounted')`); err != nil {
		t.Fatal(err)
	}
	artists := []string{"Aurora", "Beacon", "Cinder", "Drift"}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("rot%03d", i)
		artist := artists[i%len(artists)]
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album_artist,album,genre,duration_ms,year,scanned_at,decodable)
			VALUES(?,'rsrc',?,?,?,?,?,?,?,210000,2000,1,1)`,
			id, "/radio/"+id+".flac", id+".flac", "Track "+id, artist, artist, artist+" Vol1", "Electronic;Ambient"); err != nil {
			t.Fatal(err)
		}
	}
}
