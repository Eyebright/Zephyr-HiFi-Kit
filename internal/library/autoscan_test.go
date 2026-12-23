package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/media"
	"hifihub/server/internal/mount"
)

func newAutoScanner(s *Service, o AutoScanOptions) *autoScanner {
	return &autoScanner{s: s, opts: o.normalized(), retrySoon: map[string]bool{}}
}

func mountScanResult(t *testing.T, s *Service, id string) ScanResult {
	t.Helper()
	m, err := s.GetMount(id)
	if err != nil {
		t.Fatal(err)
	}
	return m.ScanResult
}

func TestAutoScanPassScansDueSourcesIncrementally(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dirA, dirB := t.TempDir(), t.TempDir()
	buildWAV(t, filepath.Join(dirA, "a.wav"))
	buildWAV(t, filepath.Join(dirB, "b.wav"))
	a := addMountedLocalSource(t, s, dirA)
	b := addMountedLocalSource(t, s, dirB)
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Hour})
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	for _, m := range []Mount{a, b} {
		if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
			t.Fatalf("auto scan of %s: %+v", m.ID, got)
		}
	}
	first := sourceTracksByPath(t, s, a.ID)["a.wav"]
	if first.ID == "" {
		t.Fatalf("auto scan indexed nothing: %+v", first)
	}
	// A source scanned moments ago is not due again: the manual scan the operator
	// just pressed must not be doubled by the scheduler.
	if scanner.pass(context.Background()); mountScanResult(t, s, a.ID) != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("undue source rescanned: %+v", mountScanResult(t, s, a.ID))
	}
	// Once due, the walk runs but re-probes nothing: the stored mtime and size still
	// match, so the row keeps its identity and the counters say "unchanged".
	scanner.opts.Interval = time.Nanosecond
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, a.ID); got != (ScanResult{Count: 1, Unchanged: 1}) {
		t.Fatalf("unchanged file was not skipped: %+v", got)
	}
	after := sourceTracksByPath(t, s, a.ID)["a.wav"]
	if after.ID != first.ID || after.AddedAt != first.AddedAt {
		t.Fatalf("incremental pass recreated the track: %+v then %+v", first, after)
	}
	// Newly copied files are picked up by the next due pass.
	buildWAV(t, filepath.Join(dirA, "new.wav"))
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, a.ID); got != (ScanResult{Count: 2, Added: 1, Unchanged: 1}) {
		t.Fatalf("new file missed by auto scan: %+v", got)
	}
	if p, err := s.PlaybackPath(sourceTracksByPath(t, s, a.ID)["new.wav"].ID); err != nil || !strings.HasSuffix(p, "new.wav") {
		t.Fatalf("auto-indexed file not playable: %s %v", p, err)
	}
}

func TestAutoScanSkipsBusySlotWithoutQueueing(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	// A scan is already running for this very source
	if !s.MarkScanStarted(m.ID) {
		t.Fatal("could not claim the scan slot")
	}
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("busy pass must not request a retry")
	}
	// The source should not be scanned again since it's already scanning
	if tracks, err := s.ListTracks(m.ID); err != nil || len(tracks) != 0 {
		t.Fatalf("auto scan started while another scan was running: %+v %v", tracks, err)
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("auto scan overwrote the running scan: %+v", got)
	}
	if p := s.ScanProgressFor(m.ID); !p.Running {
		t.Fatalf("auto scan clobbered the live progress of the manual scan: %+v", p)
	}
	// The skipped trigger is gone, not queued: once the slot frees, the regular
	// schedule picks the source up on its next pass.
	s.progUpdateFor(m.ID, func(p *ScanProgress) { p.Running = false })
	s.scheduler.unlockSource(m.ID)
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("source not scanned after the slot freed: %+v", got)
	}
}

