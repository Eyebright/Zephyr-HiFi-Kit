package library

import (
	"errors"
	"testing"
	"time"

	"hifihub/server/internal/store"
)

// seedHistory writes one playback start straight into play_history; the drill
// tests care about ordering, not about how the row got there.
func seedHistory(t *testing.T, st *store.Store, id, node, track string, at int64) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES(?,?,?,?)`,
		id, node, track, at); err != nil {
		t.Fatal(err)
	}
}

func historyIDs(hs []HistoryEntry) []string {
	out := make([]string, len(hs))
	for i, h := range hs {
		out[i] = h.ID
	}
	return out
}

// TestHistoryPinnedFirst covers the shortlist ordering contract the console
// renders blind: pinned tracks lead, the rest keeps started_at DESC, and the
// LIMIT/OFFSET pages walk the exact sequence the single query returns.
func TestHistoryPinnedFirst(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, "/mnt/zephyr")
	m, err := s.AddMount(AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	seedTrack(t, st, m.ID, "t1", "One")
	seedTrack(t, st, m.ID, "t2", "Two")
	now := time.Now().Unix()
	seedHistory(t, st, "h1", "n1", "t1", now-30)
	seedHistory(t, st, "h2", "n1", "t2", now-20)
	seedHistory(t, st, "h3", "n2", "t1", now-10)
	seedHistory(t, st, "h4", "n2", "gone", now)

	// Baseline: pure time order, nothing pinned.
	hs, err := s.ListHistory("", 10, 0)
	if err != nil || len(hs) != 4 || hs[0].ID != "h4" || hs[3].ID != "h1" {
		t.Fatalf("unpinned order wrong: %+v %v", hs, err)
	}
	for _, h := range hs {
		if h.Pinned {
			t.Fatalf("unexpected pin flag before pinning: %+v", hs)
		}
	}

	if err := s.SetTrackPin("t1", true); err != nil {
		t.Fatal(err)
	}
	hs, err = s.ListHistory("", 10, 0)
	if err != nil || len(hs) != 4 {
		t.Fatalf("pinned list shape wrong: %+v %v", hs, err)
	}
	// Both t1 rows ride to the front, time-descending among themselves; the
	// other rows keep their relative time order behind them.
	if got := historyIDs(hs); got[0] != "h3" || got[1] != "h1" || got[2] != "h4" || got[3] != "h2" {
		t.Fatalf("pinned-first order wrong: %v", got)
	}
	if !hs[0].Pinned || !hs[1].Pinned || hs[2].Pinned || hs[3].Pinned {
		t.Fatalf("pinned flags wrong: %+v", hs)
	}

	// Paging is consistent with the rendered order: size-2 pages concatenate to
	// the full list, and the flag travels with the row on every page.
	full := historyIDs(hs)
	var paged []string
	for off := 0; ; off += 2 {
		page, err := s.ListHistory("", 2, off)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if off < 4 && page[0].Pinned != (off < 2) {
			t.Fatalf("page %d pin flag wrong: %+v", off, page)
		}
		paged = append(paged, historyIDs(page)...)
		if len(page) < 2 {
			break
		}
	}
	if len(paged) != len(full) {
		t.Fatalf("paging lost rows: %v vs %v", paged, full)
	}
	for i := range full {
		if paged[i] != full[i] {
			t.Fatalf("page walk diverges at %d: %v vs %v", i, paged, full)
		}
	}

	// Unpinning drops t1 back into the pure time sequence.
	if err := s.SetTrackPin("t1", false); err != nil {
		t.Fatal(err)
	}
	hs, err = s.ListHistory("", 10, 0)
	if err != nil || len(hs) != 4 || hs[0].ID != "h4" || hs[1].ID != "h3" || hs[2].ID != "h2" || hs[3].ID != "h1" {
		t.Fatalf("unpin did not restore time order: %+v %v", hs, err)
	}
	for _, h := range hs {
		if h.Pinned {
			t.Fatalf("pin flag survived unpin: %+v", hs)
		}
	}
}

// TestSetTrackPinIdempotent pins both directions: re-pinning is a no-rows-
// changed INSERT that keeps the original pinned_at, re-unpinning never errors,
// and the empty key is refused before touching the store.
func TestSetTrackPinIdempotent(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, "/mnt/zephyr")
	if err := s.SetTrackPin("", true); !errors.Is(err, ErrEmptyPin) {
		t.Fatalf("empty pin = %v, want ErrEmptyPin", err)
	}
	if err := s.SetTrackPin("   ", false); !errors.Is(err, ErrEmptyPin) {
		t.Fatalf("blank unpin = %v, want ErrEmptyPin", err)
	}
	// Unpinning something never pinned affects no rows and stays a plain nil.
	if err := s.SetTrackPin("t9", false); err != nil {
		t.Fatalf("unpin of absent key: %v", err)
	}
	if ids, err := s.PinnedTracks(); err != nil || len(ids) != 0 {
		t.Fatalf("shortlist not empty: %v %v", ids, err)
	}

	if err := s.SetTrackPin(" t9 ", true); err != nil {
		t.Fatal(err)
	}
	// Age the row, then re-pin: ON CONFLICT DO NOTHING must preserve it.
	if _, err := st.DB.Exec(`UPDATE recent_pins SET pinned_at=1 WHERE kind='track' AND key='t9'`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTrackPin("t9", true); err != nil {
		t.Fatalf("repeat pin: %v", err)
	}
	var again int64
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM recent_pins`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("repeat pin duplicated the row: %d %v", n, err)
	}
	if err := st.DB.QueryRow(`SELECT pinned_at FROM recent_pins WHERE kind='track' AND key='t9'`).Scan(&again); err != nil || again != 1 {
		t.Fatalf("repeat pin rewrote pinned_at=%d, want the preserved 1 (%v)", again, err)
	}

	if err := s.SetTrackPin("t9", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTrackPin("t9", false); err != nil {
		t.Fatalf("repeat unpin: %v", err)
	}
	if ids, err := s.PinnedTracks(); err != nil || len(ids) != 0 {
		t.Fatalf("shortlist after unpin: %v %v", ids, err)
	}
}

