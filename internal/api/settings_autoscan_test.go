package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/store"
)

const settingsAutoScanTestPath = "/api/v1/settings/autoscan"

func autoscanTestAPI(t *testing.T, persistent bool) (*API, *store.Store) {
	t.Helper()
	var a *API
	var st *store.Store
	if persistent {
		a, st = profileTestAPI(t)
	} else {
		a = adminTestAPI(t)
	}
	return New(a.cfg, Deps{Library: a.lib}), st
}

func autoscanTestRequest(method, body string, cookie *http.Cookie) *http.Request {
	r := adminTestRequest(method, body)
	r.URL.Path = settingsAutoScanTestPath
	r.RequestURI = r.URL.RequestURI()
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

func autoscanTestCall(a *API, method, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, autoscanTestRequest(method, body, cookie))
	return w
}

func assertAutoScanResponse(t *testing.T, w *httptest.ResponseRecorder, enabled bool, minutes int, source string) {
	t.Helper()
	var state library.AutoScanState
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatalf("autoscan payload: %d %s", w.Code, w.Body.String())
	}
	if w.Code != http.StatusOK || state != (library.AutoScanState{Enabled: enabled, IntervalMinutes: minutes, Source: source}) ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("autoscan response: %d %s cache=%q, want enabled=%v %d from %s",
			w.Code, w.Body.String(), w.Header().Get("Cache-Control"), enabled, minutes, source)
	}
}

func assertAutoScanFailure(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	body := errorBody(t, w, status)
	if w.Header().Get("Cache-Control") != "no-store" || body["code"] != code ||
		body["message_code"] != "errors."+code || body["message"] != body["error"] {
		t.Fatalf("autoscan failure envelope: %d %s", w.Code, w.Body.String())
	}
}

func TestSettingsAutoScanAdminOnly(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "sqlite"}[persistent], func(t *testing.T) {
			a, _ := autoscanTestAPI(t, persistent)
			// A read-only console visitor must not learn the server's scan policy.
			assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", nil), http.StatusUnauthorized, "settings_login_required")
			assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":5}`, nil),
				http.StatusUnauthorized, "settings_login_required")
			if w := autoscanTestCall(a, "PATCH", `{"interval_minutes":5}`, &http.Cookie{Name: settingsCookie, Value: "invalid"}); w.Code != http.StatusUnauthorized {
				t.Fatalf("invalid session accepted: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestSettingsAutoScanReadSaveAndReset(t *testing.T) {
	a, _ := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	// Nothing stored yet: the environment default is what the console shows.
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 30, "config")
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":5}`, cookie), true, 5, "settings")
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 5, "settings")
	// Saving only the switch leaves the stored interval alone.
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"enabled":false}`, cookie), false, 5, "settings")
	// The scheduler re-reads the same row the console wrote, so a restart-free save
	// is already the value the running loop will time against.
	opts, err := a.lib.ResolveAutoScan()
	if err != nil || opts.Enabled || opts.Interval != 5*time.Minute {
		t.Fatalf("hot value not visible to the scheduler: %+v %v", opts, err)
	}
	assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"reset":false}`, cookie), http.StatusBadRequest, "settings_autoscan_invalid")
	assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"reset":true,"enabled":true}`, cookie), http.StatusBadRequest, "settings_autoscan_invalid")
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"reset":true}`, cookie), true, 30, "config")
	if opts, err = a.lib.ResolveAutoScan(); err != nil || !opts.Enabled || opts.Interval != 30*time.Minute {
		t.Fatalf("reset did not return to the startup configuration: %+v %v", opts, err)
	}
	// The reset deleted the row instead of writing the defaults into it, so the
	// environment stays authoritative for a later restart too.
	if got, err := a.lib.GetAutoScan(); err != nil || got.Source != "config" {
		t.Fatalf("stored override survived the reset: %+v %v", got, err)
	}
	// A later save still wins over the environment.
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"enabled":true,"interval_minutes":240}`, cookie), true, 240, "settings")
}

func TestSettingsAutoScanSurvivesRestart(t *testing.T) {
	a, st := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"enabled":false,"interval_minutes":12}`, cookie), false, 12, "settings")
	a, st = profileTestRestart(t, a, st)
	a = New(a.cfg, Deps{Library: a.lib})
	if w := autoscanTestCall(a, "PATCH", `{"interval_minutes":1}`, cookie); w.Code != http.StatusUnauthorized {
		t.Fatal("restart kept an old administrator session", w.Code)
	}
	cookie = profileTestLogin(t, a)
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), false, 12, "settings")
	// A process restart with a different environment default must not resurrect the
	// value the operator overrode in the console.
	a.lib.SetAutoScanDefaults(library.AutoScanOptions{Enabled: true, Interval: 90 * time.Minute})
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), false, 12, "settings")
}