func TestAutoScanIgnoresSourcesThatAreNotMounted(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m, err := s.AddMount(AddMountRequest{Kind: "local", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("unmounted source must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("unmounted source was scanned: %+v", got)
	}
	// A mounted source that is archived mid-schedule stops being walked too, and any
	// pending fast retry for it is dropped instead of leaking.
	if _, err := s.Mount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	scanner.retrySoon[m.ID] = true
	if _, err := s.ArchiveMount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	if scanner.pass(context.Background()) {
		t.Fatal("archived source must not request a retry")
	}
	if scanner.retrySoon[m.ID] {
		t.Fatal("retry flag survived archiving the source")
	}
}

func TestAutoScanRetriesDeferredSourceBeforeTheNextInterval(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "done.wav"))
	buildWAV(t, filepath.Join(dir, "copying.wav"))
	m := addMountedLocalSource(t, s, dir)
	orig := scanProbe
	t.Cleanup(func() { scanProbe = orig })
	scanProbe = func(p string) (media.ProbeResult, error) {
		if strings.HasSuffix(p, "copying.wav") {
			return media.ProbeResult{}, &os.PathError{Op: "open", Path: p, Err: os.ErrPermission}
		}
		return orig(p)
	}
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	if !scanner.pass(context.Background()) {
		t.Fatal("a pass that deferred a file must ask for the short retry")
	}
	if got := mountScanResult(t, s, m.ID); got.Deferred != 1 || got.Added != 1 {
		t.Fatalf("copy in flight not reported: %+v", got)
	}
	// The copy finished, and the source is nowhere near due: the retry flag is what
	// brings it back instead of waiting a whole interval for the half-written row.
	scanProbe = orig
	scanner.opts.Interval = time.Hour
	if scanner.pass(context.Background()) {
		t.Fatal("retry pass was clean")
	}
	tracks := sourceTracksByPath(t, s, m.ID)
	if len(tracks) != 2 {
		t.Fatalf("deferred file not retried: %+v", tracks)
	}
	if _, ok := tracks["copying.wav"]; !ok {
		t.Fatalf("deferred file missing after retry: %+v", tracks)
	}
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not keep asking for a retry")
	}
}

func TestAutoScanLoopRunsAndStopsOnCancel(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	m := addMountedLocalSource(t, s, dir)
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 10 * time.Millisecond,
		DriftDelay: time.Millisecond, StartDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.AutoScanLoop(ctx)
		close(done)
	}()
	// The loop re-arms after each pass, so a file copied in later is indexed without
	// anybody pressing the scan button.
	buildWAV(t, filepath.Join(dir, "dropped.wav"))
	if !waitForTrack(t, s, m.ID, "dropped.wav", 5*time.Second) {
		t.Fatal("auto scan loop never indexed the new file")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("auto scan loop ignored cancellation")
	}
}

func TestAutoScanLoopParksWhileTheKillSwitchIsOffAndResumesWithoutRestart(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	m := addMountedLocalSource(t, s, dir)
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: false, Interval: 10 * time.Millisecond,
		DriftDelay: time.Millisecond, StartDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.AutoScanLoop(ctx)
		close(done)
	}()
	buildWAV(t, filepath.Join(dir, "dropped.wav"))
	time.Sleep(200 * time.Millisecond)
	if len(sourceTracksByPath(t, s, m.ID)) != 0 {
		t.Fatal("disabled auto scan indexed anyway")
	}
	// The kill switch parks the loop rather than ending it. Turning the environment back
	// on and saving any source wakes it, and the parked loop then re-reads the startup
	// configuration: no restart, and no waiting for a StartDelay that only belongs to
	// boot.
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 10 * time.Millisecond,
		DriftDelay: time.Millisecond, StartDelay: time.Millisecond})
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(1)}); err != nil {
		t.Fatal(err)
	}
	if !waitForTrack(t, s, m.ID, "dropped.wav", 5*time.Second) {
		t.Fatal("waking a parked loop did not start scanning")
	}
}

func TestAutoScanSourceSwitchOffAbortsItsOwnWalk(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	other := t.TempDir()
	walking := addMountedLocalSource(t, s, dir)
	bystander := addMountedLocalSource(t, s, other)
	var aborted int32
	s.setAutoScanAbort(func() { atomic.AddInt32(&aborted, 1) })
	// The scheduler is walking this very source when its row is switched off.
	if !s.MarkScanStarted(walking.ID) {
		t.Fatal("could not claim the scan slot")
	}
	if _, err := s.UpdateMount(walking.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&aborted) != 1 {
		t.Fatalf("switching the walked source off did not stop it: %d", aborted)
	}
	// Turning a different source off cannot interrupt a walk that has nothing to do with
	// it, and switching one back on never aborts anything.
	if _, err := s.UpdateMount(bystander.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}); err != nil {
		t.Fatal(err)
	}
	s.progUpdateFor(walking.ID, func(p *ScanProgress) { p.Running = false })
	if _, err := s.UpdateMount(walking.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOn)}); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&aborted) != 1 {
		t.Fatalf("an unrelated switch or an enable called a stale abort: %d", aborted)
	}
}

