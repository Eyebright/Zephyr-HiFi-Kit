package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/mount"
	"hifihub/server/internal/store"
)

// newResumeLibrary builds the library a restarted process sees: one mounted local
// source and, once the caller asks for it, a persisted walk cursor.
func newResumeLibrary(t *testing.T) (*library.Service, *store.Store, library.Mount) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "hifihub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// A local source needs no mount helper, so the real backend is fine here.
	lib := library.New(st, mount.NewBackend(mount.ExecRunner{}, filepath.Join(dir, "cred")), filepath.Join(dir, "mnt"), "")
	root := filepath.Join(dir, "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("no audio here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := lib.AddMount(library.AddMountRequest{Kind: "local", Path: root})
	if err != nil {
		t.Fatal(err)
	}
	m, err = lib.Mount(context.Background(), m.ID)
	if err != nil || m.Status != library.StatusMounted {
		t.Fatalf("mount local source: %+v %v", m, err)
	}
	return lib, st, m
}

func setScanCursor(t *testing.T, st *store.Store, sourceID, rel string) {
	t.Helper()
	for _, kv := range [][2]string{{"scan_cursor_mount", sourceID}, {"scan_cursor_rel", rel}} {
		if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES(?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestStartInterruptedScanResumeWithoutCursor(t *testing.T) {
	lib, _, _ := newResumeLibrary(t)
	// The boot resume is the one walk that starts before the scheduler, so it has to
	// treat the single scan slot exactly like a manual scan does. A clean shutdown
	// leaves no cursor, and the slot must stay free for the scheduled pass.
	mid, claimed := startInterruptedScanResume(lib, discardLogger())
	if mid != "" || claimed {
		t.Fatalf("nothing was interrupted, yet resume claimed %q=%v", mid, claimed)
	}
	if p := lib.ScanProgress(); p.Running {
		t.Fatalf("a boot with no cursor holds the scan slot: %+v", p)
	}
	if got, _, ok := lib.InterruptedScan(); ok || got != "" {
		t.Fatalf("cursor state leaked into the test: %q %v", got, ok)
	}
}

func TestStartInterruptedScanResumeClaimsTheSlotAndWalks(t *testing.T) {
	lib, st, m := newResumeLibrary(t)
	setScanCursor(t, st, m.ID, "")
	mid, claimed := startInterruptedScanResume(lib, discardLogger())
	if mid != m.ID || !claimed {
		t.Fatalf("resume did not take the slot it was owed: %q %v (want %q)", mid, claimed, m.ID)
	}
	// The walk itself runs in the background exactly as it does at boot; the slot is
	// what the scheduler cares about, and it must be free again once the resume ends.
	deadline := time.Now().Add(10 * time.Second)
	for lib.ScanProgress().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if p := lib.ScanProgress(); p.Running {
		t.Fatalf("the resume never released the scan slot: %+v", p)
	}
	if _, _, ok := lib.InterruptedScan(); ok {
		t.Fatal("a finished resume left its cursor behind")
	}
}

func TestStartInterruptedScanResumeBacksOffWhenTheSlotIsBusy(t *testing.T) {
	lib, st, m := newResumeLibrary(t)
	setScanCursor(t, st, m.ID, "")
	// A manual scan that is already running when the process comes up wins the slot;
	// the resume must log and skip rather than queue a second walk.
	if !lib.MarkScanStarted("mnt-manual") {
		t.Fatal("could not claim the scan slot for the manual scan")
	}
	mid, claimed := startInterruptedScanResume(lib, discardLogger())
	if mid != m.ID || claimed {
		t.Fatalf("resume reported %q=%v while a scan was running", mid, claimed)
	}
	if p := lib.ScanProgress(); !p.Running || p.SourceID != "mnt-manual" {
		t.Fatalf("the skipped resume clobbered the live scan: %+v", p)
	}
}