func TestSettingsAutoScanStrictValidation(t *testing.T) {
	a, _ := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":7}`, cookie), true, 7, "settings")
	unchanged := func(t *testing.T) {
		t.Helper()
		assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 7, "settings")
		if got := profileTestGet(t, a); got.DisplayName != adminTestDisplayName || got.OnboardingStep != 2 {
			t.Fatalf("rejected autoscan save changed the profile: %+v", got)
		}
	}
	// A document that changes no field is a request error, not a silent no-op.
	for _, body := range []string{`{}`, `{"enabled":null}`, `{"interval_minutes":null}`, `{"enabled":null,"interval_minutes":null}`} {
		assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", body, cookie), http.StatusBadRequest, "settings_autoscan_required")
		unchanged(t)
	}
	for _, body := range []string{
		``, `null`, `[]`, `"7"`, `{"interval_minutes":"7"}`, `{"interval_minutes":7.5}`, `{"interval_minutes":true}`,
		`{"interval_minutes":0}`, `{"interval_minutes":-1}`, `{"interval_minutes":43201}`, `{"interval_minutes":1 << 40}`,
		`{"enabled":true,"interval_minutes":7,"extra":1}`, `{"INTERVAL_MINUTES":7}`, `{"Interval_minutes":7}`,
		`{"interval_minutes":7,"interval_minutes":8}`, `{"reset":false}`, `{"reset":true,"enabled":true}`,
		`{"reset":true,"interval_minutes":9}`, `{"interval_minutes":7} trailing`, `{"interval_minutes":7"}`,
		`{"interval_minutes":"` + strings.Repeat("9", 8192) + `"}`,
		`{"interval_minutes":"` + string([]byte{0xff}) + `"}`,
	} {
		assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", body, cookie), http.StatusBadRequest, "settings_autoscan_invalid")
		unchanged(t)
	}
}

func TestSettingsAutoScanMutationSecurity(t *testing.T) {
	a, _ := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		want   int
	}{
		{"anonymous", func(r *http.Request) { r.Header.Del("Cookie") }, 401},
		{"invalid-session", func(r *http.Request) { r.Header.Set("Cookie", settingsCookie+"=invalid") }, 401},
		{"cross-origin", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, 403},
		{"missing-origin", func(r *http.Request) { r.Header.Del("Origin") }, 403},
		{"null-origin", func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
		{"cross-site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"same-site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") }, 403},
		{"remote-http", func(r *http.Request) {
			r.RemoteAddr = "192.0.2.4:1234"
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("Forwarded", "for=127.0.0.1;proto=https")
		}, 403},
		{"loopback-rebinding", func(r *http.Request) {
			r.Host = "evil.example"
			r.Header.Set("Origin", "http://evil.example")
		}, 403},
		{"form", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{"read-anonymous", func(r *http.Request) { r.Header.Del("Cookie") }, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			method, body := "PATCH", `{"interval_minutes":5}`
			if strings.HasPrefix(tc.name, "read") {
				method, body = "GET", ""
			}
			r := autoscanTestRequest(method, body, cookie)
			tc.change(r)
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("autoscan guard %s: %d %s", tc.name, w.Code, w.Body.String())
			}
			assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 30, "config")
		})
	}
	// A real same-origin HTTPS request from the LAN is allowed.
	r := autoscanTestRequest("PATCH", `{"interval_minutes":5}`, cookie)
	r.TLS = &tls.ConnectionState{}
	r.RemoteAddr, r.Host = "192.0.2.4:1234", "music.example"
	r.Header.Set("Origin", "https://music.example")
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	assertAutoScanResponse(t, w, true, 5, "settings")
	a.admin.now = func() time.Time { return time.Now().Add(settingsSessionTTL + time.Minute) }
	assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":9}`, cookie), http.StatusUnauthorized, "settings_login_required")
	assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", cookie), http.StatusUnauthorized, "settings_login_required")
	// An expired session cannot even read the policy, and the rejected write left
	// the stored value intact.
	if got, err := a.lib.GetAutoScan(); err != nil || got != (library.AutoScanState{Enabled: true, IntervalMinutes: 5, Source: "settings"}) {
		t.Fatalf("expired-session write changed the stored setting: %+v %v", got, err)
	}
}

