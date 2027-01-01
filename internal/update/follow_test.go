package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/bom"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/license"
	"hifihub/server/internal/node"
	"hifihub/server/internal/signature"
	"hifihub/server/internal/store"
	"hifihub/server/internal/task"
)

// ptrHours builds the optional soak-hours argument the console sends.
func ptrHours(v int) *int { return &v }

// buildAt reconstructs the service against an existing database, which is how a restart
// reads back whatever the console wrote before it.
func buildAt(t *testing.T, dbPath string, feed Feed, opt Options) *Service {
	t.Helper()
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ver := signature.New("dev", "")
	nodes := node.New(st, 90*time.Second)
	cat := catalog.New(st)
	boms := bom.New(st, cat)
	lic := license.New(st, ver)
	return New(st, nodes, commands.New(st), task.New(st, nodes, boms, cat, false, time.Minute), lic, ver, feed, opt)
}

// releaseFeed is a publication the test can supersede, which is the only way to watch a
// policy react to a stalled release and then to the next one.
type releaseFeed struct {
	mu    sync.Mutex
	ver   string
	tar   []byte
	bad   bool // serve bytes that do not match the published digest
	asset int // how many times the bundle was fetched
}

func (f *releaseFeed) publish(t *testing.T, ver string) {
	t.Helper()
	tar, _ := buildBundle(t, ver, "amd64")
	f.mu.Lock()
	f.ver, f.tar, f.bad = ver, tar, false
	f.mu.Unlock()
}

func (f *releaseFeed) breakAsset() {
	f.mu.Lock()
	f.bad = true
	f.mu.Unlock()
}

func (f *releaseFeed) fetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asset
}

func (f *releaseFeed) mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/feed", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ver, tar := f.ver, f.tar
		f.mu.Unlock()
		name := "Zephyr-HiFi-Kit-server-" + ver + ".tar.gz"
		jsonFeedHandler("v"+ver, name, "http://"+r.Host+"/asset/"+name, "sha256:"+sha(tar), int64(len(tar)))(w, r)
	})
	mux.HandleFunc("/asset/", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		f.asset++
		body := f.tar
		if f.bad {
			body = []byte("CORRUPT")
		}
		f.mu.Unlock()
		_, _ = w.Write(body)
	})
	return mux
}

// newSelfHarness wires the service to a live feed and a throwaway binary, with the restart
// counted instead of performed. It owns the paths so a test cannot accidentally aim the
// pipeline at the real executable.
func newSelfHarness(t *testing.T, feed Feed, opt Options) (*harness, *int, string, string) {
	t.Helper()
	tmp := t.TempDir()
	exe := filepath.Join(tmp, "exe")
	if err := os.WriteFile(exe, []byte("OLD"), 0o755); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(tmp, "dist")
	restarted := 0
	opt.Executable = exe
	opt.StageDir = filepath.Join(tmp, "stage")
	opt.DistDir = dist
	opt.Restart = func() error { restarted++; return nil }
	return newHarness(t, feed, opt), &restarted, exe, dist
}

// TestFollowUndecidedWhenDeploymentStaysSilent is the reason the chooser exists: the
// shipped unit only says AUTO=false, which is silence rather than an answer, so nothing
// may restart itself unattended — while terminals still follow the server's version.
func TestFollowUndecidedWhenDeploymentStaysSilent(t *testing.T) {
	h := newHarness(t, stubFeed{rel: Release{Tag: "v0.4.0"}}, Options{
		Current: "0.3.0", SelfEnabled: true, AutoApply: true, FleetEnabled: true, FollowSoakHours: 24,
	})
	v := h.sv.Follow()
	if v.Decided || v.Mode != domain.FollowAuto || v.Reason != ReasonUndecided {
		t.Fatalf("silent deployment not undecided: %+v", v)
	}
	if v.Active || h.sv.ServerStatus().AutoApply {
		t.Fatalf("undecided policy still allows unattended apply: %+v", v)
	}
	if !v.FleetActive {
		t.Fatal("undecided policy must not stop terminal convergence")
	}
	// Nothing is applied even once the feed has been polled: the answer, not the
	// discovery, is what arms the automatic half.
	if _, err := h.sv.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := h.sv.Follow(); v.Active || v.Reason != ReasonUndecided {
		t.Fatalf("undecided policy armed after a check: %+v", v)
	}
	answered, err := h.sv.SetFollow(domain.FollowAuto, ptrHours(0))
	if err != nil || !answered.Active {
		t.Fatalf("answering auto did not arm the policy: %+v err=%v", answered, err)
	}
	if !h.sv.ServerStatus().AutoApply {
		t.Fatal("legacy auto_apply mirror not updated by the policy answer")
	}
}

