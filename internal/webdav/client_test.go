package webdav

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every test in this package runs against a fake WebDAV endpoint on loopback, so
// the suite is hermetic: no server, no share, no credential and no DNS needed.

const testPassword = "Sup3r-Secret-Pw"
const testUser = "listener"

type seenRequest struct {
	method  string
	target  string // RequestURI: the escaped form that actually went on the wire
	path    string // decoded path
	depth   string
	auth    string
	rangeH  string
	body    string
	content string
}

type fakeServer struct {
	t    *testing.T
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []seenRequest
}

func newFake(t *testing.T, h func(http.ResponseWriter, *http.Request)) *fakeServer {
	t.Helper()
	f := &fakeServer{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read and restore the body so the assertions below can inspect the
		// PROPFIND document without starving the handler.
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(io.LimitReader(r.Body, 8<<10))
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, seenRequest{
			method:  r.Method,
			target:  r.RequestURI,
			path:    r.URL.Path,
			depth:   r.Header.Get("Depth"),
			auth:    r.Header.Get("Authorization"),
			rangeH:  r.Header.Get("Range"),
			body:    string(body),
			content: r.Header.Get("Content-Type"),
		})
		f.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// newFakeTLS is the same fake over https with the self-signed certificate
// httptest generates, which is what a NAS ships.
func newFakeTLS(t *testing.T, h func(http.ResponseWriter, *http.Request)) *fakeServer {
	t.Helper()
	f := &fakeServer{t: t}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) record(r *http.Request) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(r.Body, 8<<10))
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, seenRequest{
		method:  r.Method,
		target:  r.RequestURI,
		path:    r.URL.Path,
		depth:   r.Header.Get("Depth"),
		auth:    r.Header.Get("Authorization"),
		rangeH:  r.Header.Get("Range"),
		body:    string(body),
		content: r.Header.Get("Content-Type"),
	})
}

// newFakeTLSWithOwnKey is a TLS fake carrying a certificate of its own.
//
// httptest reuses one process-wide certificate, so two plain NewTLSServer instances
// share a key and cannot model the event a pin exists to catch: a NAS that renewed
// its certificate with a new private key.
func newFakeTLSWithOwnKey(t *testing.T, h func(http.ResponseWriter, *http.Request)) *fakeServer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), crand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(20261206),
		Subject:               pkix.Name{CommonName: "nas-test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(crand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	f := &fakeServer{t: t}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		h(w, r)
	}))
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeServer) base() string { return f.srv.URL }

func (f *fakeServer) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeServer) all() []seenRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seenRequest(nil), f.reqs...)
}

// config is a Config for this fake with credentials set, so every test that
// compares error text also covers the password-leak rule.
func (f *fakeServer) config() Config {
	return Config{BaseURL: f.srv.URL, RemotePath: "/", Username: testUser, Password: testPassword}
}

func newTestClient(t *testing.T, cfg Config) (*Client, *[]time.Duration) {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%s): %v", cfg.BaseURL, err)
	}
	var sleeps []time.Duration
	// Injected so a test can assert the retry policy without waiting 8 seconds.
	c.sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	t.Cleanup(c.Close)
	return c, &sleeps
}

// xmlBody wraps rows in a multistatus document.
func xmlBody(rows ...string) string {
	return `<?xml version="1.0" encoding="utf-8"?>` +
		`<d:multistatus xmlns:d="DAV:">` + strings.Join(rows, "") + `</d:multistatus>`
}

func dirRow(href string) string {
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` +
		`<d:resourcetype><d:collection/></d:resourcetype><d:getcontentlength>1</d:getcontentlength>` +
		`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
}

func fileRow(href, size, mtime, etag string) string {
	return `<d:response><d:href>` + href + `</d:href><d:propstat><d:prop>` +
		`<d:resourcetype/>` +
		`<d:getcontentlength>` + size + `</d:getcontentlength>` +
		`<d:getlastmodified>` + mtime + `</d:getlastmodified>` +
		`<d:getetag>"` + etag + `"</d:getetag>` +
		`</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`
}

func serve207(rows ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, xmlBody(rows...))
	}
}

