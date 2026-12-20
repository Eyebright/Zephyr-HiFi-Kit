// Package core wires the terminal agent together and implements ui.Backend. It
// owns the background loops (registration, heartbeat, snapshot, server jobs) and
// delegates every lifecycle action to the shared executor, so the local UI and
// server-driven jobs behave identically and the server stays the sole source.
package core

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"hifihub/agent/internal/audio"
	"hifihub/agent/internal/commands"
	"hifihub/agent/internal/config"
	"hifihub/agent/internal/executor"
	"hifihub/agent/internal/model"
	"hifihub/agent/internal/serveraddr"
	"hifihub/agent/internal/serverclient"
	"hifihub/agent/internal/state"
	"hifihub/agent/internal/sysinfo"
	"hifihub/agent/internal/systemctrl"
	"hifihub/agent/internal/ui"
	"hifihub/agent/internal/zatclient"
	"hifihub/zat"
	wire "hifihub/zat/enrollment"
)

// Core is the assembled terminal agent.
type Core struct {
	cfg       config.Config
	st        *state.Store
	sys       *sysinfo.Collector
	ctl       *systemctrl.Controller
	run       systemctrl.Runner
	ex        *executor.Executor
	cmdExec   *commands.Executor
	client    *serverclient.Client
	zat       *zatclient.Client
	arch      string
	machineID string

	policyMu       sync.RWMutex
	policy         serverclient.Policy
	endpointMu     sync.Mutex
	registrationMu sync.Mutex  // token registration and enrollment are mutually exclusive
	enrollmentMu   sync.Mutex  // only one listener lifecycle per core
	acceptedClaim  *wire.Claim // retries are allowed only for this process's accepted claim

	compatMu     sync.Mutex
	compatAt     time.Time
	compatKey    string
	compatCached sysinfo.CompatibilityReport

	// Local sleep timers (T15): device_key -> deadline, keyed like the server's
	// playback_sleep_timer rows so one output never stacks two deadlines.
	sleepMu     sync.Mutex
	sleepStop   map[string]int64
	sleepTimers map[string]*time.Timer
	sleepStopFn func() error

	// restartFn performs the fallback service restart after an unreachable moved
	// address. nil uses systemctl; tests swap it to observe the fallback.
	restartFn func() error
}

// New builds the agent core from configuration.
func New(cfg config.Config) (*Core, error) {
	mid, _ := os.ReadFile("/etc/machine-id")
	return newCore(cfg, strings.TrimSpace(string(mid)))
}

// newCore accepts host identity explicitly so tests do not read real machine state.
func newCore(cfg config.Config, machineID string) (*Core, error) {
	arch := cfg.Arch
	if arch == "" {
		arch = sysinfo.NormalizeArch(runtime.GOARCH)
	}
	st, err := state.Load(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return nil, err
	}
	run := systemctrl.ExecRunner{Timeout: 300 * time.Second}
	ctl := systemctrl.New(run, cfg.AllowPower)
	client := serverclient.New(cfg.ServerURL, func() string { return st.Snapshot().Secret })
	pkg := executor.DpkgPackages{Run: run}
	ex := executor.New(client, ctl, pkg, st, arch, cfg.DataDir)
	c := &Core{
		cfg: cfg, st: st, sys: sysinfo.New(cfg.DataDir), ctl: ctl, run: run,
		ex: ex, client: client, arch: arch, machineID: machineID,
		sleepStop: make(map[string]int64, 2), sleepTimers: make(map[string]*time.Timer, 2),
	}
	// The sleep deadline stops playback through the same ZAT teardown the stop
	// button uses; tests swap it for a recorder.
	c.sleepStopFn = c.PlaybackStop
	// Command executor uses a longer runner timeout for upgrades; os-check
	// wraps its own 120s context. Playback gates read live DAC + cached policy.
	cmdRun := systemctrl.ExecRunner{Timeout: 900 * time.Second}
	c.cmdExec = commands.New(cmdRun, cfg.ServerURL, c.isPlaying, c.playProtectCached)
	// agent-upgrade converges this terminal to the server's version: download the
	// pinned deb from our own server, verify sha256, install detached, restart via
	// the deb postinst. Idempotent by version so a post-restart re-poll won't loop.
	c.cmdExec.SetUpgrade(arch, cfg.AgentVersion, cfg.DataDir, client.DownloadDist)
	// ZAT sink: dials the server source, renders PCM, drives the play gate. The
	// credential getter reads live state so registration is picked up on reconnect.
	c.zat = zatclient.New(cfg.ZATAddr, cfg.AgentVersion,
		func() (string, string) {
			s := c.st.Snapshot()
			if !s.Registered {
				return "", ""
			}
			return s.NodeID, s.Secret
		},
		func() []zat.ALSADevice {
			devs := c.Devices()
			out := make([]zat.ALSADevice, 0, len(devs))
			for _, d := range devs {
				out = append(out, zat.ALSADevice{HW: d.HW, Name: d.Name})
			}
			return out
		})
	// The terminal's power verbs travel as a capability, probed when the source
	// asks rather than at startup, so an operator toggling allow_power or a policy
	// change lands on the next HELLO. A machine that will do nothing reports
	// nothing, and the server shows no buttons for it.
	c.zat = c.zat.WithPower(c.PowerActions, c.Power)
	// Transport policy and the pinned key come from the environment or from the
	// endpoint state, whichever Load resolved. The callback persists a
	// trust-on-first-use pin so the next boot verifies the same key instead of
	// trusting whatever handshake arrives.
	c.zat = c.zat.WithTLS(cfg.ZATTLS, cfg.ZATSPKI, c.pinSaver(cfg.ZATAddr))
	// A moved address is adopted live; only when the sink cannot reach the new
	// server after repeated dials does the agent fall back to a restart.
	c.zat.SetStuckHandler(c.restartAgent)
	return c, nil
}