// TestTickLeavesUndecidedInstanceAlone pins the loop rather than the view: an unanswered
// instance still learns about releases and still converges terminals, but never reboots.
func TestTickLeavesUndecidedInstanceAlone(t *testing.T) {
	rf := &releaseFeed{}
	rf.publish(t, "0.4.0")
	srv := httptest.NewServer(rf.mux())
	defer srv.Close()
	opt := Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", SelfEnabled: true, AutoApply: true,
		FleetEnabled: true, RingPercent: 100, GOARCH: "amd64",
	}
	h, restarted, exe, dist := newSelfHarness(t, NewFeed(opt.FeedURL), opt)
	// Terminals converge to the server's own version, which is 0.3.0 here; the pending
	// 0.4.0 release must not be applied to them or to the server without an answer.
	writeDistSums(t, dist, "0.3.0", []string{"amd64"})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.2.0", true, false, true)

	h.sv.Tick(context.Background())
	if *restarted != 0 {
		t.Fatal("undecided policy restarted the server")
	}
	if b, _ := os.ReadFile(exe); string(b) != "OLD" {
		t.Fatalf("binary swapped without an answer: %q", b)
	}
	if st := h.sv.ServerStatus(); !st.Available || st.Latest != "0.4.0" {
		t.Fatalf("undecided instance stopped polling the feed: %+v", st)
	}
	cs, _ := h.cmds.List("n1", "pending")
	if len(cs) != 1 || cs[0].Params.Version != "0.3.0" {
		t.Fatalf("undecided policy parked the terminals: %+v", cs)
	}
}

// TestFollowModeFromDeployment covers the ways an installation can answer ahead of time,
// and that a pinned instance stops polling the feed at all.
func TestFollowModeFromDeployment(t *testing.T) {
	h := newHarness(t, stubFeed{rel: Release{Tag: "v0.4.0"}}, Options{
		Current: "0.3.0", SelfEnabled: true, AutoApply: true, FleetEnabled: true, AutoApplyExplicit: true,
	})
	v := h.sv.Follow()
	if !v.Decided || v.Mode != domain.FollowAuto || v.Source != "config" {
		t.Fatalf("explicit AUTO=true should answer auto: %+v", v)
	}
	if v.Reason != ReasonUnchecked || v.Active {
		t.Fatalf("nothing is ready before the first poll: %+v", v)
	}
	if _, err := h.sv.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := h.sv.Follow(); !v.Active {
		t.Fatalf("soak-less explicit auto is not ready to apply: %+v", v)
	}

	off := newHarness(t, stubFeed{rel: Release{Tag: "v0.4.0"}}, Options{
		Current: "0.3.0", SelfEnabled: true, AutoApply: false, FleetEnabled: true, AutoApplyExplicit: true,
	})
	if o := off.sv.Follow(); !o.Decided || o.Mode != domain.FollowNotify || o.Active {
		t.Fatalf("explicit AUTO=false should answer notify: %+v", o)
	}

	pin := newHarness(t, stubFeed{rel: Release{Tag: "v0.4.0"}}, Options{
		Current: "0.3.0", SelfEnabled: true, FleetEnabled: true, FollowMode: domain.FollowPinned,
	})
	p := pin.sv.Follow()
	if p.Mode != domain.FollowPinned || !p.Decided || p.FleetActive || p.Active {
		t.Fatalf("pinned policy resolved wrong: %+v", p)
	}
	pin.sv.Tick(context.Background())
	if st := pin.sv.ServerStatus(); st.CheckedAt != 0 {
		t.Fatalf("pinned instance still polled the feed: %+v", st)
	}
}

