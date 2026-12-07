package api

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"hifihub/server/internal/config"
)

// The management tier used to recognise one trusted place: the machine the server runs
// on. These tests cover the second one - the network behind it - and the boundary that
// keeps it from becoming a way in: the grant follows the address the request really came
// from, so a forwarded header only counts when the sender is itself inside that network.

// lanTestAPI is an installed server as it ships: cleartext management on a private
// address, and the local network standing in for the operator. A test that wants the
// other setting asks for it.
func lanTestAPI(t *testing.T, lanAdmin bool) *API {
	t.Helper()
	cfg := config.Config{DataDir: t.TempDir(), AdminAllowHTTP: true, LANAdmin: lanAdmin}
	return &API{cfg: cfg, admin: newSettingsAdmin(cfg)}
}

// lanRequest is an anonymous management request from one source address. The host is the
// server's own authority and the origin matches it, so nothing but the source separates
// these cases - a client that could also choose the Host already routes the network.
func lanRequest(method, remote, authority string, tlsConn bool) *http.Request {
	scheme := "http"
	if tlsConn {
		scheme = "https"
	}
	r := httptest.NewRequest(method, scheme+"://"+authority+"/api/v1/settings/session", nil)
	r.RemoteAddr = remote
	r.Host = authority
	r.Header.Set("Origin", scheme+"://"+authority)
	r.Header.Set("Content-Type", "application/json")
	if tlsConn {
		r.TLS = &tls.ConnectionState{}
	}
	return r
}

func TestLocalNetworkActsAsAdministratorWithoutAPassword(t *testing.T) {
	a := lanTestAPI(t, true)
	adminTestSetup(t, a)
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, test := range []struct {
		name, remote, authority, forwarded string
		tlsConn                            bool
		want                               int
	}{
		// The machine and anything on its network are the operator's own reach.
		{"server host", "127.0.0.1:24680", "127.0.0.1:8080", "", false, http.StatusNoContent},
		{"laptop on the lan", "192.168.0.24:24680", "192.168.0.6:8080", "", false, http.StatusNoContent},
		{"phone on the lan", "10.30.4.51:24680", "192.168.0.6:8080", "", false, http.StatusNoContent},
		{"ipv6 unique local", "[fd00::12]:24680", "192.168.0.6:8080", "", false, http.StatusNoContent},
		{"mapped ipv4 over ipv6", "[::ffff:192.168.7.9]:24680", "192.168.0.6:8080", "", false, http.StatusNoContent},
		// Outside it, nothing changes: the password is still the door. TLS because an
		// internet client reaching a management endpoint over cleartext is refused before
		// the credential is even considered.
		{"public client", "203.0.113.9:24680", "192.168.0.6:8080", "", true, http.StatusUnauthorized},
		{"public cleartext", "203.0.113.9:24680", "192.168.0.6:8080", "", false, http.StatusForbidden},
		{"cgnat address", "100.64.0.8:24680", "192.168.0.6:8080", "", true, http.StatusUnauthorized},
		{"link local", "169.254.9.9:24680", "192.168.0.6:8080", "", true, http.StatusUnauthorized},
		// A header is a claim. From outside it buys nothing; from a proxy inside, it is
		// believed - and believing it moves the request out of the network, not in.
		{"forged lan header", "203.0.113.9:24680", "192.168.0.6:8080", "192.168.0.6", true, http.StatusUnauthorized},
		{"forged host header", "203.0.113.9:24680", "192.168.0.6:8080", "127.0.0.1", true, http.StatusUnauthorized},
		{"chain ending inside", "203.0.113.9:24680", "192.168.0.6:8080", "10.0.0.5, 192.168.0.1", true, http.StatusUnauthorized},
		{"local proxy forwarding the internet", "127.0.0.1:24680", "192.168.0.6:8080", "203.0.113.9", false, http.StatusUnauthorized},
		{"lan proxy forwarding the internet", "192.168.0.1:24680", "192.168.0.6:8080", "203.0.113.9, 192.168.0.1", false, http.StatusUnauthorized},
		{"lan proxy forwarding a lan client", "192.168.0.1:24680", "192.168.0.6:8080", "192.168.0.40:52000", false, http.StatusNoContent},
		{"host proxy forwarding a lan client", "127.0.0.1:24680", "192.168.0.6:8080", "192.168.0.40", false, http.StatusNoContent},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := lanRequest(http.MethodGet, test.remote, test.authority, test.tlsConn)
			if test.forwarded != "" {
				r.Header.Set("X-Forwarded-For", test.forwarded)
			}
			w := httptest.NewRecorder()
			guard(w, r)
			if w.Code != test.want {
				t.Fatalf("guard from %s: %d %s, want %d", test.remote, w.Code, w.Body.String(), test.want)
			}
		})
	}
}

