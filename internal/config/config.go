// Package config loads server configuration from environment with sane defaults.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"hifihub/zat"
)

func defaultHTTPSAddr(listen string) string {
	host, _, err := net.SplitHostPort(listen)
	if err != nil || host == "" {
		return "0.0.0.0:8443"
	}
	return net.JoinHostPort(host, "8443")
}

// Config holds runtime settings for hifihub-server.
type Config struct {
	ListenAddr      string
	DataDir         string
	ArtifactsDir    string
	CoversDir       string
	DBPath          string
	DistDir         string
	GPGHome         string
	RegistryBaseURL string

	HeartbeatInterval time.Duration
	OfflineAfter      time.Duration
	SnapshotInterval  time.Duration

	// Default false enforces node secrets; explicit grace permits only missing headers and logs every bypass.
	NodeAuthGrace bool

	// SignatureMode: "enforce" rejects unsigned artifacts; "dev" allows them
	// (for local bring-up only). Production must use "enforce" (NFR-S2).
	SignatureMode string

	// SigningGPGHome and SigningKey let the server sign ingested artifacts that
	// arrive without a detached signature, so enforce mode needs no manual gpg
	// step. An empty SigningKey makes the server create and reuse an
	// instance-local key inside SigningGPGHome.
	SigningGPGHome string
	SigningKey     string

	// PlayGate controls the FR-3.10 idle gate. When true, jobs wait for
	// is_playing=false before any service-affecting step.
	PlayGateEnabled bool
	IdleWaitTimeout time.Duration

	// ZATAddr is the Zephyr Audio Transport listen address terminals dial into.
	ZATAddr string
	// MountDir is the parent directory for SMB/CIFS media-library mount points.
	MountDir string
	// MountCredDir holds transient 0600 CIFS credential files (root-owned).
	MountCredDir string
	// SecretsDir holds the master key that seals credentials the server must read
	// back in full (WebDAV passwords). It sits beside the database on purpose: a
	// support archive or sync copy of hifihub.db alone must not yield a login,
	// while an operator who can read the data directory can still decrypt.
	SecretsDir string
	// WebDAVDir is the per-source root under which remote sources keep their
	// scratch files: metadata reads that a container forces to be a whole file
	// (Ogg/M4A) are fetched here and deleted again. Nothing needed for playback
	// is stored — remote audio is streamed with range requests.
	WebDAVDir string
	// WebDAVConcurrency caps simultaneous HTTP requests to one remote server, so a
	// scan cannot turn into a flood that a NAS or a public gateway answers with 429.
	WebDAVConcurrency int
	// LibraryAutoScan periodically runs the update-mode scan over every mounted
	// music source, so newly copied albums appear without a manual trigger.
	// LibraryScanInterval is both the pause between passes and the minimum age of
	// a source's last successful scan. A second instance sharing a database copy
	// must switch it off, like the other side-effecting loops.
	LibraryAutoScan     bool
	LibraryScanInterval time.Duration

	// AllowedRoots restricts which server-side directories may be added as
	// local music sources. When empty, any absolute path is accepted (the
	// pre-source-model behaviour). When set, a local source's root_path must
	// fall within one of the listed directories; the check is applied after
	// symlink resolution so a link that escapes an allowed root is refused.
	AllowedRoots []string

	// LyricsOnline lets the server ask LRCLIB for a song whose file and sidecar carry
	// no lyrics. Requests are paced and cached, and a failure leaves playback alone, but
	// an instance that should not reach the internet at all switches this off.
	// LyricsBase points at a private mirror; empty means the public deployment.
	// LyricsGap is the pause between two lookups and is clamped by the client into the
	// band the service documents.
	LyricsOnline bool
	LyricsBase   string
	LyricsGap    time.Duration
	// Album covers the library does not have are filled from the open music databases:
	// MusicBrainz says which release an album is, Cover Art Archive has its picture. See
	// internal/library/coverfill.go for the level order and the confidence bar.
	// CoversOnline is the master switch for anything that leaves the machine; with it off
	// the fill still reads the user's own files and asks nothing of anyone.
	// CoversAutoFill lets a finished scan queue the albums it left without art.
	// CoversMBBase and CoversCAABase point at private mirrors (empty means the public
	// services), and CoversGap overrides the pause between requests, which each client
	// raises to the floor its service documents: MusicBrainz 1050ms, the archive 150ms.
	CoversOnline     bool
	CoversAutoFill   bool
	CoversDeezer     bool
	CoversMBBase     string
	CoversCAABase    string
	CoversGap        time.Duration
	CoversBatch      int
	CoversPassInterv time.Duration
	CoversMinScore   int

	// Console transport. The administrator context accepts HTTPS or loopback, so
	// a headless host can bootstrap its own leaf certificate. ProvidedCert and
	// ProvidedKey switch to an operator-issued pair (a LAN CA) so no certificate
	// warning appears.
	HTTPSEnabled bool
	HTTPSAddr    string
	ProvidedCert string
	ProvidedKey  string
	// RedirectHTTPS forces browser documents from the cleartext port to the TLS
	// listener. It is opt-in: untrusted self-signed certificates make the jump a
	// dead end on phones, and the plain port stays fully usable without it.
	// The value only seeds the running switch — the console moves it without a
	// restart and the stored row wins on the next boot.
	RedirectHTTPS bool
	// AdminAllowHTTP lets the management tier answer private-network requests
	// over cleartext. Credentials and session cookies then travel unencrypted, so
	// it is meant for a trusted home network and can be switched off to demand
	// HTTPS or loopback again. Same-origin and CSRF checks are unaffected. Like
	// the redirect, this is the seed of a switch the console can move while the
	// process runs.
	AdminAllowHTTP bool
	// LANAdmin treats a request whose real source is the local network as the
	// operator standing at the machine: the management tier opens without a
	// password. On by default, because a home server is managed from a sofa, not
	// from a terminal. Switch it off to require the password from every device
	// again, including the ones behind the router. The source is the address the
	// socket saw, or the address a proxy on this machine said it forwarded; a
	// forwarded header from anywhere else never changes the answer, so a client on
	// the internet cannot claim its way in. Transport, same-origin and CSRF checks
	// still apply first.
	LANAdmin bool
	// PlayPairing requires an approved pairing cookie before another device may
	// reach the playback tier. Off by default: a home LAN is expected to just
	// work, and the gate can be turned on to reclaim per-device approval. It is
	// the seed of a live switch, so the console can close or open the gate without
	// restarting the process.
	PlayPairing bool
	// ControlSocket is the on-host management channel the admin CLI connects to.
	// Filesystem permission on that socket is the trust anchor, so no token,
	// password or pairing code has to travel over the network.
	ControlSocket string

	// Version convergence: the server self-upgrades from the official release
	// feed and polls terminals to its own version. SelfEnabled toggles the feed
	// check; AutoApply applies unattended (still play-gated); FleetEnabled drives
	// terminal convergence. Interval bounds the polling cadence.
	UpdateFeedURL      string
	UpdateSelfEnabled  bool
	UpdateAutoApply    bool
	UpdateFleetEnabled bool
	UpdateInterval     time.Duration
	UpdateMaxParallel  int
	UpdateMaxAttempts  int
	UpdateRingPercent  int
	UpdateStageDir     string
	// UpdateFollowMode pre-answers the console's one-time upgrade policy question
	// (auto|notify|pinned) for deployments managed as images rather than by hand.
	// UpdateAutoApplyExplicit distinguishes an operator who set HIFIHUB_UPDATE_AUTO
	// from the built-in default, which is what decides whether the question is asked.
	// UpdateSoakHours is how long a new release waits before auto-follow applies it.
	UpdateFollowMode        string
	UpdateAutoApplyExplicit bool
	UpdateSoakHours         int

	// Signed channel feed. UpdateChannel picks stable|beta|canary from the official
	// manifest tree; UpdateManifestURL overrides the whole document address, which is
	// how an isolated LAN points at an internal mirror. With neither set the instance
	// follows the official signed manifest and keeps the legacy GitHub Releases feed
	// as its automatic fallback, so an untouched installation needs no configuration.
	// UpdateFeedURL still names the legacy feed and is honoured on its own when the
	// operator prefers it (or when it points at a *.json manifest mirror).
	UpdateChannel     string
	UpdateManifestURL string
	// ReleaseKeysFile lists additional trusted publication keys so a mirror operator
	// can rotate without a rebuilt server. ArtifactHosts adds public download hosts
	// (a regional mirror) to the updater's allowlist.
	ReleaseKeysFile string
	ArtifactHosts   string

	// EndpointPushEnabled drives the server-address push to offline terminals.
	// A second, non-production instance sharing a database copy must set it to
	// false: the push is persisted by the agent and survives that instance exit.
	EndpointPushEnabled bool

	// DiscoveryID identifies this server instance in terminal auto-discovery
	// replies. DiscoveryEnabled adds the signed discovery endpoint.
	DiscoveryID      string
	DiscoveryEnabled bool

	// MDNSEnabled publishes _zephyr-audio._tcp so a terminal can locate the ZAT
	// source without sweeping its /24. Binding UDP/5353 can fail when avahi or
	// Bonjour owns it, or when no multicast-capable interface is up; that is
	// logged as a warning and the signed /24 probe keeps working.
	MDNSEnabled bool
	// MDNSHostname is the name the advertisement publishes itself under: the SRV
	// target and the owner of every A record, so it reaches the LAN as
	// "<hostname>.local". It defaults to the machine hostname, which is also the
	// name the console certificate lists in its SAN set — the two have to agree or
	// a phone that resolved the name still gets a TLS warning. Empty means no
	// multicast host name is available at all.
	MDNSHostname string

	// DLNAEnabled turns on UPnP renderer discovery and the registry that turns an
	// approved renderer into a selectable output. The searches are outgoing only —
	// an M-SEARCH is a datagram to the multicast group, never a bound listener — so
	// this switch opens no port and makes nothing on the host reachable.
	DLNAEnabled bool
	// DLNAInterval is how often renderers are searched for. It must stay well under
	// the node staleness threshold: a renderer's only heartbeat is being answered by,
	// so a device stops looking online after a couple of missed passes.
	DLNAInterval time.Duration
	// DLNAStreamAddr is where the audio pull listener binds. A renderer is handed a URL
	// instead of a stream of bytes, so playing to one needs a port it can dial on this
	// host — the only inbound audio surface in the product. Paths in that URL are opaque
	// tokens this process minted, never files, so a wrong token has nowhere to go.
	DLNAStreamAddr string
	// DLNAStreamHost, when set, is the address a renderer is told to dial. It exists for
	// the host whose route to its speakers comes out of an interface the console cannot
	// guess — a VLAN, a bridge, an alias — where naming the wrong address plays silence.
	DLNAStreamHost string

	// AirPlayEnabled turns on AirPlay speaker discovery. It is Linux-only and the reason is
	// the sidecar: cliairplay publishes Linux binaries, so a Windows or macOS server has
	// nothing to feed a speaker with. The console reads this switch back as part of why a
	// machine shows no AirPlay controls, which is the honest answer rather than an empty list.
	AirPlayEnabled bool
	// AirPlayInterval is how often speakers are browsed for. Longer than the DLNA pass because
	// a DNS-SD browse is traffic on the LAN's shared UDP/5353, and a speaker that has been
	// asleep since the last pass is not going to appear in the next sixty seconds.
	AirPlayInterval time.Duration
	// Cliairplay names the sidecar binary, the same way HIFIHUB_FFMPEG names ffmpeg: an
	// absolute path is used as written, a bare name is looked up on PATH. Empty means search
	// beside the server executable first, then PATH, which is what a release bundle and a distro
	// package each need without being told apart.
	Cliairplay string
	// AirPlayInterface and AirPlayPublishIP pin the sidecar to one network interface, for a
	// host whose speakers are reachable only through an address the console cannot guess. Both
	// are the DLNA stream-host knob with the same purpose, on the outbound side.
	AirPlayInterface string
	AirPlayPublishIP string

	// ZATTLS is the transport policy of the ZAT source: "auto" upgrades a
	// connection that starts a TLS handshake and serves the rest in plaintext,
	// "off" never speaks TLS (the pre-TLS behaviour), "require" refuses
	// plaintext. Whatever the policy, a TLS session is authenticated exactly the
	// same way, so an old terminal is never locked out by "auto".
	ZATTLS string
}

