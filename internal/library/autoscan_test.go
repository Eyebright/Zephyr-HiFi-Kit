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
	// A manual scan (or the boot resume) already owns the single scan slot.
	if !s.MarkScanStarted("mnt-manual") {
		t.Fatal("could not claim the scan slot")
	}
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: true, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("busy pass must not request a retry")
	}
	if tracks, err := s.ListTracks(m.ID); err != nil || len(tracks) != 0 {
		t.Fatalf("auto scan started while another scan was running: %+v %v", tracks, err)
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("auto scan overwrote the running scan: %+v", got)
	}
	if p := s.ScanProgress(); !p.Running || p.MountID != "mnt-manual" {
		t.Fatalf("auto scan clobbered the live progress of the manual scan: %+v", p)
	}
	// The skipped trigger is gone, not queued: once the slot frees, the regular
	// schedule picks the source up on its next pass.
	s.progUpdate(func(p *ScanProgress) { p.Running = false })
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

func TestAutoScanLoopParksWhileDisabledAndResumesWithoutRestart(t *testing.T) {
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
	// Turning it on in the settings page wakes the parked loop: no restart, and no
	// waiting for a StartDelay that only belongs to boot.
	if _, err := s.UpdateAutoScan(autoScanBool(true), nil); err != nil {
		t.Fatal(err)
	}
	if !waitForTrack(t, s, m.ID, "dropped.wav", 5*time.Second) {
		t.Fatal("enabling the stored setting did not start scanning")
	}
}

func TestAutoScanDisableAbortsTheRunningPass(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	addMountedLocalSource(t, s, dir)
	var aborted int32
	s.setAutoScanAbort(func() { atomic.AddInt32(&aborted, 1) })
	if _, err := s.UpdateAutoScan(autoScanBool(false), nil); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&aborted) != 1 {
		t.Fatalf("turning the scan off did not stop the in-flight pass: %d", aborted)
	}
	// Turning it back on must not abort anything: no pass is registered.
	s.UpdateAutoScan(autoScanBool(true), nil)
	if atomic.LoadInt32(&aborted) != 1 {
		t.Fatalf("enabling the scan called a stale abort: %d", aborted)
	}
}

func TestAutoScanSettingsPrecedenceAndPersistence(t *testing.T) {
	s, st := newService(t, &fakeRunner{}, t.TempDir())
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 20 * time.Minute})
	if got, err := s.GetAutoScan(); err != nil || got != (AutoScanState{Enabled: true, IntervalMinutes: 20, Source: "config"}) {
		t.Fatalf("unset settings must follow the environment: %+v %v", got, err)
	}
	// Saving only the interval leaves the switch following the environment.
	got, err := s.UpdateAutoScan(nil, autoScanInt(45))
	if err != nil || got != (AutoScanState{Enabled: true, IntervalMinutes: 45, Source: "settings"}) {
		t.Fatalf("interval save: %+v %v", got, err)
	}
	var stored string
	if err := st.DB.QueryRow(`SELECT value FROM server_state WHERE key='library.autoscan.v1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != `{"interval_minutes":45}` {
		t.Fatalf("only the edited field must persist: %s", stored)
	}
	// A field nobody edited keeps following the environment; the saved one does not.
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: false, Interval: 120 * time.Minute})
	if got, err := s.GetAutoScan(); err != nil || got.Enabled || got.IntervalMinutes != 45 || got.Source != "settings" {
		t.Fatalf("saved interval followed the environment: %+v %v", got, err)
	}
	// A service built from the same database (a restart) reads the stored field back.
	other := New(st, mount.NewManager(&fakeRunner{}, t.TempDir()), t.TempDir(), "")
	other.SetAutoScanDefaults(AutoScanOptions{Enabled: false, Interval: 120 * time.Minute})
	if got, err := other.GetAutoScan(); err != nil || got.Enabled || got.IntervalMinutes != 45 || got.Source != "settings" {
		t.Fatalf("stored setting lost across a restart: %+v %v", got, err)
	}
	// Switching off persists beside the interval; both then come from the console.
	if got, err := s.UpdateAutoScan(autoScanBool(false), nil); err != nil || got != (AutoScanState{Enabled: false, IntervalMinutes: 45, Source: "settings"}) {
		t.Fatalf("switch save: %+v %v", got, err)
	}
	// Invalid intervals are rejected without touching what is stored.
	for _, minutes := range []int{0, -1, MaxAutoScanMinutes + 1, 1 << 30} {
		if _, err := s.UpdateAutoScan(autoScanBool(true), &minutes); !errors.Is(err, ErrAutoScanInterval) {
			t.Fatalf("interval %d accepted: %v", minutes, err)
		}
	}
	if _, err := s.UpdateAutoScan(nil, nil); err == nil {
		t.Fatal("an empty update was accepted")
	}
	if got, err := s.GetAutoScan(); err != nil || got.Enabled || got.IntervalMinutes != 45 || got.Source != "settings" {
		t.Fatalf("rejected update changed the stored setting: %+v %v", got, err)
	}
	// Turning the switch back on is possible without re-saving the interval, and a
	// stored switch keeps beating the environment afterwards.
	if got, err := s.UpdateAutoScan(autoScanBool(true), nil); err != nil || !got.Enabled || got.IntervalMinutes != 45 {
		t.Fatalf("switch restore: %+v %v", got, err)
	}
	// A corrupt row must not silently fall back to the environment.
	if _, err := st.DB.Exec(`UPDATE server_state SET value='{"enabled":"yes"}' WHERE key='library.autoscan.v1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAutoScan(); err == nil {
		t.Fatal("corrupt stored setting was accepted")
	}
}

