package library

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// livePaged is a counting RemotePager fake: ListPage serves one window of a
// fixed listing and records the arguments, standing in for Baidu's native
// start/limit paging without any network.
type livePaged struct {
	fakeRemote
	dir      string
	calls    atomic.Int32
	lastOff  atomic.Int32
	lastLim  atomic.Int32
	closes   atomic.Int32
	block    chan struct{}
}

func (f *livePaged) ListPage(ctx context.Context, dir string, offset, limit int) ([]RemoteEntry, bool, error) {
	f.calls.Add(1)
	f.dir = dir
	f.lastOff.Store(int32(offset))
	f.lastLim.Store(int32(limit))
	if f.block != nil {
		<-f.block
	}
	return f.entries, false, nil
}

func (f *livePaged) Close() { f.closes.Add(1) }

func liveEntry(p string, dir bool, size int64) RemoteEntry {
	return RemoteEntry{Path: p, Name: p[strings.LastIndex(p, "/")+1:], IsDir: dir, Size: size, Mtime: time.Unix(1700000000, 0)}
}

func liveFixtureEntries() []RemoteEntry {
	return []RemoteEntry{
		liveEntry("MUSIC/sub", true, 0),
		liveEntry("MUSIC/a.flac", false, 1000),
		liveEntry("MUSIC/b.mp3", false, 2000),
		liveEntry("MUSIC/movie.mkv", false, 9 << 30),
		liveEntry("MUSIC/.hidden.flac", false, 1),
		liveEntry("MUSIC/notes.txt", false, 2),
	}
}

// insertIndexedTrack files one scanned track row at rel_path so the live page
// must render it as a playable track item instead of a bare file row.
func insertIndexedTrack(t *testing.T, s *Service, sourceID, relPath, title string) string {
	t.Helper()
	id := "trk-" + relPath
	_, err := s.db.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album_artist,album,cover_hash,duration_ms,codec,decodable,scanned_at)
		VALUES(?,?,?,?,?, 'A', 'A', 'Al', '', 60000, 'flac', 1, ?)`, id, sourceID, "/"+relPath, relPath, title, time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLiveBrowsePagesSortsFiltersAndJoinsTracks(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &livePaged{}
	client.entries = liveFixtureEntries()
	m := remoteFixture(t, s, client)
	insertIndexedTrack(t, s, m.ID, "MUSIC/a.flac", "A 曲")

	page, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, false)
	if err != nil {
		t.Fatalf("live browse: %v", err)
	}
	if !page.Live || page.Category != "folders" || page.Total != -1 || page.HasMore {
		t.Fatalf("envelope: %+v", page)
	}
	if client.dir != "MUSIC" || client.lastOff.Load() != 0 || client.lastLim.Load() != 100 {
		t.Fatalf("pager args: dir=%q off=%d lim=%d", client.dir, client.lastOff.Load(), client.lastLim.Load())
	}
	if client.closes.Load() != 1 {
		t.Fatalf("client closes: %d", client.closes.Load())
	}
	want := []struct{ kind, name string }{{"folder", "sub"}, {"track", "A 曲"}, {"file", "b.mp3"}}
	if len(page.Items) != len(want) {
		t.Fatalf("items: %+v", page.Items)
	}
	for i, w := range want {
		it := page.Items[i]
		if it.Kind != w.kind || it.Name != w.name {
			t.Fatalf("item %d: %+v, want %s %s", i, it, w.kind, w.name)
		}
		if it.SourceID != m.ID || it.SourceKind != kindWebDAV {
			t.Fatalf("item %d identity: %+v", i, it)
		}
	}
	folder := page.Items[0]
	if folder.Directory != "MUSIC/sub" || folder.Value != "MUSIC/sub" {
		t.Fatalf("folder drill identity: %+v", folder)
	}
	tr := page.Items[1]
	if tr.Track == nil || tr.Value != "trk-MUSIC/a.flac" || !tr.Track.Decodable {
		t.Fatalf("indexed track item: %+v", tr)
	}
	file := page.Items[2]
	if file.Track != nil || file.Size != 2000 || file.MTime == 0 {
		t.Fatalf("unindexed file item: %+v", file)
	}
}

func TestLiveBrowseFallsBackToFullListWindow(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &fakeRemote{entries: liveFixtureEntries()}
	m := remoteFixture(t, s, client)

	// offset/limit window over the raw entries before filtering: entries 2..3
	// are b.mp3 and movie.mkv, so only the mp3 survives the audio filter and
	// next_offset tracks the raw window, not the visible rows.
	page, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 2, 2, false)
	if err != nil {
		t.Fatalf("live browse: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "b.mp3" || page.Items[0].Kind != "file" {
		t.Fatalf("window items: %+v", page.Items)
	}
	if !page.HasMore || page.NextOffset != 4 {
		t.Fatalf("window meta: %+v", page)
	}
}

func TestLiveBrowseCachesAndCoalesces(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	builds := atomic.Int32{}
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	block := make(chan struct{})
	var live *livePaged
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) {
		n := builds.Add(1)
		if n == 1 {
			live = &livePaged{block: block}
			live.entries = liveFixtureEntries()
		}
		return live, nil
	}
	m := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=? WHERE id=?`, kindWebDAV, m.ID); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	pages := make([]LiveBrowsePage, 4)
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); pages[i], errs[i] = s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, false) }(i)
	}
	time.Sleep(50 * time.Millisecond) // let every caller reach the in-flight window
	if n := live.calls.Load(); n != 1 {
		t.Fatalf("paged calls before unblock: %d, want the coalesced single one", n)
	}
	close(block)
	wg.Wait()
	for i := range errs {
		if errs[i] != nil || len(pages[i].Items) == 0 {
			t.Fatalf("caller %d: %v %+v", i, errs[i], pages[i])
		}
	}
	if n := live.calls.Load(); n != 1 {
		t.Fatalf("paged calls after coalesce: %d, want 1", n)
	}
	// Inside the TTL the next request is answered from the cache: no new
	// client, no new listing.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, false); err != nil {
		t.Fatal(err)
	}
	if builds.Load() != 1 || live.calls.Load() != 1 {
		t.Fatalf("cache miss within TTL: builds=%d pages=%d", builds.Load(), live.calls.Load())
	}
	// refresh bypasses the window (and builds a new client) but not coalescing.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, true); err != nil {
		t.Fatal(err)
	}
	if builds.Load() != 2 || live.calls.Load() != 2 {
		t.Fatalf("refresh did not recompute: builds=%d pages=%d", builds.Load(), live.calls.Load())
	}
	// A different window is its own key.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 100, 100, false); err != nil {
		t.Fatal(err)
	}
	if live.calls.Load() != 3 {
		t.Fatalf("window key not separate: %d", live.calls.Load())
	}
}

