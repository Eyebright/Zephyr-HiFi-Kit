// Package update implements version convergence for the whole product: the
// management server checks the official release feed and upgrades itself from
// signed-chain release bundles, and the server polls its terminals and drives
// them to the server's own version through the gated command channel. No
// online builds and no binary patching: upgrades replace wholesale published
// artifacts whose integrity is verified before anything is applied (NFR-S2).
package update

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/license"
	"hifihub/server/internal/node"
	"hifihub/server/internal/signature"
	"hifihub/server/internal/store"
	"hifihub/server/internal/task"
)

// ErrBusy reports that the play gate / in-flight jobs block a self-upgrade.
var ErrBusy = errors.New("FR-3.10：仍有终端在播放或存在未完成任务，暂缓服务端自升级")

// ErrApplyInFlight reports that another self-upgrade already owns the slot.
var ErrApplyInFlight = errors.New("自升级正在进行中")

// defaultHelperUnit is where packaging/server/install.sh leaves the systemd path
// unit that runs the root-side swap for a hardened install.
const defaultHelperUnit = "/etc/systemd/system/hifihub-apply-update.path"

// Options configures the update service. Restart and Executable are injectable
// so tests exercise the whole apply pipeline without touching the host.
type Options struct {
	Current      string
	FeedURL      string
	SelfEnabled  bool
	AutoApply    bool
	FleetEnabled bool
	Interval     time.Duration
	MaxParallel  int
	MaxAttempts  int
	RingPercent  int
	DistDir      string
	StageDir     string
	// FeedCacheDir is where the signed channel keeps its cached document; the
	// maintenance scrub needs it to offer the cache's residue for cleanup.
	FeedCacheDir string
	GOARCH       string
	GOOS         string
	Executable   string
	Restart      func() error

	// ManifestURL names the signed channel document this instance reads, when the
	// operator configured one. It doubles as the origin that artifact downloads are
	// anchored to, so an internal mirror serving both files needs no allowlisting.
	ManifestURL string
	// Channel is the display name of the followed channel (stable|beta|canary).
	Channel string

	// HelperUnit is the root-side systemd path unit that swaps the binary for a
	// hardened (ProtectSystem=strict) install. Only meaningful on Linux; empty
	// disables the handoff and a read-only target stays a plain failure.
	HelperUnit string
	// HandoffWait bounds how long Apply waits for the helper to take the staged
	// bundle before reporting the request as pending.
	HandoffWait time.Duration

	// FollowMode pre-answers the one-time policy question for deployments that want a
	// stated policy without a console visit. Empty means "derive it from AutoApply".
	FollowMode string
	// AutoApplyExplicit records that HIFIHUB_UPDATE_AUTO was actually set rather than
	// left at its default, which is what tells an undecided first run apart from an
	// operator who asked for unattended upgrades.
	AutoApplyExplicit bool
	// FollowSoakHours is how long a new release waits before auto-follow applies it.
	// Left at zero by callers that build Options by hand, which keeps an unattended
	// upgrade immediate; the shipped configuration passes the product default.
	FollowSoakHours int
}

