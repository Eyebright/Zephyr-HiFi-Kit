package library

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/mount"
	"hifihub/server/internal/store"
)

// breakBrowse makes every subsequent computation fail through the seam, so a test
// that expects a served page proves the cache answered, not the database.
func breakBrowse(t *testing.T, cause error) func() {
	t.Helper()
	orig := browseComputeFn
	browseComputeFn = func(*Service, BrowseQuery) (BrowsePage, error) {
		return BrowsePage{}, cause
	}
	t.Cleanup(func() { browseComputeFn = orig })
	return func() { browseComputeFn = orig }
}

func TestBrowseFolderSnapshotServesWithoutCompute(t *testing.T) {
	s, m := browseFixture(t)
	q := BrowseQuery{Category: "folders", SourceID: m}
	first := mustBrowse(t, s, q)
	if first.Total == 0 {
		t.Fatalf("empty fixture page: %+v", first)
	}
	breakBrowse(t, errors.New("must not compute again"))
	// Same query, same generation: the durable snapshot answers byte-identically,
	// including paging metadata, so the console cannot notice the difference.
	again := mustBrowse(t, s, q)
	if !reflect.DeepEqual(first, again) {
		t.Fatalf("snapshot page differs: %+v vs %+v", first, again)
	}
	// Any other shape of the folder view is its own cache entry: with the live path
	// broken, a different directory or a search must fail rather than be answered
	// from the top-level snapshot.
	if _, err := s.Browse(BrowseQuery{Category: "folders", SourceID: m, Directory: "中文"}); err == nil {
		t.Fatal("uncached directory query answered without computing")
	}
	if _, err := s.Browse(BrowseQuery{Category: "folders", SourceID: m, Q: "子目录"}); err == nil {
		t.Fatal("filtered folder query served from cache instead of the live path")
	}
}

func TestBrowseFolderSnapshotInvalidatedByBump(t *testing.T) {
	s, m := browseFixture(t)
	q := BrowseQuery{Category: "folders", SourceID: m}
	mustBrowse(t, s, q)
	// Any browse-content write moves the generation, and the stored row from the
	// previous one can never match again.
	s.BumpLibraryGeneration()
	cause := errors.New("recompute expected")
	breakBrowse(t, cause)
	if _, err := s.Browse(q); !errors.Is(err, cause) {
		t.Fatalf("stale snapshot survived the bump: %v", err)
	}
	// The failed compute stored nothing: a following call still reaches the live path.
	if _, err := s.Browse(q); !errors.Is(err, cause) {
		t.Fatalf("failure was cached: %v", err)
	}
}

// Reopening the database is what a server restart is here: the generation mirror in
// server_state has to carry the counter across the process boundary, or every
// folder page would recompute cold — the 2-second scan this cache exists to remove.
func TestBrowseFolderSnapshotSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, mount.NewManager(&fakeRunner{}, t.TempDir()), dir, "")
	m := insertMounted(t, s, t.TempDir())
	seedBrowseTrack(t, s, Track{ID: "r1", SourceID: m.ID, Title: "曲", Artist: "甲", Album: "A",
		RelPath: "专辑甲/A/01.wav", Decodable: true, DurationMS: 1000, AddedAt: 10})
	if err := s.RebuildTrackKeys(context.Background()); err != nil {
		t.Fatal(err)
	}
	page := mustBrowse(t, s, BrowseQuery{Category: "folders", SourceID: m.ID})
	if page.Total != 1 || page.Items[0].Value != "专辑甲" {
		t.Fatalf("fixture page: %+v", page)
	}
	if err := s.SyncLibraryGeneration(); err != nil {
		t.Fatal(err)
	}
	gen := s.LibraryGeneration()
	st.Close()

	st2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	s2 := New(st2, mount.NewManager(&fakeRunner{}, t.TempDir()), dir, "")
	if s2.LibraryGeneration() != gen {
		t.Fatalf("generation did not survive restart: %d vs %d", s2.LibraryGeneration(), gen)
	}
	breakBrowse(t, errors.New("reopened service must answer from the durable snapshot"))
	if again := mustBrowse(t, s2, BrowseQuery{Category: "folders", SourceID: m.ID}); !reflect.DeepEqual(page, again) {
		t.Fatalf("reopened page differs: %+v vs %+v", page, again)
	}
}

// Clicking into the same folder view several times while the first request is still
// cold must cost exactly one whole-library pass: the waiters share the flight.
func TestBrowseCoalescesConcurrentIdenticalRequests(t *testing.T) {
	s, m := browseFixture(t)
	var computes atomic.Int64
	release := make(chan struct{})
	orig := browseComputeFn
	browseComputeFn = func(sv *Service, q BrowseQuery) (BrowsePage, error) {
		computes.Add(1)
		<-release
		return orig(sv, q)
	}
	t.Cleanup(func() { browseComputeFn = orig })

	const callers = 8
	var wg sync.WaitGroup
	pages := make([]BrowsePage, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Each goroutine may reach the seam before the gate opens; the first
			// one computes, the rest must wait on the same flight.
			time.Sleep(time.Duration(i) * 5 * time.Millisecond)
			pages[i], errs[i] = s.Browse(BrowseQuery{Category: "folders", SourceID: m})
		}(i)
	}
	time.Sleep(80 * time.Millisecond) // let every caller arrive
	close(release)
	wg.Wait()
	if got := computes.Load(); got != 1 {
		t.Fatalf("cold browse computed %d times for %d concurrent callers", got, callers)
	}
	for i := range callers {
		if errs[i] != nil || pages[i].Total == 0 {
			t.Fatalf("caller %d: %+v %v", i, pages[i], errs[i])
		}
		if !reflect.DeepEqual(pages[i], pages[0]) {
			t.Fatalf("caller %d got a different page", i)
		}
	}
}

