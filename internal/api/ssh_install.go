package api

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/remote"
)

var (
	sshHostRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,252}$`)
	sshUserRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)
	sshTokenRE  = regexp.MustCompile(`^[0-9a-f]{48}$`)
	sshFprintRE = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{40,64}$`)
)

// sshInstallJob tracks one background SSH install for wizard progress polling.
// It never stores credentials or the registration token.
type sshInstallJob struct {
	mu      sync.Mutex
	State   string       `json:"state"` // running | done | failed
	Steps   []sshJobStep `json:"steps"`
	Error   string       `json:"error,omitempty"`
	Created time.Time    `json:"-"`
	cur     int          `json:"-"`
	// A successful install leaves the freshly provisioned agent un-authorized: it
	// registers over its own connection but the operator must approve it before it
	// joins update convergence. The completion response carries this as a
	// machine-readable flag so the console can prompt for authorization instead of
	// assuming the terminal is ready.
	awaitAuth bool
}

type sshJobStep struct {
	Name   string `json:"name"`
	State  string `json:"state"` // pending | running | done | failed
	Detail string `json:"detail,omitempty"`
	At     int64  `json:"at,omitempty"`
}

var sshStages = []string{"connect", "download", "install", "verify"}

func newSSHInstallJob() *sshInstallJob {
	j := &sshInstallJob{State: "running", Created: time.Now(), cur: -1}
	for _, s := range sshStages {
		j.Steps = append(j.Steps, sshJobStep{Name: s, State: "pending"})
	}
	return j
}

func (j *sshInstallJob) advance(stage, detail string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cur >= 0 && j.cur < len(j.Steps) && j.Steps[j.cur].State == "running" {
		j.Steps[j.cur].State = "done"
	}
	for i := range j.Steps {
		if j.Steps[i].Name == stage {
			j.Steps[i].State = "running"
			j.Steps[i].Detail = detail
			j.Steps[i].At = time.Now().Unix()
			j.cur = i
			return
		}
	}
}

func (j *sshInstallJob) finish(err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cur >= 0 && j.cur < len(j.Steps) && j.Steps[j.cur].State == "running" {
		if err != nil {
			j.Steps[j.cur].State = "failed"
		} else {
			j.Steps[j.cur].State = "done"
		}
	}
	if err != nil {
		j.State = "failed"
		j.Error = err.Error()
		return
	}
	j.State = "done"
	// Install succeeded; the agent still has to be authorized by the operator
	// before it participates in anything (convergence, play). Flag it so the
	// wizard's final screen can point at the authorize action.
	j.awaitAuth = true
}

func (j *sshInstallJob) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	steps := make([]sshJobStep, len(j.Steps))
	copy(steps, j.Steps)
	return map[string]any{
		"state":                  j.State,
		"steps":                  steps,
		"error":                  j.Error,
		"awaiting_authorization": j.State == "done" && j.awaitAuth,
	}
}

func sshTarget(host, user, password, key, passphrase string, port int) (remote.Target, error) {
	if !sshHostRE.MatchString(host) {
		return remote.Target{}, invalidInput("ssh_host_invalid", "SSH 主机地址不合法", map[string]any{"field": "host"})
	}
	if port < 1 || port > 65535 {
		return remote.Target{}, invalidInput("ssh_port_invalid", "SSH 端口必须为 1..65535", map[string]any{"field": "port"})
	}
	if !sshUserRE.MatchString(user) {
		return remote.Target{}, invalidInput("ssh_user_invalid", "SSH 用户名不合法", map[string]any{"field": "user"})
	}
	if password == "" && strings.TrimSpace(key) == "" {
		return remote.Target{}, invalidInput("ssh_auth_required", "请填写 SSH 密码或私钥", map[string]any{"field": "password"})
	}
	if len(password) > 512 || len(passphrase) > 512 || len(key) > 32*1024 {
		return remote.Target{}, invalidInput("ssh_credential_too_long", "SSH 凭据过长", map[string]any{"field": "password"})
	}
	return remote.Target{Host: host, Port: port, User: user, Password: password, PrivateKey: key, Passphrase: passphrase}, nil
}

func validateServerURL(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > 200 {
		return "", invalidInput("server_url_invalid", "服务端地址不合法", map[string]any{"field": "server_url"})
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", invalidInput("server_url_invalid", "服务端地址不合法", map[string]any{"field": "server_url"})
	}
	return strings.TrimRight(raw, "/"), nil
}