func TestLiveBrowseRejectsNonCloudSource(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, t.TempDir())
	_, err := s.LiveBrowse(context.Background(), m.ID, "", 0, 100, false)
	if !errors.Is(err, ErrLiveBrowseUnsupported) {
		t.Fatalf("local source: %v", err)
	}
}

func TestLiveBrowseBaiduRootsAtMountPath(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	client := &livePaged{}
	client.entries = liveFixtureEntries()
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) { return client, nil }
	m := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=?, remote_path=? WHERE id=?`, kindBaidu, "MUSIC", m.ID); err != nil {
		t.Fatal(err)
	}
	// The scan recorded rel_path against the account root, so a rooted listing
	// must still join the indexed track by its full path.
	insertIndexedTrack(t, s, m.ID, "MUSIC/a.flac", "A 曲")

	page, err := s.LiveBrowse(context.Background(), m.ID, "", 0, 100, false)
	if err != nil {
		t.Fatalf("rooted live browse: %v", err)
	}
	if client.dir != "MUSIC" {
		t.Fatalf("upstream dir = %q, want the mount root MUSIC", client.dir)
	}
	want := []struct{ kind, name, value, directory string }{
		{"folder", "sub", "sub", "sub"},
		{"track", "A 曲", "trk-MUSIC/a.flac", ""},
		{"file", "b.mp3", "b.mp3", ""},
	}
	if len(page.Items) != len(want) {
		t.Fatalf("items: %+v", page.Items)
	}
	for i, w := range want {
		it := page.Items[i]
		if it.Kind != w.kind || it.Name != w.name || it.Value != w.value || it.Directory != w.directory {
			t.Fatalf("item %d: %+v, want %s %s value=%q dir=%q", i, it, w.kind, w.name, w.value, w.directory)
		}
	}
	// A deeper click re-resolves against the mount root, not the account root.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "sub", 0, 100, false); err != nil {
		t.Fatal(err)
	}
	if client.dir != "MUSIC/sub" {
		t.Fatalf("drill dir = %q, want MUSIC/sub", client.dir)
	}
	// A traversal attempt never reaches upstream.
	if _, err := s.LiveBrowse(context.Background(), m.ID, "../私密", 0, 100, false); !IsRemoteConfigError(err) {
		t.Fatalf("escape dir error = %v, want a remote config error", err)
	}
	if client.dir != "MUSIC/sub" {
		t.Fatalf("escape attempt must not issue a listing, dir = %q", client.dir)
	}
	// An empty remote_path keeps the whole account walkable.
	if _, err := s.db.Exec(`UPDATE mounts SET remote_path='' WHERE id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, true); err != nil {
		t.Fatal(err)
	}
	if client.dir != "MUSIC" {
		t.Fatalf("unrooted dir = %q, want the raw request MUSIC", client.dir)
	}
}

func TestLiveBrowseFailureIsNotCached(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	boom := errors.New("HTTP 403 网盘拒绝")
	// Wrap ListPage's error through the pager contract.
	pager := &livePagerError{err: boom}
	orig := remoteClientFor
	t.Cleanup(func() { remoteClientFor = orig })
	var builds atomic.Int32
	remoteClientFor = func(*Service, Mount) (RemoteClient, error) { builds.Add(1); return pager, nil }
	m := addMountedLocalSource(t, s, t.TempDir())
	if _, err := s.db.Exec(`UPDATE mounts SET kind=? WHERE id=?`, kindWebDAV, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, false); !errors.Is(err, boom) {
		t.Fatalf("first call: %v", err)
	}
	if _, err := s.LiveBrowse(context.Background(), m.ID, "MUSIC", 0, 100, false); !errors.Is(err, boom) {
		t.Fatalf("second call must retry the network, got: %v", err)
	}
	if builds.Load() != 2 {
		t.Fatalf("failed window cached: builds=%d", builds.Load())
	}
}

// livePagerError is a RemotePager whose every ListPage fails.
type livePagerError struct{ err error }

func (p *livePagerError) ListPage(context.Context, string, int, int) ([]RemoteEntry, bool, error) {
	return nil, false, p.err
}
func (p *livePagerError) List(context.Context, string) ([]RemoteEntry, error) { return nil, p.err }
func (p *livePagerError) ListTree(context.Context, func(RemoteEntry) error) (int, error) { return 0, p.err }
func (p *livePagerError) Open(context.Context, string) (RemoteObject, error) { return nil, p.err }
func (p *livePagerError) Stat(context.Context, string) (RemoteEntry, error) { return RemoteEntry{}, p.err }
func (p *livePagerError) Incomplete() bool                                  { return false }
func (p *livePagerError) Close()                                            {}