// The snapshot table prunes rows of retired generations on every write, so repeated
// scan-then-browse cycles cannot grow it without bound.
func TestBrowseSnapshotPrunesStaleGenerations(t *testing.T) {
	s, m := browseFixture(t)
	q := BrowseQuery{Category: "folders", SourceID: m}
	mustBrowse(t, s, q)
	s.BumpLibraryGeneration()
	mustBrowse(t, s, q)
	var stale int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM browse_cache WHERE gen<>?`, s.LibraryGeneration()).Scan(&stale); err != nil {
		t.Fatal(err)
	}
	if stale != 0 {
		t.Fatalf("stale-generation rows left behind: %d", stale)
	}
}

// A recorded play is a stats write, not a content write: the folder snapshot keeps
// answering (the tree did not move), one background refresh carries the badges
// forward, and repeats of the stale hit cannot stack extra computes onto the key.
func TestBrowseFolderSnapshotStaleServeThenBackgroundRefresh(t *testing.T) {
	s, m := browseFixture(t)
	q := BrowseQuery{Category: "folders", SourceID: m}
	first := mustBrowse(t, s, q)
	if first.Total == 0 {
		t.Fatalf("empty fixture page: %+v", first)
	}
	if _, err := s.db.Exec(`INSERT INTO play_history(id,node_id,track_id,started_at) VALUES('h1','n','b',2)`); err != nil {
		t.Fatal(err)
	}
	s.BumpStatsGeneration()
	var computes atomic.Int64
	gate := make(chan struct{})
	orig := browseComputeFn
	browseComputeFn = func(sv *Service, qq BrowseQuery) (BrowsePage, error) {
		computes.Add(1)
		<-gate
		return orig(sv, qq)
	}
	t.Cleanup(func() { browseComputeFn = orig })
	if stale := mustBrowse(t, s, q); !reflect.DeepEqual(stale, first) {
		t.Fatalf("stats bump served a different page than the snapshot: %+v vs %+v", stale, first)
	}
	for i := 0; i < 4; i++ {
		mustBrowse(t, s, q)
	}
	if got := computes.Load(); got > 1 {
		t.Fatalf("stats bump stacked %d refresh computes for one key", got)
	}
	close(gate)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var stats int64
		nq, err := normalizeBrowse(q)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.db.QueryRow(`SELECT stats_gen FROM browse_cache WHERE key=?`, browseKey(nq)).Scan(&stats); err != nil {
			t.Fatal(err)
		}
		if stats == s.StatsGeneration() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("background refresh never landed (stats_gen %d, want %d)", stats, s.StatsGeneration())
		}
		time.Sleep(20 * time.Millisecond)
	}
	breakBrowse(t, errors.New("refreshed snapshot must answer without a compute"))
	refreshed := mustBrowse(t, s, q)
	var plays int64
	for _, item := range refreshed.Items {
		plays += item.PlayCount
	}
	if plays != 1 || reflect.DeepEqual(refreshed, first) {
		t.Fatalf("badges after refresh: plays=%d page=%+v", plays, refreshed)
	}
}

// The stats generation invalidates nothing durable by itself: no live directory
// window is dropped and no mirrored content counter moves, which is the whole
// point of keeping a play off the content path.
func TestStatsBumpLeavesLiveWindowsAndContentGenAlone(t *testing.T) {
	s, _ := browseFixture(t)
	gen := s.LibraryGeneration()
	liveKey := liveBrowseKey{sourceID: "m1", dir: "x", offset: 0, limit: 100}
	f := &liveFlight{done: true, at: time.Now()}
	f.wg.Add(1)
	f.wg.Done()
	s.liveMu.Lock()
	if s.liveCache == nil {
		s.liveCache = map[liveBrowseKey]*liveFlight{}
	}
	s.liveCache[liveKey] = f
	s.liveMu.Unlock()
	s.BumpStatsGeneration()
	if s.LibraryGeneration() != gen {
		t.Fatalf("stats bump moved the content generation: %d vs %d", s.LibraryGeneration(), gen)
	}
	s.liveMu.Lock()
	kept := s.liveCache[liveKey]
	s.liveMu.Unlock()
	if kept != f {
		t.Fatal("stats bump cleared the live directory windows")
	}
	// The content bump still does both, as before.
	s.BumpLibraryGeneration()
	s.liveMu.Lock()
	_, present := s.liveCache[liveKey]
	s.liveMu.Unlock()
	if present || s.LibraryGeneration() == gen {
		t.Fatalf("content bump lost its invalidation: live=%v gen=%d vs %d", present, s.LibraryGeneration(), gen)
	}
}