// Load reads configuration from the environment, applying defaults.
func Load() Config {
	c := Config{
		ListenAddr:        env("HIFIHUB_LISTEN", "0.0.0.0:8080"),
		DataDir:           env("HIFIHUB_DATA_DIR", "./data"),
		GPGHome:           env("HIFIHUB_GPG_HOME", ""),
		RegistryBaseURL:   env("HIFIHUB_REGISTRY_URL", ""),
		SignatureMode:     env("HIFIHUB_SIGNATURE_MODE", "enforce"),
		SigningKey:        env("HIFIHUB_SIGNING_KEY", ""),
		HeartbeatInterval: envDuration("HIFIHUB_HEARTBEAT", 15*time.Second),
		SnapshotInterval:  envDuration("HIFIHUB_SNAPSHOT", 10*time.Minute),
		NodeAuthGrace:     !envBool("HIFIHUB_NODE_AUTH", true),
		PlayGateEnabled:   envBool("HIFIHUB_PLAY_GATE", true),
		IdleWaitTimeout:   envDuration("HIFIHUB_IDLE_TIMEOUT", 120*time.Minute),
	}
	c.ArtifactsDir = env("HIFIHUB_ARTIFACTS_DIR", c.DataDir+"/artifacts")
	// Auto-signing defaults to the verification keyring so an instance-local key
	// is generated where the server can already verify it.
	c.SigningGPGHome = env("HIFIHUB_SIGNING_GPG_HOME", c.GPGHome)
	// Album art is content-addressed on disk; keeping the bytes out of SQLite is
	// what lets a 700 KB picture be served without the single pooled connection.
	c.CoversDir = env("HIFIHUB_COVERS_DIR", c.DataDir+"/artwork")
	c.DBPath = env("HIFIHUB_DB_PATH", c.DataDir+"/hifihub.db")
	// The distribution set is served at /dl/ and is where install.sh lays down the
	// terminal packages. Like artifacts, artwork and the database it belongs to the
	// instance's own data directory: pinning it to the packaged default made a
	// relocated instance read terminal packages from a directory that is not its
	// own, so an upgrade wrote one tree while /dl/ served another.
	c.DistDir = env("HIFIHUB_DIST_DIR", c.DataDir+"/dist")
	c.ZATAddr = env("HIFIHUB_ZAT_ADDR", "0.0.0.0:7800")
	c.MountDir = env("HIFIHUB_MOUNT_DIR", "/mnt/zephyr")
	c.MountCredDir = env("HIFIHUB_MOUNT_CRED_DIR", c.DataDir+"/cifs")
	// The sealing key lives next to the database it protects, in its own 0600 file.
	c.SecretsDir = env("HIFIHUB_SECRETS_DIR", c.DataDir+"/secrets")
	c.WebDAVDir = env("HIFIHUB_WEBDAV_DIR", c.DataDir+"/webdav")
	c.WebDAVConcurrency = envInt("HIFIHUB_WEBDAV_CONCURRENCY", 4)
	c.LibraryAutoScan = envBool("HIFIHUB_AUTO_SCAN", true)
	// Unset, blank or unparseable falls back to the same two hours the scheduler
	// uses; an explicit 0 also reaches the scheduler as 0, which library.AutoScanOptions
	// normalises to that same default rather than to a busy loop.
	c.LibraryScanInterval = envDuration("HIFIHUB_AUTO_SCAN_INTERVAL", 120*time.Minute)
	if v := os.Getenv("HIFIHUB_ALLOWED_ROOTS"); v != "" {
		for _, r := range strings.Split(v, ",") {
			if r = strings.TrimSpace(r); r != "" {
				c.AllowedRoots = append(c.AllowedRoots, r)
			}
		}
	}
	// The lyrics provider is on by default: it is the difference between a terminal that
	// shows words for a bare MP3 and one that shows nothing. HIFIHUB_LRCLIB_BASE moves
	// the lookups to a private mirror, which is also how an air-gapped installation
	// keeps the feature while sending nothing out.
	c.LyricsOnline = envBool("HIFIHUB_LYRICS_ONLINE", true)
	c.LyricsBase = env("HIFIHUB_LRCLIB_BASE", "")
	c.LyricsGap = envDuration("HIFIHUB_LRCLIB_GAP", 0)
	// Cover filling is on by default for the same reason lyrics are: an album without a
	// picture is the difference between a shelf and a database. Deezer stays off — its
	// terms and its behaviour for third-party clients are unverified, so it is not a
	// default, and the level is not implemented.
	c.CoversOnline = envBool("HIFIHUB_COVERS_ONLINE", true)
	c.CoversAutoFill = envBool("HIFIHUB_COVERS_AUTO_FILL", true)
	c.CoversDeezer = envBool("HIFIHUB_COVERS_DEEZER", false)
	c.CoversMBBase = env("HIFIHUB_COVERS_MB_BASE", "")
	c.CoversCAABase = env("HIFIHUB_COVERS_CAA_BASE", "")
	c.CoversGap = envDuration("HIFIHUB_COVERS_GAP", 0)
	c.CoversBatch = envInt("HIFIHUB_COVERS_BATCH", 200)
	c.CoversPassInterv = envDuration("HIFIHUB_COVERS_PASS_INTERVAL", 15*time.Minute)
	c.CoversMinScore = envInt("HIFIHUB_COVERS_MIN_SCORE", 70)
	// The HTTPS listener mirrors the cleartext bind host, so a loopback-only
	// instance does not suddenly answer on every interface.
	c.HTTPSEnabled = envBool("HIFIHUB_HTTPS", true)
	c.HTTPSAddr = env("HIFIHUB_HTTPS_ADDR", defaultHTTPSAddr(c.ListenAddr))
	c.ProvidedCert = env("HIFIHUB_TLS_CERT", "")
	c.ProvidedKey = env("HIFIHUB_TLS_KEY", "")
	c.RedirectHTTPS = envBool("HIFIHUB_HTTPS_REDIRECT", false)
	c.AdminAllowHTTP = envBool("HIFIHUB_ADMIN_ALLOW_HTTP", true)
	c.LANAdmin = envBool("HIFIHUB_LAN_ADMIN", true)
	c.PlayPairing = envBool("HIFIHUB_PLAY_PAIRING", false)
	c.ControlSocket = env("HIFIHUB_CONTROL_SOCKET", c.DataDir+"/admin.sock")
	c.OfflineAfter = 3 * c.HeartbeatInterval
	c.UpdateFeedURL = env("HIFIHUB_UPDATE_FEED", "")
	c.UpdateChannel = env("HIFIHUB_UPDATE_CHANNEL", "stable")
	c.UpdateManifestURL = env("HIFIHUB_UPDATE_MANIFEST", "")
	c.ReleaseKeysFile = env("HIFIHUB_RELEASE_KEYS", "")
	c.ArtifactHosts = env("HIFIHUB_ARTIFACT_HOSTS", "")
	c.UpdateSelfEnabled = envBool("HIFIHUB_UPDATE_SELF", true)
	c.UpdateAutoApply = envBool("HIFIHUB_UPDATE_AUTO", true)
	c.UpdateFleetEnabled = envBool("HIFIHUB_UPDATE_FLEET", true)
	c.UpdateInterval = envDuration("HIFIHUB_UPDATE_INTERVAL", 10*time.Minute)
	c.UpdateMaxParallel = envInt("HIFIHUB_UPDATE_MAX_PARALLEL", 2)
	c.UpdateMaxAttempts = envInt("HIFIHUB_UPDATE_MAX_ATTEMPTS", 3)
	c.UpdateRingPercent = envInt("HIFIHUB_UPDATE_RING_PERCENT", 20)
	c.UpdateStageDir = env("HIFIHUB_UPDATE_STAGE_DIR", c.DataDir+"/update")
	c.UpdateFollowMode = strings.ToLower(strings.TrimSpace(env("HIFIHUB_UPDATE_MODE", "")))
	c.UpdateAutoApplyExplicit = envSet("HIFIHUB_UPDATE_AUTO")
	c.UpdateSoakHours = envInt("HIFIHUB_UPDATE_SOAK_HOURS", 24)
	c.DiscoveryEnabled = envBool("HIFIHUB_DISCOVERY", true)
	c.MDNSEnabled = envBool("HIFIHUB_MDNS", true)
	c.MDNSHostname = cleanHostName(env("HIFIHUB_MDNS_HOSTNAME", systemHostName()))
	c.DLNAEnabled = envBool("HIFIHUB_DLNA", true)
	c.DLNAInterval = envDuration("HIFIHUB_DLNA_INTERVAL", time.Minute)
	c.DLNAStreamAddr = env("HIFIHUB_DLNA_STREAM_ADDR", "0.0.0.0:7900")
	c.DLNAStreamHost = env("HIFIHUB_DLNA_STREAM_HOST", "")
	// AirPlay is on where a sidecar could exist at all: upstream publishes Linux binaries, so a
	// Windows server would be running a browse loop whose only outcome is "no cliairplay". The
	// switch is still an operator's, and the console states the platform reason rather than
	// offering a control that cannot do anything.
	c.AirPlayEnabled = envBool("HIFIHUB_AIRPLAY", runtime.GOOS == "linux")
	c.AirPlayInterval = envDuration("HIFIHUB_AIRPLAY_INTERVAL", 3*time.Minute)
	c.Cliairplay = env("HIFIHUB_CLIAIRPLAY", "")
	c.AirPlayInterface = env("HIFIHUB_AIRPLAY_IF", "")
	c.AirPlayPublishIP = env("HIFIHUB_AIRPLAY_PUBLISH_IP", "")
	c.ZATTLS = zatTLSPolicy(env("HIFIHUB_ZAT_TLS", "auto"))
	c.EndpointPushEnabled = envBool("HIFIHUB_ENDPOINT_PUSH", true)
	c.DiscoveryID = loadDiscoveryID(c.DataDir)
	return c
}

