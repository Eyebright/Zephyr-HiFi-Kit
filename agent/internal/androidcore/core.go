// Package androidcore wires the Android terminal: a pure ZAT playback sink that
// registers with the management server, reports liveness, receives ZAT audio and
// renders it through AAudio (player package, cgo && android). It reuses the same
// pure-Go zatclient/config/state/serverclient/sysinfo as the Linux agent, but
// trims the Linux-only app-installation, systemd, dpkg and DAC-arbitration surface
// that does not exist on Android (no root, no systemd, no ALSA device nodes).
package androidcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"hifihub/agent/internal/config"
	"hifihub/agent/internal/serveraddr"
	"hifihub/agent/internal/serverclient"
	"hifihub/agent/internal/state"
	"hifihub/agent/internal/sysinfo"
	"hifihub/agent/internal/zatclient"
	"hifihub/zat"
)

// Version is the Android terminal agent version (kept in step with the release).
var Version = "1.15"

// Config is the JSON configuration handed over by the Kotlin shell at startup.
type Config struct {
	ServerURL  string `json:"server_url"`
	ZATAddr    string `json:"zat_addr"`
	Token      string `json:"token"`
	Alias      string `json:"alias"`
	DataDir    string `json:"data_dir"`
	AndroidID  string `json:"android_id"`
	OSVersion  string `json:"os_version"`
	ListenAddr string `json:"listen_addr"`
	// ZATTLS and ZATSPKI are the transport the server advertises for its ZAT source,
	// passed through from whatever pairing payload the shell received. Both are
	// optional: the LAN scan that finds the server is unauthenticated and so carries
	// no transport, and an app upgraded from a stored config written before TLS
	// existed has neither field. The endpoint state saved on the device, then the
	// opportunistic default, fill in what the shell cannot.
	ZATTLS  string `json:"zat_tls"`
	ZATSPKI string `json:"zat_spki"`
}

// Core is the assembled Android terminal.
type Core struct {
	cfg         config.Config
	st          *state.Store
	sys         *sysinfo.Collector
	client      *serverclient.Client
	zat         *zatclient.Client
	arch        string
	machineID   string
	osVersion   string
	consoleAddr string

	policyMu sync.RWMutex
	policy   serverclient.Policy

	lyricsMu    sync.Mutex
	lyricsCache map[string]serverclient.Lyrics
}

