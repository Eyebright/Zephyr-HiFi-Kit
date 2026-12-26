package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlayInventoryNotifiesOnlyVisibleChanges(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	pairingGate(a)
	client := newLANClient(t, a)
	revision, _ := a.nodes.Changes()
	check := func(changed bool) {
		t.Helper()
		next, _ := a.nodes.Changes()
		if (next != revision) != changed {
			t.Fatalf("inventory revision changed=%t, want %t", next != revision, changed)
		}
		revision = next
	}
	code := client.requestPairingCode(t)
	check(true)
	if status := client.call("GET", "/play/pair", "").Code; status != http.StatusOK {
		t.Fatal("pending pairing read failed")
	}
	check(false)
	if status, _ := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": code}); status != http.StatusCreated {
		t.Fatal("pair approval failed")
	}
	check(true)
	client.awaitGrant(t)
	grants, _ := a.play.views()
	check(false)
	if len(grants) != 1 {
		t.Fatalf("grant count=%d", len(grants))
	}
	id := grants[0].ID
	if !a.play.renameGrant(id, grants[0].Label) {
		t.Fatal("unchanged rename failed")
	}
	check(false)
	if !a.play.renameGrant(id, "Renamed remote") {
		t.Fatal("rename failed")
	}
	check(true)
	if !a.play.match(client.cookies[playCookie]) {
		t.Fatal("grant not accepted")
	}
	check(false)
	if !a.play.revokeGrant(id) {
		t.Fatal("revoke failed")
	}
	check(true)
	if a.play.revokeGrant(id) || a.play.renameGrant(id, "Absent") || a.play.denyPairing("absent") {
		t.Fatal("missing row accepted")
	}
	check(false)

	other := newLANClient(t, a)
	other.requestPairingCode(t)
	check(true)
	_, pending := a.play.views()
	if len(pending) != 1 || !a.play.denyPairing(pending[0].ID) {
		t.Fatal("pending denial failed")
	}
	check(true)
	newLANClient(t, a).requestPairingCode(t)
	check(true)
	a.play.mu.Lock()
	future := time.Now().Add(playPairTTL + time.Minute)
	a.play.now = func() time.Time { return future }
	a.play.sweep(future)
	a.play.mu.Unlock()
	check(true)
	a.play.views()
	check(false)
}

const playTestOrigin = "http://music.lan:8080"

type playView struct {
	Available bool             `json:"available"`
	Grants    []map[string]any `json:"grants"`
	Pending   []map[string]any `json:"pending"`
	TTL       int              `json:"ttl_days"`
}

// lanClient behaves like a phone on the LAN: cleartext HTTP from a non-loopback
// peer, carrying the pairing and play cookies across the steps of the dance.
type lanClient struct {
	t       *testing.T
	a       *API
	cookies map[string]string
}

func newLANClient(t *testing.T, a *API) *lanClient {
	return &lanClient{t: t, a: a, cookies: map[string]string{}}
}

// pairingGate re-enables the per-device approval. It ships off, so a test that
// walks the pairing dance has to ask for the gate instead of assuming it.
func pairingGate(a *API) {
	a.admin.access.playPairing.Store(true)
}

func (c *lanClient) send(method, path, body string, tweak func(*http.Request)) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, playTestOrigin+"/api/v1"+path, strings.NewReader(body))
	r.RemoteAddr = "192.168.10.30:50000"
	r.Header.Set("Origin", playTestOrigin)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("User-Agent", "Mozilla/5.0 (Android 15; Pixel 9) Safari/537.36")
	if method != http.MethodGet && method != http.MethodHead {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	if tweak != nil {
		tweak(r)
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

func (c *lanClient) call(method, path, body string) *httptest.ResponseRecorder {
	return c.send(method, path, body, nil)
}

// requestPairingCode asks for a pairing and returns the code the administrator
// is shown.
func (c *lanClient) requestPairingCode(t *testing.T) string {
	t.Helper()
	w := c.call("POST", "/play/pair", "{}")
	if w.Code != http.StatusCreated {
		t.Fatalf("pair request: %d %s", w.Code, w.Body.String())
	}
	code, _ := mustJSON(t, w.Body.Bytes())["code"].(string)
	if len(code) != 6 || !allDigits(code) {
		t.Fatalf("pairing code %q is not 6 digits", code)
	}
	return code
}

// awaitGrant polls until the administrator's approval reaches this device and
// leaves the durable play cookie in the jar.
func (c *lanClient) awaitGrant(t *testing.T) {
	t.Helper()
	w := c.call("GET", "/play/pair", "")
	if w.Code != http.StatusOK || mustJSON(t, w.Body.Bytes())["state"] != "granted" {
		t.Fatalf("pairing state: %d %s", w.Code, w.Body.String())
	}
}

// pairAndApprove runs the whole pairing dance for a LAN client and approves it
// through the administrator's loopback session.
func pairAndApprove(t *testing.T, base string, c *lanClient) {
	t.Helper()
	code := c.requestPairingCode(t)
	if s, b := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": code}); s != http.StatusCreated {
		t.Fatalf("approve: %d %s", s, b)
	}
	c.awaitGrant(t)
}

func adminPlayView(t *testing.T, base string) playView {
	t.Helper()
	_, b := doJSON(t, "GET", base+"/play/grants", nil)
	var v playView
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("grants view: %v (%s)", err, b)
	}
	return v
}

