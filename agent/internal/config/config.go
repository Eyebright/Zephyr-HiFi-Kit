// Package config loads terminal agent settings from environment variables and
// an optional key=value file. Defaults keep the agent usable on a fresh Pi with
// only a server URL and a one-time registration token supplied.
package config

import (
	"bufio"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"hifihub/agent/internal/serveraddr"
	"hifihub/zat"
)

// Config holds all runtime settings for the terminal agent.
type Config struct {
	ServerURL     string        // e.g. http://192.168.1.10:8080
	ZATAddr       string        // server ZAT source TCP addr (default: ServerURL host:7800)
	ZATTLS        string        // ZAT transport policy: off|auto|require (HIFIHUB_AGENT_ZAT_TLS)
	ZATSPKI       string        // leaf SubjectPublicKeyInfo pin the source must present (HIFIHUB_AGENT_ZAT_SPKI)
	Token         string        // one-time registration token (first boot only)
	NodeID        string        // persisted after successful registration
	Alias         string        // human-friendly terminal name
	LocalBind     string        // interface the local console binds (default 0.0.0.0)
	ListenAddr    string        // local UI bind host:port (derived from LocalBind unless set)
	DataDir       string        // local state + downloaded artifacts
	Arch          string        // amd64|arm64|armhf (auto-detected when empty)
	Heartbeat     time.Duration // heartbeat interval
	Snapshot      time.Duration // full snapshot interval
	JobPoll       time.Duration // server job poll interval
	CommandPoll   time.Duration // server command poll interval
	AllowPower    bool          // expose shutdown/reboot in the local UI
	AllowLocal    bool          // allow local install/uninstall from the UI
	// LocalReadonlyAuth (HIFIHUB_AGENT_LOCAL_READONLY_AUTH, default false) additionally
	// requires the node secret on the local console's open read GETs for non-loopback
	// callers; loopback reads stay passwordless for on-device screen browsing.
	LocalReadonlyAuth bool
	Discovery     bool          // auto-discover the server when it becomes unreachable
	DiscoveryPort int           // port the mDNS/sweep fallback probes when the server URL carries none (HIFIHUB_AGENT_DISCOVERY_PORT)
	MDNS          bool          // prefer an mDNS browse over the /24 sweep (HIFIHUB_AGENT_MDNS)
	RemoteControl bool          // map Linux input-device media keys to playback controls
	RemoteDevice  string        // optional /dev/input/event* override
	AgentVersion  string
	BuildFlavor   string // management|audio; audio builds report ALSA playback capability
}

// BuildVersion is injected by release builds (-ldflags -X ...config.BuildVersion=x.y.z);
// a stale value makes fleet upgrades reinstall the same deb on every restart.
var BuildVersion = "1.21.22"

// BuildFlavor is injected for audio builds (-ldflags -X ...config.BuildFlavor=audio)
// so the server can pick the matching terminal package during upgrades.
var BuildFlavor = "management"

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		ServerURL:     "http://127.0.0.1:8080",
		LocalBind:     "0.0.0.0",
		DataDir:       "/var/lib/hifihub",
		Heartbeat:     15 * time.Second,
		Snapshot:      10 * time.Minute,
		JobPoll:       10 * time.Second,
		CommandPoll:   10 * time.Second,
		AllowPower:    true,
		AllowLocal:    true,
		Discovery:     true,
		DiscoveryPort: 8080,
		MDNS:          true,
		RemoteControl: true,
		AgentVersion:  BuildVersion,
		BuildFlavor:   BuildFlavor,
	}
}