// loadDiscoveryID returns a stable per-instance id used to sign discovery
// replies. It is persisted next to the database; a runtime-random fallback
// still lets discovery work if the file cannot be written.
func loadDiscoveryID(dir string) string {
	if v := os.Getenv("HIFIHUB_DISCOVERY_ID"); v != "" {
		return v
	}
	path := filepath.Join(dir, "server-id")
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); id != "" {
			return id
		}
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "zephyr"
	}
	id := hex.EncodeToString(buf)
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
	return id
}

// systemHostName is the name the host answers to on its own, or "" when it has none.
// Both sources of that name — os.Hostname and the resolver's FQDN — have been seen
// returning a port, a trailing dot or upper case, none of which belongs in a DNS
// label or a certificate SAN.
func systemHostName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return cleanHostName(name)
}

// cleanHostName reduces a name to what a DNS label and a SAN entry can both carry.
// The label characters a multicast responder actually keeps are its own concern
// (mdns.SanitizeInstance), so this only removes the decoration the host adds.
func cleanHostName(name string) string {
	if h, _, err := net.SplitHostPort(name); err == nil {
		name = h
	}
	return strings.Trim(strings.ToLower(strings.TrimSpace(name)), ".")
}

// zatTLSPolicy normalises HIFIHUB_ZAT_TLS. A typo must not silently disable the
// encryption intent, but it must not stop the server either, so an unknown value
// falls back to auto and the effective policy is logged at startup.
func zatTLSPolicy(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "false", "0", "none", "plain", "plaintext":
		return zat.TLSOff
	case "required", "strict", "on", "true":
		return zat.TLSRequire
	default:
		return zat.TLSMode(v, zat.TLSAuto)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// envSet reports whether a variable was actually provided. The upgrade policy uses
// it to tell an operator's explicit switch apart from a built-in default: only a
// stated answer settles the question the console otherwise asks once.
func envSet(key string) bool { return strings.TrimSpace(os.Getenv(key)) != "" }

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			return d
		}
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			return n
		}
	}
	return def
}