// sshProbeResponse pairs the discovered host facts with the server address the
// terminal must use, because the browser origin is usually unreachable there.
type sshProbeResponse struct {
	remote.Info
	ServerURL string `json:"server_url"`
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func isLoopbackHost(name string) bool {
	if name == "" {
		return true
	}
	if ip := net.ParseIP(name); ip != nil {
		return ip.IsLoopback()
	}
	name = strings.ToLower(name)
	return name == "localhost" || strings.HasSuffix(name, ".localhost")
}

// isReplaceableServerURL reports the payloads that must be re-derived: an absent
// address and the loopback console origin, which the terminal resolves to its own
// console listening on the same port. A hostname is kept as a fallback because the
// terminal may lack mDNS even when the browser has it.
func isReplaceableServerURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func hostIsIPLiteral(name string) bool {
	return net.ParseIP(name) != nil
}

func defaultPortForScheme(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func authorityPort(authority, scheme string) string {
	if _, port, err := net.SplitHostPort(authority); err == nil && port != "" && port != "0" {
		return port
	}
	return defaultPortForScheme(scheme)
}

func addrPort(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" || port == "0" {
		return ""
	}
	return port
}

func portFromURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	if p := u.Port(); p != "" && p != "0" {
		return p
	}
	return defaultPortForScheme(u.Scheme)
}

func canonicalServerURL(raw string) (string, error) {
	clean, err := validateServerURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(clean)
	if err != nil {
		return "", invalidInput("server_url_invalid", "服务端地址不合法", map[string]any{"field": "server_url"})
	}
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), portFromURL(u)), nil
}

func containsString(in []string, want string) bool {
	for _, s := range in {
		if s == want {
			return true
		}
	}
	return false
}

// localServerURLsFor lists the non-loopback interface addresses at a known port,
// preferring the address family that can reach the terminal when it is an IP.
func (a *API) localServerURLsFor(r *http.Request, scheme, port, targetHost string) []string {
	if port == "" || port == "0" {
		return nil
	}
	out := []string{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	target := net.ParseIP(targetHost)
	firstIPv4 := target == nil || target.To4() != nil
	for _, wantIPv4 := range []bool{firstIPv4, !firstIPv4} {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsUnspecified() || !ip.IsGlobalUnicast() || (ip.To4() != nil) != wantIPv4 {
				continue
			}
			out = append(out, scheme+"://"+net.JoinHostPort(ip.String(), port))
		}
	}
	return out
}

// listenPort is the port terminals dial. The console may have been reached
// through a tunnel on another port, so the configured listener wins here.
func (a *API) listenPort() string {
	if _, port, err := net.SplitHostPort(a.cfg.ListenAddr); err == nil && port != "" && port != "0" {
		return port
	}
	return "8080"
}

// routeIPTo asks the routing table which local address reaches targetHost. The
// UDP dial resolves the route without sending a packet.
func routeIPTo(targetHost, targetPort string) string {
	if targetHost == "" {
		return ""
	}
	if targetPort == "" {
		targetPort = "22"
	}
	conn, err := net.Dial("udp", net.JoinHostPort(targetHost, targetPort))
	if err != nil {
		return ""
	}
	defer conn.Close()
	host, _, err := net.SplitHostPort(conn.LocalAddr().String())
	if err != nil {
		return ""
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return ""
	}
	return host
}

// localServerURLs lists the addresses this host answers on, IPv4 first.
func (a *API) localServerURLs(r *http.Request) []string {
	scheme, port := requestScheme(r), a.listenPort()
	out := []string{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, wantIPv4 := range []bool{true, false} {
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP
			if ip.IsLoopback() || ip.IsUnspecified() || !ip.IsGlobalUnicast() || (ip.To4() != nil) != wantIPv4 {
				continue
			}
			out = append(out, scheme+"://"+net.JoinHostPort(ip.String(), port))
		}
	}
	return out
}

// installServerURLCandidatesWithRoute builds a terminal-facing candidate list.
// IP literals and interface addresses are deliberately placed before mDNS or
// browser-only hostnames; the original request host remains a fallback.
func limitServerURLs(urls []string, requested string) []string {
	const maxCandidates = 4
	if len(urls) <= maxCandidates {
		return urls
	}
	out := append([]string(nil), urls[:maxCandidates]...)
	if requested != "" && !containsString(out, requested) && containsString(urls, requested) {
		return append(out, requested)
	}
	return out
}