// Load builds a Config from defaults, then an optional file, then environment
// variables (highest precedence). The file path comes from HIFIHUB_AGENT_CONFIG
// or defaults to /etc/hifihub/agent.env.
func Load() Config {
	c := Default()
	path := os.Getenv("HIFIHUB_AGENT_CONFIG")
	if path == "" {
		path = "/etc/hifihub/agent.env"
	}
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if ok {
				// Accept both bare keys (SERVER_URL) and systemd-style prefixed
				// keys (HIFIHUB_AGENT_SERVER_URL) so the shipped agent.env works
				// whether read directly or loaded via EnvironmentFile.
				k = strings.TrimPrefix(strings.TrimSpace(k), "HIFIHUB_AGENT_")
				apply(&c, k, strings.TrimSpace(v))
			}
		}
		f.Close()
	}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.HasPrefix(k, "HIFIHUB_AGENT_") {
			apply(&c, strings.TrimPrefix(k, "HIFIHUB_AGENT_"), v)
		}
	}
	// A previously discovered server address wins over the shipped default so
	// a DHCP change heals across restarts.
	// A server-pushed or discovered address always wins; Discovery only
	// controls whether the agent scans when it cannot reach that address.
	if st, ok := serveraddr.Load(c.DataDir); ok {
		c.ServerURL = strings.TrimRight(st.ServerURL, "/")
		if st.ZATAddr != "" {
			c.ZATAddr = st.ZATAddr
		}
		// The transport policy and the pin describe the endpoint they were saved
		// with, so they are restored here too. An explicit environment value still
		// wins. A saved "off" is honoured: an operator who switched the terminal off
		// must not get opportunistic TLS back on the next restart.
		if c.ZATTLS == "" {
			c.ZATTLS = normalizeTLS(st.ZATTLS)
		}
		if c.ZATSPKI == "" {
			c.ZATSPKI = strings.TrimSpace(st.ZATSPKI)
		}
	}
	// Opportunistic by default: a terminal that has never been configured tries TLS
	// and falls back to plaintext when the source refuses, so enabling encryption on
	// the server needs no fleet-wide env change. A file written before TLS existed
	// carries no policy and therefore gets this same default.
	if c.ZATTLS == "" {
		c.ZATTLS = zat.TLSAuto
	}
	// Derive the console bind address from LOCAL_BIND unless LISTEN_ADDR was
	// set explicitly. The console port is fixed at 8080.
	if c.ListenAddr == "" {
		c.ListenAddr = net.JoinHostPort(c.LocalBind, "8080")
	}
	// Derive the ZAT source address from the server URL host unless set explicitly.
	if c.ZATAddr == "" {
		host := c.ServerURL
		if u, err := url.Parse(c.ServerURL); err == nil && u.Host != "" {
			host = u.Hostname()
		}
		if host != "" {
			c.ZATAddr = net.JoinHostPort(host, "7800")
		}
	}
	return c
}

func apply(c *Config, key, val string) {
	switch strings.ToUpper(key) {
	case "SERVER_URL":
		c.ServerURL = strings.TrimRight(val, "/")
	case "ZAT_ADDR":
		c.ZATAddr = val
	case "ZAT_TLS":
		// off keeps the pre-TLS plaintext path, auto upgrades only when the source
		// takes a handshake, require refuses to play over an unencrypted socket.
		c.ZATTLS = normalizeTLS(val)
	case "ZAT_SPKI":
		c.ZATSPKI = normalizePin(val)
	case "TOKEN":
		c.Token = val
	case "NODE_ID":
		c.NodeID = val
	case "ALIAS":
		c.Alias = val
	case "LOCAL_BIND":
		if val != "" {
			c.LocalBind = val
		}
	case "LISTEN_ADDR":
		c.ListenAddr = val
	case "DATA_DIR":
		c.DataDir = val
	case "ARCH":
		c.Arch = val
	case "HEARTBEAT_SECONDS":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			c.Heartbeat = time.Duration(n) * time.Second
		}
	case "SNAPSHOT_SECONDS":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			c.Snapshot = time.Duration(n) * time.Second
		}
	case "JOB_POLL_SECONDS":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			c.JobPoll = time.Duration(n) * time.Second
		}
	case "COMMAND_POLL_SECONDS":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			c.CommandPoll = time.Duration(n) * time.Second
		}
	case "ALLOW_POWER":
		c.AllowPower = parseBool(val)
	case "ALLOW_LOCAL":
		c.AllowLocal = parseBool(val)
	case "LOCAL_READONLY_AUTH":
		// T19: opt-in read auth for the local console; off keeps every GET open.
		c.LocalReadonlyAuth = parseBool(val)
	case "SERVER_DISCOVERY":
		c.Discovery = parseBool(val)
	case "DISCOVERY_PORT":
		// Overrides the 8080 the sweep/browse fallback assumes when the configured
		// server URL carries no port. The URL's own port still wins, so this only
		// retunes the conservative default, never the server-consistency logic.
		if n, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && n > 0 && n <= 65535 {
			c.DiscoveryPort = n
		}
	case "MDNS":
		// HIFIHUB_AGENT_MDNS=false skips the browse and goes straight to the /24
		// sweep, for hosts where UDP/5353 is unavailable or unwanted.
		c.MDNS = parseBool(val)
	case "REMOTE_CONTROL":
		c.RemoteControl = parseBool(val)
	case "REMOTE_DEVICE":
		c.RemoteDevice = strings.TrimSpace(val)
	}
}

func normalizeTLS(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "":
		return ""
	case "false", "0", "none", "plain", "plaintext":
		return zat.TLSOff
	case "required", "strict", "on", "true":
		return zat.TLSRequire
	default:
		// An unreadable value means off rather than silently negotiating: the
		// operator who meant "require" sees the connection refused by a hardened
		// source, not a session that quietly stayed plaintext.
		return zat.TLSMode(s, zat.TLSOff)
	}
}

// normalizePin keeps the agent tolerant of a pin pasted with or without its
// algorithm prefix, since that is how the console and the journal print it.
func normalizePin(v string) string { return zat.CanonicalPin(v) }

func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
