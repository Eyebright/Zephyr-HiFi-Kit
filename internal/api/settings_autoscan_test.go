package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

// storeLegacyAutoScan writes the row the removed global card used to own, so a test can
// show what the compatibility read reports and what the scheduler now ignores.
func storeLegacyAutoScan(t *testing.T, st *store.Store, value string) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('library.autoscan.v1',?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value`, value); err != nil {
		t.Fatal(err)
	}
}

// The global scan card is gone: the endpoint survives as an administrative read of the
// legacy values, and every write path is closed.
func TestSettingsAutoScanAdminOnly(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "sqlite"}[persistent], func(t *testing.T) {
			a, _ := autoscanTestAPI(t, persistent)
			// A read-only console visitor must not learn the server's scan policy.
			assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", nil), http.StatusUnauthorized, "settings_login_required")
			if w := autoscanTestCall(a, "GET", "", &http.Cookie{Name: settingsCookie, Value: "invalid"}); w.Code != http.StatusUnauthorized {
				t.Fatalf("invalid session accepted: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

// TestSettingsAutoScanWriteIsRetired pins that nothing can store a global scan value any
// more. The mux knows only a GET pattern, so a write is refused before any handler runs.
func TestSettingsAutoScanWriteIsRetired(t *testing.T) {
	a, _ := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	for _, body := range []string{`{"interval_minutes":5}`, `{"enabled":false}`, `{"reset":true}`} {
		if w := autoscanTestCall(a, "PATCH", body, cookie); w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("global scan write still accepted: %d %s", w.Code, w.Body.String())
		}
	}
	// An administrator session cannot be spent on a verb the endpoint no longer has.
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 120, "config")
}

// TestSettingsAutoScanReadsLegacyRow shows the compatibility read: whatever the old card
// stored is reported back, with its origin, but it no longer decides the schedule.
func TestSettingsAutoScanReadsLegacyRow(t *testing.T) {
	a, st := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	// Nothing stored yet: the environment default is what the read reports.
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 120, "config")
	storeLegacyAutoScan(t, st, `{"enabled":false,"interval_minutes":12}`)
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), false, 12, "settings")
	// The scheduler measures each source against the startup configuration only, so a
	// leftover "off" row cannot park the loop or restyle anyone's interval.
	a.lib.SetAutoScanDefaults(library.AutoScanOptions{Enabled: true, Interval: 90 * time.Minute})
	opts := a.lib.ResolveAutoScan()
	if !opts.Enabled || opts.Interval != 90*time.Minute {
		t.Fatalf("legacy global row still shapes the schedule: %+v", opts)
	}
	// A row that only carried one field still reports the other from the environment.
	storeLegacyAutoScan(t, st, `{"interval_minutes":7}`)
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 7, "settings")
}

func TestSettingsAutoScanSurvivesRestart(t *testing.T) {
	a, st := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	storeLegacyAutoScan(t, st, `{"enabled":false,"interval_minutes":12}`)
	a, st = profileTestRestart(t, a, st)
	a = New(a.cfg, Deps{Library: a.lib})
	if w := autoscanTestCall(a, "GET", "", cookie); w.Code != http.StatusUnauthorized {
		t.Fatal("restart kept an old administrator session", w.Code)
	}
	cookie = profileTestLogin(t, a)
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), false, 12, "settings")
	// A process restart with a different environment default still reports the stored
	// legacy value; only the scheduler has stopped caring about it.
	a.lib.SetAutoScanDefaults(library.AutoScanOptions{Enabled: true, Interval: 90 * time.Minute})
	assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), false, 12, "settings")
}

func TestSettingsAutoScanReadGuards(t *testing.T) {
	a, _ := autoscanTestAPI(t, true)
	cookie := adminTestSetup(t, a)
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		want   int
	}{
		{"anonymous", func(r *http.Request) { r.Header.Del("Cookie") }, 401},
		{"invalid-session", func(r *http.Request) { r.Header.Set("Cookie", settingsCookie+"=invalid") }, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := autoscanTestRequest("GET", "", cookie)
			tc.change(r)
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("autoscan guard %s: %d %s", tc.name, w.Code, w.Body.String())
			}
			assertAutoScanResponse(t, autoscanTestCall(a, "GET", "", cookie), true, 120, "config")
		})
	}
	// A real same-origin HTTPS request from the LAN is allowed.
	r := autoscanTestRequest("GET", "", cookie)
	r.TLS = &tls.ConnectionState{}
	r.RemoteAddr, r.Host = "192.0.2.4:1234", "music.example"
	r.Header.Set("Origin", "https://music.example")
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	assertAutoScanResponse(t, w, true, 120, "config")
	a.admin.now = func() time.Time { return time.Now().Add(settingsSessionTTL + time.Minute) }
	assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", cookie), http.StatusUnauthorized, "settings_login_required")
}

func TestSettingsAutoScanNilLibraryIsUnavailable(t *testing.T) {
	// An API without the library service has no stored scan history to report; the
	// console must see a clear 503 rather than defaults it never read.
	a, _ := autoscanTestAPI(t, false)
	cookie := adminTestSetup(t, a)
	assertAutoScanFailure(t, autoscanTestCall(a, "GET", "", cookie), http.StatusServiceUnavailable, "settings_autoscan_unavailable")
}

func TestSettingsAutoScanStorageFailures(t *testing.T) {
	for _, mode := range []string{"corrupt", "closed", "missing-table"} {
		t.Run(mode, func(t *testing.T) {
			a, st := autoscanTestAPI(t, true)
			cookie := adminTestSetup(t, a)
			switch mode {
			case "corrupt":
				if _, err := st.DB.Exec(`INSERT INTO server_state(key,value) VALUES('library.autoscan.v1','{"enabled":"yes"}')`); err != nil {
					t.Fatal(err)
				}
			case "closed":
				if err := st.Close(); err != nil {
					t.Fatal(err)
				}
			case "missing-table":
				if _, err := st.DB.Exec(`DROP TABLE server_state`); err != nil {
					t.Fatal(err)
				}
			}
			// A failure must never be hidden behind in-memory defaults: the reader sees
			// 503 and knows the reported value is unknown rather than unset.
			w := autoscanTestCall(a, "GET", "", cookie)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("read failure returned defaults: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