// TestPinnedTracksOrderAndTrim shows the shortlist is its own surface: PinnedTracks
// answers newest-pin first, and a hard trim of play_history (the maintenance
// path deletes rows outright, unlike the soft clear) leaves it untouched.
func TestPinnedTracksOrderAndTrim(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, "/mnt/zephyr")
	now := time.Now().Unix()
	seedHistory(t, st, "h1", "n1", "pa", now-10)
	seedHistory(t, st, "h2", "n1", "pb", now)
	if err := s.SetTrackPin("pb", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTrackPin("pa", true); err != nil {
		t.Fatal(err)
	}
	// Second-granularity timestamps can tie inside one test run; force distinct
	// pin ages so the newest-first contract is deterministic.
	if _, err := st.DB.Exec(`UPDATE recent_pins SET pinned_at=100 WHERE key='pb'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE recent_pins SET pinned_at=200 WHERE key='pa'`); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.PinnedTracks(); err != nil || len(ids) != 2 || ids[0] != "pa" || ids[1] != "pb" {
		t.Fatalf("PinnedTracks order: %v %v", ids, err)
	}
	// The flags still show up on the history rows before the trim.
	hs, err := s.ListHistory("", 10, 0)
	if err != nil || len(hs) != 2 || !hs[0].Pinned || !hs[1].Pinned {
		t.Fatalf("pinned flags pre-trim: %+v %v", hs, err)
	}
	// Maintenance hard-deletes the playback rows; the shortlist survives, which
	// is what lets a pin land again the moment the track is heard next time.
	if _, err := st.DB.Exec(`DELETE FROM play_history`); err != nil {
		t.Fatal(err)
	}
	if ids, err := s.PinnedTracks(); err != nil || len(ids) != 2 || ids[0] != "pa" || ids[1] != "pb" {
		t.Fatalf("shortlist did not survive the history trim: %v %v", ids, err)
	}
	if hs, err := s.ListHistory("", 10, 0); err != nil || len(hs) != 0 {
		t.Fatalf("history rows gone but listed: %+v %v", hs, err)
	}
}

// TestHistoryPinIgnoresHiddenRows pins the hide/pin independence: hiding is a
// display verb on the row, pinning marks the track, and the two never leak into
// each other — including through the soft whole-table clear.
func TestHistoryPinIgnoresHiddenRows(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, "/mnt/zephyr")
	now := time.Now().Unix()
	seedHistory(t, st, "h1", "n1", "hid", now-10)
	seedHistory(t, st, "h2", "n1", "vis", now)
	if _, err := s.HideHistory([]string{"h1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTrackPin("hid", true); err != nil {
		t.Fatal(err)
	}
	hs, err := s.ListHistory("", 10, 0)
	if err != nil || len(hs) != 1 || hs[0].ID != "h2" || hs[0].Pinned {
		t.Fatalf("hidden row resurfaced through its pin: %+v %v", hs, err)
	}
	// The soft clear hides everything, and the pin flag simply has no row to
	// decorate — but the shortlist itself is untouched.
	if n, err := s.ClearHistory(); err != nil || n != 1 {
		t.Fatalf("ClearHistory = %d %v (want 1, h1 already hidden)", n, err)
	}
	if hs, err := s.ListHistory("", 10, 0); err != nil || len(hs) != 0 {
		t.Fatalf("history listed after clear: %+v %v", hs, err)
	}
	ids, err := s.PinnedTracks()
	if err != nil || len(ids) != 1 || ids[0] != "hid" {
		t.Fatalf("clear dropped the shortlist: %v %v", ids, err)
	}
}