// State exposes the local state store (used by main for the node id).
func (c *Core) State() *state.Store { return c.st }

// Secret returns the persisted per-node secret (never logged).
func (c *Core) Secret() string { return c.st.Snapshot().Secret }

// SetServerEndpoint applies the address pushed by the management server, together
// with the transport it advertises for that address. A moved address is adopted
// live: the HTTP client, command executor and ZAT sink are pointed at the new
// endpoint and the current ZAT session is dropped so the sink redials, which keeps
// the agent up instead of restarting it (a restart would cut the audio being played
// for the transition and race the console's own poll). A transport-only change for
// the address already in use was always live. If the new address turns out to be
// unreachable — the sink fails to dial it repeatedly — the agent falls back to a full
// restart so config on disk, the registration loop and any component without a live
// path all pick the new address up cleanly. The endpoint is reported as changed so
// the caller knows a switch was attempted.
func (c *Core) SetServerEndpoint(serverURL, zatAddr, tlsMode, spki string) (bool, error) {
	serverURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
	u, err := url.Parse(serverURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return false, fmt.Errorf("无效的服务端地址 %q", serverURL)
	}
	if zatAddr == "" {
		zatAddr = net.JoinHostPort(u.Hostname(), "7800")
	} else if _, _, err := net.SplitHostPort(zatAddr); err != nil {
		return false, fmt.Errorf("无效的 ZAT 地址 %q", zatAddr)
	}
	c.endpointMu.Lock()
	changed := serverURL != c.cfg.ServerURL || zatAddr != c.cfg.ZATAddr
	prev, _ := serveraddr.Load(c.cfg.DataDir)
	next := prev.WithTransport(serverURL, zatAddr, tlsMode, spki)
	transportChanged := next.ZATTLS != c.cfg.ZATTLS || next.ZATSPKI != c.cfg.ZATSPKI
	if changed || transportChanged {
		if err := serveraddr.Save(c.cfg.DataDir, next); err != nil {
			c.endpointMu.Unlock()
			return false, err
		}
		c.cfg.ServerURL, c.cfg.ZATAddr = serverURL, zatAddr
		c.cfg.ZATTLS, c.cfg.ZATSPKI = next.ZATTLS, next.ZATSPKI
	}
	c.endpointMu.Unlock()
	if !changed && transportChanged {
		log.Printf("zat transport updated to %s for %s; applies on the next reconnect", next.ZATTLS, zatAddr)
		c.zat.SetTLS(next.ZATTLS, next.ZATSPKI)
	}
	if changed {
		log.Printf("server endpoint updated to %s; hot-switching", serverURL)
		c.hotSwitchEndpoint(next)
	}
	return changed, nil
}

// hotSwitchEndpoint repoints every address-aware component at a moved server and drops
// the live ZAT session so the sink redials. It is the non-enrollment counterpart of
// adoptEnrollmentEndpoint: enrollment runs before any session exists, so it only needs
// to set the endpoint; here a session is already on the wire and must be torn down for
// the new address to take effect. The three setters (client, cmdExec, zat) are all
// mutex-guarded, so switching under no lock is safe. If the new address proves
// unreachable the sink's stuck handler restarts the agent as a last resort.
func (c *Core) hotSwitchEndpoint(next serveraddr.State) {
	c.zat.SetEndpoint(next.ZATAddr, next.ZATTLS, next.ZATSPKI, c.pinSaver(next.ZATAddr))
	c.client.SetBaseURL(next.ServerURL)
	c.cmdExec.SetServerURL(next.ServerURL)
	c.zat.Reconnect()
}