func TestPlayPairingGrantsConsoleAccess(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "play-phone")
	pairingGate(a)
	c := newLANClient(t, a)

	// Nothing on the console is readable before a grant exists.
	for _, path := range []string{"/library/browse?view=albums", "/nodes", "/favorites", "/playback/devices", "/history", "/listening"} {
		if w := c.call("GET", path, ""); w.Code != http.StatusUnauthorized || !bytes.Contains(w.Body.Bytes(), []byte("play_pairing_required")) {
			t.Fatalf("unpaired GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := c.call("POST", "/nodes/"+nid+"/play", `{"track_id":"trk-1"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unpaired play: %d %s", w.Code, w.Body.String())
	}

	// A pairing request is visible to the administrator, and only one code works.
	if w := c.call("GET", "/play/pair", ""); w.Code != http.StatusOK || mustJSON(t, w.Body.Bytes())["state"] != "none" {
		t.Fatalf("poll without pairing: %d %s", w.Code, w.Body.String())
	}
	code := c.requestPairingCode(t)
	if w := c.call("GET", "/play/pair", ""); mustJSON(t, w.Body.Bytes())["state"] != "pending" {
		t.Fatalf("poll before approve: %d %s", w.Code, w.Body.String())
	}
	if v := adminPlayView(t, base); len(v.Grants) != 0 || len(v.Pending) != 1 || !v.Available {
		t.Fatalf("grants view before approve: %+v", v)
	}
	if s, _ := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": "000000"}); s != http.StatusNotFound {
		t.Fatalf("wrong code accepted: %d", s)
	}
	if s, _ := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": "12"}); s != http.StatusBadRequest {
		t.Fatalf("short code accepted: %d", s)
	}
	if s, b := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": code}); s != http.StatusCreated {
		t.Fatalf("approve: %d %s", s, b)
	}

	token := ""
	if w := c.call("GET", "/play/pair", ""); w.Code != http.StatusOK || mustJSON(t, w.Body.Bytes())["state"] != "granted" {
		t.Fatalf("poll after approve: %d %s", w.Code, w.Body.String())
	} else {
		token = c.cookies[playCookie]
	}
	if token == "" || c.cookies[pairCookie] != "" {
		t.Fatalf("cookies after grant: %v", c.cookies)
	}
	if w := c.call("GET", "/library/browse?view=albums", ""); w.Code != http.StatusOK {
		t.Fatalf("paired browse: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("POST", "/nodes/"+nid+"/queue/mode", `{"mode":"shuffle"}`); w.Code != http.StatusOK {
		t.Fatalf("paired mode change: %d %s", w.Code, w.Body.String())
	}

	// A play session still sees the fleet, but only as speakers: no addresses,
	// certificates, BOM bindings or telemetry.
	w := c.call("GET", "/nodes", "")
	if w.Code != http.StatusOK {
		t.Fatalf("paired nodes: %d %s", w.Code, w.Body.String())
	}
	var projected []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &projected); err != nil || len(projected) == 0 {
		t.Fatalf("projected nodes: %s", w.Body.String())
	}
	for _, n := range projected {
		for _, leak := range []string{"ip", "note", "cert_fingerprint", "bom_id", "authorized", "secret", "last_seen", "dac_device"} {
			if _, ok := n[leak]; ok {
				t.Fatalf("play session leaked %s: %v", leak, n)
			}
		}
	}
	// The same endpoint keeps the full record for the administrator.
	if _, b := doJSON(t, "GET", base+"/nodes", nil); !bytes.Contains(b, []byte(`"ip"`)) {
		t.Fatalf("admin nodes list lost its management fields: %s", b)
	}

	// Management stays behind the administrator tier: a play session is refused on
	// the transport rule before the session check even runs.
	for _, tc := range []struct{ method, path string }{
		{"GET", "/audit"}, {"GET", "/mounts"}, {"GET", "/license"}, {"GET", "/play/grants"},
		{"POST", "/nodes/token"}, {"POST", "/jobs"}, {"GET", "/rollouts"}, {"GET", "/nodes/" + nid},
	} {
		rw := c.call(tc.method, tc.path, "{}")
		if rw.Code != http.StatusForbidden {
			t.Fatalf("play session reached management %s %s: %d %s", tc.method, tc.path, rw.Code, rw.Body.String())
		}
	}

	// Only the digest reaches disk, so a copied data directory cannot replay a
	// usable credential.
	raw, err := os.ReadFile(filepath.Join(dir, playGrantsFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(code)) {
		t.Fatalf("play secret written in cleartext: %s", raw)
	}

	v := adminPlayView(t, base)
	if len(v.Grants) != 1 || v.TTL != int(playGrantTTL.Hours()/24) {
		t.Fatalf("grants after approve: %+v", v)
	}
	g := v.Grants[0]
	if !strings.Contains(g["label"].(string), "Pixel 9") || g["ip"] != "192.168.10.30" {
		t.Fatalf("grant metadata: %v", g)
	}
	id := g["id"].(string)
	if s, b := doJSON(t, "PATCH", base+"/play/grants/"+id, map[string]any{"label": "客厅手机"}); s != http.StatusOK {
		t.Fatalf("rename grant: %d %s", s, b)
	}
	if s, b := doJSON(t, "DELETE", base+"/play/grants/"+id, nil); s != http.StatusOK {
		t.Fatalf("revoke grant: %d %s", s, b)
	}
	if w := c.call("GET", "/library/browse?view=albums", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked grant still works: %d %s", w.Code, w.Body.String())
	}
	if s, _ := doJSON(t, "DELETE", base+"/play/grants/"+id, nil); s != http.StatusNotFound {
		t.Fatalf("double revoke: %d", s)
	}
}

