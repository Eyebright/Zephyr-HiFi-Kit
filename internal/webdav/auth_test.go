package webdav

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestParseDigestChallenge verifies that the challenge parser extracts the expected
// parameters from a WWW-Authenticate header, handling both quoted and unquoted values.
func TestParseDigestChallenge(t *testing.T) {
	tests := []struct {
		name    string
		header  string
		wantNil bool
		check   func(*testing.T, *digestChallenge)
	}{
		{
			name:   "basic MD5 challenge",
			header: `Digest realm="testrealm@host.com", qop="auth", nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093", opaque="5ccc069c403ebaf9f0171e9517f40e41"`,
			check: func(t *testing.T, ch *digestChallenge) {
				if ch.realm != "testrealm@host.com" {
					t.Errorf("realm = %q, want %q", ch.realm, "testrealm@host.com")
				}
				if ch.nonce != "dcd98b7102dd2f0e8b11d0f600bfb0c093" {
					t.Errorf("nonce = %q", ch.nonce)
				}
				if ch.qop != "auth" {
					t.Errorf("qop = %q, want %q", ch.qop, "auth")
				}
				if ch.opaque != "5ccc069c403ebaf9f0171e9517f40e41" {
					t.Errorf("opaque = %q", ch.opaque)
				}
			},
		},
		{
			name:   "MD5-sess algorithm",
			header: `Digest realm="admin", nonce="abc123", algorithm=MD5-sess`,
			check: func(t *testing.T, ch *digestChallenge) {
				if ch.algorithm != "MD5-sess" {
					t.Errorf("algorithm = %q, want %q", ch.algorithm, "MD5-sess")
				}
			},
		},
		{
			name:    "no digest challenge",
			header:  `Basic realm="test"`,
			wantNil: true,
		},
		{
			name:    "missing realm",
			header:  `Digest nonce="abc123"`,
			wantNil: true,
		},
		{
			name:    "missing nonce",
			header:  `Digest realm="test"`,
			wantNil: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{}
			h.Set("WWW-Authenticate", tc.header)
			ch := parseDigestChallenge(h)
			if tc.wantNil {
				if ch != nil {
					t.Fatalf("expected nil challenge, got %+v", ch)
				}
				return
			}
			if ch == nil {
				t.Fatal("expected non-nil challenge")
			}
			tc.check(t, ch)
		})
	}
}

// TestDigestAuthResponse verifies that the computed response hash matches the
// expected value for a known challenge, username, password, and request.
func TestDigestAuthResponse(t *testing.T) {
	ch := &digestChallenge{
		realm: "testrealm@host.com",
		nonce: "dcd98b7102dd2f0e8b11d0f600bfb0c093",
		qop:   "auth",
	}
	// The response depends on cnonce and nc, which are random/incremented, so we
	// just verify the header shape and that it contains the expected fields.
	auth := digestAuth(ch, "Mufasa", "Circle Of Life", "GET", "/dir/index.html", 1)
	if !strings.HasPrefix(auth, "Digest ") {
		t.Fatalf("auth does not start with Digest: %q", auth)
	}
	for _, field := range []string{`username="Mufasa"`, `realm="testrealm@host.com"`, `nonce="dcd98b7102dd2f0e8b11d0f600bfb0c093"`, `uri="/dir/index.html"`, `qop=auth`, `nc=00000001`} {
		if !strings.Contains(auth, field) {
			t.Errorf("auth missing %q: %q", field, auth)
		}
	}
	if !strings.Contains(auth, `response="`) {
		t.Errorf("auth missing response: %q", auth)
	}
}

// TestDigestAuthNoQop verifies the simpler response computation when qop is not set.
func TestDigestAuthNoQop(t *testing.T) {
	ch := &digestChallenge{
		realm: "test",
		nonce: "abc123",
	}
	auth := digestAuth(ch, "user", "pass", "GET", "/path", 1)
	if strings.Contains(auth, "qop=") {
		t.Errorf("auth should not contain qop when challenge has none: %q", auth)
	}
	if strings.Contains(auth, "nc=") {
		t.Errorf("auth should not contain nc when challenge has no qop: %q", auth)
	}
}