// restartAgent stops and starts the agent service so a moved address every component
// reads from disk is picked up wholesale. It is injected in tests so the hot-switch and
// fallback paths can be told apart without touching systemd.
func (c *Core) restartAgent() {
	if c.restartFn != nil {
		if err := c.restartFn(); err != nil {
			log.Printf("restart after endpoint update: %v", err)
		}
		return
	}
	// The real path gives the console's HTTP response a moment to flush before the
	// service is torn down, so the caller that pushed the address sees a 200.
	go func() {
		time.Sleep(300 * time.Millisecond)
		if err := exec.Command("systemctl", "restart", "hifihub-agent.service").Run(); err != nil {
			log.Printf("restart after endpoint update: %v", err)
		}
	}()
}

// ApplyTransport adopts a transport the server advertised for the endpoint already in
// use. It is the discovery-path counterpart of SetServerEndpoint: persist first, then
// let the ZAT client pick the values up on its next dial, so a terminal that is
// rendering audio is not interrupted to re-read a config file.
func (c *Core) ApplyTransport(tlsMode, spki string) {
	c.endpointMu.Lock()
	prev, ok := serveraddr.Load(c.cfg.DataDir)
	if !ok || prev.ZATAddr == "" {
		c.endpointMu.Unlock()
		return
	}
	next := prev.WithTransport(prev.ServerURL, prev.ZATAddr, tlsMode, spki)
	changed := next.ZATTLS != c.cfg.ZATTLS || next.ZATSPKI != c.cfg.ZATSPKI
	if changed {
		if err := serveraddr.Save(c.cfg.DataDir, next); err != nil {
			log.Printf("discover: persist transport: %v", err)
			changed = false
		}
		c.cfg.ZATTLS, c.cfg.ZATSPKI = next.ZATTLS, next.ZATSPKI
	}
	c.endpointMu.Unlock()
	if changed {
		c.zat.SetTLS(next.ZATTLS, next.ZATSPKI)
	}
}

func (c *Core) setPolicy(p serverclient.Policy) {
	c.policyMu.Lock()
	c.policy = p
	c.policyMu.Unlock()
}

func (c *Core) cachedPolicy() serverclient.Policy {
	c.policyMu.RLock()
	defer c.policyMu.RUnlock()
	return c.policy
}

func (c *Core) playProtectCached() bool { return c.cachedPolicy().PlayProtect }

// isPlaying reports whether the terminal is rendering audio: either another
// process holds the DAC, or the agent's own ZAT sink is playing. Both feed the
// FR-3.10 play gate so upgrades/power actions are blocked during ZAT playback.
func (c *Core) isPlaying() bool { return len(c.DAC()) > 0 || c.zat.Playing() }

// RunZAT maintains the outbound ZAT sink connection until ctx is cancelled.
func (c *Core) RunZAT(ctx context.Context) { c.zat.Run(ctx) }

// GateState reports the cheap local gate inputs for the UI (no network calls).
func (c *Core) GateState() ui.GateState {
	return ui.GateState{
		AllowLocal:  c.cfg.AllowLocal,
		Secret:      c.Secret(),
		Playing:     c.isPlaying(),
		PlayProtect: c.playProtectCached(),
	}
}

// --- ui.Backend implementation ---

// Identity reports terminal identity and link health.
func (c *Core) Identity(ctx context.Context) ui.Identity {
	s := c.st.Snapshot()
	alias := s.Alias
	if alias == "" {
		alias = c.cfg.Alias
	}
	p := c.cachedPolicy()
	arb := p.DacArbitration
	if arb == "" {
		arb = "auto"
	}
	return ui.Identity{
		NodeID: s.NodeID, Alias: alias, IP: localIP(), Arch: c.arch, Registered: s.Registered,
		ServerURL: c.ServerURL(), ServerReachable: c.reachable(ctx),
		SystemAvailable: c.ctl.Available(), AllowPower: c.cfg.AllowPower,
		AllowLocal: c.cfg.AllowLocal, AgentVersion: c.cfg.AgentVersion, BuildFlavor: c.cfg.BuildFlavor,
		Playing: c.isPlaying(), PlayProtect: p.PlayProtect, DacArbitration: arb,
	}
}

// reachable reports whether the configured server answers, with a deadline of
// its own. The caller's context is the local HTTP request, which has none: an
// untimed probe of a stale or firewalled endpoint would hang every handler that
// reads identity, including the server's own address-repair challenge.
func (c *Core) reachable(ctx context.Context) bool {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return c.client.Health(pctx) == nil
}