// The grant waives the password, not the rest: a mutation still needs a same-origin
// request, and a cross-site one is refused from the trusted address exactly as it would
// be from anywhere else.
func TestLocalNetworkGrantKeepsTheOriginChecks(t *testing.T) {
	a := lanTestAPI(t, true)
	adminTestSetup(t, a)
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r := lanRequest(http.MethodPost, "192.168.0.24:24680", "192.168.0.6:8080", false)
	r.Header.Set("Origin", "http://elsewhere.example")
	w := httptest.NewRecorder()
	guard(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin mutation from the lan: %d %s", w.Code, w.Body.String())
	}
	// A form post is not the console either, however it arrived.
	r = lanRequest(http.MethodPost, "192.168.0.24:24680", "192.168.0.6:8080", false)
	r.Header.Set("Content-Type", "text/plain")
	w = httptest.NewRecorder()
	guard(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-json mutation from the lan: %d %s", w.Code, w.Body.String())
	}
}

// HIFIHUB_LAN_ADMIN=0 puts the password back on every device. The guard then makes no
// exception by source at all - which is how it already behaved for the host's own
// address, where the convenience came from the session the console endpoint hands out
// rather than from this grant.
func TestLANAdminSwitchPutsThePasswordBackOnTheNetwork(t *testing.T) {
	a := lanTestAPI(t, false)
	cookie := adminTestSetup(t, a)
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, remote := range []string{"127.0.0.1:24680", "192.168.0.24:24680"} {
		w := httptest.NewRecorder()
		guard(w, lanRequest(http.MethodGet, remote, "192.168.0.6:8080", false))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s allowed with the grant off: %d %s", remote, w.Code, w.Body.String())
		}
	}
	// The machine's own browser still gets its session, and that session is what the
	// guard reads: switching the network grant off does not lock the operator out of
	// the console on the server.
	w := httptest.NewRecorder()
	a.settingsSession(w, lanRequest(http.MethodGet, "127.0.0.1:24680", "127.0.0.1:8080", false))
	var session map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	if !session["authenticated"] {
		t.Fatalf("host console lost its session with the grant off: %v", session)
	}
	r := lanRequest(http.MethodGet, "127.0.0.1:24680", "127.0.0.1:8080", false)
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
	}
	w = httptest.NewRecorder()
	guard(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("host session rejected: %d %s", w.Code, w.Body.String())
	}
	// A logged-in client on the network is unaffected by the switch: it was never the
	// grant that let it in.
	r = lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	guard(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("a logged-in lan client was dropped with the grant off: %d %s", w.Code, w.Body.String())
	}
}

// The console asks the session endpoint what it may do. Answering yes for a local source
// is what stops the password form from appearing on a laptop at all, and the cookie that
// comes back makes the rest of the visit an ordinary authenticated one.
func TestSettingsSessionGrantsTheLocalNetworkWithoutAPassword(t *testing.T) {
	a := lanTestAPI(t, true)
	adminTestSetup(t, a)
	read := func(remote, authority string, tlsConn bool) (map[string]bool, *http.Response) {
		w := httptest.NewRecorder()
		a.settingsSession(w, lanRequest(http.MethodGet, remote, authority, tlsConn))
		if w.Code != http.StatusOK {
			t.Fatalf("session from %s: %d %s", remote, w.Code, w.Body.String())
		}
		var out map[string]bool
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out, w.Result()
	}
	lan, resp := read("192.168.0.24:24680", "192.168.0.6:8080", false)
	if !lan["authenticated"] || !lan["configured"] || !lan["secure_context"] || !lan["play"] {
		t.Fatalf("lan session state = %v", lan)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 || cookies[0].Name != settingsCookie {
		t.Fatalf("no session handed to the lan client: %v", cookies)
	}
	// The issued cookie is a real session: it passes the guard on its own, from any
	// source the transport allows, which is what keeps the grant from being a special
	// case in every handler afterwards.
	guard := a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r := lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)
	r.AddCookie(cookies[0])
	w := httptest.NewRecorder()
	guard(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("issued session rejected: %d %s", w.Code, w.Body.String())
	}
	off, resp := read("203.0.113.9:24680", "192.168.0.6:8080", true)
	if off["authenticated"] || off["can_setup"] {
		t.Fatalf("public client got admin: %v", off)
	}
	for _, c := range resp.Cookies() {
		if c.Name == settingsCookie && c.Value != "" {
			t.Fatal("a session was issued to a public client")
		}
	}
}

