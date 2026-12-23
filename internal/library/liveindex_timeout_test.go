package library

import (
	"context"
	"strings"
	"testing"
	"time"
)

// slowLiveFake makes ONE path hang on Stat and Open until the caller's context
// dies: the shape of a file whose dlink went dead mid-batch. Every other path
// is served by the ordinary in-memory fake.
type slowLiveFake struct {
	*liveIndexFake
	slowPath string
	entered  chan string
}

func (f *slowLiveFake) Open(ctx context.Context, p string) (RemoteObject, error) {
	if p == f.slowPath {
		if f.entered != nil {
			select {
			case f.entered <- p:
			default:
			}
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.liveIndexFake.Open(ctx, p)
}

func (f *slowLiveFake) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	if p == f.slowPath {
		<-ctx.Done()
		return RemoteEntry{}, ctx.Err()
	}
	return f.liveIndexFake.Stat(ctx, p)
}

// TestLiveIndexPerFileTimeoutIsolatesSlowFile pins the on-demand half of the
// 2026-12 hang: one file that never answers must fail alone (per-item error,
// within its own budget) while the rest of the selection is indexed and the
// per-source lock is released for the next request.
func TestLiveIndexPerFileTimeoutIsolatesSlowFile(t *testing.T) {
	old := liveIndexFileTimeout
	liveIndexFileTimeout = 150 * time.Millisecond
	t.Cleanup(func() { liveIndexFileTimeout = old })

	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	flac := taggedFLAC(t)
	mtime := time.Unix(1700000123, 0)
	inner := &liveIndexFake{
		dirs:  map[string][]RemoteEntry{},
		bodies: map[string][]byte{"MUSIC/fast.flac": flac},
		stats: map[string]RemoteEntry{
			"MUSIC/fast.flac": liEntry("MUSIC/fast.flac", false, int64(len(flac)), mtime),
		},
	}
	fake := &slowLiveFake{liveIndexFake: inner, slowPath: "MUSIC/slow.m4a", entered: make(chan string, 2)}
	m := liveIndexFixture(t, s, fake, "MUSIC")

	start := time.Now()
	reply, err := s.IndexLiveTracks(context.Background(), m.ID,
		[]string{"slow.m4a", "fast.flac"}, nil)
	if err != nil {
		t.Fatalf("one slow file must not fail the batch: %v", err)
	}
	if el := time.Since(start); el > 30*time.Second {
		t.Fatalf("batch took %v: the per-file timeout did not bound the hung file", el)
	}
	if reply.Failed != 1 || len(reply.TrackIDs) != 1 {
		t.Fatalf("reply: failed=%d trackIDs=%v, want exactly one of each", reply.Failed, reply.TrackIDs)
	}
	var slowErr, fastID string
	for _, it := range reply.Items {
		switch it.Value {
		case "slow.m4a":
			slowErr = it.Error
		case "fast.flac":
			fastID = it.TrackID
		}
	}
	if !strings.Contains(slowErr, "超时") {
		t.Fatalf("slow file error = %q, want a timeout wording", slowErr)
	}
	if fastID == "" {
		t.Fatalf("healthy file was not indexed: %+v", reply.Items)
	}
	stored, err := s.GetTrack(fastID)
	if err != nil || stored.Title != "标签标题" {
		t.Fatalf("indexed track: %+v %v", stored, err)
	}
	// The per-source lock must be free again: a hung file must not leak it.
	if !s.scheduler.lockSource(m.ID) {
		t.Fatal("per-source lock still held after the batch")
	}
	s.scheduler.unlockSource(m.ID)
}

// TestLiveIndexParentCancellationStillAbortsBatch keeps the distinction intact:
// a cancelled PARENT context is a batch teardown, not a per-item failure.
func TestLiveIndexParentCancellationStillAbortsBatch(t *testing.T) {
	old := liveIndexFileTimeout
	liveIndexFileTimeout = 5 * time.Second
	t.Cleanup(func() { liveIndexFileTimeout = old })

	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	flac := taggedFLAC(t)
	inner := &liveIndexFake{
		dirs:   map[string][]RemoteEntry{},
		bodies: map[string][]byte{"MUSIC/a.flac": flac},
		stats:  map[string]RemoteEntry{},
	}
	// Cancelling parent: Stat returns the parent's cancellation.
	ctx, cancel := context.WithCancel(context.Background())
	fake := &cancelLiveFake{liveIndexFake: inner, cancel: cancel}
	m := liveIndexFixture(t, s, fake, "MUSIC")
	if _, err := s.IndexLiveTracks(ctx, m.ID, []string{"a.flac"}, nil); !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("parent cancellation surfaced as %v, want context canceled", err)
	}
}

type cancelLiveFake struct {
	*liveIndexFake
	cancel context.CancelFunc
}

func (f *cancelLiveFake) Stat(ctx context.Context, p string) (RemoteEntry, error) {
	f.cancel()
	return RemoteEntry{}, ctx.Err()
}