func TestSetFollowValidation(t *testing.T) {
	h := newHarness(t, stubFeed{}, Options{Current: "0.3.0", SelfEnabled: true, FollowSoakHours: 24})
	if _, err := h.sv.SetFollow("yolo", nil); err == nil {
		t.Fatal("illegal mode accepted")
	}
	if _, err := h.sv.SetFollow(domain.FollowAuto, ptrHours(-1)); err == nil {
		t.Fatal("negative soak accepted")
	}
	if _, err := h.sv.SetFollow(domain.FollowAuto, ptrHours(maxSoakHours+1)); err == nil {
		t.Fatal("soak beyond the window accepted")
	}
	if v, err := h.sv.SetFollow(domain.FollowAuto, nil); err != nil || v.SoakHours != 24 {
		t.Fatalf("omitting soak_hours must keep the configured window: %+v err=%v", v, err)
	}
	if v, err := h.sv.SetFollow(domain.FollowNotify, ptrHours(0)); err != nil || v.SoakHours != 0 {
		t.Fatalf("zero soak rejected: %+v err=%v", v, err)
	}
	if v, err := h.sv.SetFollow(domain.FollowAuto, ptrHours(maxSoakHours)); err != nil || v.SoakHours != maxSoakHours {
		t.Fatalf("upper soak bound rejected: %+v err=%v", v, err)
	}
}

// TestSoakWindowOpensOncePerRelease is the waiting-room half: the first poll that sees a
// release starts the clock, later polls do not slide it, and the release is applied
// unattended only once it has been out long enough.
func TestSoakWindowOpensOncePerRelease(t *testing.T) {
	rf := &releaseFeed{}
	rf.publish(t, "0.4.0")
	srv := httptest.NewServer(rf.mux())
	defer srv.Close()
	opt := Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", SelfEnabled: true, FleetEnabled: true,
		FollowMode: domain.FollowAuto, FollowSoakHours: 24, GOARCH: "amd64",
	}
	h, restarted, exe, _ := newSelfHarness(t, NewFeed(opt.FeedURL), opt)

	h.sv.Tick(context.Background())
	v := h.sv.Follow()
	if v.Reason != ReasonSoak || !v.Waiting || v.Active {
		t.Fatalf("fresh release should sit in the soak window: %+v", v)
	}
	if v.PendingVersion != "0.4.0" || v.ReadyAt <= time.Now().Unix() {
		t.Fatalf("soak window not armed for 0.4.0: %+v", v)
	}
	if *restarted != 0 || rf.fetches() != 0 {
		t.Fatalf("release applied inside its window: restarts=%d fetches=%d", *restarted, rf.fetches())
	}
	if b, _ := os.ReadFile(exe); string(b) != "OLD" {
		t.Fatal("binary swapped during the soak window")
	}
	stamped := h.sv.ServerStatus().PendingSince

	// A later poll must not slide the window.
	h.sv.Tick(context.Background())
	if got := h.sv.ServerStatus().PendingSince; got != stamped {
		t.Fatalf("soak clock restarted on re-poll: %d -> %d", stamped, got)
	}

	// An expired window applies on the very next pass. Moving the first sighting back is
	// what a day of waiting amounts to.
	h.sv.mu.Lock()
	h.sv.state.PendingSince = time.Now().Add(-25 * time.Hour).Unix()
	h.sv.mu.Unlock()
	h.sv.Tick(context.Background())
	if *restarted != 1 {
		t.Fatalf("expired window did not apply: restarts=%d view=%+v", *restarted, h.sv.Follow())
	}
	if b, _ := os.ReadFile(exe); string(b) != "NEWBINARY-0.4.0" {
		t.Fatalf("binary not swapped after the window: %q", b)
	}
}

// TestFleetConvergesWhileSelfUpdateIsNotAutomatic keeps the documented container story
// intact: terminals follow the server's version even when the server itself will never
// restart on its own.
func TestFleetConvergesWhileSelfUpdateIsNotAutomatic(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", FleetEnabled: true, MaxParallel: 2, MaxAttempts: 3, RingPercent: 100,
		DistDir: distDir, FollowMode: domain.FollowNotify,
	})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	if v := h.sv.Follow(); v.Active || !v.FleetActive {
		t.Fatalf("notify policy should converge terminals only: %+v", v)
	}
	h.sv.Tick(context.Background())
	cs, _ := h.cmds.List("n1", "pending")
	if len(cs) != 1 || cs[0].Type != domain.CommandAgentUpgrade {
		t.Fatalf("notify policy did not converge terminals: %+v", cs)
	}
}