// localIP reports the primary outbound IPv4 address. The UDP dial sends no
// packets; it only selects the route. Falls back to the first non-loopback
// interface address when no default route exists.
func localIP() string {
	if conn, err := net.Dial("udp4", "8.8.8.8:53"); err == nil {
		defer conn.Close()
		if a, ok := conn.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsUnspecified() {
			return a.IP.String()
		}
	}
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
				return ipn.IP.String()
			}
		}
	}
	return ""
}

// Services builds the service cards from local inventory, systemd state and a
// live process scan. Primary services always render; extra audio-protocol
// services render only when detected locally and not managed by the server.
func (c *Core) Services(ctx context.Context) []ui.ServiceStatus {
	apps := c.st.Snapshot().Apps
	procs := audio.ServiceProcesses(audio.RealProc{})
	var out []ui.ServiceStatus
	for _, def := range model.PrimaryServices() {
		out = append(out, c.serviceStatus(def, apps, procs))
	}
	for _, def := range model.AutoServices() {
		ss := c.serviceStatus(def, apps, procs)
		// Server-managed helpers stay hidden behind their primary's card; a
		// server-installed standalone renderer still gets its own card.
		if ss.Installed && (ss.Source != "server" || def.HelperFor == "") {
			out = append(out, ss)
		}
	}
	return out
}

// serviceStatus resolves one service card: server inventory first, then the
// systemd unit, then live processes (which also prove existence for services
// started outside systemd, e.g. moode's own shairport-sync).
func (c *Core) serviceStatus(def model.ServiceDef, apps map[string]model.InstalledApp, procs map[string][]audio.ServiceProc) ui.ServiceStatus {
	ss := ui.ServiceStatus{
		AppID: def.AppID, Name: def.Name, Protocol: def.Protocol, Category: def.Category,
		Description: def.Description, Primary: def.Primary, OccupiesDAC: def.OccupiesDAC,
		Helpers: model.HelpersFor(def.AppID), ConfigFields: def.ConfigFields,
	}
	if a, ok := apps[def.AppID]; ok {
		ss.Installed = true
		ss.Version = a.Version
		ss.Enabled = a.Enabled
		ss.Config = a.Config
		ss.Source = "server"
	}
	if us, err := c.ctl.Status(def.Units[0]); err == nil {
		ss.Running = us.Running()
		ss.ActiveState = us.ActiveState
		ss.SubState = us.SubState
		if us.Enabled {
			ss.Enabled = true
		}
		// A unit file present on the system proves the service is installed
		// even when the agent never installed it (pre-existing terminal image).
		if us.LoadState == "loaded" {
			ss.Unit = def.Units[0]
			if !ss.Installed {
				ss.Installed = true
				ss.Source = "system"
			}
		}
	}
	if hs := procs[def.AppID]; len(hs) > 0 {
		ss.Running = true
		ss.Process = hs[0].Comm
		for _, h := range hs {
			ss.PIDs = append(ss.PIDs, h.PID)
		}
		if !ss.Installed {
			ss.Installed = true
			ss.Source = "system"
		}
	}
	return ss
}

// Metrics returns a performance snapshot.
func (c *Core) Metrics() sysinfo.Metrics { return c.sys.Sample() }

// DAC returns current PCM playback holders.
func (c *Core) DAC() []audio.Holder { return audio.DetectHolders(audio.RealProc{}) }

// DeviceStatus enumerates ALSA playback devices without hiding probe failures.
func (c *Core) DeviceStatus() audio.DeviceReport {
	return audio.ProbeDevices(systemctrl.ExecRunner{Timeout: 5 * time.Second})
}

func (c *Core) Devices() []audio.ALSADevice { return c.DeviceStatus().Devices }

func (c *Core) Compatibility(devices audio.DeviceReport) sysinfo.CompatibilityReport {
	distro := c.sys.DistroInfo()
	flavor := c.cfg.BuildFlavor
	if flavor == "" {
		flavor = "management"
	}
	dacBusy := len(c.DAC()) > 0
	key := fmt.Sprintf("%s|%s|%s|%t|%d|%s|%t", distro.ID, distro.VersionID, flavor, devices.Available, len(devices.Devices), devices.Error, dacBusy)
	c.compatMu.Lock()
	if time.Since(c.compatAt) < 5*time.Second && key == c.compatKey {
		cached := c.compatCached
		c.compatMu.Unlock()
		return cached
	}
	c.compatMu.Unlock()

	libOK, libDetail := c.alsaLibraryStatus()
	report := sysinfo.EvaluateCompatibility(sysinfo.CompatibilityInput{
		Distro: distro, Arch: c.arch, Flavor: flavor,
		APT: commandAvailable("apt-get"), Dpkg: commandAvailable("dpkg"), Systemd: c.ctl.Available(),
		ALSAUtils: commandAvailable("aplay"), ALSALibrary: libOK, ALSALibraryDetail: libDetail,
		SoundAvailable: devices.Available, DeviceCount: len(devices.Devices), DeviceError: devices.Error,
		DACBusy: dacBusy,
	})
	c.compatMu.Lock()
	c.compatAt, c.compatKey, c.compatCached = time.Now(), key, report
	c.compatMu.Unlock()
	return report
}

