package library

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/media"
)

// TestDeleteMountEndsScanOfDeletedSource covers the console symptom this fix is
// for: a source deleted while its scan was still walking the tree left a progress
// card stuck on Running=true under an id that no longer existed, so the 遍历 banner
// never cleared and the cancel control could no longer reach the walk (the lookup
// is by source id). Deleting the row is not enough because the walk only inspects
// its context between entries, and the progress map is memory-only.
func TestDeleteMountEndsScanOfDeletedSource(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	for _, n := range []string{"a.wav", "b.wav", "c.wav"} {
		buildWAV(t, filepath.Join(dir, n))
	}
	m := addMountedLocalSource(t, s, dir)

	// Park the walk inside the second probe so the scan is provably in flight when
	// the source is deleted.
	gate := make(chan struct{})
	orig := scanProbe
	var probes atomic.Int32
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
		scanProbe = orig
	})
	scanProbe = func(p string) (media.ProbeResult, error) {
		if probes.Add(1) == 2 {
			<-gate
		}
		return orig(p)
	}

	done := make(chan error, 1)
	go func() {
		_, err := s.ScanChanges(context.Background(), m.ID, true)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if p := s.ScanProgressFor(m.ID); p.Running {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if p := s.ScanProgressFor(m.ID); !p.Running {
		t.Fatalf("scan never became visible: %+v", p)
	}

	if err := s.DeleteMount(context.Background(), m.ID); err != nil {
		t.Fatalf("delete while scanning: %v", err)
	}
	close(gate)

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Fatalf("deleted source did not stop its walk: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("scan of deleted source is still running")
	}

	// The card must be gone rather than finished: a stale entry keyed by a deleted
	// id is what the banner renders forever.
	if p := s.ScanProgressFor(m.ID); p.Running || p.SourceID != "" {
		t.Fatalf("progress survived the deletion: %+v", p)
	}
	if all := s.AllScanProgress(); len(all) != 0 {
		t.Fatalf("stale progress entries after delete: %+v", all)
	}
	// A source that no longer exists must not be indexable again, and its rows are
	// gone for good: the dying walk cannot leave tracks behind.
	if s.MarkScanStarted(m.ID) {
		t.Fatal("deleted source accepted a new scan")
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM tracks WHERE source_id=?`, m.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("deleted source kept %d index rows", n)
	}
}