// TestAutoScanLegacyGlobalRowIsCompatibilityOnly pins what is left of the removed global
// card: the stored row is still readable, and it decides nothing any more.
func TestAutoScanLegacyGlobalRowIsCompatibilityOnly(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 20 * time.Minute})
	if got, err := s.GetAutoScan(); err != nil || got != (AutoScanState{Enabled: true, IntervalMinutes: 20, Source: "config"}) {
		t.Fatalf("unset row must report the environment: %+v %v", got, err)
	}
	if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('library.autoscan.v1','{"enabled":false,"interval_minutes":45}')`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetAutoScan(); err != nil || got != (AutoScanState{Enabled: false, IntervalMinutes: 45, Source: "settings"}) {
		t.Fatalf("stored row not reported: %+v %v", got, err)
	}
	// The scheduler measures sources against the startup configuration, so a leftover
	// "off" row cannot idle the library and a leftover interval cannot restyle it.
	if opts := s.ResolveAutoScan(); !opts.Enabled || opts.Interval != 20*time.Minute {
		t.Fatalf("legacy row still shapes the schedule: %+v", opts)
	}
	// A service built from the same database (a restart) reads the stored row back.
	other := New(st, mount.NewManager(&fakeRunner{}, t.TempDir()), t.TempDir(), "")
	other.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 120 * time.Minute})
	if got, err := other.GetAutoScan(); err != nil || got != (AutoScanState{Enabled: false, IntervalMinutes: 45, Source: "settings"}) {
		t.Fatalf("stored row lost across a restart: %+v %v", got, err)
	}
	// A corrupt row must not silently fall back to the environment.
	if _, err := st.DB.Exec(`UPDATE server_state SET value='{"enabled":"yes"}' WHERE key='library.autoscan.v1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAutoScan(); err == nil {
		t.Fatal("corrupt stored row was accepted")
	}
}

func TestAutoScanRechecksSavedSettingsBeforeWalking(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  AddMountRequest
	}{
		{"longer interval", AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(60)}},
		{"disabled", AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newService(t, &fakeRunner{}, t.TempDir())
			dir := t.TempDir()
			m := addMountedLocalSource(t, s, dir)
			buildWAV(t, filepath.Join(dir, "first.wav"))
			if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
				t.Fatal(err)
			}
			stale, err := s.GetMount(m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.UpdateMount(m.ID, tc.req); err != nil {
				t.Fatal(err)
			}
			buildWAV(t, filepath.Join(dir, "second.wav"))
			a := &autoScanner{s: s, opts: AutoScanOptions{Enabled: true, Interval: time.Millisecond}, retrySoon: map[string]bool{}}
			if retry := a.scanSource(context.Background(), stale); retry {
				t.Fatalf("skipped source requested retry")
			}
			if _, ok := sourceTracksByPath(t, s, m.ID)["second.wav"]; ok {
				t.Fatal("a stale source snapshot overrode saved scan settings")
			}
			if s.ScanProgress().Running {
				t.Fatal("skipped source claimed the scan slot")
			}
		})
	}
}

func TestAutoScanDoesNotQueueBehindMetadataChanges(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	m := addMountedLocalSource(t, s, t.TempDir())
	a := &autoScanner{s: s, opts: AutoScanOptions{Enabled: true, Interval: time.Millisecond}, retrySoon: map[string]bool{}}
	// Simulate a scan already running for this source
	if !s.MarkScanStarted(m.ID) {
		t.Fatal("could not claim the scan slot")
	}
	// scanSource should skip this source since it's already scanning
	if retry := a.scanSource(context.Background(), m); retry {
		t.Fatal("already-scanning source requested retry")
	}
	if p := s.ScanProgressFor(m.ID); !p.Running {
		t.Fatal("scan slot was released unexpectedly")
	}
	s.scheduler.unlockSource(m.ID)
}