// New builds the Android core from the shell-supplied configuration.
func New(in Config) (*Core, error) {
	if in.DataDir == "" {
		in.DataDir = "."
	}
	if err := os.MkdirAll(in.DataDir, 0o755); err != nil {
		return nil, err
	}
	cfg := config.Config{
		ServerURL:    in.ServerURL,
		ZATAddr:      in.ZATAddr,
		Token:        in.Token,
		Alias:        in.Alias,
		DataDir:      in.DataDir,
		Arch:         "android",
		AgentVersion: Version,
		AllowLocal:   true,
		AllowPower:   false,
		Heartbeat:    15 * time.Second,
		Snapshot:     10 * time.Minute,
	}
	if cfg.ZATAddr == "" {
		host := cfg.ServerURL
		if u, err := url.Parse(cfg.ServerURL); err == nil && u.Host != "" {
			host = u.Hostname()
		}
		if host != "" {
			cfg.ZATAddr = net.JoinHostPort(host, "7800")
		}
	}
	st, err := state.Load(filepath.Join(in.DataDir, "state.json"))
	if err != nil {
		return nil, err
	}
	// Adopt an endpoint this device already saved when the shell config carries none.
	// A fresh install starts with no server_url and pairs through a claim, and a
	// relaunch after auto-pairing comes back through the same token-less path; without
	// this, both would build the client on an empty address and never reach the server
	// again. The claim persists the endpoint via serveraddr.Commit, so the saved state
	// is authoritative for these two fields whenever the shell supplies nothing.
	saved, hadSaved := serveraddr.Load(in.DataDir)
	if cfg.ServerURL == "" && saved.ServerURL != "" {
		cfg.ServerURL = saved.ServerURL
	}
	if cfg.ZATAddr == "" && saved.ZATAddr != "" {
		cfg.ZATAddr = saved.ZATAddr
	}
	mid := in.AndroidID
	if mid == "" {
		mid = persistentMachineID(in.DataDir)
	}
	consoleAddr := in.ListenAddr
	if consoleAddr == "" {
		consoleAddr = "127.0.0.1:8090"
	}
	c := &Core{
		cfg: cfg, st: st, sys: sysinfo.New(in.DataDir),
		client: serverclient.New(cfg.ServerURL, func() string { return st.Snapshot().Secret }), arch: "android",
		machineID: mid, osVersion: in.OSVersion, consoleAddr: consoleAddr,
	}
	// Transport resolution, weakest source first: the shell config, then the endpoint
	// state this device already saved, then opportunistic TLS. WithTransport is what the
	// Linux agent uses for a server advertisement, so a key the address already earned
	// is not overwritten by a different one under the same address, and a saved "off"
	// survives a restart instead of reverting to the default.
	resolved := saved.WithTransport(cfg.ServerURL, cfg.ZATAddr, in.ZATTLS, in.ZATSPKI)
	resolved.ZATTLS = zat.TLSMode(resolved.ZATTLS, zat.TLSAuto)
	c.cfg.ZATTLS, c.cfg.ZATSPKI = resolved.ZATTLS, resolved.ZATSPKI
	// SavePin only annotates the endpoint already on file, so the resolved pair has to
	// be written before the first handshake or the trust-on-first-use pin is discarded
	// and every boot starts unpinned.
	if !hadSaved || saved != resolved {
		if err := serveraddr.Save(in.DataDir, resolved); err != nil {
			log.Printf("androidcore: persist endpoint: %v", err)
		}
	}
	// A registration left over from a pairing that never reached its first
	// heartbeat (older builds wiped the endpoint on restart) must not keep the
	// device silent: with no server address there is nothing to reconnect to,
	// so drop the stale identity and advertise for a fresh claim instead.
	if c.st.Snapshot().Registered && resolved.ServerURL == "" {
		if err := c.st.ClearRegistration(); err != nil {
			log.Printf("androidcore: clear stale registration: %v", err)
		} else {
			log.Printf("androidcore: stale registration without endpoint cleared; re-advertising")
		}
	}
	c.zat = zatclient.New(cfg.ZATAddr, Version,
		func() (string, string) { s := c.st.Snapshot(); return s.NodeID, s.Secret },
		func() []zat.ALSADevice { return androidAudio.list() }).
		WithTLS(c.cfg.ZATTLS, c.cfg.ZATSPKI, func(pin string) {
			if err := serveraddr.SavePin(cfg.DataDir, cfg.ZATAddr, pin); err != nil {
				log.Printf("zat client: persist pinned key: %v", err)
			}
		})
	installUSB(c.zat)
	// Bridge the shell's proven-audible output choice into the session's device
	// override. Only a pin this hook set is ever cleared, so the USB provider's
	// preference (installed above) survives an audio report with no flag.
	onPreferredAudio = func(hw string) {
		if hw == "" {
			if appliedPreferred != "" {
				appliedPreferred = ""
				c.zat.SetDevice("")
			}
			return
		}
		if hw == appliedPreferred {
			return
		}
		appliedPreferred = hw
		c.zat.SetDevice(hw)
	}
	return c, nil
}

// Transport is the ZAT link view for the shell: the policy in force, the key the
// terminal verifies the source against, and whether the session up right now is
// actually encrypted.
type Transport struct {
	Policy    string `json:"policy"`
	SPKI      string `json:"spki"`
	Encrypted bool   `json:"encrypted"`
	ZATAddr   string `json:"zat_addr"`
}

// Transport reports the effective audio transport. An "auto" policy over a plaintext
// session is the designed fallback, not an error: the source refused the handshake or
// does not speak TLS at all, and playback continues.
func (c *Core) Transport() Transport {
	policy, pin, encrypted := c.zat.Transport()
	return Transport{Policy: policy, SPKI: pin, Encrypted: encrypted, ZATAddr: c.cfg.ZATAddr}
}

// persistentMachineID returns a stable per-install id, generating and persisting
// one on first run. Android has no /etc/machine-id.
func persistentMachineID(dataDir string) string {
	path := filepath.Join(dataDir, "machine-id")
	if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
		return string(b)
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "android-unknown"
	}
	id := hex.EncodeToString(buf)
	_ = os.WriteFile(path, []byte(id), 0o600)
	return id
}

// State exposes the local state store.
func (c *Core) State() *state.Store { return c.st }

