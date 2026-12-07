package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/config"
	"hifihub/server/internal/library"
	"hifihub/server/internal/secure"
	"hifihub/server/internal/store"
)

const settingsAccessTestPath = "/api/v1/settings/access"
const accessTestDB = "access-test.db"

// accessTestRestart closes the database and opens the same file again, which is how a
// service restart reaches a stored row.
func accessTestRestart(t *testing.T, dataDir string, st *store.Store) *store.Store {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := store.Open(filepath.Join(dataDir, accessTestDB))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	return next
}

// accessTestAPI builds an installed server whose three access switches still come from the
// environment, the way a boot leaves them before anybody has touched the card. A persistent
// one also gets a library, so a PATCH has somewhere to prove it writes.
//
// LANAdmin stays off in these seeds on purpose: with the free-LAN-admin grant removed,
// pairing is the only thing standing between a neighbour and the play tier, which is what
// the switch is supposed to demonstrably change.
func accessTestAPI(t *testing.T, persistent bool, seed config.Config) (*API, *store.Store) {
	t.Helper()
	cfg := seed
	cfg.DataDir = t.TempDir()
	var st *store.Store
	var lib *library.Service
	if persistent {
		var err error
		st, err = store.Open(filepath.Join(cfg.DataDir, accessTestDB))
		if err != nil {
			t.Fatal(err)
		}
		opened := st
		t.Cleanup(func() { _ = opened.Close() })
		lib = library.New(st, nil, "", "")
	}
	return New(cfg, Deps{Library: lib}), st
}

func accessTestRequest(method, body string, cookie *http.Cookie) *http.Request {
	r := adminTestRequest(method, body)
	r.URL.Path = settingsAccessTestPath
	r.RequestURI = r.URL.RequestURI()
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

func accessTestCall(a *API, method, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, accessTestRequest(method, body, cookie))
	return w
}

// accessTestResponse decodes a successful reply and checks the shape the card depends on:
// three switches, whether a redirect could work at all, and whether a row backs them.
func accessTestResponse(t *testing.T, w *httptest.ResponseRecorder) (library.AccessFlags, map[string]any) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("access status = %d: %s", w.Code, w.Body.String())
	}
	var flags library.AccessFlags
	if err := json.Unmarshal(w.Body.Bytes(), &flags); err != nil {
		t.Fatalf("access payload: %s", w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body) != 5 {
		t.Fatalf("access response shape: %s", w.Body.String())
	}
	return flags, body
}

func assertAccessFailure(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	body := errorBody(t, w, status)
	if w.Header().Get("Cache-Control") != "no-store" || body["code"] != code ||
		body["message_code"] != "errors."+code {
		t.Fatalf("access failure envelope: %d %s", w.Code, w.Body.String())
	}
}

// The switches report what the process is doing right now, not what a restart would do, so
// a PATCH has to move the guard and the read in the same breath.
func TestSettingsAccessPlayPairingIsLive(t *testing.T) {
	a, _ := accessTestAPI(t, false, config.Config{AdminAllowHTTP: true})
	cookie := adminTestSetup(t, a)
	flags, body := accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if flags != (library.AccessFlags{AdminHTTP: true}) || body["stored"] != false || body["https_enabled"] != false {
		t.Fatalf("seeded access = %+v %v, want cleartext management only", flags, body)
	}
	lan := func() int {
		return a.requestScope(lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false))
	}
	if lan() != scopePlay {
		t.Fatalf("lan play scope = %d, want the pairing-free play tier", lan())
	}
	flags, body = accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"play_pairing":true}`, cookie))
	if flags != (library.AccessFlags{PlayPairing: true, AdminHTTP: true}) || body["stored"] != false {
		t.Fatalf("after pairing on: %+v %v", flags, body)
	}
	// No restart, no re-login: the same process now refuses the neighbour.
	if lan() != scopeNone {
		t.Fatalf("lan play scope with pairing on = %d, want none", lan())
	}
	if _, body := accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"play_pairing":false}`, cookie)); body["play_pairing"] != false {
		t.Fatal("the pairing switch stopped being live once turned back off")
	}
	if lan() != scopePlay {
		t.Fatalf("lan play scope after restoring = %d, want the play tier", lan())
	}
}