// TestAutoScanSourceIntervalTakesEffectWithoutRestart checks that editing one source's own
// interval re-times the running loop instead of leaving it on the interval it started with.
func TestAutoScanSourceIntervalTakesEffectWithoutRestart(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	m := addMountedLocalSource(t, s, dir)
	// The environment starts the scheduler on a fast cycle; the source then asks for a
	// calm one, and the loop must stop re-walking it immediately.
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 10 * time.Millisecond,
		DriftDelay: time.Millisecond, StartDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.AutoScanLoop(ctx)
	// The fast cycle may hold the source lock at the moment of a save; since the
	// lifecycle entries went non-blocking (409 library_busy), retry until idle.
	updateMount := func(req AddMountRequest) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if _, err := s.UpdateMount(m.ID, req); err == nil {
				return
			} else if !errors.Is(err, ErrLibraryBusy) {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("UpdateMount kept returning library_busy")
	}
	buildWAV(t, filepath.Join(dir, "first.wav"))
	if !waitForTrack(t, s, m.ID, "first.wav", 5*time.Second) {
		t.Fatal("the startup interval never scanned")
	}
	updateMount(AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOn), ScanIntervalMin: autoScanInt(60)})
	buildWAV(t, filepath.Join(dir, "second.wav"))
	time.Sleep(300 * time.Millisecond)
	if _, ok := sourceTracksByPath(t, s, m.ID)["second.wav"]; ok {
		t.Fatal("the loop kept scanning on the old interval after the save")
	}
	// Handing the interval back to the startup default (a stored 0) re-arms the fast
	// cycle, and the file that arrived during the calm window is indexed without a
	// restart. In production that default is two hours unless the environment changed it.
	updateMount(AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOn), ScanIntervalMin: autoScanInt(AutoScanFollowInterval)})
	if !waitForTrack(t, s, m.ID, "second.wav", 5*time.Second) {
		t.Fatal("a saved source interval did not reach the running loop")
	}
}

func TestAutoScanSourceSaveWakesTheWaitingLoop(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	m := addMountedLocalSource(t, s, dir)
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: time.Hour})
	wake := s.autoScanNotifier()
	// Recording the startup configuration is not a reason to scan right now: the
	// loop keeps its start delay, so no wake may be pending here.
	if len(wake) != 0 {
		t.Fatalf("SetAutoScanDefaults queued %d wakes", len(wake))
	}
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(45)}); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 1 {
		t.Fatalf("a saved interval did not interrupt the wait: %d", len(wake))
	}
	<-wake
	// A save that changes neither scan field is not a schedule edit, so it must not
	// trigger a walk: renaming a source is not "rescan the library now".
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", Share: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 0 {
		t.Fatalf("an edit that touched no scan field queued %d wakes", len(wake))
	}
	// Turning the source off wakes the loop too, otherwise the parked state is only
	// reached after the whole old interval has elapsed.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 1 {
		t.Fatalf("switching a source off did not wake the loop: %d", len(wake))
	}
	<-wake
	// A wake never stacks: the loop is either already due or about to be woken once.
	for _, minutes := range []int{5, 10, 15} {
		if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(minutes)}); err != nil {
			t.Fatal(err)
		}
	}
	if len(wake) > 1 {
		t.Fatalf("repeated saves queued %d wakes", len(wake))
	}
}

func TestAutoScanFirstPassWaitsForTheStartDelay(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	// Boot work comes first: sources reconnect and an interrupted scan resumes, so
	// the scheduler must not walk the library the instant the process is up. The
	// startup configuration is recorded without a wake, which is what keeps the
	// first pass behind StartDelay instead of firing it immediately.
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: time.Hour, StartDelay: time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.AutoScanLoop(ctx)
	time.Sleep(200 * time.Millisecond)
	if tracks, err := s.ListTracks(m.ID); err != nil || len(tracks) != 0 {
		t.Fatalf("the loop scanned before the start delay elapsed: %+v %v", tracks, err)
	}
	if !waitForTrack(t, s, m.ID, "a.wav", 5*time.Second) {
		t.Fatal("the first pass never ran once the start delay elapsed")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("first pass result: %+v", got)
	}
}

func TestAutoScanSkipsTheRoundWhileTheBootResumeWalks(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	// The resume claims the slot for its own mount before it starts walking. A
	// scheduled pass in the same window therefore skips, rather than queueing on the
	// scan lock and re-walking the source once the resume finishes.
	if !s.MarkScanStarted(m.ID) {
		t.Fatal("could not claim the scan slot for the resume")
	}
	if newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond}).pass(context.Background()) {
		t.Fatal("a pass during the resume must not request a retry")
	}
	if tracks, err := s.ListTracks(m.ID); err != nil || len(tracks) != 0 {
		t.Fatalf("the scheduler walked a source the resume owns: %+v %v", tracks, err)
	}
	if p := s.ScanProgress(); !p.Running || p.SourceID != m.ID {
		t.Fatalf("the skipped pass clobbered the resume progress: %+v", p)
	}
}

