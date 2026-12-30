package api

import (
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/config"
	"hifihub/server/internal/secure"
)

const adminNewPassword = "replacement-password-9999"

// securityTestAPI wires the two console-security routes the way main.go does: the
// mux is the network entry point and the socket handler is that same mux marked as
// the local channel. Sharing one API keeps the credential and the session map
// identical across both transports, so a bypass cannot pass by accident.
func securityTestAPI(t *testing.T) (network, socket http.Handler, a *API) {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir()}
	a = &API{cfg: cfg, admin: newSettingsAdmin(cfg), mux: http.NewServeMux()}
	a.adminScope("GET /api/v1/settings/tls", a.settingsTLS)
	a.adminScope("POST /api/v1/settings/password", a.changeSettingsAdmin)
	return a.mux, LocalAdminChannel(a.mux), a
}

// securityDo performs a request against one of the two entry points, carrying the
// caller's session cookie so a multi-step flow reads like the CLI's.
func securityDo(t *testing.T, h http.Handler, method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	r := adminTestRequest(method, body)
	r.URL.Path = path
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// credentialMatches derives a candidate password with the stored parameters, which
// is how a test proves a rotation landed without reading the secret file itself.
func credentialMatches(t *testing.T, a *API, password string) bool {
	t.Helper()
	a.admin.mu.Lock()
	defer a.admin.mu.Unlock()
	if len(a.admin.password.Salt) != 32 {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, password, a.admin.password.Salt, a.admin.password.Iterations, 32)
	return err == nil && subtle.ConstantTimeCompare(derived, a.admin.password.Hash) == 1
}

// sessionToken mints a second live session directly, standing in for a browser that
// signed in before the credential was rotated.
func sessionToken(t *testing.T, a *API) string {
	t.Helper()
	w := httptest.NewRecorder()
	r := adminTestRequest(http.MethodGet, "")
	if err := a.admin.issueSession(w, r); err != nil {
		t.Fatal(err)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == settingsCookie {
			return c.Value
		}
	}
	t.Fatal("no session issued")
	return ""
}

func TestConsoleTLSInfoIsPublicFactsOnly(t *testing.T) {
	network, _, a := securityTestAPI(t)
	cookie := adminTestSetup(t, a)
	cert, err := secure.LoadOrGenerate(a.cfg.DataDir, []string{"hifi-nas"}, nil, time.Now())
	if err != nil {
		t.Fatalf("generate leaf: %v", err)
	}
	a.SetConsoleTLS(cert)
	w := securityDo(t, network, http.MethodGet, "/api/v1/settings/tls", "", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["fingerprint"] != cert.Fingerprint || out["source"] != "generated" || out["self_signed"] != true {
		t.Fatalf("body = %v", out)
	}
	if out["expiring_soon"] != false {
		t.Fatalf("a fresh leaf must not be flagged: %v", out["expiring_soon"])
	}
	var haveNAS bool
	for _, s := range out["sans"].([]any) {
		haveNAS = haveNAS || s == "hifi-nas"
	}
	if !haveNAS {
		t.Fatalf("sans = %v, must include the hostname the user types", out["sans"])
	}
	// live_urls is the contract the console leans on after the host's address
	// moves: an array of reachable https URLs (possibly empty on a headless box
	// with no LAN interface), never a bare host list.
	live, ok := out["live_urls"].([]any)
	if !ok {
		t.Fatalf("live_urls = %T, must be an array", out["live_urls"])
	}
	for _, u := range live {
		s, _ := u.(string)
		if !strings.HasPrefix(s, "https://") {
			t.Fatalf("live_urls entry %q must be an https URL", s)
		}
	}
	// The private half must never cross the API, only the facts a user compares
	// against the browser warning.
	for _, leak := range []string{"PRIVATE KEY", "private_key", "BEGIN CERTIFICATE"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Fatalf("tls info leaked %q", leak)
		}
	}
	// An anonymous caller gets nothing, so the route really sits in the admin tier.
	if w := securityDo(t, network, http.MethodGet, "/api/v1/settings/tls", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", w.Code)
	}
}

func TestConsoleTLSInfoWithoutListener(t *testing.T) {
	network, _, a := securityTestAPI(t)
	cookie := adminTestSetup(t, a)
	w := securityDo(t, network, http.MethodGet, "/api/v1/settings/tls", "", cookie)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "settings_tls_unavailable") {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
}

func TestPasswordChangeRequiresCurrentOffTheSocket(t *testing.T) {
	network, _, a := securityTestAPI(t)
	cookie := adminTestSetup(t, a)

	w := securityDo(t, network, http.MethodPost, "/api/v1/settings/password", `{"password":"`+adminNewPassword+`"}`, cookie)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "settings_current_password_required") {
		t.Fatalf("missing current: status = %d %s", w.Code, w.Body.String())
	}

	w = securityDo(t, network, http.MethodPost, "/api/v1/settings/password",
		`{"current_password":"wrong-password-123456","password":"`+adminNewPassword+`"}`, cookie)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "settings_password_incorrect") {
		t.Fatalf("wrong current: status = %d %s", w.Code, w.Body.String())
	}
	// The counter the login path uses applies here too, so a scripted guesser stalls.
	w = securityDo(t, network, http.MethodPost, "/api/v1/settings/password",
		`{"current_password":"wrong-password-123456","password":"`+adminNewPassword+`"}`, cookie)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second wrong current: status = %d, want 429", w.Code)
	}
	if credentialMatches(t, a, adminNewPassword) {
		t.Fatal("a rejected change rotated the credential")
	}

	// Clearing the throttle window is what a real operator waits for; advance the
	// clock instead of sleeping on an exponential backoff.
	a.admin.mu.Lock()
	a.admin.nextAttempt = time.Time{}
	a.admin.mu.Unlock()
	w = securityDo(t, network, http.MethodPost, "/api/v1/settings/password",
		`{"current_password":"`+adminTestPassword+`","password":"`+adminNewPassword+`"}`, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("correct current: status = %d %s", w.Code, w.Body.String())
	}
	if !credentialMatches(t, a, adminNewPassword) || credentialMatches(t, a, adminTestPassword) {
		t.Fatal("credential did not rotate")
	}
	// The caller keeps its own session, or a CLI loses the channel it reports over.
	// 503 is the expected body here (no leaf is attached in this test); reaching it
	// at all is the proof the session survived.
	if w := securityDo(t, network, http.MethodGet, "/api/v1/settings/tls", "", cookie); w.Code == http.StatusUnauthorized {
		t.Fatalf("caller session was dropped by its own change: %s", w.Body.String())
	}
}

