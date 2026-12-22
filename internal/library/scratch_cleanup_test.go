package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// agedTagsFile creates a tags-* temp file inside <webdavDir>/<mount>/ and backdates
// its mtime, the shape crash residue has.
func agedTagsFile(t *testing.T, dir, name string, age time.Duration) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("residue"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-age)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCleanupStaleRemoteScratchRemovesOnlyOldTagsFiles(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	mount := filepath.Join(s.webdavDir, "mnt-1")

	old := agedTagsFile(t, mount, "tags-old.mp4", 2*time.Hour)
	fresh := agedTagsFile(t, mount, "tags-fresh.mp4", time.Minute)
	// Non-temp media (a pinned file) must survive regardless of age.
	pinned := agedTagsFile(t, mount, "album.flac", 3*time.Hour)
	// A second mount and residue at the webdav root itself.
	other := agedTagsFile(t, filepath.Join(s.webdavDir, "mnt-2"), "tags-x.m4a", 90*time.Minute)
	rootFile := agedTagsFile(t, s.webdavDir, "tags-rootless.mp4", 5*time.Hour)

	n, err := s.CleanupStaleRemoteScratch(time.Hour)
	if err != nil {
		t.Fatalf("CleanupStaleRemoteScratch: %v", err)
	}
	if n != 2 {
		t.Fatalf("removed %d files, want 2 (both mounts' stale tags-*)", n)
	}
	for _, gone := range []string{old, other} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("stale file %s survived", gone)
		}
	}
	for _, kept := range []string{fresh, pinned, rootFile} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("file %s should have been kept: %v", kept, err)
		}
	}
}

func TestCleanupStaleRemoteScratchZeroAgeRemovesAllTagsFiles(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	mount := filepath.Join(s.webdavDir, "mnt-1")
	a := agedTagsFile(t, mount, "tags-a.mp4", 0)
	b := agedTagsFile(t, mount, "tags-b.mp4", 0)
	keep := agedTagsFile(t, mount, "keep.flac", 0)

	n, err := s.CleanupStaleRemoteScratch(0)
	if err != nil {
		t.Fatalf("CleanupStaleRemoteScratch: %v", err)
	}
	if n != 2 {
		t.Fatalf("removed %d, want 2", n)
	}
	for _, gone := range []string{a, b} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s survived maxAge=0 cleanup", gone)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("non-temp file removed: %v", err)
	}
}

func TestCleanupStaleRemoteScratchMissingRoot(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	// s.webdavDir does not exist yet — nothing was ever materialised.
	if _, err := os.Stat(s.webdavDir); !os.IsNotExist(err) {
		t.Fatalf("test premise: webdavDir already exists (%v)", err)
	}
	n, err := s.CleanupStaleRemoteScratch(time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("missing root: got (%d, %v), want (0, nil)", n, err)
	}
}

func TestStartScratchJanitorSweepsStartupAndPeriodic(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	mount := filepath.Join(s.webdavDir, "mnt-1")

	// Shrink the janitor clock for the test; the startup sweep uses the startup
	// threshold, the periodic one the routine threshold.
	restore := func(every, routine, startup time.Duration) {
		scratchJanitorEvery, scratchJanitorMaxAge, scratchStartupMaxAge = every, routine, startup
	}
	defer restore(scratchJanitorEvery, scratchJanitorMaxAge, scratchStartupMaxAge)
	restore(20*time.Millisecond, time.Hour, 30*time.Minute)

	// 40 minutes old: past the 30-minute startup threshold, gone immediately.
	startupVictim := agedTagsFile(t, mount, "tags-startup.mp4", 40*time.Minute)
	// 10 minutes old: survives startup, and survives the routine sweep too
	// (threshold 1h) — proves the janitor does not delete fresh files.
	young := agedTagsFile(t, mount, "tags-young.mp4", 10*time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartScratchJanitor(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(startupVictim); os.IsNotExist(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(startupVictim); !os.IsNotExist(err) {
		t.Fatalf("startup sweep did not remove the stale file: %v", err)
	}
	// Let a few periodic ticks run; the young file must stay.
	time.Sleep(80 * time.Millisecond)
	if _, err := os.Stat(young); err != nil {
		t.Fatalf("janitor removed a file younger than every threshold: %v", err)
	}

	// Cancellation stops the goroutine (no ticks panic after cancel).
	cancel()
	time.Sleep(40 * time.Millisecond)
}