func TestAutoScanDoesNotRescanAfterTheResumeWalked(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	// The resume walk itself: it claims the slot, walks, and releases the slot on the way out.
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	if p := s.ScanProgressFor(m.ID); p.Running {
		t.Fatalf("the resume never released the scan slot: %+v", p)
	}
	resumed := mountScanResult(t, s, m.ID)
	if resumed != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("resume result: %+v", resumed)
	}
	// The next pass sees a source scanned seconds ago and leaves it alone, so the
	// startup double walk is gone.
	if newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Hour}).pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != resumed {
		t.Fatalf("the pass re-walked what the resume just scanned: %+v then %+v", resumed, got)
	}
	if p := s.ScanProgressFor(m.ID); p.Running || p.Phase != "done" {
		t.Fatalf("the pass took over the finished resume: %+v", p)
	}
}

func waitForTrack(t *testing.T, s *Service, id, rel string, within time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, ok := sourceTracksByPath(t, s, id)[rel]; ok {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, ok := sourceTracksByPath(t, s, id)[rel]
	return ok
}

func autoScanInt(v int) *int { return &v }

func TestAutoScanForResolvesPerSourceSettings(t *testing.T) {
	on := AutoScanOptions{Enabled: true, Interval: 30 * time.Minute}.normalized()
	killOff := AutoScanOptions{Enabled: false, Interval: 30 * time.Minute}.normalized()
	for _, c := range []struct {
		name       string
		mount      Mount
		opts       AutoScanOptions
		wantRun    bool
		wantMinute time.Duration
	}{
		{"legacy follow reads as scheduled", Mount{AutoScan: AutoScanFollow}, on, true, 30 * time.Minute},
		{"source off is never walked", Mount{AutoScan: AutoScanOff, ScanIntervalMin: 5}, on, false, 5 * time.Minute},
		{"source on needs no global enable", Mount{AutoScan: AutoScanOn}, on, true, 30 * time.Minute},
		{"the startup kill switch still closes everything", Mount{AutoScan: AutoScanOn}, killOff, false, 30 * time.Minute},
		{"source interval wins over the startup default", Mount{AutoScan: AutoScanOn, ScanIntervalMin: 5}, on, true, 5 * time.Minute},
		{"stored zero means the startup default", Mount{AutoScan: AutoScanOn, ScanIntervalMin: AutoScanFollowInterval}, on, true, 30 * time.Minute},
		{"a stray stored value falls back to the default", Mount{AutoScan: 42, ScanIntervalMin: MaxAutoScanMinutes + 5}, on, true, 30 * time.Minute},
		{"an unset startup interval still means the two hour default", Mount{AutoScan: AutoScanOn}, AutoScanOptions{Enabled: true}, true, 120 * time.Minute},
	} {
		run, interval := autoScanFor(c.mount, c.opts)
		if run != c.wantRun || interval != c.wantMinute {
			t.Fatalf("%s: got %v %v, want %v %v", c.name, run, interval, c.wantRun, c.wantMinute)
		}
	}
}

// TestAutoScanNewSourceIsScheduledOnTheDefaultInterval pins the console's contract: adding
// a source without saying anything about scanning puts it in the schedule, because the
// per-source row is now the only place that setting exists.
func TestAutoScanNewSourceIsScheduledOnTheDefaultInterval(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m, err := s.AddMount(AddMountRequest{Kind: "local", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if m.AutoScan != AutoScanOn || m.ScanIntervalMin != AutoScanFollowInterval {
		t.Fatalf("new source not scheduled by default: %+v", m)
	}
	if _, err := s.Mount(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	// The stored zero resolves to the startup default rather than to "never".
	run, interval := autoScanFor(m, DefaultAutoScanOptions())
	if !run || interval != defaultAutoScanInterval {
		t.Fatalf("new source resolves to %v %v, want true %v", run, interval, defaultAutoScanInterval)
	}
	if newAutoScanner(s, DefaultAutoScanOptions()).pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("a source added with no schedule words was not scanned: %+v", got)
	}
}

// TestMigrateAutoScanDefaultsConvertsLegacyRows covers the one-time boot conversion: a
// source that used to follow the global card ends up stating what that card enforced, and
// nothing that has already been converted moves again.
func TestMigrateAutoScanDefaultsConvertsLegacyRows(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	legacy := func(t *testing.T, id string, auto, minutes int) {
		t.Helper()
		if _, err := s.db.Exec(`UPDATE mounts SET auto_scan=?,scan_interval_min=? WHERE id=?`, auto, minutes, id); err != nil {
			t.Fatal(err)
		}
	}
	storeLegacy := func(t *testing.T, value string) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('library.autoscan.v1',?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, id string) (int, int) {
		t.Helper()
		m, err := s.GetMount(id)
		if err != nil {
			t.Fatal(err)
		}
		return m.AutoScan, m.ScanIntervalMin
	}
	plain := addMountedLocalSource(t, s, t.TempDir())
	eager := addMountedLocalSource(t, s, t.TempDir())
	legacy(t, plain.ID, AutoScanFollow, AutoScanFollowInterval)
	legacy(t, eager.ID, AutoScanFollow, 60)
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 30 * time.Minute})
	if changed, err := s.MigrateAutoScanDefaults(); err != nil || changed != 2 {
		t.Fatalf("migration of two legacy rows: %d %v", changed, err)
	}
	// The switch becomes explicit; a source that had asked for an hour keeps it, and the
	// one that had not keeps the stored zero that stands for the startup default.
	if auto, minutes := read(t, plain.ID); auto != AutoScanOn || minutes != AutoScanFollowInterval {
		t.Fatalf("legacy row with no interval: %d/%d", auto, minutes)
	}
	if auto, minutes := read(t, eager.ID); auto != AutoScanOn || minutes != 60 {
		t.Fatalf("legacy row with its own interval: %d/%d", auto, minutes)
	}
	if run, interval := autoScanFor(Mount{ID: eager.ID, AutoScan: AutoScanOn, ScanIntervalMin: 60}, s.ResolveAutoScan()); !run || interval != time.Hour {
		t.Fatalf("converted row does not scan on its own interval: %v %v", run, interval)
	}
	// Idempotent: a second boot converts nothing, so the log stays quiet.
	if changed, err := s.MigrateAutoScanDefaults(); err != nil || changed != 0 {
		t.Fatalf("second migration run changed %d rows: %v", changed, err)
	}
	// A global card that was switched off means those sources were not being walked, so
	// the conversion must not start scanning a library the operator had closed.
	off := addMountedLocalSource(t, s, t.TempDir())
	legacy(t, off.ID, AutoScanFollow, AutoScanFollowInterval)
	storeLegacy(t, `{"enabled":false}`)
	if changed, err := s.MigrateAutoScanDefaults(); err != nil || changed != 1 {
		t.Fatalf("conversion of a row under a closed global switch: %d %v", changed, err)
	}
	if auto, minutes := read(t, off.ID); auto != AutoScanOff || minutes != AutoScanFollowInterval {
		t.Fatalf("row converted to scanning although the global switch was off: %d/%d", auto, minutes)
	}
	// Values the console could never have stored are normalised rather than left as noise.
	stray := addMountedLocalSource(t, s, t.TempDir())
	legacy(t, stray.ID, 7, MaxAutoScanMinutes+5)
	if changed, err := s.MigrateAutoScanDefaults(); err != nil || changed != 1 {
		t.Fatalf("conversion of an out-of-range row: %d %v", changed, err)
	}
	if auto, minutes := read(t, stray.ID); auto != AutoScanOff || minutes != AutoScanFollowInterval {
		t.Fatalf("out-of-range row: %d/%d", auto, minutes)
	}
	// A corrupt legacy row cannot decide anything: the environment default, which is on,
	// is what the rows are converted to, and the boot is not blocked by the failure.
	corrupt := addMountedLocalSource(t, s, t.TempDir())
	legacy(t, corrupt.ID, AutoScanFollow, -3)
	storeLegacy(t, `{"enabled":"yes"}`)
	if changed, err := s.MigrateAutoScanDefaults(); err != nil || changed != 1 {
		t.Fatalf("conversion under a corrupt legacy row: %d %v", changed, err)
	}
	if auto, minutes := read(t, corrupt.ID); auto != AutoScanOn || minutes != AutoScanFollowInterval {
		t.Fatalf("corrupt legacy row changed the conversion: %d/%d", auto, minutes)
	}
}

func TestAutoScanSourceSwitchKeepsItsSourceOutOfTheWalk(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}); err != nil {
		t.Fatal(err)
	}
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	// A pending fast retry must not resurrect a source the operator excluded, and
	// the flag has to be dropped rather than leak until the source is deleted.
	scanner.retrySoon[m.ID] = true
	if scanner.pass(context.Background()) {
		t.Fatal("a switched-off source must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("switched-off source was scanned: %+v", got)
	}
	if tracks, err := s.ListTracks(m.ID); err != nil || len(tracks) != 0 {
		t.Fatalf("switched-off source indexed files: %+v %v", tracks, err)
	}
	if scanner.retrySoon[m.ID] {
		t.Fatal("pending retry survived switching the source off")
	}
	// The same source is picked up again the moment it is allowed to be.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOn)}); err != nil {
		t.Fatal(err)
	}
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("source not scanned after being re-enabled: %+v", got)
	}
}

