package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"hifihub/server/internal/config"
	"hifihub/server/internal/remote"
)

func TestSSHTargetValidation(t *testing.T) {
	ok, err := sshTarget("192.168.0.123", "pi", "secret", "", "", 22)
	if err != nil || ok.Host != "192.168.0.123" || ok.Port != 22 {
		t.Fatalf("valid target rejected: %v", err)
	}
	bad := []struct {
		host, user, pass string
		port             int
	}{
		{"", "pi", "x", 22},
		{"host name", "pi", "x", 22},
		{"192.168.0.1; rm -rf /", "pi", "x", 22},
		{"192.168.0.1", "p i", "x", 22},
		{"192.168.0.1", "pi", "", 0},
		{"192.168.0.1", "pi", "x", 70000},
	}
	for _, c := range bad {
		if _, err := sshTarget(c.host, c.user, c.pass, "", "", c.port); err == nil {
			t.Fatalf("target accepted: %+v", c)
		}
	}
	if _, err := sshTarget("192.168.0.1", "pi", "", "-----BEGIN OPENSSH PRIVATE KEY-----\n", "", 22); err != nil {
		t.Fatalf("key auth rejected: %v", err)
	}
}

func TestValidateServerURL(t *testing.T) {
	if got, err := validateServerURL("http://192.168.0.138:8080/"); err != nil || got != "http://192.168.0.138:8080" {
		t.Fatalf("valid url: %q %v", got, err)
	}
	for _, raw := range []string{"", "ftp://x", "http://", "http://user@host", "http://host/path", "http://host?q=1", "javascript:alert(1)"} {
		if _, err := validateServerURL(raw); err == nil {
			t.Fatalf("url accepted: %q", raw)
		}
	}
}

func TestSSHInstallJobStates(t *testing.T) {
	j := newSSHInstallJob()
	j.advance("connect", "ok")
	j.advance("download", "ok")
	j.finish(errors.New("下载安装脚本失败"))
	snap := j.snapshot()
	if snap["state"] != "failed" {
		t.Fatalf("state = %v", snap["state"])
	}
	steps := snap["steps"].([]sshJobStep)
	if steps[0].State != "done" || steps[1].State != "failed" || steps[2].State != "pending" {
		t.Fatalf("steps = %+v", steps)
	}
	if !strings.Contains(snap["error"].(string), "下载") {
		t.Fatalf("error = %v", snap["error"])
	}

	j2 := newSSHInstallJob()
	for _, s := range sshStages {
		j2.advance(s, "")
	}
	j2.finish(nil)
	if j2.snapshot()["state"] != "done" {
		t.Fatal("expected done state")
	}
	for _, s := range j2.snapshot()["steps"].([]sshJobStep) {
		if s.State != "done" {
			t.Fatalf("step %s = %s", s.Name, s.State)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "127.1.2.3", "::1", "localhost", "pi.localhost", "LOCALHOST"} {
		if !isLoopbackHost(host) {
			t.Fatalf("%q should be loopback", host)
		}
	}
	for _, host := range []string{"192.168.0.16", "10.0.0.5", "pi.local", "example.internal"} {
		if isLoopbackHost(host) {
			t.Fatalf("%q should not be loopback", host)
		}
	}
}

func TestListenPort(t *testing.T) {
	cases := []struct{ addr, want string }{
		{"0.0.0.0:9999", "9999"},
		{":8080", "8080"},
		{"127.0.0.1:7800", "7800"},
		{"0.0.0.0:0", "8080"},
		{"", "8080"},
	}
	for _, c := range cases {
		a := &API{cfg: config.Config{ListenAddr: c.addr}}
		if got := a.listenPort(); got != c.want {
			t.Fatalf("listenPort(%q) = %q, want %q", c.addr, got, c.want)
		}
	}
}

func TestResolveInstallServerURLPrefersRouteIP(t *testing.T) {
	a := &API{cfg: config.Config{ListenAddr: "0.0.0.0:8080"}}
	r := httptest.NewRequest(http.MethodPost, "http://example.internal:8080/api/v1/nodes/ssh/install", nil)
	fake := func(string, string) string { return "192.168.0.42" }
	for _, requested := range []string{"", "http://127.0.0.1:8080", "http://localhost:8080"} {
		got, err := a.resolveInstallServerURLWithRoute(r, requested, "192.168.0.46", 22, fake)
		if err != nil {
			t.Fatalf("requested %q: %v", requested, err)
		}
		if got != "http://192.168.0.42:8080" {
			t.Fatalf("requested %q resolved to %q", requested, got)
		}
	}
}

// A browser may resolve zephyr.local through mDNS while a minimal Arch terminal
// cannot. The installer must send a terminal-reachable IP candidate first and
// keep the operator's hostname only as a fallback.
func TestInstallServerURLCandidatesPrefersIPBeforeHostname(t *testing.T) {
	a := &API{cfg: config.Config{
		ListenAddr:   "0.0.0.0:80",
		HTTPSEnabled: true,
		HTTPSAddr:    "0.0.0.0:443",
	}}
	r := httptest.NewRequest(http.MethodPost, "https://zephyr.local/api/v1/nodes/ssh/install", nil)
	r.Host = "zephyr.local"
	fake := func(string, string) string { return "192.168.0.42" }

	urls, err := a.installServerURLCandidatesWithRoute(r, "https://zephyr.local", "192.168.0.46", 22, fake)
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) < 3 {
		t.Fatalf("expected fallback candidates, got %v", urls)
	}
	if urls[0] != "http://192.168.0.42:80" {
		t.Fatalf("IP cleartext candidate should lead: %v", urls)
	}
	if !strings.Contains(urls[1], "192.168.0.42:443") {
		t.Fatalf("configured HTTPS IP should follow: %v", urls)
	}
	if urls[len(urls)-1] != "https://zephyr.local:443" {
		t.Fatalf("requested hostname should remain the fallback: %v", urls)
	}
}