// TestStalledReleaseStopsAndNewerReopens is the "失败停手" guarantee end to end: a release
// that the unattended apply could not install is left alone instead of being retried on
// every poll, and the next publication still gets its own unattended try.
func TestStalledReleaseStopsAndNewerReopens(t *testing.T) {
	rf := &releaseFeed{}
	rf.publish(t, "0.4.0")
	rf.breakAsset()
	srv := httptest.NewServer(rf.mux())
	defer srv.Close()
	opt := Options{
		Current: "0.3.0", FeedURL: srv.URL + "/feed", SelfEnabled: true, FleetEnabled: true,
		FollowMode: domain.FollowAuto, GOARCH: "amd64",
	}
	h, restarted, _, _ := newSelfHarness(t, NewFeed(opt.FeedURL), opt)
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.3.0", true, false, true)

	h.sv.Tick(context.Background())
	if *restarted != 0 {
		t.Fatal("corrupt bundle restarted the service")
	}
	st := h.sv.ServerStatus()
	if st.State != "failed" || st.AutoFailedVersion != "0.4.0" {
		t.Fatalf("stall not recorded: %+v", st)
	}
	v := h.sv.Follow()
	if v.Reason != ReasonBlocked || v.Active {
		t.Fatalf("stalled release not blocked: %+v", v)
	}
	if !v.FleetActive {
		t.Fatal("a stalled self-upgrade must not park the terminals")
	}
	// The polling loop must not hammer a release it already gave up on.
	first := rf.fetches()
	h.sv.Tick(context.Background())
	h.sv.Tick(context.Background())
	if got := rf.fetches(); got != first {
		t.Fatalf("stalled release retried on its own: %d -> %d fetches", first, got)
	}

	rf.publish(t, "0.5.0")
	h.sv.Tick(context.Background())
	if *restarted != 1 {
		t.Fatalf("newer release did not get its own try: restarts=%d view=%+v", *restarted, h.sv.Follow())
	}
	if got := h.sv.Follow(); got.PendingVersion != "0.5.0" || got.Reason == ReasonBlocked {
		t.Fatalf("newer release still held back: %+v", got)
	}
}

// TestFollowFreezeKeepsTheChoice covers the overview's pause control: freezing parks both
// halves and resuming needs no reconfiguration.
func TestFollowFreezeKeepsTheChoice(t *testing.T) {
	h := newHarness(t, stubFeed{rel: Release{Tag: "v0.4.0"}}, Options{
		Current: "0.3.0", SelfEnabled: true, FleetEnabled: true, FollowMode: domain.FollowAuto,
	})
	if _, err := h.sv.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := h.sv.Follow(); !v.Active {
		t.Fatalf("precondition: %+v", v)
	}
	v := h.sv.SetFollowFrozen(true)
	if v.Reason != ReasonFrozen || v.Active || v.FleetActive || v.Mode != domain.FollowAuto ||
		v.FrozenAt == 0 || h.sv.ServerStatus().AutoApply {
		t.Fatalf("freeze did not park the policy: %+v", v)
	}
	back := h.sv.SetFollowFrozen(false)
	if back.Frozen || back.FrozenAt != 0 || back.Mode != domain.FollowAuto || !back.Active {
		t.Fatalf("resume lost the choice: %+v", back)
	}
	if !h.sv.ServerStatus().AutoApply {
		t.Fatal("resume did not re-arm the unattended flag")
	}
}

// TestFollowSurvivesRestart checks the record, not the derived view: the answer outlives
// the process, and a console reload sees the policy that was set before it.
func TestFollowSurvivesRestart(t *testing.T) {
	db := filepath.Join(t.TempDir(), "follow.db")
	first := buildAt(t, db, stubFeed{}, Options{Current: "0.3.0", SelfEnabled: true, FollowSoakHours: 24})
	if _, err := first.SetFollow(domain.FollowNotify, ptrHours(36)); err != nil {
		t.Fatal(err)
	}
	if !first.SetFollowFrozen(true).Frozen {
		t.Fatal("freeze not applied")
	}
	_ = first.db.Close()

	second := buildAt(t, db, stubFeed{}, Options{Current: "0.3.0", SelfEnabled: true, FollowSoakHours: 24})
	v := second.Follow()
	if v.Mode != domain.FollowNotify || v.SoakHours != 36 || !v.Frozen || !v.Decided || v.Source != "admin" {
		t.Fatalf("policy lost across restart: %+v", v)
	}
	if second.ServerStatus().AutoApply {
		t.Fatal("frozen instance reports itself as unattended")
	}
}