// Flipping the cleartext gate closes the management door for a private address while the
// host's own channel keeps working, which is the fallback the card promises: an operator who
// locks the LAN out of cleartext management can still undo it from the server itself.
func TestSettingsAccessCleartextManagementIsLive(t *testing.T) {
	a, _ := accessTestAPI(t, false, config.Config{AdminAllowHTTP: true, LANAdmin: true})
	cookie := adminTestSetup(t, a)
	cleartext := lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	allow := func() int {
		w := httptest.NewRecorder()
		guard(w, cleartext)
		return w.Code
	}
	if allow() != http.StatusNoContent {
		t.Fatal("cleartext lan management refused while the switch is on")
	}
	if flags, _ := accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"admin_http":false}`, cookie)); flags.AdminHTTP {
		t.Fatalf("the reply still claims cleartext is allowed: %+v", flags)
	}
	w := httptest.NewRecorder()
	guard(w, cleartext)
	assertAccessFailure(t, w, http.StatusForbidden, "settings_secure_context_required")
	// The host's own loopback session survives, so the console can put the switch back.
	if got := accessTestCall(a, http.MethodGet, "", cookie); got.Code != http.StatusOK {
		t.Fatalf("loopback management after cleartext off = %d, want it still reachable", got.Code)
	}
	if flags, _ := accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"admin_http":true}`, cookie)); !flags.AdminHTTP {
		t.Fatalf("cleartext restored = %+v", flags)
	}
	if allow() != http.StatusNoContent {
		t.Fatalf("cleartext lan management after restoring = %d, want allowed", allow())
	}
}