func TestPasswordChangeRevokesOtherSessions(t *testing.T) {
	network, _, a := securityTestAPI(t)
	first := adminTestSetup(t, a)
	other := &http.Cookie{Name: settingsCookie, Value: sessionToken(t, a)}
	w := securityDo(t, network, http.MethodPost, "/api/v1/settings/password",
		`{"current_password":"`+adminTestPassword+`","password":"`+adminNewPassword+`"}`, first)
	if w.Code != http.StatusOK {
		t.Fatalf("change: status = %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["sessions_revoked"] != float64(1) {
		t.Fatalf("sessions_revoked = %v, want exactly the other session", out["sessions_revoked"])
	}
	if w := securityDo(t, network, http.MethodGet, "/api/v1/settings/tls", "", other); w.Code != http.StatusUnauthorized {
		t.Fatalf("stale session status = %d, want 401", w.Code)
	}
}

func TestPasswordResetOverTheSocketNeedsNoCurrent(t *testing.T) {
	network, socket, a := securityTestAPI(t)
	cookie := adminTestSetup(t, a)
	w := securityDo(t, socket, http.MethodPost, "/api/v1/settings/password", `{"password":"`+adminNewPassword+`"}`, cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("socket reset: status = %d %s", w.Code, w.Body.String())
	}
	if credentialMatches(t, a, adminTestPassword) || !credentialMatches(t, a, adminNewPassword) {
		t.Fatal("socket reset did not replace the credential")
	}
	// The identical request on the network listener must be refused: the mark lives
	// in the context, so 127.0.0.1 over TCP cannot borrow the socket's privilege.
	if w := securityDo(t, network, http.MethodPost, "/api/v1/settings/password", `{"password":"another-password-7777"}`, cookie); w.Code != http.StatusBadRequest {
		t.Fatalf("cleartext bypass status = %d %s, want the current password demanded", w.Code, w.Body.String())
	}
	if credentialMatches(t, a, "another-password-7777") {
		t.Fatal("the network listener honoured a local-channel reset")
	}
}

// TestAdminLoginOverCleartextLAN pins HIFIHUB_ADMIN_ALLOW_HTTP, which config.Load
// ships on: a private-network browser signs in over cleartext and gets a cookie the
// transport can actually carry, while a public address never reaches the credential.
// Switching the flag off returns every non-loopback cleartext request to the refusal.
func TestAdminLoginOverCleartextLAN(t *testing.T) {
	a := adminTestAPI(t)
	cookie := adminTestSetup(t, a)
	cleartextLogin := func(remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://192.168.0.30:8080/api/v1/settings/login",
			strings.NewReader(`{"password":"`+adminTestPassword+`"}`))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://192.168.0.30:8080")
		w := httptest.NewRecorder()
		a.loginSettingsAdmin(w, r)
		return w
	}
	// adminTestAPI builds the struct directly, where the zero value is the strict one.
	if w := cleartextLogin("192.168.0.30:50000"); w.Code != http.StatusForbidden ||
		!strings.Contains(w.Body.String(), "settings_secure_context_required") {
		t.Fatalf("cleartext management with the flag off: %d %s", w.Code, w.Body.String())
	}
	a.admin.access.adminHTTP.Store(true)

	w := cleartextLogin("192.168.0.30:50000")
	if w.Code != http.StatusOK {
		t.Fatalf("LAN cleartext login: %d %s", w.Code, w.Body.String())
	}
	var session *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == settingsCookie {
			session = c
		}
	}
	if session == nil {
		t.Fatal("cleartext login issued no session")
	}
	if session.Secure {
		t.Fatal("a Secure cookie is dropped by the browser over cleartext, so login would silently fail")
	}
	if !session.HttpOnly || session.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session flags = %+v, must stay HttpOnly and SameSite=Strict", session)
	}
	// Reads use the same gate, so the new session has to survive one.
	if !a.admin.authenticated(httptest.NewRecorder(), cleartextRequest(session, "192.168.0.30:50000")) {
		t.Fatal("LAN cleartext session was not accepted for a management read")
	}
	// The peer address, not the Host header, decides: an internet-facing source is
	// refused with the flag on exactly as with it off.
	if w := cleartextLogin("192.0.2.10:50000"); w.Code != http.StatusForbidden {
		t.Fatalf("internet cleartext login: %d %s", w.Code, w.Body.String())
	}
	if a.admin.authenticated(httptest.NewRecorder(), cleartextRequest(cookie, "192.0.2.10:50000")) {
		t.Fatal("a loopback-issued session replayed from the internet was accepted")
	}
	a.admin.access.adminHTTP.Store(false)
	if a.admin.authenticated(httptest.NewRecorder(), cleartextRequest(session, "192.168.0.30:50000")) {
		t.Fatal("the LAN session outlived the flag that issued it")
	}
}