// TestFollowInheritsTheRecordedCheckbox is the migration path for an instance predating the
// policy card: whatever its own database said about unattended upgrades becomes the answer,
// so nobody is re-asked and nobody's setting quietly changes.
func TestFollowInheritsTheRecordedCheckbox(t *testing.T) {
	cases := []struct {
		auto bool
		want string
	}{
		{auto: true, want: domain.FollowAuto},
		{auto: false, want: domain.FollowNotify},
	}
	for _, tc := range cases {
		db := filepath.Join(t.TempDir(), "inherit.db")
		st, err := store.Open(db)
		if err != nil {
			t.Fatal(err)
		}
		prior := domain.ServerUpdateState{Current: "0.4.0", State: "idle", AutoApply: tc.auto}
		if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('update.server',?)`, store.ToJSON(prior)); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()

		sv := buildAt(t, db, stubFeed{}, Options{Current: "0.4.0", SelfEnabled: true, FleetEnabled: true})
		v := sv.Follow()
		if !v.Decided || v.Mode != tc.want || v.Source != "inherited" {
			t.Fatalf("auto_apply=%v inherited as %+v", tc.auto, v)
		}
		if sv.ServerStatus().AutoApply != tc.auto {
			t.Fatalf("auto_apply=%v not mirrored: %+v", tc.auto, sv.ServerStatus())
		}
	}
}

// TestRetryFollowReleasesTheStall is the overview's one click: it clears the release the
// unattended apply gave up on, returns suspended terminals to the queue and runs the pass
// the policy would have run.
func TestRetryFollowReleasesTheStall(t *testing.T) {
	distDir := t.TempDir()
	writeDistSums(t, distDir, "0.4.0", []string{"amd64"})
	h := newHarness(t, stubFeed{}, Options{
		Current: "0.4.0", SelfEnabled: true, FleetEnabled: true, MaxParallel: 2, MaxAttempts: 1,
		RingPercent: 100, DistDir: distDir, FollowMode: domain.FollowNotify,
	})
	h.insertNode(t, "n1", "amd64", domain.NodeOnline, "0.3.0", true, false, true)
	h.sv.Converge(context.Background())
	cs, _ := h.cmds.List("n1", "pending")
	if len(cs) != 1 {
		t.Fatalf("no upgrade command: %+v", cs)
	}
	_, _ = h.cmds.Result(cs[0].ID, "err", "dpkg failed", nil)
	if _, err := h.st.DB.Exec(`UPDATE update_nodes SET attempts=1,command_id='' WHERE node_id='n1'`); err != nil {
		t.Fatal(err)
	}
	if rep := h.sv.Converge(context.Background()); rep.Counts["suspended"] != 1 {
		t.Fatalf("terminal not suspended after its last attempt: %v", rep.Counts)
	}
	h.sv.mu.Lock()
	h.sv.state.PendingVersion = "0.5.0"
	h.sv.state.AutoFailedVersion = "0.5.0"
	h.sv.mu.Unlock()
	if r := h.sv.Follow(); r.Reason != ReasonBlocked {
		t.Fatalf("precondition: %+v", r)
	}

	v, retried, err := h.sv.RetryFollow(context.Background())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if retried != 1 {
		t.Fatalf("suspended terminal not counted: %d", retried)
	}
	if v.Reason == ReasonBlocked || v.Mode != domain.FollowNotify {
		t.Fatalf("retry left the policy blocked or changed it: %+v", v)
	}
	cs, _ = h.cmds.List("n1", "pending")
	if len(cs) != 1 {
		t.Fatalf("retry did not reissue the terminal: %+v", cs)
	}
}

// The signed chain can park a release behind a floor version this instance is not
// allowed to jump. Auto-follow must show that stall honestly instead of promising
// an apply Tick will never run, and the terminals keep converging regardless.
func TestFollowParksBehindManualFloor(t *testing.T) {
	fd := &planFeed{
		rel:     Release{Tag: "v1.11.0", Source: SourceManifest},
		status:  ManifestStatus{Kind: "manifest", Channel: "stable", Trust: TrustVerified},
		minFrom: map[string]string{"1.11.0": "1.10.0"},
	}
	h := newHarness(t, fd, Options{Current: "1.9.0", SelfEnabled: true, FleetEnabled: true, FollowMode: domain.FollowAuto})
	h.sv.Tick(context.Background())
	v := h.sv.Follow()
	if v.Reason != ReasonManual || v.Active || v.ManualFrom != "1.10.0" {
		t.Fatalf("follow view=%+v", v)
	}
	st := h.sv.ServerStatus()
	if st.PendingVersion != "" || st.PendingSince != 0 {
		t.Fatalf("a floored release must not open the soak window: %+v", st)
	}
	if !v.FleetActive {
		t.Fatal("the terminal half stays alive while the server is parked on the floor")
	}
}