func (o *Options) defaults() {
	if o.GOARCH == "" {
		o.GOARCH = runtime.GOARCH
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.Channel == "" {
		o.Channel = ChannelStable
	}
	// The root-side swap only exists on a systemd install, and its unit file is
	// how the sandboxed server learns that a handoff is possible at all: without
	// it a read-only binary stays the plain, correctly explained failure it was
	// before the helper shipped.
	if o.HelperUnit == "" && runtime.GOOS == "linux" {
		o.HelperUnit = defaultHelperUnit
	}
	if o.HandoffWait <= 0 {
		o.HandoffWait = 15 * time.Second
	}
	if o.Interval <= 0 {
		o.Interval = 10 * time.Minute
	}
	if o.MaxParallel <= 0 {
		o.MaxParallel = 2
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 3
	}
	if o.RingPercent <= 0 || o.RingPercent > 100 {
		o.RingPercent = 20
	}
	if o.FeedURL == "" {
		o.FeedURL = DefaultFeed
	}
}

// Service owns self-update and fleet convergence state.
type Service struct {
	db    *sql.DB
	nodes *node.Service
	cmds  *commands.Service
	tasks *task.Service
	lic   *license.Service
	ver   signature.Verifier
	feed  Feed
	opt   Options

	// status and plan are the optional halves a signed-manifest feed implements. A
	// legacy releases feed leaves both nil and the service behaves as it did before:
	// no trust column to show, terminals pinned to the server's own version.
	status  FeedStatus
	plan    TerminalPlanner

	mu     sync.Mutex
	state  domain.ServerUpdateState
	policy domain.FleetUpdatePolicy
	// follow is the administrator's one-time answer about unattended upgrades; see
	// follow.go. state.AutoApply mirrors it so the older status readers agree.
	follow domain.UpdateFollow
	ring   int
	rel    Release

	distMu sync.Mutex // serializes on-demand terminal package downloads
}

// New builds the update service and restores persisted state.
func New(s *store.Store, n *node.Service, c *commands.Service, t *task.Service, lic *license.Service, ver signature.Verifier, feed Feed, opt Options) *Service {
	opt.defaults()
	sv := &Service{db: s.DB, nodes: n, cmds: c, tasks: t, lic: lic, ver: ver, feed: feed, opt: opt}
	if st, ok := feed.(FeedStatus); ok {
		sv.status = st
	}
	if pl, ok := feed.(TerminalPlanner); ok {
		sv.plan = pl
	}
	sv.state = domain.ServerUpdateState{Current: opt.Current, State: "idle", AutoApply: opt.AutoApply, FeedURL: opt.FeedURL}
	sv.policy = domain.FleetUpdatePolicy{Enabled: opt.FleetEnabled, MaxParallel: opt.MaxParallel, MaxAttempts: opt.MaxAttempts, RingPercent: opt.RingPercent}
	restored := false
	if raw, ok := sv.readKV("update.server"); ok {
		var st domain.ServerUpdateState
		store.FromJSON(raw, &st)
		if st.Current != "" {
			// A restart recorded before the process died means the swap landed.
			// Compare the feed version (Latest) that was applied against the running
			// version (opt.Current). If they match, the new version is now live.
			if st.State == "restarting" && st.Latest != "" && st.Latest == opt.Current {
				st.State = "idle"
				st.Detail = "自升级完成，已运行新版本"
				st.RestartReq = false
			}
			st.Current = opt.Current
			st.FeedURL = opt.FeedURL
			sv.state = st
			restored = true
		}
	}
	if raw, ok := sv.readKV("update.policy"); ok {
		var p domain.FleetUpdatePolicy
		store.FromJSON(raw, &p)
		if p.MaxParallel > 0 {
			sv.policy = p
		}
	}
	if raw, ok := sv.readKV("update.ring"); ok {
		fmt.Sscanf(raw, "%d", &sv.ring)
	}
	// The policy is read last so it can look at the restored state, and the legacy
	// auto-apply flag is then mirrored from it: one answer, two readers.
	sv.follow = sv.loadFollow(restored)
	sv.syncAutoApplyLocked()
	return sv
}

func (s *Service) readKV(key string) (string, bool) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM server_state WHERE key=?`, key).Scan(&v)
	if err != nil || v == "" {
		return "", false
	}
	return v, true
}

func (s *Service) writeKV(key, val string) {
	_, _ = s.db.Exec(`INSERT INTO server_state(key,value) VALUES(?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, val)
}

func (s *Service) persistState() { s.writeKV("update.server", store.ToJSON(s.state)) }

// ServerStatus returns the current self-update status.
func (s *Service) ServerStatus() domain.ServerUpdateState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// ManifestStatus reports what the update source is and whether it verified. With a
// legacy releases feed it still answers, so the console always has a source line to
// show instead of a blank one.
func (s *Service) ManifestStatus() ManifestStatus {
	if s.status != nil {
		return s.status.Status()
	}
	kind, trust := SourceGitHub, TrustNone
	if s.opt.ManifestURL != "" {
		kind, trust = SourceManifest, TrustNone
	}
	return ManifestStatus{Kind: kind, Channel: s.opt.Channel, URL: s.feedURL(), Trust: trust}
}

func (s *Service) feedURL() string {
	if s.opt.ManifestURL != "" {
		return s.opt.ManifestURL
	}
	return s.opt.FeedURL
}

// assetAnchor is the origin downloads are compared against. A manifest and its
// artifacts normally share one host, so an internal mirror needs no allowlisting.
func (s *Service) assetAnchor() string { return s.feedURL() }

// terminalRelease consults the feed's compatibility matrix. It answers false when
// the configured source carries no matrix, which is what keeps the legacy
// "terminals follow the server" behaviour untouched.
func (s *Service) terminalRelease(platform, arch, flavor, format, serverVersion string) (TerminalRelease, bool) {
	if s.plan == nil {
		return TerminalRelease{}, false
	}
	return s.plan.TerminalRelease(platform, arch, flavor, format, serverVersion)
}

