package library

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestMountLifecycleFastFailsWhileScanHoldsSourceMu pins the 2026-12-22 fix: the
// scan commit phase (and a remote probe) hold sourceMu for minutes, and mount
// lifecycle operations used to queue behind them with a blocking lock, which is
// what made the console look frozen. Every lifecycle entry point must answer
// ErrLibraryBusy immediately instead.
func TestMountLifecycleFastFailsWhileScanHoldsSourceMu(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, t.TempDir())

	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	ctx := context.Background()
	check := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrLibraryBusy) {
			t.Fatalf("%s while busy: %v", name, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not fail fast", name)
		}
	}
	_, err := s.AddMount(AddMountRequest{Kind: "local", Path: t.TempDir()})
	check("AddMount", err)
	_, err = s.UpdateMount(m.ID, AddMountRequest{Kind: "local", Share: "renamed"})
	check("UpdateMount", err)
	check("DeleteMount", s.DeleteMount(ctx, m.ID))
	_, err = s.ArchiveMount(ctx, m.ID)
	check("ArchiveMount", err)
	_, err = s.Mount(ctx, m.ID)
	check("Mount", err)
	_, err = s.Unmount(ctx, m.ID)
	check("Unmount", err)
	_, err = s.TestMount(ctx, m.ID)
	check("TestMount", err)

	// The failed attempts took metadataMu before losing the sourceMu race; a
	// missing rollback there would leak the lock and freeze every later attempt.
	s.sourceMu.Unlock()
	if _, err := s.AddMount(AddMountRequest{Kind: "local", Path: t.TempDir()}); err != nil {
		t.Fatalf("lifecycle after release: %v", err)
	}
	s.sourceMu.Lock()
}

// TestMountLifecycleFastFailsWhileApplyHoldsMetadataMu covers the other lock a
// long operation holds alone (metadata organization apply, volume confirm):
// lifecycle must not acquire sourceMu on its way out either.
func TestMountLifecycleFastFailsWhileApplyHoldsMetadataMu(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, t.TempDir())

	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	if _, err := s.AddMount(AddMountRequest{Kind: "local", Path: t.TempDir()}); !errors.Is(err, ErrLibraryBusy) {
		t.Fatalf("AddMount while metadataMu held: %v", err)
	}
	if err := s.DeleteMount(context.Background(), m.ID); !errors.Is(err, ErrLibraryBusy) {
		t.Fatalf("DeleteMount while metadataMu held: %v", err)
	}

	// TestMount only needs sourceMu, which this holder never takes: it must keep
	// working while a metadata apply runs, proving the two locks stayed separate.
	if _, err := s.TestMount(context.Background(), m.ID); errors.Is(err, ErrLibraryBusy) {
		t.Fatalf("TestMount wrongly queued behind metadataMu: %v", err)
	}
}