// Secret returns the persisted per-node secret (never logged).
func (c *Core) Secret() string { return c.st.Snapshot().Secret }

// ConsoleAddr is the loopback address of the local web console.
func (c *Core) ConsoleAddr() string { return c.consoleAddr }

// Playing reports whether ZAT audio is actively rendering.
func (c *Core) Playing() bool { return c.zat.Playing() }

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

// numericCode reports whether s is a 6-8 digit Android registration code.
func numericCode(s string) bool {
	if len(s) < 6 || len(s) > 8 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Register consumes the one-time token on first launch.
func (c *Core) Register(ctx context.Context) error {
	s := c.st.Snapshot()
	if s.Registered || c.cfg.Token == "" {
		return nil
	}
	if !numericCode(c.cfg.Token) {
		return fmt.Errorf("registration code must be 6-8 digits")
	}
	m := c.sys.Sample()
	alias := c.cfg.Alias
	if alias == "" {
		alias = m.Hostname
	}
	if alias == "" {
		alias = "android-terminal"
	}
	n, err := c.client.Register(ctx, c.cfg.Token, alias, c.arch, "android", c.osVersion, c.machineID)
	if err != nil {
		return err
	}
	if err := c.st.SetNode(n.NodeID, n.Alias, c.arch); err != nil {
		return err
	}
	if n.Secret != "" {
		if err := c.st.SetSecret(n.Secret); err != nil {
			return err
		}
	}
	return nil
}

// Heartbeat reports liveness, playback and resource usage.
func (c *Core) Heartbeat(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	m := c.sys.Sample()
	playing := c.zat.Playing()
	active := ""
	if playing {
		active = "zat"
	}
	p, err := c.client.Heartbeat(ctx, s.NodeID, serverclient.Heartbeat{
		AgentVersion: Version, Playing: playing, ActiveProto: active,
		CPU: m.CPUPercent, MemMB: m.MemUsedMB, TempC: m.TempC,
		AgentCPU: m.ProcCPUPercent, AgentMemMB: m.ProcMemMB,
	})
	if err != nil {
		return err
	}
	c.setPolicy(p)
	return nil
}

// Snapshot reports identity. Android installs no server apps, so the inventory
// is empty; the server still tracks the node as an online ZAT terminal.
func (c *Core) Snapshot(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil
	}
	m := c.sys.Sample()
	return c.client.SendSnapshot(ctx, s.NodeID, serverclient.Snapshot{
		Alias: s.Alias, Arch: c.arch, Distro: "android", Kernel: m.Kernel,
	})
}

// RunZAT maintains the outbound ZAT sink connection until ctx is cancelled.
func (c *Core) RunZAT(ctx context.Context) { c.zat.Run(ctx) }

// Run launches the background loops (registration, heartbeat, snapshot) and the
// ZAT sink. It returns when ctx is cancelled.
func (c *Core) Run(ctx context.Context) {
	go c.RunEnrollment(ctx)
	if err := c.Register(ctx); err != nil {
		log.Printf("androidcore: registration pending: %v", err)
	} else if c.st.Snapshot().Registered {
		_ = c.Snapshot(ctx)
	}
	go c.loop(ctx, c.cfg.Heartbeat, func() {
		if err := c.Register(ctx); err != nil {
			return
		}
		if err := c.Heartbeat(ctx); err != nil {
			log.Printf("androidcore: heartbeat: %v", err)
		}
	})
	go c.loop(ctx, c.cfg.Snapshot, func() {
		if err := c.Snapshot(ctx); err != nil {
			log.Printf("androidcore: snapshot: %v", err)
		}
	})
	c.RunZAT(ctx)
}

