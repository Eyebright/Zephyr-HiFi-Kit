package library

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeRemote is a RemoteClient whose listings are in memory and whose reads all
// fail with one cause: the shape a cloud source takes when the account or the
// upstream starts refusing files. visited counts how many entries the walk
// actually handed to the callback, so a breaker that stops early is observable.
type fakeRemote struct {
	entries    []RemoteEntry
	openErr    error
	visited    int
	incomplete bool
	// block makes ListTree park until the caller cancels, standing in for a
	// source whose uplink froze mid-walk.
	block chan struct{}
}

func (f *fakeRemote) List(ctx context.Context, dir string) ([]RemoteEntry, error) {
	return f.entries, nil
}

func (f *fakeRemote) ListTree(ctx context.Context, fn func(RemoteEntry) error) (int, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	n := 0
	for _, e := range f.entries {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		n++
		f.visited = n
		if err := fn(e); err != nil {
			return n, err
		}
	}
	return n, nil
}

func (f *fakeRemote) Open(ctx context.Context, path string) (RemoteObject, error) {
	return nil, f.openErr
}

func (f *fakeRemote) Stat(ctx context.Context, path string) (RemoteEntry, error) {
	return RemoteEntry{}, f.openErr
}

func (f *fakeRemote) Incomplete() bool { return f.incomplete }
func (f *fakeRemote) Close()            {}

// remoteFixture turns a mounted local source into a cloud one and swaps in the
// fake client: the scan takes the remote walk with a real mounts row behind it.
func remoteFixture(t *testing.T, s *Service, client RemoteClient) Mount {
	t.Helper()
	m := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=? WHERE id=?`, kindWebDAV, m.ID); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) { return client, nil }
	return m
}

func flacEntries(n int) []RemoteEntry {
	out := make([]RemoteEntry, 0, n)
	for i := 0; i < n; i++ {
		name := "t" + strings.Repeat("x", 1) + string(rune('a'+i%26)) + strings.Repeat("9", i/26) + ".flac"
		out = append(out, RemoteEntry{Path: "专辑/" + name, Name: name, Size: 4096, Mtime: time.Unix(1700000000, 0)})
	}
	return out
}

// TestRemoteScanSurfacesFirstDescribeFailure pins the operator-facing half of a
// broken cloud source: the first concrete error rides in the live progress, the
// walk's log, and the failure the scan reports — instead of a bare defer count.
func TestRemoteScanSurfacesFirstDescribeFailure(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	cause := errors.New("HTTP 403 禁止访问（dlink 已失效）")
	client := &fakeRemote{entries: flacEntries(3), openErr: cause, incomplete: true}
	m := remoteFixture(t, s, client)

	_, err := s.ScanChanges(context.Background(), m.ID, true)
	if err == nil {
		t.Fatal("an all-failing remote scan reported success")
	}
	if !strings.Contains(err.Error(), "3 个音频文件") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("scan error hides the first cause: %v", err)
	}
	p := s.ScanProgressFor(m.ID)
	if p.FileError == "" || !strings.Contains(p.FileError, "403") || !strings.Contains(p.FileError, "专辑/") {
		t.Fatalf("progress carries no first-file error: %+v", p)
	}
	if p.Deferred != 3 || p.Running {
		t.Fatalf("progress counters: %+v", p)
	}
}

// TestRemoteScanSurfacesWalkLevelFailure keeps the pre-existing report intact on the
// new code path: a source that cannot even be listed fails with its own reason, and
// no file sample is invented for it.
func TestRemoteScanSurfacesWalkLevelFailure(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &fakeRemote{openErr: errors.New("read refused")}
	client.entries = []RemoteEntry{{Path: "专辑/only.flac", Name: "only.flac", IsDir: false}}
	m := remoteFixture(t, s, client)
	_, err := s.ScanChanges(context.Background(), m.ID, true)
	if err == nil {
		t.Fatal("unreadable source scanned clean")
	}
	if p := s.ScanProgressFor(m.ID); p.FileError == "" {
		t.Fatalf("describe failure not sampled: %+v", p)
	}
}