func (a *API) installServerURLCandidatesWithRoute(r *http.Request, requested, targetHost string, targetPort int, route func(string, string) string) ([]string, error) {
	cleanRequested := strings.TrimSpace(requested)
	if cleanRequested != "" {
		if !isReplaceableServerURL(cleanRequested) {
			var err error
			cleanRequested, err = canonicalServerURL(cleanRequested)
			if err != nil {
				return nil, err
			}
		} else if strings.TrimRight(cleanRequested, "/") != "" {
			var err error
			cleanRequested, err = canonicalServerURL(cleanRequested)
			if err != nil {
				return nil, err
			}
		}
	}

	scheme := requestScheme(r)
	out := []string{}
	add := func(raw string) {
		if raw == "" {
			return
		}
		normalized, err := canonicalServerURL(raw)
		if err != nil || containsString(out, normalized) {
			return
		}
		out = append(out, normalized)
	}

	requestedHost := ""
	if cleanRequested != "" {
		if u, err := url.Parse(cleanRequested); err == nil {
			requestedHost = u.Hostname()
		}
	}
	if cleanRequested != "" && hostIsIPLiteral(requestedHost) && !isLoopbackHost(requestedHost) {
		add(cleanRequested)
	}

	if authority, ok := settingsAuthority(r.Host, scheme); ok {
		host, _, _ := net.SplitHostPort(authority)
		if !isLoopbackHost(host) && hostIsIPLiteral(host) {
			add(scheme + "://" + authority)
		}
	}

	if targetHost != "" && isLoopbackHost(targetHost) {
		add(scheme + "://" + net.JoinHostPort("127.0.0.1", a.listenPort()))
	}

	if route == nil {
		route = routeIPTo
	}
	if routeIP := route(targetHost, strconv.Itoa(targetPort)); routeIP != "" && !isLoopbackHost(routeIP) {
		if p := a.listenPort(); p != "" && p != "0" {
			add("http://" + net.JoinHostPort(routeIP, p))
		}
		if authority, ok := settingsAuthority(r.Host, scheme); ok {
			add(scheme + "://" + net.JoinHostPort(routeIP, authorityPort(authority, scheme)))
		}
		if cleanRequested != "" {
			u, _ := url.Parse(cleanRequested)
			add(u.Scheme + "://" + net.JoinHostPort(routeIP, portFromURL(u)))
		}
		if a.cfg.HTTPSEnabled {
			if p := addrPort(a.cfg.HTTPSAddr); p != "" {
				add("https://" + net.JoinHostPort(routeIP, p))
			}
		}
	}

	if p := a.listenPort(); p != "" && p != "0" {
		for _, u := range a.localServerURLsFor(r, "http", p, targetHost) {
			add(u)
		}
	}
	if authority, ok := settingsAuthority(r.Host, scheme); ok {
		for _, u := range a.localServerURLsFor(r, scheme, authorityPort(authority, scheme), targetHost) {
			add(u)
		}
	}
	if cleanRequested != "" {
		u, _ := url.Parse(cleanRequested)
		for _, l := range a.localServerURLsFor(r, u.Scheme, portFromURL(u), targetHost) {
			add(l)
		}
	}
	if a.cfg.HTTPSEnabled {
		if p := addrPort(a.cfg.HTTPSAddr); p != "" {
			for _, l := range a.localServerURLsFor(r, "https", p, targetHost) {
				add(l)
			}
		}
	}

	if authority, ok := settingsAuthority(r.Host, scheme); ok {
		host, _, _ := net.SplitHostPort(authority)
		if !isLoopbackHost(host) {
			add(scheme + "://" + authority)
		}
	}
	if cleanRequested != "" && (!isLoopbackHost(requestedHost) || (targetHost != "" && isLoopbackHost(targetHost))) {
		add(cleanRequested)
	}
	return limitServerURLs(out, cleanRequested), nil
}

func (a *API) installServerURLCandidates(r *http.Request, requested, targetHost string, targetPort int) ([]string, error) {
	return a.installServerURLCandidatesWithRoute(r, requested, targetHost, targetPort, routeIPTo)
}

func (a *API) installServerURLList(r *http.Request) []string {
	urls, err := a.installServerURLCandidates(r, "", "", 0)
	if err != nil || len(urls) == 0 {
		return a.localServerURLs(r)
	}
	return urls
}