// nodeTarget names the version one terminal should run: the newest agent this
// server is allowed to drive per the published matrix, falling back to the
// server's own version when there is no matrix.
func (s *Service) nodeTarget(n domain.Node) string {
	if s.plan == nil {
		return s.opt.Current
	}
	if t, ok := s.terminalRelease(terminalPlatform(n.Arch), n.Arch, n.BuildFlavor, n.UpgradeFormat, s.opt.Current); ok && t.Version != "" {
		return t.Version
	}
	return s.opt.Current
}

// bundlePin reports the manifest artifact entry for this host's server bundle,
// which is where a manifest-sourced download takes its URL, mirrors and digest.
func (s *Service) bundlePin(version string) (ManifestArtifact, bool) {
	if s.plan == nil {
		return ManifestArtifact{}, false
	}
	return s.plan.BundleArtifact(version)
}

// minUpgradeFrom is the oldest version allowed to jump to the given release. A
// publication that needs a migration states it, which is how a very old server
// stays on the manual path instead of skipping a step it cannot recover from.
func (s *Service) minUpgradeFrom(version string) string {
	if s.plan == nil {
		return ""
	}
	if from, ok := s.plan.MinUpgradeFrom(version); ok {
		return from
	}
	return ""
}

// terminalPin reports the manifest entry that publishes one terminal package, or
// nil when the configured source does not name it. It is what separates a
// distribution gap the server can close from one nobody has published.
func (s *Service) terminalPin(version, arch, flavor, format string) *TerminalRelease {
	if s.plan == nil {
		return nil
	}
	t, ok := s.terminalRelease(terminalPlatform(arch), arch, flavor, format, s.opt.Current)
	if !ok || t.Version != version {
		return nil
	}
	return &t
}

// channelAndroid reports the APK the followed channel publishes for this server
// version. Informational only: an Android upgrade stays user-confirmed and is
// served from this server's own /dl/, so a channel version that was never copied
// there is reported, not pushed.
func (s *Service) channelAndroid() (TerminalRelease, bool) {
	if s.plan == nil {
		return TerminalRelease{}, false
	}
	return s.plan.AndroidRelease(s.opt.Current)
}

// SetAutoApply is the legacy half of the policy question. Turning unattended
// self-upgrade on selects auto-follow and turning it off leaves the instance
// notify-only; both answers land on the policy record so the old switch and the
// new card can never disagree about what the instance will do.
func (s *Service) SetAutoApply(v bool) domain.ServerUpdateState {
	mode := domain.FollowNotify
	if v {
		mode = domain.FollowAuto
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.follow.Mode != mode || !s.follow.Decided || s.follow.Frozen {
		s.follow.Mode = mode
		s.follow.Decided = true
		s.follow.Source = "admin"
		s.follow.DecidedAt = time.Now().Unix()
		s.follow.Frozen = false
		// Re-asking by hand clears a stall the operator has now overruled.
		s.state.AutoFailedVersion = ""
		s.persistFollow()
	}
	s.syncAutoApplyLocked()
	s.persistState()
	return s.state
}

// syncAutoApplyLocked mirrors the policy onto the flag older readers use: it is
// true only while an unattended apply would actually be allowed to run.
func (s *Service) syncAutoApplyLocked() {
	s.state.AutoApply = s.follow.Decided && !s.follow.Frozen &&
		s.follow.Mode == domain.FollowAuto && s.opt.SelfEnabled
}

// Policy returns the fleet convergence policy.
func (s *Service) Policy() domain.FleetUpdatePolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.policy
}