func TestAutoScanSavedIntervalTakesEffectWithoutRestart(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	m := addMountedLocalSource(t, s, dir)
	// The environment starts the scheduler on a fast cycle; the operator then saves
	// a calm one, and the loop must stop re-walking the source immediately.
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: 10 * time.Millisecond,
		DriftDelay: time.Millisecond, StartDelay: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.AutoScanLoop(ctx)
	buildWAV(t, filepath.Join(dir, "first.wav"))
	if !waitForTrack(t, s, m.ID, "first.wav", 5*time.Second) {
		t.Fatal("the startup interval never scanned")
	}
	if _, err := s.UpdateAutoScan(nil, autoScanInt(60)); err != nil {
		t.Fatal(err)
	}
	buildWAV(t, filepath.Join(dir, "second.wav"))
	time.Sleep(300 * time.Millisecond)
	if _, ok := sourceTracksByPath(t, s, m.ID)["second.wav"]; ok {
		t.Fatal("the loop kept scanning on the old interval after the save")
	}
	// Handing the value back to the process configuration re-arms the fast cycle, and
	// the file that arrived during the calm window is indexed without a restart. The
	// reported minutes are rounded up, so a sub-minute test cycle reads back as 1.
	if got, err := s.ResetAutoScan(); err != nil || got != (AutoScanState{Enabled: true, IntervalMinutes: 1, Source: "config"}) {
		t.Fatalf("reset: %+v %v", got, err)
	}
	if !waitForTrack(t, s, m.ID, "second.wav", 5*time.Second) {
		t.Fatal("reset did not return the running loop to the startup configuration")
	}
}