// An explicitly typed IP is the operator's intent and must not be reordered.
func TestInstallServerURLCandidatesKeepsExplicitIP(t *testing.T) {
	a := &API{cfg: config.Config{ListenAddr: "0.0.0.0:8080"}}
	r := httptest.NewRequest(http.MethodPost, "http://zephyr.local:8080/api/v1/nodes/ssh/install", nil)
	fake := func(string, string) string { return "192.168.0.99" }
	urls, err := a.installServerURLCandidatesWithRoute(r, "http://10.0.0.5:8080/", "10.0.0.99", 22, fake)
	if err != nil {
		t.Fatal(err)
	}
	if len(urls) == 0 || urls[0] != "http://10.0.0.5:8080" {
		t.Fatalf("explicit IP moved: %v", urls)
	}
}

func TestTerminalServerURLKeepsSameHostLoopbackTerminal(t *testing.T) {
	a := &API{cfg: config.Config{ListenAddr: "0.0.0.0:8080"}}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/nodes/ssh/probe", nil)
	got, err := a.resolveInstallServerURLWithRoute(r, "", "127.0.0.1", 22, func(string, string) string { return "127.0.0.1" })
	if err != nil {
		t.Fatalf("same-machine terminal rejected: %v", err)
	}
	if want := "http://127.0.0.1:8080"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveInstallServerURLRejectsInvalid(t *testing.T) {
	a := &API{cfg: config.Config{ListenAddr: "0.0.0.0:8080"}}
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/nodes/ssh/install", nil)
	for _, requested := range []string{"ftp://10.0.0.5", "http://user@10.0.0.5", "http://10.0.0.5/path", "javascript:alert(1)"} {
		if _, err := a.resolveInstallServerURL(r, requested, "10.0.0.99", 22); err == nil {
			t.Fatalf("invalid url accepted: %q", requested)
		}
	}
}

func TestPreferredServerURLNeverLoopback(t *testing.T) {
	a := &API{cfg: config.Config{ListenAddr: "0.0.0.0:8080"}}
	loop := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/nodes/token", nil)
	if got := a.preferredServerURL(loop); got != "" && isLoopbackHost(hostOfURL(t, got)) {
		t.Fatalf("loopback preferred for terminals: %q", got)
	}
	ext := httptest.NewRequest(http.MethodPost, "http://192.168.0.16:8080/api/v1/nodes/token", nil)
	if got, want := a.preferredServerURL(ext), "http://192.168.0.16:8080"; got != want {
		t.Fatalf("preferred = %q, want %q", got, want)
	}
	for _, u := range a.localServerURLs(loop) {
		if isLoopbackHost(hostOfURL(t, u)) {
			t.Fatalf("local list contains loopback: %q", u)
		}
	}
}

// Over HTTP a loopback console origin must be re-derived instead of rejected, and
// the endpoints stay admin-gated; garbage addresses keep failing validation.
func TestSSHInstallEndpointDerivesServerURL(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")

	s, b := doJSON(t, "POST", base+"/nodes/token", map[string]any{"ttl_seconds": 1800})
	if s != http.StatusCreated {
		t.Fatalf("issue token: %d %s", s, b)
	}
	tok := mustJSON(t, b)
	urls, ok := tok["server_urls"].([]any)
	if !ok {
		t.Fatalf("token response missing server_urls: %s", b)
	}
	for _, raw := range urls {
		if isLoopbackHost(hostOfURL(t, raw.(string))) {
			t.Fatalf("server_urls contains loopback: %v", urls)
		}
	}
	if got, isStr := tok["server_url"].(string); isStr && got != "" && isLoopbackHost(hostOfURL(t, got)) {
		t.Fatalf("server_url is loopback: %q", got)
	}

	fprint := "SHA256:" + strings.Repeat("A", 43)
	const regToken = "0123456789abcdef0123456789abcdef0123456789abcdef"
	install := func(serverURL string) (int, map[string]any) {
		s, body := doJSON(t, "POST", base+"/nodes/ssh/install", map[string]any{
			"host": "192.0.2.1", "port": 22, "user": "pi", "password": "x-only",
			"fingerprint": fprint, "token": regToken, "server_url": serverURL,
		})
		return s, mustJSON(t, body)
	}
	// 192.0.2.1 is TEST-NET: an unreachable answer is as good as a job here. Only
	// one install is started because the endpoint runs two concurrently at most.
	s, body := install("http://127.0.0.1:8080")
	if s == http.StatusAccepted {
		if _, ok := body["job_id"].(string); !ok {
			t.Fatalf("install response missing job_id: %v", body)
		}
	} else if body["message_code"] != "errors.server_url_unreachable" {
		t.Fatalf("loopback server_url rejected as %v (%d)", body["message_code"], s)
	}
	if s, body := install("ftp://192.0.2.9:8080"); s != http.StatusBadRequest || body["message_code"] != "errors.server_url_invalid" {
		t.Fatalf("malformed url accepted: %d %v", s, body)
	}

	for _, route := range []string{"/nodes/ssh/probe", "/nodes/ssh/install"} {
		if code := remoteGateCall(t, a, http.MethodPost, route, "{}"); code != http.StatusUnauthorized {
			t.Fatalf("%s reachable without admin login: %d", route, code)
		}
	}
}

func hostOfURL(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("bad url %q: %v", raw, err)
	}
	return u.Hostname()
}