func TestPlayPairDenyAndRateLimit(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a)
	c.requestPairingCode(t)
	keep := c.requestPairingCode(t)
	if w := c.call("POST", "/play/pair", "{}"); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("third pending pairing: %d %s", w.Code, w.Body.String())
	}
	v := adminPlayView(t, base)
	if len(v.Pending) != 2 {
		t.Fatalf("pending list: %+v", v)
	}
	pid := v.Pending[0]["id"].(string)
	if s, b := doJSON(t, "POST", base+"/play/grants/deny", map[string]any{"id": pid}); s != http.StatusOK {
		t.Fatalf("deny: %d %s", s, b)
	}
	if s, _ := doJSON(t, "POST", base+"/play/grants/deny", map[string]any{"id": pid}); s != http.StatusNotFound {
		t.Fatalf("double deny: %d", s)
	}
	if s, _ := doJSON(t, "POST", base+"/play/grants/deny", map[string]any{}); s != http.StatusBadRequest {
		t.Fatalf("deny without id: %d", s)
	}
	// The surviving request can still be approved by its code.
	if s, b := doJSON(t, "POST", base+"/play/grants/approve", map[string]any{"code": keep}); s != http.StatusCreated {
		t.Fatalf("approve survivor: %d %s", s, b)
	}
	c.awaitGrant(t)
}