// terminalServerURL resolves the address a terminal at targetHost can reach.
// Handing it only the console origin would make a terminal without mDNS download
// from a host name it cannot resolve, or from its own loopback console.
func (a *API) terminalServerURL(r *http.Request, targetHost, targetPort string) string {
	port, _ := strconv.Atoi(targetPort)
	urls, _ := a.installServerURLCandidates(r, "", targetHost, port)
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

// resolveInstallServerURL keeps an explicit non-loopback IP and otherwise returns
// the highest-priority candidate. Hostnames are no longer automatically first.
func (a *API) resolveInstallServerURL(r *http.Request, requested, targetHost string, targetPort int) (string, error) {
	urls, err := a.installServerURLCandidates(r, requested, targetHost, targetPort)
	if err != nil {
		return "", err
	}
	if len(urls) == 0 {
		return "", invalidInput("server_url_unreachable", "无法确定终端可访问的服务端地址，请填写服务端的局域网地址", map[string]any{"field": "server_url"})
	}
	return urls[0], nil
}

func (a *API) resolveInstallServerURLCandidates(r *http.Request, requested, targetHost string, targetPort int) ([]string, error) {
	return a.resolveInstallServerURLCandidatesWithRoute(r, requested, targetHost, targetPort, routeIPTo)
}

func (a *API) resolveInstallServerURLCandidatesWithRoute(r *http.Request, requested, targetHost string, targetPort int, route func(string, string) string) ([]string, error) {
	urls, err := a.installServerURLCandidatesWithRoute(r, requested, targetHost, targetPort, route)
	if err != nil {
		return nil, err
	}
	if len(urls) == 0 {
		return nil, invalidInput("server_url_unreachable", "无法确定终端可访问的服务端地址，请填写服务端的局域网地址", map[string]any{"field": "server_url"})
	}
	return urls, nil
}

func (a *API) resolveInstallServerURLWithRoute(r *http.Request, requested, targetHost string, targetPort int, route func(string, string) string) (string, error) {
	urls, err := a.resolveInstallServerURLCandidatesWithRoute(r, requested, targetHost, targetPort, route)
	if err != nil {
		return "", err
	}
	return urls[0], nil
}

// sshProbe validates reachability and returns the host key fingerprint plus
// detected OS facts. The fingerprint must be confirmed before install, which
// then refuses a mismatched host key before sending credentials.
func (a *API) sshProbe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host       string `json:"host"`
		Port       int    `json:"port"`
		User       string `json:"user"`
		Password   string `json:"password"`
		PrivateKey string `json:"private_key"`
		Passphrase string `json:"passphrase"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	t, err := sshTarget(body.Host, body.User, body.Password, body.PrivateKey, body.Passphrase, body.Port)
	if err != nil {
		fail(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	info, err := remote.Probe(ctx, t)
	if err != nil {
		writeErrorCode(w, http.StatusBadGateway, "ssh_probe_failed", err.Error())
		return
	}
	serverURL := a.terminalServerURL(r, body.Host, strconv.Itoa(body.Port))
	writeJSON(w, http.StatusOK, sshProbeResponse{Info: info, ServerURL: serverURL})
}

// sshInstall starts a background install. The response carries a job id whose
// progress the wizard polls; credentials are kept only inside the goroutine.
func (a *API) sshInstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host         string `json:"host"`
		Port         int    `json:"port"`
		User         string `json:"user"`
		Password     string `json:"password"`
		PrivateKey   string `json:"private_key"`
		Passphrase   string `json:"passphrase"`
		SudoPassword string `json:"sudo_password"`
		Fingerprint  string `json:"fingerprint"`
		ServerURL    string `json:"server_url"`
		Token        string `json:"token"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	t, err := sshTarget(body.Host, body.User, body.Password, body.PrivateKey, body.Passphrase, body.Port)
	if err != nil {
		fail(w, err)
		return
	}
	if !sshFprintRE.MatchString(body.Fingerprint) {
		writeErrorCode(w, http.StatusBadRequest, "ssh_fingerprint_required", "缺少已确认的主机指纹", map[string]any{"field": "fingerprint"})
		return
	}
	if !sshTokenRE.MatchString(body.Token) {
		writeErrorCode(w, http.StatusBadRequest, "ssh_token_invalid", "注册令牌不合法", map[string]any{"field": "token"})
		return
	}
	serverURLs, err := a.resolveInstallServerURLCandidates(r, body.ServerURL, body.Host, body.Port)
	if err != nil {
		fail(w, err)
		return
	}
	t.SudoPassword = body.SudoPassword

	select {
	case a.sshSem <- struct{}{}:
	default:
		writeErrorCode(w, http.StatusTooManyRequests, "ssh_busy", "已有两个 SSH 安装任务在进行，请稍后再试")
		return
	}
	id := uuid.NewString()
	job := newSSHInstallJob()
	a.sshMu.Lock()
	a.pruneSSHJobsLocked()
	a.sshJobs[id] = job
	a.sshMu.Unlock()

	go func() {
		defer func() { <-a.sshSem }()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
		defer cancel()
		err := remote.Install(ctx, t, body.Fingerprint, serverURLs, body.Token, job.advance)
		job.finish(err)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": id})
}

func (a *API) sshInstallStatus(w http.ResponseWriter, r *http.Request) {
	a.sshMu.Lock()
	job := a.sshJobs[r.PathValue("id")]
	a.sshMu.Unlock()
	if job == nil {
		writeErrorCode(w, http.StatusNotFound, "ssh_job_not_found", "安装任务不存在或已过期")
		return
	}
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (a *API) pruneSSHJobsLocked() {
	cutoff := time.Now().Add(-30 * time.Minute)
	for id, j := range a.sshJobs {
		if j.Created.Before(cutoff) {
			delete(a.sshJobs, id)
		}
	}
}