func TestSettingsAutoScanNilLibraryIsUnavailable(t *testing.T) {
	// An API without the library service has no scheduler to configure; the console
	// must see a clear 503 rather than a success it cannot rely on.
	a, _ := autoscanTestAPI(t, false)
	cookie := adminTestSetup(t, a)
	assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", cookie), http.StatusServiceUnavailable, "settings_autoscan_unavailable")
	assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":5}`, cookie), http.StatusServiceUnavailable, "settings_autoscan_unavailable")
	assertAutoScanFailure(t, autoscanTestCall(a, "PATCH", `{"reset":true}`, cookie), http.StatusServiceUnavailable, "settings_autoscan_unavailable")
}

func TestSettingsAutoScanStorageFailures(t *testing.T) {
	for _, mode := range []string{"corrupt", "closed", "missing-table", "insert", "update"} {
		t.Run(mode, func(t *testing.T) {
			a, st := autoscanTestAPI(t, true)
			cookie := adminTestSetup(t, a)
			want := library.AutoScanState{Enabled: true, IntervalMinutes: 30, Source: "config"}
			switch mode {
			case "corrupt":
				if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('library.autoscan.v1','{"enabled":"yes"}')`); err != nil {
					t.Fatal(err)
				}
				want = library.AutoScanState{}
			case "closed":
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
				want = library.AutoScanState{}
			case "missing-table":
				if _, err := st.DB.Exec(`DROP TABLE server_state`); err != nil {
					t.Fatal(err)
				}
				want = library.AutoScanState{}
			case "insert":
				if _, err := st.DB.Exec(`CREATE TRIGGER reject_autoscan_insert BEFORE INSERT ON server_state
					WHEN NEW.key='library.autoscan.v1' BEGIN SELECT RAISE(ABORT, 'synthetic insert failure'); END`); err != nil {
					t.Fatal(err)
				}
			case "update":
				assertAutoScanResponse(t, autoscanTestCall(a, "PATCH", `{"interval_minutes":11}`, cookie), true, 11, "settings")
				want = library.AutoScanState{Enabled: true, IntervalMinutes: 11, Source: "settings"}
				if _, err := st.DB.Exec(`CREATE TRIGGER reject_autoscan_update BEFORE UPDATE ON server_state
					WHEN NEW.key='library.autoscan.v1' AND NEW.value<>OLD.value
					BEGIN SELECT RAISE(ABORT, 'synthetic update failure'); END`); err != nil {
					t.Fatal(err)
				}
			}
			// A failure must never be hidden behind an in-memory fallback: the console
			// sees 503 and the last stored value keeps governing the scheduler.
			w := autoscanTestCall(a, "PATCH", `{"interval_minutes":5}`, cookie)
			if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "synthetic") {
				t.Fatalf("save failure hidden/leaked: %d %s", w.Code, w.Body.String())
			}
			w = autoscanTestCall(a, "GET", "", cookie)
			if want == (library.AutoScanState{}) {
				if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "synthetic") {
					t.Fatalf("read failure returned defaults/leaked: %d %s", w.Code, w.Body.String())
				}
				return
			}
			assertAutoScanResponse(t, w, want.Enabled, want.IntervalMinutes, want.Source)
			opts, err := a.lib.ResolveAutoScan()
			if err != nil || opts.Interval != time.Duration(want.IntervalMinutes)*time.Minute {
				t.Fatalf("storage failure changed the live interval: %+v %v", opts, err)
			}
		})
	}
}