func (c *Core) RefreshCompatibility(devices audio.DeviceReport) sysinfo.CompatibilityReport {
	c.compatMu.Lock()
	c.compatAt = time.Time{}
	c.compatMu.Unlock()
	return c.Compatibility(devices)
}

func commandAvailable(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (c *Core) alsaLibraryStatus() (bool, string) {
	run := systemctrl.ExecRunner{Timeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if path, err := exec.LookPath("ldconfig"); err == nil {
		out, runErr := run.Run(ctx, path, "-p")
		if runErr == nil && strings.Contains(out, "libasound.so.2") {
			return true, ""
		}
	}
	out, err := run.Run(ctx, "dpkg-query", "-W", "-f=${db:Status-Abbrev}", "libasound2", "libasound2t64")
	if err == nil && strings.Contains(out, "ii") {
		return true, ""
	}
	if err != nil {
		return false, strings.TrimSpace(out)
	}
	return false, "未检测到 libasound2 或 libasound2t64"
}

// Catalog lists installable apps and versions from the server.
func (c *Core) Catalog(ctx context.Context) ([]ui.CatalogEntry, error) {
	apps, err := c.client.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	installable := map[string]bool{}
	for _, d := range model.PrimaryServices() {
		installable[d.AppID] = true
	}
	for _, d := range model.AutoServices() {
		if d.HelperFor == "" {
			installable[d.AppID] = true
		}
	}
	var out []ui.CatalogEntry
	for _, a := range apps {
		if !installable[a.AppID] {
			continue
		}
		vs, err := c.client.ListVersions(ctx, a.AppID)
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		var versions []string
		for _, v := range vs {
			if v.Arch != c.arch || v.Banned || seen[v.Version] {
				continue
			}
			seen[v.Version] = true
			versions = append(versions, v.Version)
		}
		out = append(out, ui.CatalogEntry{AppID: a.AppID, Name: a.Name, Versions: versions})
	}
	if out == nil {
		out = []ui.CatalogEntry{}
	}
	return out, nil
}

// Install installs an app from the server, applying DAC arbitration first when
// the app occupies the DAC.
func (c *Core) Install(ctx context.Context, appID, version string, cfg map[string]string) error {
	if err := c.arbitrateDAC(appID); err != nil {
		return err
	}
	return c.ex.Install(ctx, appID, version, cfg)
}

// appForProcess maps a DAC-holder process name to its primary app id.
func appForProcess(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "shairport"):
		return "shairport-sync"
	case strings.Contains(n, "roon"):
		return "roonbridge"
	case strings.Contains(n, "networkaudiod"):
		return "networkaudiod"
	case strings.Contains(n, "upmpdcli"), strings.Contains(n, "mpd"):
		return "upmpdcli"
	default:
		return ""
	}
}

// arbitrateDAC enforces the cached dac_arbitration policy (fallback "auto")
// before installing an app that occupies the DAC. The decision is logged.
func (c *Core) arbitrateDAC(appID string) error {
	def, ok := model.Registry[appID]
	if !ok || !def.OccupiesDAC {
		return nil
	}
	policy := c.cachedPolicy().DacArbitration
	if policy == "" {
		policy = "auto"
	}
	holders := c.DAC()
	playing := len(holders) > 0
	holderApp := ""
	if playing {
		holderApp = appForProcess(holders[0].Process)
	}
	switch policy {
	case "manual":
		if playing && holderApp != "" && holderApp != appID {
			hd := model.Registry[holderApp]
			for _, u := range hd.Units {
				_ = c.ctl.Stop(u)
				_ = c.ctl.Disable(u)
			}
			_ = c.st.SetEnabled(holderApp, false)
			log.Printf("DAC arbitration manual: stopped+disabled holder %s before installing %s", holderApp, appID)
		} else {
			log.Printf("DAC arbitration manual: no conflicting holder, installing %s", appID)
		}
	case "exclusive":
		for id, a := range c.st.Snapshot().Apps {
			if id == appID {
				continue
			}
			d := model.Registry[id]
			if d.OccupiesDAC && a.Enabled {
				log.Printf("DAC arbitration exclusive: refuse %s, %s already installed+enabled", appID, id)
				return fmt.Errorf("独占模式：%s 已安装并启用并占用 DAC，无法安装 %s。请先卸载或停用 %s。", d.Name, def.Name, d.Name)
			}
		}
		log.Printf("DAC arbitration exclusive: no other DAC app enabled, installing %s", appID)
	default: // auto
		if playing {
			name := def.Name
			holderName := holderApp
			if holderName != "" {
				holderName = model.Registry[holderApp].Name
			} else {
				holderName = holders[0].Process
			}
			log.Printf("DAC arbitration auto: refuse %s while %s is playing", appID, holderApp)
			return fmt.Errorf("DAC 正被 %s 占用播放，自动模式下无法安装 %s。请先停止播放再安装。", holderName, name)
		}
		log.Printf("DAC arbitration auto: DAC idle, installing %s", appID)
	}
	return nil
}

