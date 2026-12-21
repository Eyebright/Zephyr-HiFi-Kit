package library

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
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
	// okBody, when set, answers Open with an in-memory object for paths it
	// returns a body for, so one walk can mix readable and unreadable files the
	// way a source with one broken folder does.
	okBody func(path string) []byte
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
	if f.okBody != nil {
		if b := f.okBody(path); b != nil {
			return &fakeObject{Reader: bytes.NewReader(b), size: int64(len(b))}, nil
		}
	}
	return nil, f.openErr
}

// fakeObject is one in-memory file handed to the probe and tag readers, which
// only ever need Read, ReadAt, Size and Close from a RemoteObject.
type fakeObject struct {
	*bytes.Reader
	size int64
}

func (o *fakeObject) Close() error { return nil }
func (o *fakeObject) Size() int64  { return o.size }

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

// TestRemoteScanLogsFirstFailureOnce pins the server-log half of the first-failure
// contract: an operator reading only the log must find the concrete cause of the
// round there, exactly once, even when the walk defers dozens of files. Thousands
// of identical lines would bury every other warning, and silence would leave the
// "why" only in the live progress, which is gone by the time anyone looks.
func TestRemoteScanLogsFirstFailureOnce(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(orig) })

	client := &fakeRemote{entries: flacEntries(80), openErr: errors.New("HTTP 403 禁止访问"), incomplete: true}
	m := remoteFixture(t, s, client)
	if _, err := s.ScanChanges(context.Background(), m.ID, true); err == nil {
		t.Fatal("all-failing walk scanned clean")
	}
	out := buf.String()
	const marker = "网盘扫描：音频文件读取失败（本轮首个）"
	if n := strings.Count(out, marker); n != 1 {
		t.Fatalf("first-failure log lines = %d, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "403") || !strings.Contains(out, "专辑/") {
		t.Fatalf("logged first failure lacks the cause or path:\n%s", out)
	}
}

// TestRemoteScanBreakerAbortsHopelessWalk pins the cost side of the breaker: on a
// source that refuses every file, the walk stops at the sample window instead of
// grinding through the remaining hundred thousand entries, and the abort carries
// both the ratio and the first concrete cause out to the caller.
func TestRemoteScanBreakerAbortsHopelessWalk(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &fakeRemote{entries: flacEntries(400), openErr: errors.New("HTTP 403 禁止访问"), incomplete: true}
	m := remoteFixture(t, s, client)

	_, err := s.ScanChanges(context.Background(), m.ID, true)
	if !errors.Is(err, ErrScanFailureRate) {
		t.Fatalf("breaker did not fire: %v", err)
	}
	if client.visited != remoteFailSamples {
		t.Fatalf("walk kept going past the trip: visited %d", client.visited)
	}
	msg := err.Error()
	if !strings.Contains(msg, "50/50") || !strings.Contains(msg, "403") {
		t.Fatalf("breaker error lost the ratio or the first cause: %v", err)
	}
	if p := s.ScanProgressFor(m.ID); !strings.Contains(p.Error, "失败率过高") {
		t.Fatalf("live progress does not show the abort: %+v", p)
	}
	// The mount stays mounted: an error status would reject the manual 更新扫描
	// the message invites until a full reconnect.
	if gm, err := s.GetMount(m.ID); err != nil || gm.Status != StatusMounted {
		t.Fatalf("breaker marked the source unusable: %+v (%v)", gm, err)
	}
	// Nothing was described, so nothing was written, and no rows were deleted:
	// an aborted walk has not seen the tail of the listing.
	if tracks, _ := s.ListTracks(m.ID); len(tracks) != 0 {
		t.Fatalf("aborted walk wrote tracks: %+v", tracks)
	}
}

// TestRemoteScanBreakerKeepsDescribedRows is the other half of the abort: a mostly
// broken source still banks the files it did manage to read, and the rows those
// files already had stay in place.
func TestRemoteScanBreakerKeepsDescribedRows(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	wavPath := filepath.Join(t.TempDir(), "ok.wav")
	buildWAV(t, wavPath)
	wavBytes, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	entries := []RemoteEntry{}
	for i := 0; i < 10; i++ {
		name := "ok" + string(rune('a'+i)) + ".wav"
		entries = append(entries, RemoteEntry{Path: "专辑/" + name, Name: name, Size: int64(len(wavBytes)), Mtime: time.Unix(1700000000, 0)})
	}
	entries = append(entries, flacEntries(300)...)
	// Trip math with 10 readable files first: deferred >= 0.9*(deferred+10) means
	// the breaker fires at the 90th failure, not at the 50th sample.
	client := &fakeRemote{
		entries: entries, openErr: errors.New("read refused"), incomplete: true,
		okBody: func(p string) []byte {
			if strings.HasSuffix(p, ".wav") {
				return wavBytes
			}
			return nil
		},
	}
	m := remoteFixture(t, s, client)

	res, err := s.ScanChanges(context.Background(), m.ID, true)
	if !errors.Is(err, ErrScanFailureRate) {
		t.Fatalf("mixed source did not trip the breaker: %v", err)
	}
	if res.Added != 10 || res.Deferred != 90 {
		t.Fatalf("breaker counts: %+v", res)
	}
	if client.visited != 100 {
		t.Fatalf("walk stopped at the wrong entry: visited %d", client.visited)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 10 {
		t.Fatalf("committed rows lost on abort: %d tracks", len(tracks))
	}
}

// TestAutoScanBreakerBackoffDelayAndReset ties the walk's sentinel to the schedule:
// a tripped source must not be re-walked on the ordinary tick, its window doubles
// while it keeps failing, an expired window reopens scheduling, and one scan that
// runs through retires the whole breaker state.
func TestAutoScanBreakerBackoffDelayAndReset(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &fakeRemote{entries: flacEntries(200), openErr: errors.New("access_token 已失效"), incomplete: true}
	m := remoteFixture(t, s, client)
	a := &autoScanner{s: s, opts: AutoScanOptions{Enabled: true, Interval: 30 * time.Minute}, retrySoon: map[string]bool{}}
	mount, err := s.GetMount(m.ID)
	if err != nil {
		t.Fatal(err)
	}

	if a.scanSource(context.Background(), mount) {
		t.Fatal("breaker round queued the fast drift retry")
	}
	if a.isDue(mount) {
		t.Fatal("breaker-tripped source is due on the ordinary interval")
	}
	if d := time.Until(a.backoff[m.ID]); d < 50*time.Minute || d > autoScanMinBackoff+time.Minute {
		t.Fatalf("first backoff window = %v, want about %v", d, autoScanMinBackoff)
	}
	if d := a.noteFailure(m.ID); d != 2*time.Hour {
		t.Fatalf("second window = %v, want doubling to 2h", d)
	}
	for i := 0; i < 12; i++ {
		if d := a.noteFailure(m.ID); d > autoScanMaxBackoff {
			t.Fatalf("backoff escaped the cap: %v", d)
		}
	}

	// Expired window: the source is schedulable again on its ordinary age.
	a.backoff[m.ID] = time.Now().Add(-time.Second)
	if !a.isDue(mount) {
		t.Fatal("expired backoff did not reopen the source")
	}

	// A walk that runs through resets the streak and the window.
	client.entries = nil
	client.openErr = nil
	if a.scanSource(context.Background(), mount) {
		t.Fatal("empty healthy scan asked for a retry")
	}
	if _, ok := a.failStreak[m.ID]; ok {
		t.Fatal("success kept the failure streak")
	}
	if _, ok := a.backoff[m.ID]; ok {
		t.Fatal("success kept the backoff window")
	}
}
