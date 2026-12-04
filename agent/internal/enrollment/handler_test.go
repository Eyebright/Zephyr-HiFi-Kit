package enrollment

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hifihub/zat"
	wire "hifihub/zat/enrollment"
)

func testMetadata() wire.Metadata {
	return wire.Metadata{Protocol: wire.Protocol, MachineID: "1f2e3d4c5f60", Arch: "arm64",
		Version: "0.89", Fingerprint: zat.SPKIPin([]byte("enrollment key")), Port: 44321}
}

func testClaim() wire.Claim {
	return wire.Claim{Metadata: testMetadata(), NodeID: "n-1", Secret: strings.Repeat("s", 32),
		ServerURL: "http://192.168.1.20:8090", ZATAddr: "192.168.1.20:7800",
		ZATTLS: zat.TLSRequire, ZATSPKI: zat.SPKIPin([]byte("server key"))}
}

// request drives the handler without a listener: the credential-bearing paths are
// validated for their own sake, and the TLS binding is covered in internal/discovery.
func request(t *testing.T, h http.Handler, method, target string, body []byte, head map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	r.RemoteAddr = "192.168.1.20:52123"
	for k, v := range head {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func testHandler(claim func(wire.Claim) error, registered bool) http.Handler {
	return Handler(wire.Probe{Metadata: testMetadata(), Alias: "客厅"}, func() bool { return registered }, claim)
}

func jsonBody(t *testing.T, c wire.Claim) []byte {
	t.Helper()
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestProbeServesIdentityOnlyWhileUnregistered(t *testing.T) {
	h := testHandler(func(wire.Claim) error { return nil }, false)
	w := request(t, h, http.MethodGet, wire.ProbePath, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("probe: %d %s", w.Code, w.Body)
	}
	var got wire.Probe
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Metadata != testMetadata() || got.Alias != "客厅" {
		t.Fatalf("probe = %+v", got)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("probe content type = %q", ct)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("probe headers = %v", w.Header())
	}
	if code := request(t, testHandler(nil, true), http.MethodGet, wire.ProbePath, nil, nil).Code; code != http.StatusConflict {
		t.Fatalf("registered probe = %d", code)
	}
	w = request(t, h, http.MethodPost, wire.ProbePath, nil, nil)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("probe POST = %d allow %q", w.Code, w.Header().Get("Allow"))
	}
	for _, path := range []string{"/", "/discovery", "/discovery/probe/extra", "/local/api/server-endpoint"} {
		if code := request(t, h, http.MethodGet, path, nil, nil).Code; code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", path, code)
		}
	}
}

func TestClaimAcceptsOneValidDelivery(t *testing.T) {
	var got []wire.Claim
	h := testHandler(func(c wire.Claim) error {
		got = append(got, c)
		return nil
	}, false)
	w := request(t, h, http.MethodPost, wire.ClaimPath, jsonBody(t, testClaim()),
		map[string]string{"Content-Type": "application/json"})
	if w.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", w.Code, w.Body)
	}
	var ack struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil || !ack.OK {
		t.Fatalf("ack = %s (%v)", w.Body, err)
	}
	if len(got) != 1 || got[0] != testClaim() {
		t.Fatalf("delivered = %+v", got)
	}
}

// A browser cannot claim on a terminal's behalf: no CORS headers are served and any
// Origin, even an empty one, is refused before the body is read.
func TestClaimRejectsBrowserAndTransportVariants(t *testing.T) {
	var called int
	h := testHandler(func(wire.Claim) error { called++; return nil }, false)
	body := jsonBody(t, testClaim())
	for _, head := range []map[string]string{
		{"Content-Type": "application/json", "Origin": "http://192.168.1.20:8090"},
		{"Content-Type": "application/json", "Origin": "null"},
		{"Content-Type": "application/json", "origin": "http://evil.example"},
		{"Content-Type": "text/plain"},
		{"Content-Type": "application/x-www-form-urlencoded"},
		{},
	} {
		w := request(t, h, http.MethodPost, wire.ClaimPath, body, head)
		if w.Code == http.StatusOK {
			t.Fatalf("claim with %v was accepted", head)
		}
	}
	if called != 0 {
		t.Fatalf("handler reached the claim gate %d times", called)
	}
	w := request(t, h, http.MethodGet, wire.ClaimPath, nil, nil)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("claim GET = %d allow %q", w.Code, w.Header().Get("Allow"))
	}
	if w := request(t, h, http.MethodPost, wire.ClaimPath, append(bytes.Clone(body), []byte("{}")...),
		map[string]string{"Content-Type": "application/json"}); w.Code != http.StatusBadRequest {
		t.Fatalf("trailing document = %d", w.Code)
	}
	oversized := append(bytes.Clone(body), bytes.Repeat([]byte(" "), MaxClaimBody)...)
	if w := request(t, h, http.MethodPost, wire.ClaimPath, oversized,
		map[string]string{"Content-Type": "application/json"}); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized claim = %d", w.Code)
	}
}