// Uninstall removes an app.
func (c *Core) Uninstall(ctx context.Context, appID string) error { return c.ex.Uninstall(ctx, appID) }

// Enable enables an app.
func (c *Core) Enable(appID string) error { return c.ex.Enable(appID) }

// Disable disables an app.
func (c *Core) Disable(appID string) error { return c.ex.Disable(appID) }

// Configure re-renders config and restarts an app.
func (c *Core) Configure(appID string, cfg map[string]string) error {
	return c.ex.Configure(appID, cfg)
}

// Power reboots, shuts down or suspends the terminal. The verbs are the ones the
// protocol names; anything else, and anything the operator disabled with
// allow_power, is refused by the system controller.
func (c *Core) Power(action string) error { return c.ctl.Power(action) }

// PowerActions lists what this machine will actually do, for the HELLO caps the
// server reads to decide whether to offer a power control at all.
func (c *Core) PowerActions() []string { return c.ctl.PowerActions() }

// --- background loops ---

// Register consumes the one-time token on first boot.
func (c *Core) Register(ctx context.Context) error {
	c.registrationMu.Lock()
	defer c.registrationMu.Unlock()
	s := c.st.Snapshot()
	if s.Registered || c.cfg.Token == "" {
		return nil
	}
	m := c.sys.Sample()
	alias := c.cfg.Alias
	if alias == "" {
		alias = m.Hostname
	}
	n, err := c.client.Register(ctx, c.cfg.Token, alias, c.arch, m.Distro, m.Kernel, c.machineID)
	if err != nil {
		return err
	}
	secret := n.Secret
	if secret == "" {
		secret = s.Secret // retain legacy servers' registration behaviour
	}
	return c.st.SetRegistration(n.NodeID, n.Alias, c.arch, secret)
}

func (c *Core) protoForProcess(name string) string {
	switch {
	case strings.Contains(name, "shairport"):
		return "airplay"
	case strings.Contains(name, "roon"):
		return "raat"
	case strings.Contains(name, "networkaudiod"):
		return "naa"
	case strings.Contains(name, "upmpdcli"):
		return "upnp"
	case strings.Contains(name, "mpd"):
		// MPD holds the DAC both for UPnP/DLNA casting (via upmpdcli) and for
		// local playback; only the former is a network renderer protocol.
		if len(audio.ServiceProcesses(audio.RealProc{})["upmpdcli"]) > 0 {
			return "upnp"
		}
		return "mpd"
	default:
		return ""
	}
}

// Heartbeat reports liveness, playback and resource usage.
func (c *Core) Heartbeat(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	m := c.sys.Sample()
	holders := c.DAC()
	playing := len(holders) > 0
	active, pid, holderProcess := "", 0, ""
	if playing {
		active = c.protoForProcess(holders[0].Process)
		pid = holders[0].PID
		holderProcess = holders[0].Process
	}
	// The agent's own ZAT sink counts as playback and owns the active protocol.
	if c.zat.Playing() {
		playing = true
		active = "zat"
	}
	p, err := c.client.Heartbeat(ctx, s.NodeID, serverclient.Heartbeat{
		AgentVersion: c.cfg.AgentVersion, BuildFlavor: c.cfg.BuildFlavor, Playing: playing, ActiveProto: active,
		DacHolderPID: pid, DacHolderProcess: holderProcess,
		CPU: m.CPUPercent, MemMB: m.MemUsedMB, TempC: m.TempC,
		AgentCPU: m.ProcCPUPercent, AgentMemMB: m.ProcMemMB,
	})
	if err != nil {
		return err
	}
	c.setPolicy(p)
	return nil
}