func statusHandler(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

// --- construction ---

func TestNewRejectsUnsafeAddresses(t *testing.T) {
	bad := []string{
		"",
		"not a url",
		"ftp://host/dav",
		"//host/dav",
		"https://host/dav?token=abc",
		"https://host/dav#frag",
		"https://user:secret@host/dav",
		"https://user:" + testPassword + "@host/dav",
	}
	for _, b := range bad {
		_, err := New(Config{BaseURL: b})
		if !errors.Is(err, ErrInvalidURL) {
			t.Errorf("New(%q) err = %v, want ErrInvalidURL", b, err)
		}
		if err != nil && strings.Contains(err.Error(), testPassword) {
			t.Errorf("New(%q) leaked the password: %v", b, err)
		}
	}
}

func TestNewRejectsUnsafeRemotePaths(t *testing.T) {
	for _, p := range []string{"Music/album", "..", "/../secret", `D:\音乐`, "/a/../../b"} {
		_, err := New(Config{BaseURL: "https://host/dav", RemotePath: p})
		if !errors.Is(err, ErrInvalidURL) {
			t.Errorf("New(RemotePath %q) err = %v, want ErrInvalidURL", p, err)
		}
	}
}

func TestNewRejectsBadTLSConfiguration(t *testing.T) {
	cases := map[string]string{
		"unknown mode": "trustme",
		"empty pin":    "",
		"short pin":    base64.StdEncoding.EncodeToString([]byte("only16bytes!!!!!")),
		"not base64":   "not!!a!!pin",
	}
	for name, pin := range cases {
		mode := "pin"
		if name == "unknown mode" {
			mode, pin = "trustme", ""
		}
		_, err := New(Config{BaseURL: "https://host/dav", TLSMode: mode, CertPin: pin})
		if !errors.Is(err, ErrTLSConfig) {
			t.Errorf("%s: err = %v, want ErrTLSConfig", name, err)
		}
	}
	// A 32-byte pin and the two non-pinning modes must construct.
	for _, mode := range []string{"", "verify", "insecure", "pin"} {
		pin := ""
		if mode == "pin" {
			pin = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
		}
		if _, err := New(Config{BaseURL: "https://host/dav", TLSMode: mode, CertPin: pin}); err != nil {
			t.Errorf("mode %q: %v", mode, err)
		}
	}
}

func TestNewAppliesDefaultsAndMountPath(t *testing.T) {
	c, err := New(Config{BaseURL: "http://host:8080/remote.php/dav/files/user"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.listMax != defaultListingMax {
		t.Errorf("listMax = %d, want %d", c.listMax, defaultListingMax)
	}
	if got, want := c.mount, "/remote.php/dav/files/user"; got != want {
		t.Errorf("mount = %q, want %q", got, want)
	}
	if c.tr.MaxConnsPerHost != defaultMaxConns {
		t.Errorf("MaxConnsPerHost = %d, want %d", c.tr.MaxConnsPerHost, defaultMaxConns)
	}
	if got := c.meta.Timeout; got != defaultTimeout {
		t.Errorf("metadata timeout = %v, want %v", got, defaultTimeout)
	}
	if c.data.Timeout != 0 {
		t.Errorf("body client timeout = %v, want 0 so a long download survives", c.data.Timeout)
	}
	withRoot, err := New(Config{BaseURL: "http://host/dav", RemotePath: "/音乐/"})
	if err != nil {
		t.Fatal(err)
	}
	defer withRoot.Close()
	if got, want := withRoot.mount, "/dav/音乐"; got != want {
		t.Errorf("mount = %q, want %q", got, want)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	c, err := New(Config{BaseURL: "http://host/dav"})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	c.Close()
	var nilClient *Client
	nilClient.Close()
}

// --- error taxonomy ---

func TestKindAndErrorIdentity(t *testing.T) {
	if Kind(nil) != "" {
		t.Error("Kind(nil) must be empty")
	}
	if Kind(io.EOF) != KindUnknown {
		t.Errorf("Kind(io.EOF) = %q, want %q", Kind(io.EOF), KindUnknown)
	}
	status := statusError("list", http.StatusTooManyRequests, http.Header{"Retry-After": {"4"}}, "a.flac")
	if !errors.Is(status, ErrRateLimited) || Kind(status) != KindRateLimited {
		t.Fatalf("429 misclassified: %v (%s)", status, Kind(status))
	}
	var e *Error
	if !errors.As(status, &e) {
		t.Fatal("errors.As lost the typed error")
	}
	if e.RetryAfter != 4*time.Second || e.Status != http.StatusTooManyRequests || e.Path != "a.flac" {
		t.Errorf("unexpected fields: %+v", e)
	}
	// The taxonomy must survive the caller wrapping it again.
	if !errors.Is(fmt.Errorf("scan: %w", status), ErrRateLimited) {
		t.Error("wrapped error no longer matches its sentinel")
	}
	if errors.Is(status, ErrAuth) {
		t.Error("429 must not match ErrAuth")
	}
	// A password can never appear: it is not in any field of the error.
	if strings.Contains(status.Error(), testPassword) {
		t.Error("password in error text")
	}
}

func TestParseRetryAfterAcceptsBothForms(t *testing.T) {
	now := time.Now()
	h := http.Header{}
	h.Set("Retry-After", "2")
	if got := parseRetryAfter(h, now); got != 2*time.Second {
		t.Errorf("delta form = %v", got)
	}
	h.Set("Retry-After", now.Add(5*time.Second).UTC().Format(http.TimeFormat))
	if got := parseRetryAfter(h, now); got < 4*time.Second || got > 6*time.Second {
		t.Errorf("date form = %v", got)
	}
	h.Set("Retry-After", "3600")
	if got := parseRetryAfter(h, now); got != maxRetryWait {
		t.Errorf("clamp = %v, want %v", got, maxRetryWait)
	}
	h.Set("Retry-After", "soon maybe")
	if got := parseRetryAfter(h, now); got != 0 {
		t.Errorf("garbage = %v, want 0", got)
	}
}

// --- request shape ---

func TestPROPFINDRequestShape(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			t.Errorf("method = %s", r.Method)
		}
		if r.URL.Path != "/dav/音乐/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		serve207(dirRow("/dav/%E9%9F%B3%E4%B9%90/"))(w, r)
	})
	c, _ := newTestClient(t, Config{
		BaseURL: f.base() + "/dav", RemotePath: "/音乐",
		Username: testUser, Password: testPassword,
	})
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	got := f.all()[0]
	if got.body != propfindBody {
		t.Errorf("request body = %q, want %q", got.body, propfindBody)
	}
	if got.depth != "1" {
		t.Errorf("Depth = %q, want 1", got.depth)
	}
	if !strings.HasPrefix(got.content, "application/xml") {
		t.Errorf("Content-Type = %q", got.content)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(testUser+":"+testPassword))
	if got.auth != want {
		t.Errorf("Authorization = %q, want the Basic header", got.auth)
	}
	// Credentials belong to the header only.
	if strings.Contains(got.target, testUser) || strings.Contains(got.target, testPassword) {
		t.Errorf("request target carries credentials: %q", got.target)
	}
}

func TestStatUsesDepthZeroAndFileTarget(t *testing.T) {
	f := newFake(t, serve207(fileRow("/dav/album/track.flac", "1234", "Mon, 02 Jan 2006 15:04:05 GMT", "abc")))
	c, _ := newTestClient(t, Config{
		BaseURL: f.base() + "/dav", RemotePath: "/",
		Username: testUser, Password: testPassword,
	})
	e, err := c.Stat(context.Background(), "album/track.flac")
	if err != nil {
		t.Fatal(err)
	}
	if f.all()[0].depth != "0" {
		t.Errorf("Depth = %q, want 0", f.all()[0].depth)
	}
	if f.all()[0].target != "/dav/album/track.flac" {
		t.Errorf("target = %q", f.all()[0].target)
	}
	if e.Size != 1234 || e.ETag != "abc" || e.IsDir {
		t.Errorf("entry = %+v", e)
	}
}

func TestOptionsReturnsDAVTokens(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions {
			t.Errorf("method = %s", r.Method)
		}
		w.Header().Set("DAV", "1, 2, 1, access-control,")
		w.WriteHeader(http.StatusNoContent)
	})
	c, _ := newTestClient(t, f.config())
	tokens, err := c.Options(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1", "2", "access-control"}
	if strings.Join(tokens, ",") != strings.Join(want, ",") {
		t.Errorf("tokens = %v, want %v", tokens, want)
	}
}