// Playback is the tier a home user actually hits, and pairing is its gate. A local
// source now clears it as the administrator rather than as a device waiting to be
// approved; with the grant off and pairing on it is a stranger again, which is the
// behaviour the flag exists to restore.
func TestLocalNetworkCountsAsAdminForPlayback(t *testing.T) {
	a := lanTestAPI(t, true)
	adminTestSetup(t, a)
	a.admin.access.playPairing.Store(true)
	if got := a.requestScope(lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)); got != scopeAdmin {
		t.Fatalf("lan scope = %d, want admin", got)
	}
	if got := a.requestScope(lanRequest(http.MethodGet, "203.0.113.9:24680", "192.168.0.6:8080", true)); got != scopeNone {
		t.Fatalf("public scope = %d, want none", got)
	}
	off := lanTestAPI(t, false)
	off.cfg = a.cfg
	// The gates are live values, so a second instance has to be told about them the
	// way a boot would: the copied config alone no longer carries the pairing switch.
	off.admin.access.playPairing.Store(true)
	off.cfg.LANAdmin = false
	if got := off.requestScope(lanRequest(http.MethodGet, "192.168.0.24:24680", "192.168.0.6:8080", false)); got != scopeNone {
		t.Fatalf("lan scope with the grant off = %d, want none", got)
	}
}

func TestSettingsClientIPBelievesAProxyOnlyInsideTheNetwork(t *testing.T) {
	for _, test := range []struct {
		name, remote, host, forwarded string
		blank, repeat                 bool
		lan                           bool
	}{
		{"host", "127.0.0.1:1", "", "", false, false, true},
		{"host without a port", "127.0.0.1", "", "", false, false, false},
		{"garbage peer", "not-an-address", "", "", false, false, false},
		{"lan", "172.20.3.4:1", "", "", false, false, true},
		{"public", "8.8.8.8:1", "", "", false, false, false},
		{"public claiming a lan client", "8.8.8.8:1", "", "192.168.0.6", false, false, false},
		{"public claiming a host client", "8.8.8.8:1", "", "127.0.0.1", false, false, false},
		{"header never reaches the decision from outside", "8.8.8.8:1", "", "192.168.0.6, 10.0.0.1", false, false, false},
		{"lan proxy naming a lan client", "192.168.0.1:1", "", "192.168.0.66:4000", false, false, true},
		{"lan proxy naming a public client", "192.168.0.1:1", "", "203.0.113.9", false, false, false},
		{"lan proxy naming a host client", "192.168.0.1:1", "", "127.0.0.1", false, false, true},
		{"chain from a lan proxy", "192.168.0.1:1", "", "198.51.100.4, 192.168.0.1", false, false, false},
		{"proxy that did not know the client", "192.168.0.1:1", "", "unknown, 192.168.0.9", false, false, false},
		{"proxy that wrote nothing", "192.168.0.1:1", "", "", true, false, false},
		{"proxy naming a hostname", "192.168.0.1:1", "", "client.internal", false, false, false},
		{"two hops in one header", "192.168.0.1:1", "", "192.168.0.66, 192.168.0.1", false, false, true},
		{"two accounts of one chain", "127.0.0.1:1", "", "203.0.113.9", false, true, false},
		{"host proxy with nothing forwarded", "127.0.0.1:1", "", "", false, false, true},
		{"ipv6 loopback", "[::1]:1", "", "", false, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "http://192.168.0.6:8080/api/v1/settings/session", nil)
			r.RemoteAddr = test.remote
			if test.host != "" {
				r.Host = test.host
			}
			if test.forwarded != "" {
				r.Header.Set("X-Forwarded-For", test.forwarded)
			}
			if test.blank {
				r.Header.Set("X-Forwarded-For", "")
			}
			if test.repeat {
				r.Header.Add("X-Forwarded-For", "192.168.0.9")
			}
			if got := settingsLANRequest(r); got != test.lan {
				t.Fatalf("settingsLANRequest from %q with %q = %v, want %v", test.remote, test.forwarded, got, test.lan)
			}
		})
	}
}
