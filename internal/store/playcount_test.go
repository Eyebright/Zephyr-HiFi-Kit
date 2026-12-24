package store

import (
	"path/filepath"
	"testing"
)

// Browse reads tracks.play_count instead of grouping play_history per request,
// so the column must agree with the aggregate it replaced — through play
// inserts, history deletes and track_id rewrites, a source removed and rescanned
// (the track row dies and is born again with its history still pointing at it),
// and history that arrives before the track row exists (restore ordering).
// The DB owns this invariant through triggers, so every writer — the service,
// the restore path, a test fixture — keeps it without cooperation.
func TestTrackPlayCountMaintenance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hifihub.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at) VALUES('m','h','s','/music',1)`); err != nil {
		t.Fatalf("mount: %v", err)
	}
	seed := func(id string) {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,scanned_at) VALUES(?,'m','/music/'||?||'.wav',?||'.wav','T',1)`, id, id, id); err != nil {
			t.Fatalf("seed track %s: %v", id, err)
		}
	}
	history := func(id, trackID string) {
		if _, err := st.DB.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES(?,'n',?,1)`, id, trackID); err != nil {
			t.Fatalf("history %s: %v", id, err)
		}
	}
	count := func(trackID string) int {
		var n int
		if err := st.DB.QueryRow(`SELECT play_count FROM tracks WHERE id=?`, trackID).Scan(&n); err != nil {
			t.Fatalf("read count %s: %v", trackID, err)
		}
		return n
	}
	// The column must match what the old GROUP BY answered, everywhere.
	mustMatch := func() {
		t.Helper()
		var drift int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM tracks t WHERE t.play_count <> (SELECT COUNT(*) FROM play_history ph WHERE ph.track_id=t.id)`).Scan(&drift); err != nil {
			t.Fatalf("drift check: %v", err)
		}
		if drift != 0 {
			t.Fatalf("%d tracks disagree with the play_history aggregate", drift)
		}
	}

	seed("t1")
	seed("t2")
	history("h1", "t1")
	history("h2", "t1")
	history("h3", "t1")
	if got := count("t1"); got != 3 {
		t.Fatalf("after three inserts t1=%d, want 3", got)
	}

	if _, err := st.DB.Exec(`DELETE FROM play_history WHERE id='h3'`); err != nil {
		t.Fatalf("delete history: %v", err)
	}
	if got := count("t1"); got != 2 {
		t.Fatalf("after delete t1=%d, want 2", got)
	}

	// Maintenance identity rewrites move a row between tracks; both sides update.
	if _, err := st.DB.Exec(`UPDATE play_history SET track_id='t2' WHERE id='h2'`); err != nil {
		t.Fatalf("repoint history: %v", err)
	}
	if count("t1") != 1 || count("t2") != 1 {
		t.Fatalf("after repoint t1=%d t2=%d, want 1 and 1", count("t1"), count("t2"))
	}

	// A source that is removed and re-scanned loses the track row but keeps the
	// history; the recreated row must count what already happened to it.
	if _, err := st.DB.Exec(`DELETE FROM tracks WHERE id='t1'`); err != nil {
		t.Fatalf("drop track: %v", err)
	}
	seed("t1")
	if got := count("t1"); got != 1 {
		t.Fatalf("recreated track counted %d, want its one surviving history row", got)
	}

	// History written before the track row exists (restore import order) lands
	// when the row appears.
	history("h4", "t3")
	seed("t3")
	if got := count("t3"); got != 1 {
		t.Fatalf("track created after its history counted %d, want 1", got)
	}

	mustMatch()
}