// The wizard reads server_url from this response, so the field name is a contract.
func TestSSHProbeResponseShape(t *testing.T) {
	data, err := json.Marshal(sshProbeResponse{
		Info:      remote.Info{Hostname: "pi-test", Fingerprint: "SHA256:test"},
		ServerURL: "http://192.168.0.16:8080",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"server_url":"http://192.168.0.16:8080"`, `"hostname":"pi-test"`, `"fingerprint":"SHA256:test"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("probe response missing %s: %s", want, data)
		}
	}
}

// The wizard pre-fills the address field from this endpoint before any token is
// issued, so a loopback answer would be the original bug.
func TestInstallInfoEndpoint(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	s, b := doJSON(t, "GET", base+"/nodes/install-info", nil)
	if s != http.StatusOK {
		t.Fatalf("install-info: %d %s", s, b)
	}
	got := mustJSON(t, b)
	if raw, ok := got["server_url"].(string); ok && raw != "" && isLoopbackHost(hostOfURL(t, raw)) {
		t.Fatalf("server_url is loopback: %q", raw)
	}
	if urls, ok := got["server_urls"].([]any); ok {
		for _, raw := range urls {
			if isLoopbackHost(hostOfURL(t, raw.(string))) {
				t.Fatalf("server_urls contains loopback: %v", urls)
			}
		}
	}
	if code := remoteGateCall(t, a, http.MethodGet, "/nodes/install-info", ""); code != http.StatusUnauthorized {
		t.Fatalf("install-info reachable without admin login: %d", code)
	}
}

// TestSSHInstallJobAwaitingAuthorization pins the machine-readable hand-off field: a
// finished install reports awaiting_authorization=true (the terminal registers but must
// be approved before it joins convergence), while running/failed jobs never set it.
func TestSSHInstallJobAwaitingAuthorization(t *testing.T) {
	j := newSSHInstallJob()
	if snap := j.snapshot(); snap["awaiting_authorization"] != false {
		t.Fatalf("running job = %v", snap["awaiting_authorization"])
	}
	j.finish(errors.New("boom"))
	if snap := j.snapshot(); snap["awaiting_authorization"] != false {
		t.Fatalf("failed job = %v", snap["awaiting_authorization"])
	}
	j2 := newSSHInstallJob()
	for _, s := range sshStages {
		j2.advance(s, "")
	}
	j2.finish(nil)
	snap := j2.snapshot()
	if snap["state"] != "done" || snap["awaiting_authorization"] != true {
		t.Fatalf("done job = %+v", snap)
	}
	raw, err := json.Marshal(snap)
	if err != nil || !strings.Contains(string(raw), `"awaiting_authorization":true`) {
		t.Fatalf("serialized snapshot = %s err=%v", raw, err)
	}
}
