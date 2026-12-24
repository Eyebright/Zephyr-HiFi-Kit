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

// Option attaches a collaborator that the integrity chain uses. It is kept out
// of New's positional arguments so every existing caller stays valid while the
// chain gains capabilities, and so an absent collaborator stays a distinguishable
// state instead of a zero value that pretends to work.
type Option func(*Service)

// WithSigner lets the service sign the distribution manifest it rewrites, so
// /dl/SHA256SUMS.asc keeps covering the bytes the cache actually serves.
func WithSigner(sg signature.Signer) Option {
	return func(s *Service) { s.signer = sg }
}

// Service owns self-update and fleet convergence state.
type Service struct {
	db    *sql.DB
	nodes *node.Service
	cmds  *commands.Service
	tasks *task.Service
	lic   *license.Service
	ver   signature.Verifier
	// signer produces the detached signature that keeps /dl/SHA256SUMS.asc
	// covering the bytes the cache actually serves. Nil when no signing key is
	// configured, which is a stated state of the chain rather than a failure.
	signer signature.Signer
	feed   Feed
	opt    Options

	// status and plan are the optional halves a signed-manifest feed implements. A
	// legacy releases feed leaves both nil and the service behaves as it did before:
	// no trust column to show, terminals pinned to the server's own version.
	status  FeedStatus
	plan    TerminalPlanner

	mu     sync.Mutex
	state  domain.ServerUpdateState
	policy domain.FleetUpdatePolicy
	ring   int
	rel    Release

	distMu sync.Mutex // serializes on-demand terminal package downloads
}

// New builds the update service and restores persisted state.
func New(s *store.Store, n *node.Service, c *commands.Service, t *task.Service, lic *license.Service, ver signature.Verifier, feed Feed, opt Options, opts ...Option) *Service {
	opt.defaults()
	sv := &Service{db: s.DB, nodes: n, cmds: c, tasks: t, lic: lic, ver: ver, feed: feed, opt: opt}
	for _, o := range opts {
		o(sv)
	}
	if st, ok := feed.(FeedStatus); ok {
		sv.status = st
	}
	if pl, ok := feed.(TerminalPlanner); ok {
		sv.plan = pl
	}
	sv.state = domain.ServerUpdateState{Current: opt.Current, State: "idle", AutoApply: opt.AutoApply, FeedURL: opt.FeedURL}
	sv.policy = domain.FleetUpdatePolicy{Enabled: opt.FleetEnabled, MaxParallel: opt.MaxParallel, MaxAttempts: opt.MaxAttempts, RingPercent: opt.RingPercent}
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

// SetAutoApply toggles unattended self-upgrade.
func (s *Service) SetAutoApply(v bool) domain.ServerUpdateState {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.AutoApply = v
	s.persistState()
	return s.state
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
	case s.state.Available:
		s.state.Detail = fmt.Sprintf("发现新版本 %s（当前 %s）", rel.Version(), s.opt.Current)
	default:
		s.state.Detail = "已是最新版本"
	}
	s.persistState()
	return s.state, nil
}

// Tick is one polling iteration: self-check (+optional auto-apply) and fleet
// convergence. It is safe to call concurrently; the mutex serialises state.
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	selfOn, auto := s.opt.SelfEnabled, s.state.AutoApply
	s.mu.Unlock()
	if selfOn {
		st, err := s.Check(ctx)
		// A release that names a floor version is never jumped to unattended.
		if err == nil && auto && st.Available && st.ManualFrom == "" {
			_, _ = s.Apply(ctx)
		}
	}
	s.mu.Lock()
	fleetOn := s.policy.Enabled
	s.mu.Unlock()
	if fleetOn {
		s.fleetTick(ctx, false, false)
	}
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