func TestClaimValidationRefusesEveryAmbiguity(t *testing.T) {
	cases := []struct {
		name   string
		change func(*wire.Claim)
	}{
		{"identity", func(c *wire.Claim) { c.MachineID = "other" }},
		{"fingerprint", func(c *wire.Claim) { c.Fingerprint = zat.SPKIPin([]byte("other")) }},
		{"port", func(c *wire.Claim) { c.Port++ }},
		{"empty node", func(c *wire.Claim) { c.NodeID = "" }},
		{"node syntax", func(c *wire.Claim) { c.NodeID = "n 1/../../etc" }},
		{"short secret", func(c *wire.Claim) { c.Secret = "too" }},
		{"secret control byte", func(c *wire.Claim) { c.Secret = "a\x00bcdefghijklmno" + strings.Repeat("p", 16) }},
		{"server dns", func(c *wire.Claim) { c.ServerURL = "http://server.invalid:8090" }},
		{"server credentials", func(c *wire.Claim) { c.ServerURL = "http://u:p@192.168.1.20:8090" }},
		{"server query", func(c *wire.Claim) { c.ServerURL = "http://192.168.1.20:8090/x?a=1" }},
		{"server other host", func(c *wire.Claim) { c.ServerURL = "http://192.168.1.99:8090" }},
		{"server bad port", func(c *wire.Claim) { c.ServerURL = "http://192.168.1.20:99999" }},
		{"zat dns", func(c *wire.Claim) { c.ZATAddr = "server.invalid:7800" }},
		{"zat other host", func(c *wire.Claim) { c.ZATAddr = "192.168.1.99:7800" }},
		{"zat missing port", func(c *wire.Claim) { c.ZATAddr = "192.168.1.20" }},
		{"zat mode", func(c *wire.Claim) { c.ZATTLS = "sometimes" }},
		{"zat pin", func(c *wire.Claim) { c.ZATSPKI = "sha256/not-base64!!" }},
		{"public server", func(c *wire.Claim) { c.ServerURL = "http://8.8.8.8:8090"; c.ZATAddr = "8.8.8.8:7800" }},
	}
	for _, tc := range cases {
		claim := testClaim()
		tc.change(&claim)
		var called bool
		h := testHandler(func(wire.Claim) error { called = true; return nil }, false)
		w := request(t, h, http.MethodPost, wire.ClaimPath, jsonBody(t, claim),
			map[string]string{"Content-Type": "application/json"})
		if w.Code != http.StatusBadRequest || called {
			t.Fatalf("%s: status %d, gate reached = %v", tc.name, w.Code, called)
		}
	}
}

func TestClaimIgnoresForwardedAuthority(t *testing.T) {
	var reached bool
	h := testHandler(func(wire.Claim) error { reached = true; return nil }, false)
	body := jsonBody(t, testClaim())
	for _, head := range []map[string]string{
		{"Forwarded": "for=8.8.8.8"},
		{"X-Forwarded-For": "8.8.8.8", "X-Forwarded-Host": "evil.example"},
	} {
		head["Content-Type"] = "application/json; charset=utf-8"
		w := request(t, h, http.MethodPost, wire.ClaimPath, body, head)
		if w.Code != http.StatusOK || !reached {
			t.Fatalf("forwarded headers changed the outcome: %d %v", w.Code, w.Body)
		}
	}
	// The peer address, not a header, decides which endpoints may be adopted.
	claim := testClaim()
	r := httptest.NewRequest(http.MethodPost, wire.ClaimPath, bytes.NewReader(jsonBody(t, claim)))
	r.RemoteAddr = "203.0.113.9:52123"
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("claim from %s = %d", r.RemoteAddr, w.Code)
	}
}

func TestClaimReportsGateOutcomes(t *testing.T) {
	body := jsonBody(t, testClaim())
	for _, tc := range []struct {
		err  error
		want int
	}{
		{ErrRegistered, http.StatusConflict},
		{errors.New("disk full"), http.StatusInternalServerError},
	} {
		w := request(t, testHandler(func(wire.Claim) error { return tc.err }, false),
			http.MethodPost, wire.ClaimPath, body, map[string]string{"Content-Type": "application/json"})
		if w.Code != tc.want {
			t.Fatalf("%v = %d, want %d", tc.err, w.Code, tc.want)
		}
	}
	// A retried delivery after a lost response reaches the gate, which decides.
	w := request(t, testHandler(func(wire.Claim) error { return nil }, true),
		http.MethodPost, wire.ClaimPath, body, map[string]string{"Content-Type": "application/json"})
	if w.Code != http.StatusOK {
		t.Fatalf("registered retry = %d %s", w.Code, w.Body)
	}
}

func TestValidateClaimDirectly(t *testing.T) {
	claim := testClaim()
	if err := ValidateClaim(claim, "192.168.1.20:1"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateClaim(claim, "192.168.1.20:70000"); err == nil {
		t.Fatal("invalid peer port accepted")
	}
	if err := ValidateClaim(claim, "192.168.1.20"); err == nil {
		t.Fatal("peer without port accepted")
	}
	loopback := testClaim()
	loopback.ServerURL = "http://127.0.0.1:8090"
	loopback.ZATAddr = "127.0.0.1:7800"
	if err := ValidateClaim(loopback, "[::ffff:127.0.0.1]:4000"); err != nil {
		t.Fatalf("mapped loopback refused: %v", err)
	}
	if err := ValidateClaim(testClaim(), "[fe80::1%eth0]:4000"); err == nil {
		t.Fatal("zoned peer accepted")
	}
	noTransport := testClaim()
	noTransport.ZATTLS, noTransport.ZATSPKI = "", ""
	if err := ValidateClaim(noTransport, "192.168.1.20:4000"); err != nil {
		t.Fatalf("bare endpoint push shape refused: %v", err)
	}
}