func TestAutoScanSaveWakesTheWaitingLoop(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	s.SetAutoScanDefaults(AutoScanOptions{Enabled: true, Interval: time.Hour})
	wake := s.autoScanNotifier()
	// Recording the startup configuration is not a reason to scan right now: the
	// loop keeps its start delay, so no wake may be pending here.
	if len(wake) != 0 {
		t.Fatalf("SetAutoScanDefaults queued %d wakes", len(wake))
	}
	if _, err := s.UpdateAutoScan(nil, autoScanInt(45)); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 1 {
		t.Fatalf("a saved interval did not interrupt the wait: %d", len(wake))
	}
	<-wake
	// Turning the scan off must wake the loop as well, otherwise the parked state is
	// only reached after the whole old interval has elapsed.
	if _, err := s.UpdateAutoScan(autoScanBool(false), nil); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 1 {
		t.Fatalf("disabling the scan did not wake the loop: %d", len(wake))
	}
	<-wake
	if _, err := s.ResetAutoScan(); err != nil {
		t.Fatal(err)
	}
	if len(wake) != 1 {
		t.Fatalf("reset did not wake the loop: %d", len(wake))
	}
	// A wake never stacks: the loop is either already due or about to be woken once.
	for range 3 {
		if _, err := s.UpdateAutoScan(autoScanBool(true), autoScanInt(1)); err != nil {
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
	if p := s.ScanProgress(); !p.Running || p.MountID != m.ID {
		t.Fatalf("the skipped pass clobbered the resume progress: %+v", p)
	}
}

func TestAutoScanDoesNotRescanAfterTheResumeWalked(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	dir := t.TempDir()
	buildWAV(t, filepath.Join(dir, "a.wav"))
	m := addMountedLocalSource(t, s, dir)
	if !s.MarkScanStarted(m.ID) {
		t.Fatal("could not claim the scan slot for the resume")
	}
	// The resume walk itself: it releases the slot and stamps last_scan on the way out.
	if _, err := s.ScanChanges(context.Background(), m.ID, false); err != nil {
		t.Fatal(err)
	}
	if p := s.ScanProgress(); p.Running {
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
	if p := s.ScanProgress(); p.Running || p.Phase != "done" {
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

func autoScanBool(v bool) *bool { return &v }

func autoScanInt(v int) *int { return &v }

func TestAutoScanForResolvesPerSourceSettings(t *testing.T) {
	on := AutoScanOptions{Enabled: true, Interval: 30 * time.Minute}.normalized()
	masterOff := AutoScanOptions{Enabled: false, Interval: 30 * time.Minute}.normalized()
	for _, c := range []struct {
		name       string
		mount      Mount
		opts       AutoScanOptions
		wantRun    bool
		wantMinute time.Duration
	}{
		{"follow takes the global pair", Mount{AutoScan: AutoScanFollow}, on, true, 30 * time.Minute},
		{"source off beats a running master", Mount{AutoScan: AutoScanOff, ScanIntervalMin: 5}, on, false, 5 * time.Minute},
		{"source on still needs the master", Mount{AutoScan: AutoScanOn}, masterOff, false, 30 * time.Minute},
		{"source interval wins over the global one", Mount{AutoScan: AutoScanOn, ScanIntervalMin: 5}, on, true, 5 * time.Minute},
		{"stored zero means global", Mount{AutoScan: AutoScanFollow, ScanIntervalMin: AutoScanFollowInterval}, on, true, 30 * time.Minute},
		{"a stray stored value follows", Mount{AutoScan: 42}, on, true, 30 * time.Minute},
	} {
		run, interval := autoScanFor(c.mount, c.opts)
		if run != c.wantRun || interval != c.wantMinute {
			t.Fatalf("%s: got %v %v, want %v %v", c.name, run, interval, c.wantRun, c.wantMinute)
		}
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
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", AutoScan: autoScanInt(AutoScanFollow)}); err != nil {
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
	// The global card is a master switch, not merely a default: a source that asked
	// to be scanned every minute is still walked by nothing while it is off.
	scanner := newAutoScanner(s, AutoScanOptions{Enabled: false, Interval: time.Nanosecond})
	if scanner.pass(context.Background()) {
		t.Fatal("a closed master switch must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{}) {
		t.Fatalf("source scanned against the closed master switch: %+v", got)
	}
}

func TestAutoScanSourceIntervalOverridesTheGlobalOne(t *testing.T) {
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
	// A source that follows the global interval is walked on every tick instead.
	if _, err := s.UpdateMount(m.ID, AddMountRequest{Kind: "local", ScanIntervalMin: autoScanInt(AutoScanFollowInterval)}); err != nil {
		t.Fatal(err)
	}
	if scanner.pass(context.Background()) {
		t.Fatal("clean pass must not request a retry")
	}
	if got := mountScanResult(t, s, m.ID); got != (ScanResult{Count: 2, Added: 1, Unchanged: 1}) {
		t.Fatalf("global interval not restored for the source: %+v", got)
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
	if slow.AutoScan != AutoScanFollow || closed.AutoScan != AutoScanOff {
		t.Fatalf("fixture drift: %+v %+v", slow, closed)
	}
}