// --- retry policy ---

func TestUnauthorizedIsNotRetried(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		f := newFake(t, statusHandler(code, "<html>no</html>"))
		c, sleeps := newTestClient(t, f.config())
		_, err := c.List(context.Background(), "")
		if !errors.Is(err, ErrAuth) {
			t.Errorf("status %d: err = %v, want ErrAuth", code, err)
		}
		if f.count() != 1 {
			t.Errorf("status %d: %d requests, want 1 (auth failures must not be retried)", code, f.count())
		}
		if len(*sleeps) != 0 {
			t.Errorf("status %d: slept %v", code, *sleeps)
		}
	}
}

func TestTooManyRequestsHonoursRetryAfter(t *testing.T) {
	var hits int
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		serve207(dirRow("/")).ServeHTTP(w, r)
	})
	c, sleeps := newTestClient(t, f.config())
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(*sleeps) != 1 || (*sleeps)[0] != 3*time.Second {
		t.Errorf("sleeps = %v, want exactly one 3s wait", *sleeps)
	}
}

func TestRetryAfterIsClamped(t *testing.T) {
	var hits int
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		serve207(dirRow("/")).ServeHTTP(w, r)
	})
	c, sleeps := newTestClient(t, f.config())
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(*sleeps) != 1 || (*sleeps)[0] != maxRetryWait {
		t.Errorf("sleeps = %v, want one clamped %v wait", *sleeps, maxRetryWait)
	}
}