func (c *Core) loop(ctx context.Context, every time.Duration, fn func()) {
	if every <= 0 {
		every = 15 * time.Second
	}
	fn()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

// --- playback controls (local console + JNI) ---

// Playback returns the live ZAT now-playing snapshot.
func (c *Core) Playback() zatclient.Snapshot { return c.zat.Snapshot() }

// Pause toggles local pause/resume, returning the new paused state.
func (c *Core) Pause() (bool, error) { return c.zat.TogglePause() }

// Stop drains AAudio and tears down the ZAT session.
func (c *Core) Stop() error { return c.zat.Stop() }

// Seek skips forward to a sample position.
func (c *Core) Seek(pts uint64) error { return c.zat.Seek(pts) }

// Volume sets soft volume 0..100.
func (c *Core) Volume(v int) error { return c.zat.SetVolume(v) }

// PlaybackQueue returns the server-side playlist.
func (c *Core) PlaybackQueue(ctx context.Context) (serverclient.QueueState, error) {
	s := c.st.Snapshot()
	if !s.Registered {
		return serverclient.QueueState{}, fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.Queue(ctx, s.NodeID)
}

// PlaybackHistory returns the node's recent finished plays from the server
// history endpoint, through the same serverclient channel as the queue read.
func (c *Core) PlaybackHistory(ctx context.Context, limit int) ([]serverclient.HistoryEntry, error) {
	s := c.st.Snapshot()
	if !s.Registered {
		return nil, fmt.Errorf("terminal is not registered; no server playback history")
	}
	return c.client.NodeHistory(ctx, s.NodeID, limit)
}

// PlaybackLyrics returns the lyrics for the current ZAT track. Results are
// cached per track in-process so repeated console polls (and page reloads) do
// not refetch; the server additionally caches extraction across sessions.
func (c *Core) PlaybackLyrics(ctx context.Context) (serverclient.Lyrics, error) {
	p := c.Playback()
	if p.TrackID == "" {
		return serverclient.Lyrics{Source: "none", Lines: []serverclient.LyricsLine{}}, nil
	}
	c.lyricsMu.Lock()
	if l, ok := c.lyricsCache[p.TrackID]; ok {
		c.lyricsMu.Unlock()
		return l, nil
	}
	c.lyricsMu.Unlock()
	l, err := c.client.TrackLyrics(ctx, p.TrackID)
	if err != nil {
		return serverclient.Lyrics{}, err
	}
	c.lyricsMu.Lock()
	if c.lyricsCache == nil || len(c.lyricsCache) > 512 {
		c.lyricsCache = make(map[string]serverclient.Lyrics)
	}
	c.lyricsCache[p.TrackID] = l
	c.lyricsMu.Unlock()
	return l, nil
}

// PlaybackNext advances the server queue and starts the next track.
func (c *Core) PlaybackNext(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.QueueNext(ctx, s.NodeID)
}

// PlaybackPrev goes back one queue entry, restarting the current track at the head.
func (c *Core) PlaybackPrev(ctx context.Context) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.QueuePrev(ctx, s.NodeID)
}

// PlaybackJump starts the selected server queue entry.
func (c *Core) PlaybackJump(ctx context.Context, index int) error {
	s := c.st.Snapshot()
	if !s.Registered {
		return fmt.Errorf("terminal is not registered; no server playlist")
	}
	return c.client.QueueJump(ctx, s.NodeID, index)
}

// Device sets a local preferred output (Android uses the AAudio default).
func (c *Core) Device(dev string) { c.zat.SetDevice(dev) }

// PreferredDevice returns the local output override.
func (c *Core) PreferredDevice() string { return c.zat.PreferredDevice() }

// Metrics returns a performance snapshot with the Android distro label.
func (c *Core) Metrics() sysinfo.Metrics {
	m := c.sys.Sample()
	m.Distro = "android"
	m.Arch = c.arch
	return m
}

// Identity is the focused node identity for the Android console.
type Identity struct {
	NodeID          string `json:"node_id"`
	Alias           string `json:"alias"`
	Arch            string `json:"arch"`
	Registered      bool   `json:"registered"`
	ServerURL       string `json:"server_url"`
	ServerReachable bool   `json:"server_reachable"`
	AgentVersion    string `json:"agent_version"`
	OSVersion       string `json:"os_version"`
	Playing         bool   `json:"playing"`
	PlayProtect     bool   `json:"play_protect"`
}

// Identity reports terminal identity and link health.
func (c *Core) Identity(ctx context.Context) Identity {
	s := c.st.Snapshot()
	alias := s.Alias
	if alias == "" {
		alias = c.cfg.Alias
	}
	return Identity{
		NodeID: s.NodeID, Alias: alias, Arch: c.arch, Registered: s.Registered,
		ServerURL: c.cfg.ServerURL, ServerReachable: c.client.Health(ctx) == nil,
		AgentVersion: Version, OSVersion: c.osVersion, Playing: c.Playing(),
		PlayProtect: c.cachedPolicy().PlayProtect,
	}
}
