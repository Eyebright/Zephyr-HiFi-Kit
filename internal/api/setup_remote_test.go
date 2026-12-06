package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// remoteConsole is a browser on another machine: a source address that is neither
// loopback nor on the private network, talking TLS, which is what the console redirect
// pushes it onto. It keeps its own cookie jar so a whole wizard run can be walked.
type remoteConsole struct {
	t       *testing.T
	a       *API
	addr    string
	origin  string
	cookies map[string]string
}

func newRemoteConsole(t *testing.T, a *API) *remoteConsole {
	t.Helper()
	return &remoteConsole{t: t, a: a, addr: "203.0.113.42:443", origin: "https://zephyr.example", cookies: map[string]string{}}
}

func (c *remoteConsole) call(method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, c.origin+"/api/v1"+path, strings.NewReader(body))
	r.RemoteAddr = c.addr
	r.TLS = &tls.ConnectionState{}
	r.Header.Set("Origin", c.origin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	c.a.mux.ServeHTTP(w, r)
	for _, sc := range w.Result().Cookies() {
		if sc.Value == "" {
			delete(c.cookies, sc.Name)
		} else {
			c.cookies[sc.Name] = sc.Value
		}
	}
	return w
}

// TestRemoteFirstSetupCreatesAndClosesAdmin covers the bootstrap itself: the first
// administrator is created from a remote browser, the session it returns is a normal
// administrator session, and the entry point closes behind it for every address.
func TestRemoteFirstSetupCreatesAndClosesAdmin(t *testing.T) {
	a := adminTestAPI(t)
	w := httptest.NewRecorder()
	a.settingsSession(w, adminRemoteRequest("GET", ""))
	before := mustJSON(t, w.Body.Bytes())
	if before["can_setup"] != true || before["secure_context"] != true || before["local"] != false ||
		before["authenticated"] != false || before["configured"] != false {
		t.Fatalf("remote session before setup: %s", w.Body.String())
	}
	req := adminRemoteRequest("POST", adminTestSetupBody)
	w = httptest.NewRecorder()
	a.setupSettingsAdmin(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("remote first setup: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatalf("remote setup cookie: %+v", cookies)
	}
	session := adminRemoteRequest("GET", "")
	session.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	a.settingsSession(w, session)
	after := mustJSON(t, w.Body.Bytes())
	if after["authenticated"] != true || after["configured"] != true || after["can_setup"] != false ||
		after["local"] != false || after["secure_context"] != true {
		t.Fatalf("remote session after setup: %s", w.Body.String())
	}
	// The remote session is the same key that opens the management tier, and an
	// anonymous remote request still does not.
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	w = httptest.NewRecorder()
	guard(w, session)
	if w.Code != 204 {
		t.Fatalf("remote admin session rejected: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	guard(w, adminRemoteRequest("POST", `{}`))
	if w.Code != 401 {
		t.Fatalf("anonymous remote accepted: %d", w.Code)
	}
	// Once it exists, nobody creates a second administrator - not from the network and
	// not sitting at the server's own keyboard.
	for _, late := range []*http.Request{
		adminRemoteRequest("POST", `{"password":"another-long-password","display_name":"Another"}`),
		adminTestRequest("POST", `{"password":"another-long-password","display_name":"Another"}`),
	} {
		w = httptest.NewRecorder()
		a.setupSettingsAdmin(w, late)
		if w.Code != http.StatusConflict || mustJSON(t, w.Body.Bytes())["message_code"] != "errors.settings_setup_unavailable" {
			t.Fatalf("setup reopened: %d %s", w.Code, w.Body.String())
		}
	}
	// Restarting over the same data directory keeps it closed.
	a.admin = newSettingsAdmin(a.cfg)
	w = httptest.NewRecorder()
	a.settingsSession(w, adminRemoteRequest("GET", ""))
	if restarted := mustJSON(t, w.Body.Bytes()); restarted["can_setup"] != false || restarted["configured"] != true {
		t.Fatalf("restart advertises setup: %s", w.Body.String())
	}
	w = httptest.NewRecorder()
	a.setupSettingsAdmin(w, adminRemoteRequest("POST", adminTestSetupBody))
	if w.Code != http.StatusConflict {
		t.Fatalf("restart allowed a second administrator: %d %s", w.Code, w.Body.String())
	}
}

// TestRemoteFirstSetupAttemptBudget verifies that the one open door is not free to hammer:
// valid creation attempts from one address are bounded, the bound is per address, malformed
// bodies cost nothing, and the window slides instead of locking the operator out for good.
func TestRemoteFirstSetupAttemptBudget(t *testing.T) {
	a, st := profileTestAPI(t)
	// A synthetic persistence failure short-circuits each attempt before the credential
	// work, so the budget is what this test measures rather than 600000 PBKDF2 rounds.
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_profile_insert BEFORE INSERT ON server_state
		WHEN NEW.key='settings.profile.v1' BEGIN SELECT RAISE(ABORT, 'synthetic insert failure'); END`); err != nil {
		t.Fatal(err)
	}
	from := func(addr string) *http.Request {
		r := adminRemoteRequest("POST", adminTestSetupBody)
		r.RemoteAddr = addr
		return r
	}
	for i := 0; i < settingsSetupPerAddress; i++ {
		w := httptest.NewRecorder()
		a.setupSettingsAdmin(w, from("192.0.2.20:1000"))
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("attempt %d: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	a.setupSettingsAdmin(w, from("192.0.2.20:1000"))
	body := mustJSON(t, w.Body.Bytes())
	if w.Code != http.StatusTooManyRequests || body["message_code"] != "errors.settings_setup_rate_limited" {
		t.Fatalf("per-address budget not enforced: %d %s", w.Code, w.Body.String())
	}
	if retry, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || retry < 1 || retry > int(settingsSetupWindow/time.Second) {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
	if a.admin.configured {
		t.Fatal("throttled attempt created credentials")
	}
	// Another address still gets its own budget, so one busy laptop cannot lock the rest of
	// the house out.
	for _, addr := range []string{"192.0.2.21:1000", "192.0.2.22:1000"} {
		for i := 0; i < settingsSetupPerAddress; i++ {
			w = httptest.NewRecorder()
			a.setupSettingsAdmin(w, from(addr))
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s attempt %d: %d %s", addr, i+1, w.Code, w.Body.String())
			}
		}
	}
	w = httptest.NewRecorder()
	a.setupSettingsAdmin(w, from("192.0.2.23:1000"))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("shared budget not enforced: %d %s", w.Code, w.Body.String())
	}
	// Rotating the source address does not buy a fresh budget: the shared window total is
	// what stops a client that changes its address, and the bookkeeping stays bounded.
	if n := len(a.admin.setupAttempts); n != 3 {
		t.Fatalf("attempt bookkeeping recorded %d addresses", n)
	}
	// Malformed bodies are cheap and must not consume what the real operator needs.
	for _, bad := range []string{`{"password":"short","display_name":"Admin"}`, `{"password":"` + adminTestPassword + `"}`, `null`} {
		r := adminRemoteRequest("POST", bad)
		r.RemoteAddr = "192.0.2.24:1000"
		w = httptest.NewRecorder()
		a.setupSettingsAdmin(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("invalid body %s: %d %s", bad, w.Code, w.Body.String())
		}
	}
	if n := len(a.admin.setupAttempts["192.0.2.24"]); n != 0 {
		t.Fatalf("malformed bodies spent the budget: %d", n)
	}
	// Once the window passes, the addresses that were spending it are free to try again.
	a.admin.now = func() time.Time { return time.Now().Add(settingsSetupWindow + time.Minute) }
	if _, err := st.DB.Exec(`DROP TRIGGER reject_profile_insert`); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	a.setupSettingsAdmin(w, from("192.0.2.20:1000"))
	if w.Code != http.StatusCreated {
		t.Fatalf("window did not slide: %d %s", w.Code, w.Body.String())
	}
	if !a.admin.configured {
		t.Fatal("window expiry did not create the administrator")
	}
}

// TestRemoteBrowserCompletesFirstRunChain walks every step the first-run wizard needs
// from a browser on another machine: sign in, name the space, advance the wizard, add a
// music folder, test and scan it, mint a terminal pairing token, approve a phone's play
// pairing - and proves each of them still requires the administrator session.
func TestRemoteBrowserCompletesFirstRunChain(t *testing.T) {
	_, _, dir, a := setupFullAPI(t, "dev")
	pairingGate(a)
	admin := newRemoteConsole(t, a)
	if w := admin.call("POST", "/nodes/token", `{"ttl_seconds":1800}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("management step without a session: %d %s", w.Code, w.Body.String())
	}
	login, err := json.Marshal(map[string]string{"password": adminTestLoopbackPassword})
	if err != nil {
		t.Fatal(err)
	}
	w := admin.call("POST", "/settings/login", string(login))
	if w.Code != http.StatusOK {
		t.Fatalf("remote login: %d %s", w.Code, w.Body.String())
	}
	issued := false
	for _, c := range w.Result().Cookies() {
		if c.Name == settingsCookie {
			issued = c.Secure && c.HttpOnly
		}
	}
	if !issued {
		t.Fatal("remote login issued an unsafe cookie")
	}
	w = admin.call("GET", "/settings/session", "")
	if s := mustJSON(t, w.Body.Bytes()); s["authenticated"] != true ||
		s["local"] != false || s["secure_context"] != true || s["can_setup"] != false || s["play"] != true {
		t.Fatalf("remote session: %s", w.Body.String())
	}
	// Wizard steps 1 and 2: the administrator's own name and the saved progress.
	if w := admin.call("PATCH", "/settings/profile", `{"display_name":"客厅"}`); w.Code != http.StatusOK {
		t.Fatalf("remote profile write: %d %s", w.Code, w.Body.String())
	}
	if w := admin.call("PATCH", "/settings/onboarding", `{"step":2,"complete":false}`); w.Code != http.StatusOK {
		t.Fatalf("remote onboarding write: %d %s", w.Code, w.Body.String())
	}
	if w := admin.call("PATCH", "/settings/language", `{"default_language":"zh-CN"}`); w.Code != http.StatusOK {
		t.Fatalf("remote language write: %d %s", w.Code, w.Body.String())
	}
	// The music folder: add it, prove it is readable, then index it.
	music := filepath.Join(dir, "remote-library")
	if err := os.MkdirAll(music, 0o755); err != nil {
		t.Fatal(err)
	}
	addBody, err := json.Marshal(map[string]any{"kind": "local", "path": music})
	if err != nil {
		t.Fatal(err)
	}
	w = admin.call("POST", "/mounts", string(addBody))
	if w.Code != http.StatusCreated {
		t.Fatalf("remote add source: %d %s", w.Code, w.Body.String())
	}
	id := mustJSON(t, w.Body.Bytes())["id"].(string)
	if w = admin.call("POST", "/mounts/"+id+"/test", ""); w.Code != http.StatusOK {
		t.Fatalf("remote test source: %d %s", w.Code, w.Body.String())
	}
	if w = admin.call("POST", "/mounts/"+id+"/scan?mode=full", ""); w.Code != http.StatusAccepted {
		t.Fatalf("remote scan trigger: %d %s", w.Code, w.Body.String())
	}
	if w = admin.call("PATCH", "/mounts/"+id, `{"kind":"local","share":"客厅曲库"}`); w.Code != http.StatusOK {
		t.Fatalf("remote rename source: %d %s", w.Code, w.Body.String())
	}
	// The terminal side of the wizard starts from a pairing token minted here.
	w = admin.call("POST", "/nodes/token", `{"ttl_seconds":1800}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("remote pairing token: %d %s", w.Code, w.Body.String())
	}
	if tok, ok := mustJSON(t, w.Body.Bytes())["token"].(string); !ok || tok == "" {
		t.Fatal("remote pairing token response has no token")
	}
	// The play gate: a phone asks from the LAN, the administrator approves from a browser
	// that is not sitting on the server.
	phone := newLANClient(t, a)
	code := phone.requestPairingCode(t)
	approve, err := json.Marshal(map[string]string{"code": code})
	if err != nil {
		t.Fatal(err)
	}
	if w = admin.call("POST", "/play/grants/approve", string(approve)); w.Code != http.StatusCreated {
		t.Fatalf("remote play approval: %d %s", w.Code, w.Body.String())
	}
	phone.awaitGrant(t)
	// None of it leaks to a remote browser that never signed in.
	anon := newRemoteConsole(t, a)
	for _, step := range []struct{ method, path, body string }{
		{"PATCH", "/settings/profile", `{"display_name":"Squatting"}`},
		{"PATCH", "/settings/onboarding", `{"step":1,"complete":false}`},
		{"PATCH", "/settings/language", `{"default_language":"en-US"}`},
		{"POST", "/mounts", string(addBody)},
		{"GET", "/mounts", ""},
		{"POST", "/mounts/" + id + "/scan", ""},
		{"POST", "/nodes/token", `{"ttl_seconds":1800}`},
		{"POST", "/play/grants/approve", `{"code":"000000"}`},
		{"GET", "/settings/maintenance", ""},
	} {
		if w = anon.call(step.method, step.path, step.body); w.Code != http.StatusUnauthorized {
			t.Fatalf("unguarded remote %s %s: %d %s", step.method, step.path, w.Code, w.Body.String())
		}
	}
}
