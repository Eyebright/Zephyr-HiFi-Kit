package api

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hifihub/server/internal/config"
	"hifihub/server/internal/library"
	"hifihub/server/internal/secure"
)

const (
	settingsCookie     = "zephyr_settings_session"
	settingsIterations = 600000
	settingsSessionTTL = 12 * time.Hour

	// Creating the first administrator is open to any address that reaches the
	// management tier - a server on another machine has nobody sitting in front of
	// it - so a sliding attempt budget is what stops that one open door from being
	// squatted by a stream of creations.
	settingsSetupWindow     = 15 * time.Minute
	settingsSetupPerAddress = 10
	settingsSetupTotal      = 30
	settingsSetupAddressCap = 64
)

type settingsPassword struct {
	Version    int    `json:"version"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Hash       []byte `json:"hash"`
}

// validSettingsPassword is the one rule every password entry point applies: long
// enough to survive an offline crack, short enough that a UTF-8 secret cannot
// balloon past the 4 KB credential cap.
func validSettingsPassword(p string) bool {
	return utf8.ValidString(p) && len(p) <= 1024 && utf8.RuneCountInString(p) >= 12
}

func deriveSettingsPassword(password string) (settingsPassword, error) {
	p := settingsPassword{Version: 1, Iterations: settingsIterations, Salt: make([]byte, 32)}
	if _, err := rand.Read(p.Salt); err != nil {
		return settingsPassword{}, err
	}
	hash, err := pbkdf2.Key(sha256.New, password, p.Salt, p.Iterations, 32)
	if err != nil {
		return settingsPassword{}, err
	}
	p.Hash = hash
	return p, nil
}

// One local administrator, not an agent identity or an RBAC role. Tokens are
// never persisted; only their SHA-256 digests live in this process.
type settingsAdmin struct {
	mu          sync.Mutex
	dataDir     string
	configured  bool
	unavailable bool
	password    settingsPassword
	sessions    map[[32]byte]time.Time
	failures    int
	nextAttempt time.Time

	// setupAttempts is the first-run creation budget: source address to the
	// timestamps of its recent attempts. Entries expire on their own, so the map
	// never needs cleaning once the bootstrap window closes.
	setupAttempts map[string][]time.Time
	now           func() time.Time

	profileInitialized bool
	profile            *library.SettingsProfile // in-memory fallback only when lib is nil
	defaultLanguage    string                   // independent in-memory fallback only when lib is nil

	// console is the leaf the HTTPS listener is actually serving. It is set once at
	// boot so the CLI and the settings page can show the fingerprint a user compares
	// against the browser warning; the private key is never part of it.
	console *secure.Certificate

	// access carries the two gates the console can move while the process runs, so
	// they are live values rather than a copy of the boot environment. HIFIHUB_
	// ADMIN_ALLOW_HTTP and HIFIHUB_PLAY_PAIRING seed them; a stored row overrides
	// after a restart. See settings_access.go.
	access accessLive
	// lanAdmin mirrors HIFIHUB_LAN_ADMIN: a request that really came from the local
	// network acts as the operator without a password. It is a privilege decision,
	// not a transport one, so it is kept apart from the transport gates and it reads
	// the resolved source (settingsClientIP), never the peer alone.
	lanAdmin bool
}

func newSettingsAdmin(cfg config.Config) *settingsAdmin {
	s := &settingsAdmin{dataDir: cfg.DataDir, sessions: make(map[[32]byte]time.Time),
		setupAttempts: make(map[string][]time.Time), now: time.Now, lanAdmin: cfg.LANAdmin}
	s.access.seed(cfg)
	if strings.TrimSpace(cfg.DataDir) == "" {
		return s
	}
	path := filepath.Join(cfg.DataDir, "settings-admin.json")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	// Existing but unreadable/corrupt credentials must never re-enable setup.
	s.configured = true
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		s.unavailable = true
		return s
	}
	f, err := os.Open(path)
	if err != nil {
		s.unavailable = true
		return s
	}
	defer f.Close()
	err = decodeSettingsJSON(io.LimitReader(f, 4097), &s.password)
	p := s.password
	if err != nil || info.Size() > 4096 || p.Version != 1 || p.Iterations != settingsIterations || len(p.Salt) != 32 || len(p.Hash) != 32 {
		s.unavailable = true
	}
	return s
}

func decodeSettingsJSON(r io.Reader, out any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return errors.New("invalid JSON document")
	}
	return nil
}

func settingsAuthority(host, scheme string) (string, bool) {
	u, err := url.Parse(scheme + "://" + host)
	if err != nil || u.Host != host || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
		return "", false
	}
	name := strings.ToLower(u.Hostname())
	if strings.ContainsAny(name, " /\\%\t\r\n") {
		return "", false
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(name, port), true
}

func settingsLocalRequest(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(remote)
	if ip == nil || !ip.IsLoopback() {
		return false
	}
	authority, ok := settingsAuthority(r.Host, "http")
	if !ok {
		return false
	}
	host, _, _ := net.SplitHostPort(authority)
	if host == "localhost" {
		return true
	}
	ip = net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// settingsPrivateRequest reports whether the peer address belongs to a network
// that cannot be reached from the public internet. It is the boundary
// HIFIHUB_ADMIN_ALLOW_HTTP widens the management tier to, so a machine out on the
// general internet never gains management reach by spoofing nothing but a route.
func settingsPrivateRequest(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(remote)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// settingsClientIP resolves where a request really came from, which is what the
// privilege tiers are judged on. The peer address is the answer unless the peer is
// itself inside the local network: a machine behind you on the LAN is where a reverse
// proxy terminates TLS and hands the connection over, so its account of the original
// client (X-Forwarded-For) is worth reading. From any other socket the header is text
// the client typed, so it is dropped and the peer stands.
//
// The asymmetry is deliberate and fails closed. A client outside cannot add a local
// claim it did not have, and a proxy cannot be talked into one from the internet. A
// proxy inside can only move a request out of the grant, by naming - or failing to name
// readably - the client behind it. That is the double-NAT and guest-VLAN case, and the
// reason to ask a proxy at all: an address nobody resolved is treated as a stranger,
// because the alternative is trusting whatever the chain did not say.
func settingsClientIP(r *http.Request) (net.IP, bool) {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return nil, false
	}
	peer := net.ParseIP(remote)
	if peer == nil {
		return nil, false
	}
	if !settingsLANIP(peer) {
		return peer, true
	}
	client, forwarded, ok := settingsForwardedClient(r)
	if forwarded && !ok {
		return nil, false
	}
	if forwarded {
		return client, true
	}
	return peer, true
}

// settingsForwardedClient reads the chain a proxy wrote. forwarded says a header exists
// at all, ok says its first entry - the client the first proxy accepted - is an address.
// A repeated header is not a chain but two accounts of one, and "unknown" is a proxy
// admitting it did not know: either way the answer is unreadable, not absent.
func settingsForwardedClient(r *http.Request) (ip net.IP, forwarded, ok bool) {
	values, present := r.Header["X-Forwarded-For"]
	if !present {
		return nil, false, false
	}
	if len(values) != 1 {
		return nil, true, false
	}
	left, _, _ := strings.Cut(values[0], ",")
	left = strings.Trim(strings.TrimSpace(left), "[]")
	if h, _, err := net.SplitHostPort(left); err == nil {
		left = h
	}
	if left == "" || strings.EqualFold(left, "unknown") {
		return nil, true, false
	}
	ip = net.ParseIP(left)
	return ip, true, ip != nil
}

// settingsLANIP reports whether an address is the machine's own or belongs to a network
// that cannot be reached from outside it. Link-local and carrier-grade-NAT ranges are
// not on it: the first is what a host falls back to when it has no route, the second is
// someone else's network that happens to look internal.
func settingsLANIP(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// settingsLANRequest reports whether the source of a request is the local network:
// the machine's own address or a range that cannot be reached from outside it. It
// answers who is asking rather than how it arrived, so a request pushed through a
// proxy on the server is judged by the client behind that proxy. When a loopback
// peer addresses the server by a non-local, non-private name, the request is
// treated as remote: the client is simulating a distinct host (e.g. e2e tests
// using custom host resolution).
func settingsLANRequest(r *http.Request) bool {
	ip, ok := settingsClientIP(r)
	if !ok || !settingsLANIP(ip) {
		return false
	}
	// A loopback peer that addresses the server by a public name is not a LAN
	// client: it is simulating a remote host. Check the Host header to exclude this,
	// but only for loopback peers. Private-network peers are trusted regardless of
	// the Host header they use, since they are genuinely on the local network.
	if ip.IsLoopback() {
		authority, ok := settingsAuthority(r.Host, "http")
		if !ok {
			// An invalid or empty Host header from a loopback peer is still trusted:
			// the peer itself is local.
			return true
		}
		host, _, _ := net.SplitHostPort(authority)
		if host == "localhost" {
			return true
		}
		hostIP := net.ParseIP(host)
		if hostIP != nil {
			// Accept loopback and private IPs; reject public IPs.
			return hostIP.IsLoopback() || hostIP.IsPrivate()
		}
		// A non-IP hostname (e.g. "zephyr-e2e.test") from a loopback peer is treated
		// as remote, since it is not a recognized local name.
		return false
	}
	return true
}

// secureContext decides whether the management tier may act on this request.
// Deliberately judges the socket, not a header: a remote cleartext request must
// not become privileged by claiming that a proxy used TLS. Allowing cleartext
// management is opt-in and stays limited to private source addresses. Where a claim
// about the client address is what matters, the LAN administrator grant, that is
// decided by settingsClientIP under its own rules.
func (s *settingsAdmin) secureContext(r *http.Request) bool {
	if r.TLS != nil || settingsLocalRequest(r) {
		return true
	}
	return s != nil && s.access.adminHTTP.Load() && settingsPrivateRequest(r)
}

// adminSecureContext exposes the same decision to the API-layer guards.
func (a *API) adminSecureContext(r *http.Request) bool {
	var admin *settingsAdmin
	if a != nil {
		admin = a.admin
	}
	return admin.secureContext(r)
}

// lanAdministrator reports whether this request stands on the operator's own network
// and may therefore act as the administrator without a password. A local network is
// the place the user's speakers, phone and laptop already live; making them type a
// secret to change the volume they are listening to is friction with no adversary
// behind it. Everything the password was protecting stays protected: the transport
// gate, the same-origin and CSRF checks that ran before this, and the credential
// itself, which is never revealed by the grant.
//
// The risk it accepts is that any device on the LAN now holds the management tier, so
// a guest Wi-Fi client or a compromised smart plug is one address away from
// administration. HIFIHUB_LAN_ADMIN=0 puts the password back on every device; scoping
// the trusted network to a VLAN of one is the answer that keeps the convenience.
func (s *settingsAdmin) lanAdministrator(r *http.Request) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lanAdmin && s.configured && !s.unavailable && s.secureContext(r) && settingsLANRequest(r)
}

// administrator reports whether a request carries the management tier: either a live
// session from the password login, or the local-network grant that stands in for one.
// Callers that also need the cookie - the console page, the audit actor - read the
// session directly; this is the yes/no every guard wants.
func (a *API) administrator(r *http.Request) bool {
	if a.admin.validSession(r) {
		return true
	}
	return a.admin.lanAdministrator(r)
}

type localChannelKey struct{}

// LocalAdminChannel wraps the handler served on the on-host control socket only.
// The mark lives in the request context, so a client that reaches the network
// listeners - even from 127.0.0.1 - cannot ask for it or forge it with a header.
func LocalAdminChannel(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localChannelKey{}, true)))
	})
}

// fromLocalChannel reports whether this request came in over the control socket.
// It is the one credential the CLI has, and it is what lets an operator who is
// locked out of the password still act on the machine that owns the data.
func fromLocalChannel(r *http.Request) bool {
	marked, _ := r.Context().Value(localChannelKey{}).(bool)
	return marked
}

func (a *API) settingsRequestAllowed(w http.ResponseWriter, r *http.Request, mutation bool) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !a.adminSecureContext(r) {
		writeErrorCode(w, http.StatusForbidden, "settings_secure_context_required", "管理操作需要 HTTPS 或本机连接；如需局域网明文管理请开启 HIFIHUB_ADMIN_ALLOW_HTTP")
		return false
	}
	// The process-internal bearer (see mcpSelfCaller) authenticates the server's
	// own MCP endpoint when it replays tool calls through this same HTTP stack.
	// There is no browser and no ambient credential in that hop, so the CSRF
	// shape checks do not apply; possession of the secret is the check.
	if a.internalBearer(r) {
		return true
	}
	if !sameOriginRequest(w, r, mutation) {
		return false
	}
	if mutation {
		// Artifact uploads are the only mutation that is not a JSON document.
		mediaType, _, err := parseContentType(r)
		artifactUpload := (r.Pattern == "POST /api/v1/apps/{id}/versions" ||
			r.Pattern == "POST /api/v1/apps/{id}/versions/import-upload" ||
			r.Pattern == "POST /api/v1/apps/{id}/versions/import-upload/commit") && mediaType == "multipart/form-data"
		if err != nil || (mediaType != "application/json" && !artifactUpload) {
			writeErrorCode(w, http.StatusUnsupportedMediaType, "settings_json_required", "需要 application/json")
			return false
		}
	}
	return true
}

func parseOrigin(origin string) (*url.URL, error) {
	return url.Parse(origin)
}

// parseContentType reads the declared body type. A repeated header is an error of
// its own: Header.Get would validate the first value and let the second describe
// the body to whatever parses it next.
func parseContentType(r *http.Request) (string, map[string]string, error) {
	raw, unique := singleHeaderValue(r, "Content-Type")
	if !unique {
		return "", nil, errors.New("repeated Content-Type header")
	}
	return mime.ParseMediaType(raw)
}

func settingsSetCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	c := &http.Cookie{Name: settingsCookie, Value: token, Path: "/api/v1", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, Expires: expires, MaxAge: int(settingsSessionTTL.Seconds())}
	if token == "" {
		c.MaxAge = -1
		c.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, c)
}

func (s *settingsAdmin) authenticated(w http.ResponseWriter, r *http.Request) bool {
	if s == nil {
		return false
	}
	c, err := r.Cookie(settingsCookie)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, until := range s.sessions {
		if !now.Before(until) {
			delete(s.sessions, k)
		}
	}
	digest := sha256.Sum256([]byte(c.Value))
	until, ok := s.sessions[digest]
	if s.configured && !s.unavailable && s.secureContext(r) && ok && now.Before(until) {
		return true
	}
	delete(s.sessions, digest)
	settingsSetCookie(w, r, "", time.Time{})
	return false
}

// validSession reports whether this request carries a live administrator
// session, without the cookie-clearing side effect authenticated() performs.
// The play tier uses it to let an admin session cover playback endpoints.
func (s *settingsAdmin) validSession(r *http.Request) bool {
	if s == nil {
		return false
	}
	c, err := r.Cookie(settingsCookie)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.configured || s.unavailable || !s.secureContext(r) {
		return false
	}
	until, ok := s.sessions[sha256.Sum256([]byte(c.Value))]
	return ok && s.now().Before(until)
}

func (s *settingsAdmin) issueSession(w http.ResponseWriter, r *http.Request) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	until := s.now().Add(settingsSessionTTL)
	// Bound memory even if an administrator repeatedly signs in.
	for k, expiry := range s.sessions {
		if !s.now().Before(expiry) {
			delete(s.sessions, k)
		}
	}
	if len(s.sessions) >= 32 {
		var oldest [32]byte
		var earliest time.Time
		for k, expiry := range s.sessions {
			if earliest.IsZero() || expiry.Before(earliest) {
				oldest, earliest = k, expiry
			}
		}
		delete(s.sessions, oldest)
	}
	s.sessions[sha256.Sum256([]byte(token))] = until
	settingsSetCookie(w, r, token, until)
	return nil
}

// settingsSessionDigest is how a session is keyed: the token itself never
// survives the request that created it.
func settingsSessionDigest(r *http.Request) ([32]byte, bool) {
	c, err := r.Cookie(settingsCookie)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(c.Value)), true
}

// dropSessionsExcept invalidates every other administrator session, keeping the
// caller's own so a command that changes the credential does not cut the channel
// it is reporting its result over.
func (s *settingsAdmin) dropSessionsExcept(keep [32]byte) int {
	dropped := 0
	for k := range s.sessions {
		if k != keep {
			delete(s.sessions, k)
			dropped++
		}
	}
	return dropped
}

func (a *API) settingsSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	auth := a.admin.authenticated(w, r)
	local := settingsLocalRequest(r)
	// Read before the lock below: lanAdministrator takes it, and the session this
	// handler issues is written after that lock is released.
	lan := a.admin.lanAdministrator(r)
	configured, canSetup := false, false
	if a.admin != nil {
		a.admin.mu.Lock()
		configured = a.admin.configured
		canSetup = !configured && !a.admin.unavailable && strings.TrimSpace(a.admin.dataDir) != ""
		if canSetup {
			_, err := a.settingsProfileLocked()
			canSetup = err == nil
		}
		available := !a.admin.unavailable
		a.admin.mu.Unlock()
		// Access from the machine itself, or from its local network while that grant
		// is on, is trusted: once an admin exists a session is issued automatically, so
		// neither asks for the password. The cookie makes the rest of the visit look
		// like a login to every other guard. Clients beyond both are remote and must
		// authenticate explicitly.
		if (local || lan) && !auth && configured && available {
			if err := a.admin.issueSession(w, r); err == nil {
				auth = true
			}
		}
	}
	// canPlay tells an unauthenticated client whether playback is reachable for this
	// very request, so the console raises the pairing gate only where the play tier
	// would actually deny it: an admin session, a grant cookie, the server's own
	// machine, or - with pairing off - any address on the private network.
	canPlay := auth
	if !canPlay {
		canPlay = a.requestScope(r) != scopeNone
	}
	writeJSON(w, http.StatusOK, map[string]bool{"configured": configured, "authenticated": auth, "can_setup": canSetup, "secure_context": a.adminSecureContext(r), "local": local, "play": canPlay})
}

func settingsReadPassword(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 8192), &req); err != nil || !validSettingsPassword(req.Password) {
		writeErrorCode(w, http.StatusBadRequest, "settings_password_invalid", "密码须为至少12个字符，最多1024字节")
		return "", false
	}
	return req.Password, true
}

func settingsReadSetup(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	var req struct {
		Password    string  `json:"password"`
		DisplayName *string `json:"display_name"`
	}
	if err := decodeSettingsProfileRequest(w, r, &req, "password", "display_name"); err != nil || req.DisplayName == nil {
		writeErrorCode(w, http.StatusBadRequest, "settings_identity_required", "需要 password 和 display_name")
		return "", "", false
	}
	if !validSettingsPassword(req.Password) {
		writeErrorCode(w, http.StatusBadRequest, "settings_password_invalid", "密码须为至少12个字符，最多1024字节")
		return "", "", false
	}
	name, err := library.NormalizeSettingsDisplayName(*req.DisplayName)
	if err != nil {
		writeErrorCode(w, http.StatusBadRequest, "settings_display_name_invalid", "显示名字须为1至40个Unicode字符，且不含控制字符")
		return "", "", false
	}
	return req.Password, name, true
}

// setupOpen reports whether this instance still has no usable administrator, which is
// the only thing that makes the creation endpoint reachable. Reaching the server from
// the network is no longer a reason to refuse it: a machine installed in a cupboard,
// or running on a Linux box nobody sits at, has to be configurable from a browser on
// another device. Credentials that exist, or that exist but cannot be read, close it.
func (s *settingsAdmin) setupOpen() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.configured && !s.unavailable
}

// allowSetupAttempt records one administrator-creation attempt and reports how long to
// wait when the budget is already spent. Only well-formed attempts count: a rejected
// body costs a JSON decode, while a valid one costs 600000 PBKDF2 rounds plus a write,
// so it is the valid stream that has to be bounded. The per-address window keeps one
// busy laptop from locking the rest of the house out, and the total keeps a client that
// rotates its source address from buying a fresh budget every time.
func (s *settingsAdmin) allowSetupAttempt(ip string) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.setupAttempts == nil {
		s.setupAttempts = make(map[string][]time.Time)
	}
	total := 0
	for address, times := range s.setupAttempts {
		kept := times[:0]
		for _, at := range times {
			if now.Sub(at) < settingsSetupWindow {
				kept = append(kept, at)
			}
		}
		if len(kept) == 0 {
			delete(s.setupAttempts, address)
			continue
		}
		s.setupAttempts[address] = kept
		total += len(kept)
	}
	wait := func(times []time.Time) time.Duration {
		earliest := times[0]
		for _, at := range times[1:] {
			if at.Before(earliest) {
				earliest = at
			}
		}
		return settingsSetupWindow - now.Sub(earliest)
	}
	mine := s.setupAttempts[ip]
	if len(mine) >= settingsSetupPerAddress || total >= settingsSetupTotal {
		if len(mine) == 0 {
			return settingsSetupWindow, false
		}
		return wait(mine), false
	}
	if _, seen := s.setupAttempts[ip]; !seen && len(s.setupAttempts) >= settingsSetupAddressCap {
		// Forget whichever address was quietest longest so a flood of source
		// addresses cannot grow this map without bound.
		quietest, last := "", time.Time{}
		for address, times := range s.setupAttempts {
			if at := times[len(times)-1]; quietest == "" || at.Before(last) {
				quietest, last = address, at
			}
		}
		delete(s.setupAttempts, quietest)
	}
	s.setupAttempts[ip] = append(mine, now)
	return 0, true
}

// setupRetryHeader is the Retry-After value for a throttled attempt, rounded up so the
// caller is never told to come back a fraction of a second before the window moves.
func setupRetryHeader(wait time.Duration) string {
	seconds := int64((wait + time.Second - time.Nanosecond) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.FormatInt(seconds, 10)
}

func (a *API) setupSettingsAdmin(w http.ResponseWriter, r *http.Request) {
	if !a.settingsRequestAllowed(w, r, true) {
		return
	}
	if a.admin == nil || strings.TrimSpace(a.admin.dataDir) == "" {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_data_dir_required", "请先配置数据目录")
		return
	}
	// Once an administrator exists this entry point is closed for good: no remote
	// caller, from any address, can create a second one or overwrite the first. The
	// check runs before the body is read so an already-configured server does not
	// spend attempt budget on requests that can never succeed.
	if !a.admin.setupOpen() {
		writeErrorCode(w, http.StatusConflict, "settings_setup_unavailable", "管理员已初始化或不可用")
		return
	}
	password, name, ok := settingsReadSetup(w, r)
	if !ok {
		return
	}
	if wait, allowed := a.admin.allowSetupAttempt(clientIP(r)); !allowed {
		w.Header().Set("Retry-After", setupRetryHeader(wait))
		writeErrorCode(w, http.StatusTooManyRequests, "settings_setup_rate_limited", "管理员初始化尝试过多，请稍后再试")
		return
	}
	s := a.admin
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.configured || s.unavailable {
		writeErrorCode(w, http.StatusConflict, "settings_setup_unavailable", "管理员已初始化或不可用")
		return
	}
	// Commit the new-instance marker BEFORE creating any credentials. If this
	// fails, no account is created; a restart must not classify it as legacy.
	if _, err := a.settingsProfileLocked(); err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_initial_state_failed", "无法保存初始引导状态，尚未创建管理员")
		return
	}
	p, err := deriveSettingsPassword(password)
	if err != nil {
		writeErrorCode(w, 500, "settings_setup_failed", "无法初始化管理员")
		return
	}
	data, _ := json.Marshal(p)
	if err = os.MkdirAll(s.dataDir, 0700); err != nil {
		writeErrorCode(w, 500, "settings_credentials_save_failed", "无法保存管理员配置")
		return
	}
	path := filepath.Join(s.dataDir, "settings-admin.json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			// Another creator (or a corrupt file) won the exclusive create. Do
			// not advertise setup again, or overwrite credentials we do not own.
			s.configured, s.unavailable = true, true
		}
		writeErrorCode(w, http.StatusConflict, "settings_credentials_save_failed", "无法保存管理员配置")
		return
	}
	// From this point a partial file also disables setup, including on restart.
	s.configured, s.unavailable = true, true
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		writeErrorCode(w, 500, "settings_credentials_write_failed", "管理员配置写入失败，无法再次初始化")
		return
	}
	s.password, s.unavailable = p, false
	if err = a.completeSettingsSetupLocked(name); err != nil {
		writeErrorCode(w, 500, "settings_setup_profile_incomplete", "管理员已创建，请登录后补全显示名字并继续引导")
		return
	}
	if err = s.issueSession(w, r); err != nil {
		writeErrorCode(w, 500, "settings_setup_login_required", "管理员已创建，请重新登录")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]bool{"configured": true, "authenticated": true})
}

func (a *API) loginSettingsAdmin(w http.ResponseWriter, r *http.Request) {
	if !a.settingsRequestAllowed(w, r, true) {
		return
	}
	if a.admin == nil {
		writeErrorCode(w, http.StatusUnauthorized, "settings_setup_required", "请先初始化管理员")
		return
	}
	password, ok := settingsReadPassword(w, r)
	if !ok {
		return
	}
	s := a.admin
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.configured || s.unavailable {
		writeErrorCode(w, http.StatusUnauthorized, "settings_admin_unavailable", "管理员未初始化或不可用")
		return
	}
	if s.now().Before(s.nextAttempt) {
		w.Header().Set("Retry-After", "60")
		writeErrorCode(w, http.StatusTooManyRequests, "settings_login_rate_limited", "登录尝试过多，请稍后再试")
		return
	}
	derived, err := pbkdf2.Key(sha256.New, password, s.password.Salt, s.password.Iterations, 32)
	if err != nil || subtle.ConstantTimeCompare(derived, s.password.Hash) != 1 {
		s.failures++
		delay := time.Second << min(s.failures-1, 6)
		s.nextAttempt = s.now().Add(delay)
		writeErrorCode(w, http.StatusUnauthorized, "settings_password_incorrect", "密码错误")
		return
	}
	s.failures, s.nextAttempt = 0, time.Time{}
	if err := s.issueSession(w, r); err != nil {
		writeErrorCode(w, 500, "settings_session_failed", "无法创建会话")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func (a *API) logoutSettingsAdmin(w http.ResponseWriter, r *http.Request) {
	if !a.settingsRequestAllowed(w, r, true) {
		return
	}
	if a.admin != nil {
		if c, err := r.Cookie(settingsCookie); err == nil {
			a.admin.mu.Lock()
			delete(a.admin.sessions, sha256.Sum256([]byte(c.Value)))
			a.admin.mu.Unlock()
		}
	}
	settingsSetCookie(w, r, "", time.Time{})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (a *API) requireSettingsAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
		if !a.settingsRequestAllowed(w, r, mutation) {
			return
		}
		// The network grant is asked first: an admin whose access comes from it has no
		// cookie to validate, and authenticated() would answer by clearing one.
		if !a.admin.lanAdministrator(r) && !a.admin.authenticated(w, r) {
			writeErrorCode(w, http.StatusUnauthorized, "settings_login_required", "需要管理员登录")
			return
		}
		next(w, r)
	}
}