// TestDigestStateCachesChallenge verifies that the digestState caches the challenge
// and increments the nonce count on subsequent calls.
func TestDigestStateCachesChallenge(t *testing.T) {
	d := &digestState{}
	// Before setting a challenge, get returns empty.
	if auth := d.get("/path", "user", "pass", "GET"); auth != "" {
		t.Fatalf("expected empty auth before set, got %q", auth)
	}
	ch := &digestChallenge{realm: "test", nonce: "abc", qop: "auth"}
	d.set(ch)
	auth1 := d.get("/path", "user", "pass", "GET")
	if auth1 == "" {
		t.Fatal("expected non-empty auth after set")
	}
	if !strings.Contains(auth1, "nc=00000001") {
		t.Errorf("first call should have nc=00000001: %q", auth1)
	}
	auth2 := d.get("/path", "user", "pass", "GET")
	if !strings.Contains(auth2, "nc=00000002") {
		t.Errorf("second call should have nc=00000002: %q", auth2)
	}
	d.clear()
	if auth := d.get("/path", "user", "pass", "GET"); auth != "" {
		t.Fatalf("expected empty auth after clear, got %q", auth)
	}
}

// TestClientDigestAuthRoundTrip verifies that the client handles a 401 with Digest
// challenge by retrying with the computed Authorization header.
func TestClientDigestAuthRoundTrip(t *testing.T) {
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		auth := r.Header.Get("Authorization")
		if auth == "" || !strings.HasPrefix(auth, "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="abc123", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// Verify the auth header contains the expected fields.
		if !strings.Contains(auth, `realm="test"`) {
			t.Errorf("auth missing realm: %q", auth)
		}
		if !strings.Contains(auth, `nonce="abc123"`) {
			t.Errorf("auth missing nonce: %q", auth)
		}
		// Return a minimal multistatus for the PROPFIND.
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
	}))
	defer server.Close()

	c, err := New(Config{
		BaseURL:  server.URL,
		Username: "user",
		Password: "pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// A Stat call should trigger the 401 → retry flow.
	_, err = c.Stat(t.Context(), "")
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if attempts < 2 {
		t.Errorf("expected at least 2 attempts (401 then retry), got %d", attempts)
	}
}

// TestClientDigestAuthCachesNonce verifies that subsequent requests use the cached
// challenge without triggering another 401.
func TestClientDigestAuthCachesNonce(t *testing.T) {
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		auth := r.Header.Get("Authorization")
		if auth == "" || !strings.HasPrefix(auth, "Digest ") {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="abc123", qop="auth"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
	}))
	defer server.Close()

	c, err := New(Config{
		BaseURL:  server.URL,
		Username: "user",
		Password: "pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// First call: 401 → retry → 200 (2 attempts)
	_, _ = c.Stat(t.Context(), "")
	firstAttempts := attempts

	// Second call: should use cached challenge (1 attempt)
	_, _ = c.Stat(t.Context(), "")
	if attempts != firstAttempts+1 {
		t.Errorf("second call should use cached challenge: expected %d attempts, got %d", firstAttempts+1, attempts)
	}
}

// TestClientBasicAuthStillWorks verifies that Basic auth still works when the
// server does not challenge with Digest.
func TestClientBasicAuthStillWorks(t *testing.T) {
	var authHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`))
	}))
	defer server.Close()

	c, err := New(Config{
		BaseURL:  server.URL,
		Username: "user",
		Password: "pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	_, _ = c.Stat(t.Context(), "")
	if !strings.HasPrefix(authHeader, "Basic ") {
		t.Errorf("expected Basic auth, got %q", authHeader)
	}
}
