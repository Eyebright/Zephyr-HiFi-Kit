package library

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// The SMB incident: a scan commit transaction held the single writer
// connection (store.DB is MaxOpenConns(1)) while the drift pass lstat'ed every
// walked file over CIFS. Every reader not on the read-only pool — the locale
// callback of each "/" page render, /api/v1/nodes — queued behind it and the
// whole site blocked for about a minute. This test pins the core fix: the
// commit transaction contains no filesystem I/O, so the writer connection is
// free while the drift pass runs. (The companion read-only-pool tests live in
// language_test.go and internal/node/list_readonly_test.go.)

// writerFree probes whether the single writer connection can serve a trivial
// query right now. It reports false when an open transaction (or a statement
// queued behind one) holds the connection.
func writerFree(db *sql.DB, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var one int
		_ = db.QueryRow(`SELECT 1`).Scan(&one)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func TestScanDriftCheckNeverRunsInsideCommitTransaction(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	target := t.TempDir()
	m := addMountedLocalSource(t, s, target)
	buildWAV(t, filepath.Join(target, "a.wav"))
	buildWAV(t, filepath.Join(target, "b.wav"))
	assertScanChanges(t, s, m.ID, false, ScanResult{Count: 2, Added: 2})

	// Instrument scanLstat — the drift-detection touchpoint of the commit
	// phase — so every call checks whether the writer connection is occupied.
	// Inside a commit transaction it would be for the whole (on CIFS, minute-
	// long) duration of the pass; outside, a probe query is served at once.
	orig := scanLstat
	t.Cleanup(func() { scanLstat = orig })
	var probes, blocked int32
	scanLstat = func(p string) (os.FileInfo, error) {
		atomic.AddInt32(&probes, 1)
		if !writerFree(st.DB, 2*time.Second) {
			atomic.AddInt32(&blocked, 1)
		}
		return orig(p)
	}
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatalf("incremental scan: %v", err)
	}
	if probes == 0 {
		t.Fatal("drift detection never ran; the commit path is not exercised")
	}
	if n := atomic.LoadInt32(&blocked); n > 0 {
		t.Fatalf("writer connection was held by a transaction during %d/%d drift lstats: filesystem I/O inside the commit transaction blocks the whole site", n, probes)
	}
}