func TestTransientFailuresUseJitteredBackoff(t *testing.T) {
	var hits int
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		serve207(dirRow("/")).ServeHTTP(w, r)
	})
	c, sleeps := newTestClient(t, f.config())
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if len(*sleeps) != 2 {
		t.Fatalf("sleeps = %v, want 2", *sleeps)
	}
	// min(500ms*2^n, 8s) with +/-25% jitter.
	for i, base := range []time.Duration{initialBackoff, initialBackoff * 2} {
		lo, hi := time.Duration(float64(base)*0.75), time.Duration(float64(base)*1.25)
		if d := (*sleeps)[i]; d < lo || d > hi {
			t.Errorf("sleep %d = %v, want within [%v, %v]", i, d, lo, hi)
		}
	}
}

func TestRetriesStopAfterThreeAttempts(t *testing.T) {
	f := newFake(t, statusHandler(http.StatusInternalServerError, "boom"))
	c, sleeps := newTestClient(t, f.config())
	_, err := c.List(context.Background(), "")
	if !errors.Is(err, ErrUnreachable) || Kind(err) != KindUnreachable {
		t.Fatalf("err = %v (%s), want unreachable", err, Kind(err))
	}
	if f.count() != maxAttempts {
		t.Errorf("%d requests, want %d", f.count(), maxAttempts)
	}
	if len(*sleeps) != maxAttempts-1 {
		t.Errorf("sleeps = %v, want %d", *sleeps, maxAttempts-1)
	}
}