// Snapshot reports the full installed-app inventory.
func (c *Core) Snapshot(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	m := c.sys.Sample()
	var apps []serverclient.InstalledApp
	for _, a := range s.Apps {
		apps = append(apps, serverclient.InstalledApp{
			AppID: a.AppID, Version: a.Version, Package: a.Package, Unit: a.Unit,
			Enabled: a.Enabled, ConfigHash: a.ConfigHash, Source: a.Source,
		})
	}
	return c.client.SendSnapshot(ctx, s.NodeID, serverclient.Snapshot{
		Alias: s.Alias, Arch: c.arch, Distro: m.Distro, Kernel: m.Kernel, Apps: apps,
	})
}

func terminalJob(state string) bool {
	switch state {
	case "done", "failed_rolledback", "failed_unrecovered", "suspended":
		return true
	}
	return false
}

// RunJobs polls and executes server-driven provision/upgrade jobs.
func (c *Core) RunJobs(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	jobs, err := c.client.ListJobs(ctx, s.NodeID)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if terminalJob(j.State) {
			continue
		}
		j, err = c.client.AdvanceJob(ctx, j.ID)
		if err != nil {
			continue
		}
		if j.State == "downloading" {
			c.executeJob(ctx, j)
		}
	}
	return nil
}

func (c *Core) executeJob(ctx context.Context, j serverclient.Job) {
	bom, err := c.client.LatestBom(ctx, j.BomID)
	if err != nil {
		c.client.ReportPhase(ctx, j.ID, "installing", "failed", err.Error())
		return
	}
	for _, ba := range bom.Apps {
		if err := c.Install(ctx, ba.AppID, ba.Version, bom.Variables); err != nil {
			c.client.ReportPhase(ctx, j.ID, "installing", "failed", err.Error())
			return
		}
	}
	for _, ph := range []string{"downloading", "verifying", "installing", "rendering_config", "enabling_units", "validating"} {
		c.client.ReportPhase(ctx, j.ID, ph, "ok", "")
	}
}

// RunCommands polls and executes pending server commands sequentially, posting
// each result with its full log. One failing command never kills the loop:
// Execute recovers panics into err results and posting errors are logged only.
func (c *Core) RunCommands(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	cmds, err := c.client.ListCommands(ctx, s.NodeID)
	if err != nil {
		return err
	}
	for _, cmd := range cmds {
		if cmd.Status != "" && cmd.Status != "pending" {
			continue
		}
		result := c.cmdExec.Execute(ctx, cmd)
		if err := c.client.CommandResult(ctx, cmd.ID, result); err != nil {
			log.Printf("command %s result post: %v", cmd.ID, err)
		}
	}
	return nil
}

// OSCheck runs an os-check command locally (shared executor) and returns its
// result for the local console.
func (c *Core) OSCheck(ctx context.Context) serverclient.CommandResult {
	return c.cmdExec.Execute(ctx, serverclient.Command{Type: "os-check"})
}

// OSUpgrade runs an os-upgrade command locally with the given package list
// (empty means all upgradable). The FR-3.10 play gate applies in the executor.
func (c *Core) OSUpgrade(ctx context.Context, packages []string) serverclient.CommandResult {
	return c.cmdExec.Execute(ctx, serverclient.Command{
		Type:   "os-upgrade",
		Params: serverclient.CommandParams{Packages: packages},
	})
}

// Netdiag runs the network diagnostic command locally and returns its result.
func (c *Core) Netdiag(ctx context.Context) serverclient.CommandResult {
	return c.cmdExec.Execute(ctx, serverclient.Command{Type: "netdiag"})
}

// --- ZAT playback (local console) ---

// Playback returns the live ZAT now-playing state plus the local device override.
func (c *Core) Playback() ui.PlaybackState {
	s := c.zat.Snapshot()
	return ui.PlaybackState{
		Connected: s.Connected, State: s.State, Playing: s.Playing, SessionID: s.SessionID,
		TrackID: s.TrackID, Title: s.Title, Artist: s.Artist, Album: s.Album,
		DurationMS: s.DurationMS, Codec: s.Codec, Rate: s.Rate, OutputRate: s.OutputRate, Channels: s.Channels,
		PTS: s.PTS, BufferMS: s.BufferMS, Volume: s.Volume, ALSADevice: s.ALSADevice,
		Device: c.zat.PreferredDevice(),
	}
}

// PlaybackPause toggles local pause/resume and returns the new paused state.
func (c *Core) PlaybackPause() (bool, error) { return c.zat.TogglePause() }