// SetPolicy validates and persists the fleet convergence policy.
func (s *Service) SetPolicy(p domain.FleetUpdatePolicy) (domain.FleetUpdatePolicy, error) {
	if p.MaxParallel < 1 || p.MaxParallel > 16 {
		return p, fmt.Errorf("max_parallel 需在 1..16")
	}
	if p.MaxAttempts < 1 || p.MaxAttempts > 10 {
		return p, fmt.Errorf("max_attempts 需在 1..10")
	}
	if p.RingPercent < 5 || p.RingPercent > 100 {
		return p, fmt.Errorf("ring_percent 需在 5..100")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policy = p
	s.writeKV("update.policy", store.ToJSON(p))
	return s.policy, nil
}

// Check polls the feed and records whether a newer release exists.
func (s *Service) Check(ctx context.Context) (domain.ServerUpdateState, error) {
	s.mu.Lock()
	// A run that already claimed the upgrade slot owns the state machine: a
	// poll (from the console, from Tick, or from a second apply request) must
	// not rewrite "applying" and let another upgrade slip past the gate.
	if s.state.State == "applying" || s.state.State == "restarting" {
		cur := s.state
		s.mu.Unlock()
		return cur, nil
	}
	s.state.State = "checking"
	s.state.Detail = ""
	s.persistState()
	s.mu.Unlock()

	rel, err := s.feed.Latest(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CheckedAt = time.Now().Unix()
	if err != nil {
		s.state.State = "offline"
		s.state.LastError = err.Error()
		s.state.Detail = "无法访问更新源（离线或镜像不可达），不影响现有服务"
		s.persistState()
		return s.state, err
	}
	s.state.Latest = rel.Version()
	if !ValidVersion(rel.Version()) {
		s.state.State = "failed"
		s.state.LastError = "feed tag 非法: " + rel.Tag
		s.state.Detail = "更新源返回了非法版本号，已拒绝"
		s.persistState()
		return s.state, fmt.Errorf("feed tag 非法: %s", rel.Tag)
	}
	s.rel = rel
	s.state.Available = Compare(rel.Version(), s.opt.Current) > 0
	s.state.LastError = ""
	s.state.State = "idle"
	// The source line records which chain answered this poll, so a restart before the
	// next one still shows the operator what the instance was last trusting.
	src := s.ManifestStatus()
	s.state.Channel = src.Channel
	s.state.Source = src.Kind
	s.state.Trust = src.Trust
	// A publication can require a floor version to jump from. Refusing to walk past it
	// automatically is what keeps a very old server on the documented manual path.
	if from := s.minUpgradeFrom(rel.Version()); from != "" && Compare(s.opt.Current, from) < 0 {
		s.state.ManualFrom = from
	} else {
		s.state.ManualFrom = ""
	}
	switch {
	case s.state.ManualFrom != "":
		s.state.Detail = fmt.Sprintf("新版本 %s 需从 %s 及以上手动升级（当前 %s）", rel.Version(), s.state.ManualFrom, s.opt.Current)
		// A release behind a floor is never applied unattended, so it gets no
		// waiting room: the soak window stays closed until the manual path ran.
		s.state.PendingVersion = ""
		s.state.PendingSince = 0
	case s.state.Available:
		s.state.Detail = fmt.Sprintf("发现新版本 %s（当前 %s）", rel.Version(), s.opt.Current)
		// The waiting room opens the first time this release is seen rather than on
		// every poll, so the soak window measures how long the version has been out.
		if s.state.PendingVersion != rel.Version() {
			s.state.PendingVersion = rel.Version()
			s.state.PendingSince = s.state.CheckedAt
		}
	default:
		s.state.Detail = "已是最新版本"
		s.state.PendingVersion = ""
		s.state.PendingSince = 0
		// Nothing is held back, so there is nothing left to be stalled on.
		s.state.AutoFailedVersion = ""
	}
	s.persistState()
	return s.state, nil
}

// Tick is one polling iteration: the self-check and fleet convergence the chosen
// policy allows. It is safe to call concurrently; the mutex serialises state.
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	selfOn := s.opt.SelfEnabled
	v := s.followLocked(time.Now().Unix())
	s.mu.Unlock()
	// A pinned instance stops asking: no feed traffic, no notifications, and the
	// console keeps showing what was last seen until an operator checks by hand.
	if selfOn && v.Mode != domain.FollowPinned {
		st, err := s.Check(ctx)
		// Recomputed after the check because that is what opens or closes the soak
		// window, and a play gate is a wait rather than a failure. A release that
		// names a floor version is never jumped to unattended.
		if err == nil && st.Available && st.ManualFrom == "" && s.autoApplyNow() {
			if _, e := s.Apply(ctx); e != nil && !errors.Is(e, ErrBusy) {
				s.noteAutoFailure(st.Latest)
			}
		}
	}
	if s.fleetActiveNow() {
		s.fleetTick(ctx, false, false)
	}
}

// autoApplyNow resolves the self-update half of the policy at this instant.
func (s *Service) autoApplyNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.followLocked(time.Now().Unix()).Active
}

// fleetActiveNow resolves the terminal-convergence half.
func (s *Service) fleetActiveNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.followLocked(time.Now().Unix()).FleetActive
}

// busy reports whether the play gate or in-flight jobs block a self-upgrade.
func (s *Service) busy() (bool, string) {
	ns, err := s.nodes.List()
	if err == nil {
		for _, n := range ns {
			if n.Playing && n.PlayProtect {
				return true, fmt.Sprintf("终端 %s 正在播放", n.NodeID)
			}
		}
	}
	js, err := s.tasks.List("")
	if err == nil {
		for _, j := range js {
			if !task.IsTerminal(j.State) {
				return true, fmt.Sprintf("任务 %s 仍在执行（%s）", j.ID, j.State)
			}
		}
	}
	return false, ""
}