func TestSettingsAccessRequiresASwitch(t *testing.T) {
	a, _ := accessTestAPI(t, false, config.Config{AdminAllowHTTP: true})
	cookie := adminTestSetup(t, a)
	for _, tc := range []struct{ name, body, code string }{
		{"not json", `{"play_pairing":`, "settings_access_invalid"},
		{"wrong type", `{"play_pairing":"yes"}`, "settings_access_invalid"},
		{"empty", `{}`, "settings_access_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := a.accessSnapshot()
			assertAccessFailure(t, accessTestCall(a, http.MethodPatch, tc.body, cookie), http.StatusBadRequest, tc.code)
			if a.accessSnapshot() != before {
				t.Fatalf("a refused write moved the gates from %+v to %+v", before, a.accessSnapshot())
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		want   int
	}{
		{"anonymous", func(r *http.Request) { r.Header.Del("Cookie") }, http.StatusUnauthorized},
		{"invalid-session", func(r *http.Request) { r.Header.Set("Cookie", settingsCookie+"=invalid") }, http.StatusUnauthorized},
	} {
		r := accessTestRequest(http.MethodPatch, `{"play_pairing":true}`, cookie)
		tc.change(r)
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("access guard %s = %d, want %d", tc.name, w.Code, tc.want)
		}
		if a.accessSnapshot().PlayPairing {
			t.Fatalf("an unauthenticated %s changed the gates", tc.name)
		}
	}
}

// A redirect is only a control when something is listening on the other side, so the
// answer follows the TLS listener rather than the request.
func TestSettingsAccessRedirectNeedsALiveListener(t *testing.T) {
	a, _ := accessTestAPI(t, false, config.Config{AdminAllowHTTP: true})
	cookie := adminTestSetup(t, a)
	_, body := accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if body["https_enabled"] != false {
		t.Fatalf("https_enabled = %v on a cleartext-only host", body["https_enabled"])
	}
	before := a.accessSnapshot()
	assertAccessFailure(t, accessTestCall(a, http.MethodPatch, `{"redirect_https":true}`, cookie),
		http.StatusConflict, "settings_access_redirect_unavailable")
	if a.accessSnapshot() != before {
		t.Fatalf("a refused redirect changed the gates to %+v", a.accessSnapshot())
	}
	// With the HTTPS listener actually served, the same PATCH succeeds and the cleartext
	// middleware stops asking.
	a.cfg.HTTPSEnabled = true
	a.cfg.HTTPSAddr = ":443"
	cert, err := secure.LoadOrGenerate(a.cfg.DataDir, []string{"hifi-nas"}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.SetConsoleTLS(cert)
	if !a.httpsRedirectAvailable() {
		t.Fatal("the certificate did not make the redirect available")
	}
	flags, body := accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if body["https_enabled"] != true || flags.Redirect {
		t.Fatalf("available but still off: %+v %v", flags, body)
	}
	flags, _ = accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"redirect_https":true}`, cookie))
	if !flags.Redirect || !a.HTTPSRedirectEnabled() {
		t.Fatalf("redirect flag = %+v, live = %v", flags, a.HTTPSRedirectEnabled())
	}
	flags, _ = accessTestResponse(t, accessTestCall(a, http.MethodPatch, `{"redirect_https":false}`, cookie))
	if flags.Redirect || a.HTTPSRedirectEnabled() {
		t.Fatal("the switch stopped being live once turned back off")
	}
}

// A stored row wins over the environment, including across a restart; a row this build
// cannot read leaves the boot values alone rather than inventing a safe default.
func TestSettingsAccessSurvivesRestart(t *testing.T) {
	a, st := accessTestAPI(t, true, config.Config{AdminAllowHTTP: true})
	cookie := adminTestSetup(t, a)
	_, body := accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if body["stored"] != false {
		t.Fatalf("a fresh server already reports a stored row: %v", body)
	}
	flags, body := accessTestResponse(t, accessTestCall(a, http.MethodPatch,
		`{"play_pairing":true,"admin_http":false}`, cookie))
	if body["stored"] != true || flags != (library.AccessFlags{PlayPairing: true}) {
		t.Fatalf("after the write: %+v %v", flags, body)
	}
	st = accessTestRestart(t, a.cfg.DataDir, st)
	// The boot environment says the opposite of what the operator chose; the row wins.
	a = New(config.Config{DataDir: a.cfg.DataDir, PlayPairing: false, AdminAllowHTTP: true},
		Deps{Library: library.New(st, nil, "", "")})
	cookie = profileTestLogin(t, a)
	flags, body = accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if flags != (library.AccessFlags{PlayPairing: true}) || body["stored"] != true {
		t.Fatalf("after restart: %+v %v", flags, body)
	}
	if got := a.requestScope(lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)); got != scopeNone {
		t.Fatalf("restart lost the pairing gate: scope = %d", got)
	}
	w := httptest.NewRecorder()
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })(w,
		lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false))
	if w.Code != http.StatusForbidden {
		t.Fatalf("restart lost the cleartext gate: %d", w.Code)
	}
	// A row this build cannot parse must not silently unlock anything: the environment the
	// process booted with stays in charge.
	if _, err := st.DB.Exec(`UPDATE server_state SET value='not json' WHERE key='settings.access.v1'`); err != nil {
		t.Fatal(err)
	}
	a = New(config.Config{DataDir: a.cfg.DataDir, PlayPairing: true, AdminAllowHTTP: true}, Deps{Library: library.New(st, nil, "", "")})
	cookie = profileTestLogin(t, a)
	flags, body = accessTestResponse(t, accessTestCall(a, http.MethodGet, "", cookie))
	if flags != (library.AccessFlags{PlayPairing: true, AdminHTTP: true}) || body["stored"] != false {
		t.Fatalf("a corrupt row changed the gates: %+v %v", flags, body)
	}
}