// PlaybackPlay resumes a paused session or restarts the current server queue entry.
func (c *Core) PlaybackPlay(ctx context.Context) error {
	s := c.zat.Snapshot()
	if s.Playing || s.State == string(zat.StatePlaying) {
		return nil
	}
	if s.State == string(zat.StatePaused) {
		_, err := c.zat.TogglePause()
		return err
	}
	st := c.st.Snapshot()
	if !st.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	deviceKey := c.playbackDeviceKey(ctx)
	q, err := c.client.QueueDevice(ctx, st.NodeID, deviceKey)
	if err != nil {
		return err
	}
	if len(q.Tracks) == 0 {
		return fmt.Errorf("server playlist is empty")
	}
	if q.Position < 0 || q.Position >= len(q.Tracks) {
		return fmt.Errorf("server playlist position is out of range")
	}
	return c.client.QueueJumpDevice(ctx, st.NodeID, deviceKey, q.Position)
}

// PlaybackStop drains ALSA and tears down the ZAT session.
func (c *Core) PlaybackStop() error { return c.zat.Stop() }

// PlaybackSeek skips forward to a sample position.
func (c *Core) PlaybackSeek(pts uint64) error { return c.zat.Seek(pts) }

// PlaybackVolume sets soft volume 0..100.
func (c *Core) PlaybackVolume(v int) error { return c.zat.SetVolume(v) }

// PlaybackDevice sets a local preferred ALSA device (overrides the server suggestion).
func (c *Core) PlaybackDevice(dev string) error { c.zat.SetDevice(dev); return nil }

// PlaybackQueue returns the server-side playlist (the queue lives on the server).
func (c *Core) PlaybackQueue(ctx context.Context) (serverclient.QueueState, error) {
	s := c.st.Snapshot()
	if !s.Registered {
		return serverclient.QueueState{}, fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.Queue(ctx, s.NodeID)
}

// PlaybackHistory returns the node's recent finished plays from the server
// history endpoint, the same serverclient channel the queue read uses (P2-4).
func (c *Core) PlaybackHistory(ctx context.Context, limit int) ([]serverclient.HistoryEntry, error) {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil, fmt.Errorf("terminal is not registered; no server playback history")
	}
	return c.client.NodeHistory(ctx, s.NodeID, limit)
}

// PlaybackNext plays the next queue entry via the server.
func (c *Core) PlaybackNext(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.QueueNextDevice(ctx, s.NodeID, c.playbackDeviceKey(ctx))
}

// PlaybackPrev plays the previous queue entry via the server.
func (c *Core) PlaybackPrev(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.QueuePrevDevice(ctx, s.NodeID, c.playbackDeviceKey(ctx))
}

// PlaybackJump starts the selected queue entry, the same verb the Android
// console already offers (T15: the Linux local console gets it too).
func (c *Core) PlaybackJump(ctx context.Context, index int) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	if index < 0 {
		return fmt.Errorf("queue index is out of range")
	}
	return c.client.QueueJumpDevice(ctx, s.NodeID, c.playbackDeviceKey(ctx), index)
}

func (c *Core) playbackDeviceKey(ctx context.Context) string {
	st := c.st.Snapshot()
	if !st.Registered {
		return ""
	}
	s := c.zat.Snapshot()
	device := s.ALSADevice
	if device == "" {
		device = s.PrefDevice
	}
	if device == "" {
		device = c.zat.PreferredDevice()
	}
	if device != "" {
		return st.NodeID + "::" + device
	}
	status, err := c.client.PlayStatus(ctx, st.NodeID)
	if err != nil {
		return ""
	}
	return resolvePlaybackDeviceKey(st.NodeID, "", status)
}

func resolvePlaybackDeviceKey(nodeID, localDevice string, status serverclient.PlayStatus) string {
	if nodeID == "" {
		return ""
	}
	if localDevice != "" {
		return nodeID + "::" + localDevice
	}
	available := make(map[string]bool)
	for _, d := range status.PlayDevices {
		if d.DeviceKey != "" && d.Present && d.Online {
			available[d.DeviceKey] = true
		}
	}
	for _, key := range []string{status.DeviceKey, status.ConfiguredDevice} {
		if key != "" {
			if available[key] {
				return key
			}
			if candidate := nodeID + "::" + key; available[candidate] {
				return candidate
			}
		}
	}
	for _, device := range []string{status.ALSADevice, status.PrefDevice} {
		if candidate := nodeID + "::" + device; device != "" && available[candidate] {
			return candidate
		}
	}
	if len(available) == 1 {
		for key := range available {
			return key
		}
	}
	if status.ConfiguredDevice != "" {
		return nodeID + "::" + status.ConfiguredDevice
	}
	return ""
}
