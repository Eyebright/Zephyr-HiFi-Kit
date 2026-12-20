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
// console listening on the same port. Anything else the operator typed is kept.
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

// terminalServerURL resolves the address a terminal at targetHost can reach.
// Handing it the loopback console origin would make the terminal download its
// agent package from its own local console, which listens on 8080 as well.
func (a *API) terminalServerURL(r *http.Request, targetHost, targetPort string) string {
	scheme := requestScheme(r)
	if authority, ok := settingsAuthority(r.Host, scheme); ok {
		host, _, _ := net.SplitHostPort(authority)
		if !isLoopbackHost(host) {
			return scheme + "://" + authority
		}
	}
	if isLoopbackHost(targetHost) {
		return scheme + "://" + net.JoinHostPort("127.0.0.1", a.listenPort())
	}
	if ip := routeIPTo(targetHost, targetPort); ip != "" {
		return scheme + "://" + net.JoinHostPort(ip, a.listenPort())
	}
	if urls := a.localServerURLs(r); len(urls) > 0 {
		return urls[0]
	}
	return ""
}

// resolveInstallServerURL keeps an explicit non-loopback address the operator
// typed and replaces a missing or loopback one with a reachable candidate.
func (a *API) resolveInstallServerURL(r *http.Request, requested, targetHost string, targetPort int) (string, error) {
	candidate := strings.TrimRight(requested, "/")
	if !isReplaceableServerURL(candidate) {
		return validateServerURL(candidate)
	}
	derived := a.terminalServerURL(r, targetHost, strconv.Itoa(targetPort))
	if derived == "" {
		return "", invalidInput("server_url_unreachable", "无法确定终端可访问的服务端地址，请填写服务端的局域网地址", map[string]any{"field": "server_url"})
	}
	return validateServerURL(derived)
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
	serverURL, err := a.resolveInstallServerURL(r, body.ServerURL, body.Host, body.Port)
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
		err := remote.Install(ctx, t, body.Fingerprint, serverURL, body.Token, job.advance)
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