func TestPlayTierKeepsOriginGuards(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a)
	pairAndApprove(t, base, c)
	guarded := []struct {
		name   string
		tweak  func(*http.Request)
		status int
	}{
		{"foreign origin", func(r *http.Request) { r.Header.Set("Origin", "http://evil.example:8080") }, http.StatusForbidden},
		{"merged origins", func(r *http.Request) { r.Header.Add("Origin", playTestOrigin) }, http.StatusForbidden},
		{"origin path", func(r *http.Request) { r.Header.Set("Origin", playTestOrigin+"/console") }, http.StatusForbidden},
		{"scheme mismatch", func(r *http.Request) { r.Header.Set("Origin", "https://music.lan:8080") }, http.StatusForbidden},
		{"forwarded host", func(r *http.Request) {
			r.Header.Set("Origin", "https://evil.example")
			r.Header.Set("X-Forwarded-Host", "evil.example")
			r.Header.Set("X-Forwarded-Proto", "https")
		}, http.StatusForbidden},
		{"cross site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		{"no origin", func(r *http.Request) { r.Header.Del("Origin") }, http.StatusForbidden},
		{"form body", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, http.StatusUnsupportedMediaType},
		{"no content type", func(r *http.Request) { r.Header.Del("Content-Type") }, http.StatusUnsupportedMediaType},
	}
	for _, tc := range guarded {
		t.Run(tc.name, func(t *testing.T) {
			w := c.send("POST", "/nodes/node-1/queue/mode", `{"mode":"shuffle"}`, tc.tweak)
			if w.Code != tc.status {
				t.Fatalf("got %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
	// A GET carries no Origin requirement, so the console can still poll.
	if w := c.send("GET", "/nodes", "", func(r *http.Request) { r.Header.Del("Origin") }); w.Code != http.StatusOK {
		t.Fatalf("cookie-only poll: %d %s", w.Code, w.Body.String())
	}
}

// TestPlayPairingIsAnonymous verifies the pairing door itself is reachable from
// the LAN without any credential, otherwise a phone could not ask for access.
func TestPlayPairingIsAnonymous(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a)
	if w := c.call("POST", "/play/pair", "{}"); w.Code != http.StatusCreated {
		t.Fatalf("anonymous pair request: %d %s", w.Code, w.Body.String())
	}
	if c.cookies[pairCookie] == "" {
		t.Fatal("pairing cookie not issued")
	}
	if w := c.call("POST", "/play/pair/cancel", "{}"); w.Code != http.StatusOK || mustJSON(t, w.Body.Bytes())["state"] != "none" {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	if c.cookies[pairCookie] != "" {
		t.Fatal("pairing cookie survived cancel")
	}
}

func TestAgentPathsDoNotRequirePlayPairing(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a)
	reads := []string{"/health", "/apps", "/apps/shairport-sync", "/apps/shairport-sync/versions",
		"/boms/nope", "/jobs", "/jobs/nope", "/nodes/nope/queue", "/nodes/nope/play",
		"/tracks/trk-1/lyrics", "/covers/0000000000000000000000000000000000000000000000000000000000000000",
		"/repo/shairport-sync/1.0/arm64", "/dl/agent-install.sh", "/apt-apps", "/android/endpoint/update",
		"/keys/trust-root.asc", "/discover"}
	for _, path := range reads {
		if w := c.call("GET", path, ""); bytes.Contains(w.Body.Bytes(), []byte("play_pairing_required")) {
			t.Fatalf("agent read %s now needs a play grant: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/nodes/nope/heartbeat", `{"playing":false}`},
		{"POST", "/nodes/nope/snapshot", `{}`},
		{"POST", "/commands/nope/result", `{"status":"ok"}`},
		{"POST", "/jobs/nope/advance", `{}`},
		{"POST", "/nodes/nope/queue/next", `{}`},
	} {
		if w := c.call(tc.method, tc.path, tc.body); bytes.Contains(w.Body.Bytes(), []byte("play_pairing_required")) {
			t.Fatalf("agent write %s now needs a play grant: %d %s", tc.method, w.Code, w.Body.String())
		}
	}
	// With the pairing gate off - the shipped default - the same LAN browser reads
	// the play tier directly. Only the gate puts this behind a grant again.
	if w := c.call("GET", "/nodes", ""); w.Code != http.StatusOK {
		t.Fatalf("console nodes list blocked without pairing: %d %s", w.Code, w.Body.String())
	}
	pairingGate(a)
	if w := c.call("GET", "/nodes", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("console nodes list must be gated: %d %s", w.Code, w.Body.String())
	}
}

// TestLoopbackConsoleNeedsNoCookie pins the本机免密 contract: the server's own
// machine drives playback before any cookie exists, because the console reads
// its first cards before the session call that issues the loopback session.
func TestLoopbackConsoleNeedsNoCookie(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	call := func(method, path, remote, host, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://"+host+"/api/v1"+path, strings.NewReader(body))
		r.RemoteAddr = remote
		r.Header.Set("Origin", "http://"+host)
		if method != http.MethodGet {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		a.mux.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/nodes", "/library/browse?view=albums", "/favorites", "/playback/devices", "/listening"} {
		if w := call("GET", path, "127.0.0.1:50000", "127.0.0.1:8080", ""); w.Code != http.StatusOK {
			t.Fatalf("loopback GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := call("POST", "/nodes/none/queue/mode", "127.0.0.1:50000", "localhost:8080", `{"mode":"shuffle"}`); w.Code == http.StatusUnauthorized {
		t.Fatalf("loopback mutation needs a credential: %s", w.Body.String())
	}
	// Playback is not management: the administrator tier still demands a session.
	if w := call("GET", "/audit", "127.0.0.1:50000", "localhost:8080", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("loopback reached management without a session: %d %s", w.Code, w.Body.String())
	}
	// A loopback Host is not a credential: with the gate on, a remote peer claiming
	// one stays behind pairing.
	pairingGate(a)
	if w := call("GET", "/nodes", "192.168.10.30:50000", "localhost:8080", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("remote peer spoofed localhost: %d %s", w.Code, w.Body.String())
	}
	// And with the gate off, which is how the server ships, the grant keys on the
	// peer address, so an internet-facing source is still refused.
	a.admin.access.playPairing.Store(false)
	if w := call("GET", "/nodes", "203.0.113.9:50000", "localhost:8080", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("public peer spoofed localhost: %d %s", w.Code, w.Body.String())
	}
}

// TestPairingOffLeavesLANOnThePlayTier pins the shipped default: another machine on
// the private network reads and drives the console over cleartext without holding any
// cookie, because a home LAN is expected to just work. Management is unchanged by it,
// and no pairing state is created on the way.
func TestPairingOffLeavesLANOnThePlayTier(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	nid := registerNode(t, base, "lan-open")
	c := newLANClient(t, a)
	for _, path := range []string{"/nodes", "/library/browse?view=albums", "/favorites", "/playback/devices", "/listening", "/history"} {
		if w := c.call("GET", path, ""); w.Code != http.StatusOK {
			t.Fatalf("unpaired GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := c.call("POST", "/nodes/"+nid+"/queue/mode", `{"mode":"shuffle"}`); w.Code != http.StatusOK {
		t.Fatalf("unpaired mode change: %d %s", w.Code, w.Body.String())
	}
	if w := c.call("GET", "/play/pair", ""); w.Code != http.StatusOK || mustJSON(t, w.Body.Bytes())["state"] != "none" {
		t.Fatalf("open LAN visit created pairing state: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/audit", "/settings/tls"} {
		// An open LAN buys playback, not management: 401 without a session, or 403
		// because this config leaves the cleartext management opt-in off.
		w := c.call("GET", path, "")
		if w.Code == http.StatusOK || (w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden) {
			t.Fatalf("unpaired LAN client reached management %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for name := range c.cookies {
		t.Fatalf("an open-LAN visit issued a cookie: %s", name)
	}
}

// TestSessionReportsOpenLanPlay pins the field the pairing gate is raised from: an
// un-granted LAN device must be told it can play, or the console shows a gate its own
// requests sail through.
func TestSessionReportsOpenLanPlay(t *testing.T) {
	_, _, _, a := setupFullAPI(t, "dev")
	c := newLANClient(t, a)
	if w := c.call("GET", "/settings/session", ""); mustJSON(t, w.Body.Bytes())["play"] != true {
		t.Fatalf("open LAN session = %s, must report play", w.Body.String())
	}
	pairingGate(a)
	if w := c.call("GET", "/settings/session", ""); mustJSON(t, w.Body.Bytes())["play"] != false {
		t.Fatalf("gated LAN session = %s, must report play=false", w.Body.String())
	}
	// A public address sees play=false whichever way the flag is set, because the
	// grant keys on the peer address rather than on the Host header.
	a.admin.access.playPairing.Store(false)
	public := func(path string) map[string]any {
		w := c.send("GET", path, "", func(r *http.Request) { r.RemoteAddr = "203.0.113.9:50000" })
		return mustJSON(t, w.Body.Bytes())
	}
	if public("/settings/session")["play"] != false {
		t.Fatalf("public session = %v, must report play=false", public("/settings/session"))
	}
	if w := c.send("GET", "/nodes", "", func(r *http.Request) { r.RemoteAddr = "203.0.113.9:50000" }); w.Code != http.StatusUnauthorized {
		t.Fatalf("public nodes read with pairing off: %d %s", w.Code, w.Body.String())
	}
}

// TestRoutesDeclareTheirTier keeps the default-deny property structural: a new
// endpoint has to name its access tier, because no generic helper is left to
// register an anonymous one by accident.
func TestRoutesDeclareTheirTier(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(".", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var registered, helpers int
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		registered += bytes.Count(src, []byte("a.public(")) + bytes.Count(src, []byte("a.playScope(")) +
			bytes.Count(src, []byte("a.adminScope("))
		helpers += bytes.Count(src, []byte("a.mux.HandleFunc("))
		if bytes.Contains(src, []byte("a.route(")) {
			t.Fatalf("%s still uses the removed generic route() helper", name)
		}
	}
	if helpers != 3 {
		t.Fatalf("only the three registrars may touch the mux directly: %d", helpers)
	}
	if registered < 100 {
		t.Fatalf("only %d tiered route registrations: routes() looks truncated", registered)
	}
}