func cleartextRequest(cookie *http.Cookie, remote string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://192.168.0.30:8080/api/v1/settings/session", nil)
	r.RemoteAddr = remote
	r.Header.Set("Origin", "http://192.168.0.30:8080")
	r.AddCookie(cookie)
	return r
}

func TestPasswordChangeValidationAndAtomicity(t *testing.T) {
	network, _, a := securityTestAPI(t)
	cookie := adminTestSetup(t, a)
	for _, body := range []string{
		`{"current_password":"` + adminTestPassword + `","password":"short"}`,
		`{"current_password":"` + adminTestPassword + `","password":"短"}`,
		`{"current_password":"` + adminTestPassword + `","password":"` + strings.Repeat("a", 12) + `","junk":1}`,
		`{"current_password":"` + adminTestPassword + `","password":` + `"` + strings.Repeat("a", 40) + `"`,
	} {
		if w := securityDo(t, network, http.MethodPost, "/api/v1/settings/password", body, cookie); w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400 (%s)", body, w.Code, w.Body.String())
		}
	}
	// The credential file keeps the owner-only mode the loader insists on, and the
	// atomic replace leaves no staging file a later boot could misread.
	path := filepath.Join(a.cfg.DataDir, "settings-admin.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("credential mode = %o", info.Mode().Perm())
	}
	if _, err := os.Stat(path + ".new"); !os.IsNotExist(err) {
		t.Fatalf("temp credential left behind: %v", err)
	}
}