func TestConnectionFailureIsUnreachable(t *testing.T) {
	// Port 1 on loopback refuses immediately: no firewall, no DNS, no wait.
	c, err := New(Config{BaseURL: "http://127.0.0.1:1/dav", Username: testUser, Password: testPassword, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.sleep = func(time.Duration) {}
	_, err = c.Options(context.Background())
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
	assertNoPassword(t, err)
}

func TestCancelledContextSurvivesErrorsIs(t *testing.T) {
	f := newFake(t, serve207(dirRow("/")))
	c, _ := newTestClient(t, f.config())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.List(ctx, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want it to still match context.Canceled", err)
	}
	if Kind(err) != KindUnreachable {
		t.Errorf("kind = %s, want unreachable", Kind(err))
	}
}

// assertNoPassword is the credential rule: no error this package produces may
// quote the password, because these strings are written to the activity log.
func assertNoPassword(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if strings.Contains(err.Error(), testPassword) {
		t.Errorf("error text contains the password: %v", err)
	}
	if strings.Contains(err.Error(), "Authorization") {
		t.Errorf("error text mentions the credential header: %v", err)
	}
}

func TestCredentialsNeverReachAnErrorMessage(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		h    http.HandlerFunc
		call func(*Client) error
	}{
		{"401 list", statusHandler(http.StatusUnauthorized, "x"), func(c *Client) error { _, err := c.List(ctx, "a"); return err }},
		{"403 stat", statusHandler(http.StatusForbidden, "x"), func(c *Client) error { _, err := c.Stat(ctx, "a"); return err }},
		{"404 open", statusHandler(http.StatusNotFound, "x"), func(c *Client) error { _, err := c.Open(ctx, "a"); return err }},
		{"500 options", statusHandler(http.StatusNotImplemented, "x"), func(c *Client) error { _, err := c.Options(ctx); return err }},
		{"html as listing", statusHandler(http.StatusOK, "<html><body>Sign in</body></html>"), func(c *Client) error { _, err := c.List(ctx, "a"); return err }},
		{"broken xml", statusHandler(http.StatusOK, "<multistatus><oops"), func(c *Client) error { _, err := c.List(ctx, "a"); return err }},
		{"empty body", statusHandler(http.StatusOK, ""), func(c *Client) error { _, err := c.List(ctx, "a"); return err }},
		{"redirect", statusHandler(http.StatusMovedPermanently, ""), func(c *Client) error { _, err := c.List(ctx, "a"); return err }},
		{"walk", statusHandler(http.StatusInternalServerError, "x"), func(c *Client) error { _, err := c.ListTree(ctx, func(Entry) error { return nil }); return err }},
		{"range", statusHandler(http.StatusRequestedRangeNotSatisfiable, "x"), func(c *Client) error { _, err := c.SupportsRange(ctx, "a"); return err }},
	}
	for _, tc := range cases {
		f := newFake(t, tc.h)
		cfg := f.config()
		cfg.Password = testPassword
		c, _ := newTestClient(t, cfg)
		c.sleep = func(time.Duration) {}
		if err := tc.call(c); err == nil {
			t.Errorf("%s: expected an error", tc.name)
			continue
		} else {
			assertNoPassword(t, err)
		}
	}
	// The construction-time rejection must not echo a pasted credential either.
	_, err := New(Config{BaseURL: "https://u:" + testPassword + "@host/dav"})
	assertNoPassword(t, err)
	// Neither must an unreachable host, whose net/http error embeds the URL.
	dead, err := New(Config{BaseURL: "http://127.0.0.1:1/dav", Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	defer dead.Close()
	dead.sleep = func(time.Duration) {}
	assertNoPassword(t, mustFailList(t, dead))
}

func mustFailList(t *testing.T, c *Client) error {
	t.Helper()
	_, err := c.List(context.Background(), "")
	if err == nil {
		t.Fatal("expected the dead endpoint to fail")
	}
	return err
}

// --- TLS modes ---

// pinOf reads the fingerprint a user would paste, straight off the certificate
// the fake server is serving.
func pinOf(srv *httptest.Server) string {
	return SPKIPin(srv.Certificate().RawSubjectPublicKeyInfo)
}

func TestPinModeAcceptsThePinnedServer(t *testing.T) {
	f := newFakeTLS(t, serve207(dirRow("/"), fileRow("/a.flac", "10", "Mon, 02 Jan 2006 15:04:05 GMT", "e1")))
	c, _ := newTestClient(t, Config{
		BaseURL: f.base(), RemotePath: "/", Username: testUser, Password: testPassword,
		TLSMode: "pin", CertPin: pinOf(f.srv),
	})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatalf("pinned handshake rejected: %v", err)
	}
	if len(entries) != 1 || entries[0].Path != "a.flac" {
		t.Errorf("entries = %+v", entries)
	}
}

func TestPinModeRejectsADifferentCertificate(t *testing.T) {
	good := newFakeTLS(t, serve207(dirRow("/")))
	bad := newFakeTLSWithOwnKey(t, serve207(dirRow("/")))
	c, _ := newTestClient(t, Config{
		BaseURL: bad.base(), RemotePath: "/", Username: testUser, Password: testPassword,
		TLSMode: "pin", CertPin: pinOf(good.srv),
	})
	_, err := c.List(context.Background(), "")
	if !errors.Is(err, ErrTLSUntrusted) || Kind(err) != KindTLSUntrusted {
		t.Fatalf("err = %v (%s), want tls_untrusted", err, Kind(err))
	}
	assertNoPassword(t, err)
	if bad.count() != 0 {
		t.Errorf("the handshake should have failed before any request was served, saw %d", bad.count())
	}
}

func TestVerifyModeRejectsSelfSigned(t *testing.T) {
	f := newFakeTLS(t, serve207(dirRow("/")))
	for _, mode := range []string{"", "verify"} {
		c, err := New(Config{BaseURL: f.base(), TLSMode: mode, Password: testPassword})
		if err != nil {
			t.Fatal(err)
		}
		c.sleep = func(time.Duration) {}
		_, err = c.List(context.Background(), "")
		if !errors.Is(err, ErrTLSUntrusted) {
			t.Errorf("mode %q: err = %v (%s), want tls_untrusted", mode, err, Kind(err))
		}
		assertNoPassword(t, err)
		c.Close()
	}
}

func TestInsecureModeAcceptsSelfSigned(t *testing.T) {
	f := newFakeTLS(t, serve207(dirRow("/"), fileRow("/x.flac", "7", "Mon, 02 Jan 2006 15:04:05 GMT", "e2")))
	c, _ := newTestClient(t, Config{BaseURL: f.base(), TLSMode: "insecure", Password: testPassword})
	entries, err := c.List(context.Background(), "")
	if err != nil {
		t.Fatalf("insecure mode should connect: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("entries = %+v", entries)
	}
}

func TestPinHelpersAgree(t *testing.T) {
	f := newFakeTLS(t, serve207(dirRow("/")))
	fromCert, err := PinFromDERCertificate(f.srv.Certificate().Raw)
	if err != nil {
		t.Fatal(err)
	}
	if fromCert != pinOf(f.srv) {
		t.Errorf("PinFromDERCertificate = %q, want %q", fromCert, pinOf(f.srv))
	}
	// An unpinned paste of the same digest must validate, so a fingerprint copied
	// without its padding is not a broken source.
	raw, derr := base64.StdEncoding.DecodeString(fromCert)
	if derr != nil {
		t.Fatal(derr)
	}
	c, err := New(Config{BaseURL: f.base(), TLSMode: "pin", CertPin: base64.RawStdEncoding.EncodeToString(raw)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Errorf("unpadded pin refused: %v", err)
	}
}

// TestNormalizePinAcceptsWhatToolsPrint covers the paste path: certificate tools
// print colon-separated hex, the package stores base64, and a pin that quietly
// stops matching because of punctuation reads as "the NAS changed its key".
func TestNormalizePinAcceptsWhatToolsPrint(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i*7 + 3)
	}
	canonical := base64.StdEncoding.EncodeToString(raw)
	hexed := make([]string, 0, len(raw))
	for _, b := range raw {
		hexed = append(hexed, fmt.Sprintf("%02X", b))
	}
	for _, in := range []string{
		canonical,
		strings.Join(hexed, ":"),
		strings.ToLower(strings.Join(hexed, "-")),
		strings.Join(hexed, " "),
	} {
		got, err := NormalizePin(in)
		if err != nil {
			t.Errorf("NormalizePin(%q): %v", in, err)
			continue
		}
		if got != canonical {
			t.Errorf("NormalizePin(%q) = %q, want %q", in, got, canonical)
		}
	}
	for _, bad := range []string{"", "not-a-pin", base64.StdEncoding.EncodeToString(raw[:31]), "zz"} {
		if got, err := NormalizePin(bad); err == nil {
			t.Errorf("NormalizePin(%q) = %q, want an error", bad, got)
		}
	}
}

// The mode names are what a source stores in the database, so they must be the
// strings newTLSConfig switches on, not constants that drifted away from it.
func TestTLSModeNames(t *testing.T) {
	f := newFakeTLS(t, serve207(dirRow("/"), fileRow("/a.flac", "3", "Mon, 02 Jan 2006 15:04:05 GMT", "e")))
	if TLSVerify != "verify" || TLSPin != "pin" || TLSInsecure != "insecure" {
		t.Fatalf("mode names changed: %q %q %q", TLSVerify, TLSPin, TLSInsecure)
	}
	c, err := New(Config{BaseURL: f.base(), TLSMode: TLSInsecure, Password: testPassword})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.List(context.Background(), ""); err != nil {
		t.Errorf("TLSInsecure constant does not work: %v", err)
	}
	if _, err := New(Config{BaseURL: f.base(), TLSMode: TLSPin}); err == nil {
		t.Error("pin mode without a pin must be refused at construction")
	}
}