func TestAutoScanMasterSwitchClosesEvenAnEagerSource(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOn), ScanIntervalMin: autoScanInt(1)}); err != nil {
		t.Fatal(err)
	}
	// The startup configuration is a kill switch, not merely a default: a source that
	// asked to be scanned every minute is still walked by nothing while it is off, which
	// is what keeps scripts/e2e-server.sh and an isolated verification instance quiet.
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: false, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("a closed kill switch must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("source scanned against the closed kill switch: %+v", got)
	}
}

func TestAutoScanSourceIntervalBeatsTheStartupDefault(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	// Ask for hourly walks. The loop still ticks at its own rate, but this source is
	// not due, so a file copied in during the hour is not indexed yet.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(60)}); err != nil {
		t.Fatal(err)
	}
	buildWAV(t, filepath.Join(dir, "b.wav"))
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 1, Added: 1}) {
		t.Fatalf("source asked for an hour but was rescanned: %+v", got)
	}
	// A source that stored no interval of its own is walked on the startup rhythm instead.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(AutoScanFollowInterval)}); err != nil {
		t.Fatal(err)
	}
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 2, Added: 1, Unchanged: 1}) {
		t.Fatalf("startup default not restored for the source: %+v", got)
	}
}

func TestAutoScanNextDelayWaitsForTheShortestScheduledSource(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	add := func(t *testing.T, req AddMountRequest) Mount {
		t.Helper()
		dir := t.TempDir()
		buildWAV(t, filepath.Join(dir, "a.wav"))
		m, err := s.AddMount(AddMountRequest{Kind: "local", Path: dir, AutoScan: req.AutoScan, ScanIntervalMin: req.ScanIntervalMin})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Mount(context.Background(), m.ID); err != nil {
			t.Fatal(err)
		}
		return m
	}
	fast := add(t, AddMountRequest{ScanIntervalMin: autoScanInt(5)})
	slow := add(t, AddMountRequest{ScanIntervalMin: autoScanInt(600)})
	closed := add(t, AddMountRequest{AutoScan: autoScanInt(AutoScanOff), ScanIntervalMin: autoScanInt(1)})
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Hour, DriftDelay: time.Minute, StartDelay: time.Minute})
	// The loop has to look again when the 5-minute source is due, and neither the
	// 600-minute source nor the closed 1-minute source may drag that forward.
	if got := scanner.nextDelay(); got != 5*time.Minute {
		t.Fatalf("next delay with a 5 minute source: %v", got)
	}
	if _, err := s.UpdateMount(fast.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanOff)}); err != nil {
		t.Fatal(err)
	}
	if got := scanner.nextDelay(); got != time.Hour {
		t.Fatalf("a closed source must not set the rhythm: %v", got)
	}
	// A source that is configured but not mounted is never walked, so it cannot
	// shorten the wait either.
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	if _, err := s.AddMount(AddMountRequest{Kind: "local", Path: dir, ScanIntervalMin: autoScanInt(1)}); err != nil {
		t.Fatal(err)
	}
	if got := scanner.nextDelay(); got != time.Hour {
		t.Fatalf("an unmounted source must not set the rhythm: %v", got)
	}
	if slow.AutoScan != AutoScanOn || closed.AutoScan != AutoScanOff {
		t.Fatalf("fixture drift: %+v %+v", slow, closed)
	}
}
