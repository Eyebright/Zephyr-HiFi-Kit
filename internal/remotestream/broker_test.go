package remotestream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hifihub/server/internal/webdav"
)

// The credential strings below exist only so that every leakage assertion has something to
// look for. A change that starts echoing an Authorization header, an upstream error body, or
// a password in a minted URL fails here rather than in a production log.
const (
	testUser = "listen"
	testPass = "s3cr3t-dav-pass"
	testRel  = "album.flac"
)

// fakeDAV is one album behind HTTP Basic, with the two behaviours a real NAS adds on top of
// a static file server: a genuine Range answer, and a Content-Length on HEAD.
type fakeDAV struct {
	body []byte
	// ignoreRanges reproduces the gateway that accepts a Range header and answers the whole
	// object anyway. It is the one failure mode that becomes corrupt audio instead of an
	// error, so the proxy has to refuse it.
	ignoreRanges bool
	// badPassword makes the server reject the credential it is given, so the upstream answer
	// is a 401 whose body quotes the share path.
	badPassword bool

	mu       sync.Mutex
	rangeReq int
	fullReq  int
	headReq  int
	lastAuth string
}

func (f *fakeDAV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.lastAuth = r.Header.Get("Authorization")
	switch {
	case r.Method == http.MethodHead:
		f.headReq++
	case r.Header.Get("Range") != "":
		f.rangeReq++
	default:
		f.fullReq++
	}
	badAuth := f.badPassword
	if badAuth {
		_, sent, _ := r.BasicAuth()
		badAuth = sent != testPass
	}
	f.mu.Unlock()
	if badAuth {
		w.Header().Set("WWW-Authenticate", `Basic realm="WebDAV"`)
		http.Error(w, fmt.Sprintf("401 Unauthorized for /music/%s", testRel), http.StatusUnauthorized)
		return
	}
	if path.Clean(r.URL.Path) != "/music/"+testRel {
		http.Error(w, "not found: "+r.URL.Path, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "audio/flac")
	w.Header().Set("Accept-Ranges", "bytes")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", fmt.Sprint(len(f.body)))
		return
	}
	v := r.Header.Get("Range")
	if v == "" || f.ignoreRanges {
		// The ignoreRanges branch is the lie: a 200 carrying the whole file in answer to a
		// range request, which a decoder then misreads as the window it asked for.
		w.Header().Set("Content-Length", fmt.Sprint(len(f.body)))
		_, _ = w.Write(f.body)
		return
	}
	start, end, ok := parseTestRange(v, int64(len(f.body)))
	if !ok {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(f.body)))
		http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(f.body)))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(f.body[start : end+1])
}

// parseTestRange understands only the shapes webdav.Object sends: "a-b", "a-", "-n".
func parseTestRange(v string, size int64) (int64, int64, bool) {
	if !strings.HasPrefix(v, "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimPrefix(v, "bytes=")
	i := strings.IndexByte(spec, '-')
	if i < 0 {
		return 0, 0, false
	}
	head, tail := spec[:i], spec[i+1:]
	var start, end int64
	if head == "" {
		var n int64
		if _, err := fmt.Sscanf(tail, "%d", &n); err != nil || n <= 0 || n > size {
			return 0, 0, false
		}
		start, end = size-n, size-1
	} else {
		if _, err := fmt.Sscanf(head, "%d", &start); err != nil || start >= size {
			return 0, 0, false
		}
		end = size - 1
		if tail != "" {
			if _, err := fmt.Sscanf(tail, "%d", &end); err != nil || end < start {
				return 0, 0, false
			}
			if end >= size {
				end = size - 1
			}
		}
	}
	return start, end, true
}

func testBody(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return b
}

// davDealer opens through the real WebDAV client, so the passthrough tests cover the request
// the proxy actually produces rather than a stand-in. The error mapping mirrors
// internal/library's, because only this package's sentinels mean anything to the handler.
func davDealer(srv *httptest.Server, password string) DealerFunc {
	return func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		client, err := webdav.New(webdav.Config{
			BaseURL: srv.URL, RemotePath: "/music", Username: testUser, Password: password,
			Timeout: 2 * time.Second,
		})
		if err != nil {
			return nil, 0, "", err
		}
		obj, err := client.Open(ctx, testRel)
		if err != nil {
			client.Close()
			return nil, 0, "", mapDAVError(err)
		}
		return &hostedObject{Object: obj, client: client}, obj.Size(), "audio/flac", nil
	}
}

func mapDAVError(err error) error {
	switch webdav.Kind(err) {
	case webdav.KindRangeUnsupported:
		return fmt.Errorf("%w: %s", ErrNoRange, err)
	case webdav.KindNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, err)
	default:
		return err
	}
}

// hostedObject ties the connection pool to the object lifetime the way the library's dealer
// does: one request, one client, closed when the response is done with it. The error mapping
// is the library's job in production and is repeated here so the tests exercise the same
// contract the broker is actually given.
type hostedObject struct {
	*webdav.Object
	client *webdav.Client
}

func (o *hostedObject) ReadAt(p []byte, off int64) (int, error) {
	n, err := o.Object.ReadAt(p, off)
	return n, mapDAVError(err)
}

func (o *hostedObject) Close() error {
	err := o.Object.Close()
	o.client.Close()
	return err
}

func newBroker(t *testing.T, dealer Dealer, opts ...Option) *Broker {
	t.Helper()
	b, err := New(dealer, opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = b.Shutdown() })
	return b
}

func mustOpen(t *testing.T, b *Broker, trackID string) (string, func()) {
	t.Helper()
	u, release, err := b.Open(trackID)
	if err != nil {
		t.Fatalf("Open(%q): %v", trackID, err)
	}
	t.Cleanup(release)
	return u, release
}

// TestRangePassthrough is the whole reason the proxy exists: one range from the decoder
// becomes one range to the share, with the upstream's headers intact.
func TestRangePassthrough(t *testing.T) {
	body := testBody(9000)
	origin := &fakeDAV{body: body}
	srv := httptest.NewServer(origin)
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, _ := mustOpen(t, b, "trk-1")
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Range", "bytes=1000-1999")
	got, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy get: %v", err)
	}
	defer got.Body.Close()
	payload, err := io.ReadAll(got.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if got.StatusCode != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", got.StatusCode)
	}
	if cr := got.Header.Get("Content-Range"); cr != "bytes 1000-1999/9000" {
		t.Errorf("Content-Range = %q, want bytes 1000-1999/9000", cr)
	}
	if cl := got.Header.Get("Content-Length"); cl != "1000" {
		t.Errorf("Content-Length = %q, want 1000", cl)
	}
	if ar := got.Header.Get("Accept-Ranges"); ar != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", ar)
	}
	if ct := got.Header.Get("Content-Type"); ct != "audio/flac" {
		t.Errorf("Content-Type = %q, want audio/flac", ct)
	}
	if string(payload) != string(body[1000:2000]) {
		t.Fatalf("body = %d bytes starting %q, want the 1000-1999 window", len(payload), head(payload))
	}
	origin.mu.Lock()
	ranges, full := origin.rangeReq, origin.fullReq
	origin.mu.Unlock()
	if ranges == 0 {
		t.Error("the share saw no range request: the proxy fetched the whole file")
	}
	if full > 0 {
		t.Errorf("the share saw %d whole-object requests for one ranged read", full)
	}
}

func head(b []byte) string {
	if len(b) > 8 {
		return string(b[:8])
	}
	return string(b)
}

// TestWholeGetMatchesUpstreamLength: the length must come from the live object. A row whose
// size went stale would otherwise become a truncated or padded track.
func TestWholeGetMatchesUpstreamLength(t *testing.T) {
	body := testBody(5000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, _ := mustOpen(t, b, "trk-whole")
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("Content-Length") != "5000" {
		t.Errorf("Content-Length = %q, want 5000", resp.Header.Get("Content-Length"))
	}
	if string(got) != string(body) {
		t.Errorf("body = %d bytes, want %d", len(got), len(body))
	}
}

// TestHeadCarriesMetadataOnly: a decoder probes with HEAD before it asks for windows.
func TestHeadCarriesMetadataOnly(t *testing.T) {
	body := testBody(3000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, _ := mustOpen(t, b, "trk-head")
	req, _ := http.NewRequest(http.MethodHead, u, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if resp.ContentLength != 3000 {
		t.Errorf("Content-Length = %d, want 3000", resp.ContentLength)
	}
	if leftover, _ := io.ReadAll(resp.Body); len(leftover) != 0 {
		t.Errorf("HEAD body = %d bytes, want 0", len(leftover))
	}
}

// TestUpstreamIgnoresRangeIsFailure is the brief's hardest rule: a server that answers 200 to
// a Range request must produce an HTTP failure here, never a body that is quietly the wrong
// window.
func TestUpstreamIgnoresRangeIsFailure(t *testing.T) {
	body := testBody(8000)
	srv := httptest.NewServer(&fakeDAV{body: body, ignoreRanges: true})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, _ := mustOpen(t, b, "trk-norange")
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", "bytes=4000-4999")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusPartialContent || resp.StatusCode == http.StatusOK {
		t.Fatalf("status = %d: a range request was answered with a body", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501 (this server will never support ranges)", resp.StatusCode)
	}
	if len(got) > 64 {
		t.Errorf("error body is %d bytes, want a status text only", len(got))
	}
}

// TestRangePastEndAnswers416 keeps the real total on the wire, which is the only way a
// seeking decoder can recover its position.
func TestRangePastEndAnswers416(t *testing.T) {
	body := testBody(2000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, _ := mustOpen(t, b, "trk-end")
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", "bytes=9000-9500")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("status = %d, want 416", resp.StatusCode)
	}
	if cr := resp.Header.Get("Content-Range"); cr != "bytes */2000" {
		t.Errorf("Content-Range = %q, want bytes */2000", cr)
	}
}

// TestTokenAuthorisation covers the three ways a stream URL can be wrong: forged, expired,
// and valid for another track.
func TestTokenAuthorisation(t *testing.T) {
	body := testBody(2000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass), WithIdleTimeout(400*time.Millisecond))

	u, release := mustOpen(t, b, "trk-a")
	token, trackID, ok := splitTarget(mustURL(t, u).Path)
	if !ok {
		t.Fatalf("minted URL %q is not a valid session target", u)
	}
	if trackID != "trk-a" {
		t.Fatalf("url track = %q", trackID)
	}
	base := "http://" + b.Addr()

	forged := strings.Repeat("0", len(token))
	if forged == token {
		forged = strings.Repeat("1", len(token))
	}
	if s := requestStatus(t, base+"/"+forged+"/"+trackID, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("forged token: status %d, want 404", s)
	}
	tampered := token[:len(token)-1]
	if token[len(token)-1] == 'a' {
		tampered += "b"
	} else {
		tampered += "a"
	}
	if s := requestStatus(t, base+"/"+tampered+"/"+trackID, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("tampered token: status %d, want 404", s)
	}
	// A token is bound to one track, so rewriting the id is a different refusal than guessing
	// a token: 403, and never a stream of someone else's album.
	if s := requestStatus(t, base+"/"+token+"/trk-b", http.MethodGet); s != http.StatusForbidden {
		t.Errorf("foreign track id: status %d, want 403", s)
	}
	// A malformed target must be indistinguishable from an unknown token.
	for _, p := range []string{"/", "/" + token, "/" + token + "/" + trackID + "/x", "/short/" + trackID} {
		if s := requestStatus(t, base+p, http.MethodGet); s != http.StatusNotFound {
			t.Errorf("target %q: status %d, want 404", p, s)
		}
	}
	if s := requestStatus(t, u, http.MethodHead); s != http.StatusOK {
		t.Fatalf("live session HEAD: status %d, want 200", s)
	}
	// The idle deadline is refreshed by traffic, and expires without it: a killed ffmpeg must
	// not leave an authorisation behind forever.
	time.Sleep(700 * time.Millisecond)
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("expired session: status %d, want 404", s)
	}
	if n := b.Sessions(); n != 0 {
		t.Errorf("Sessions() = %d after expiry, want 0", n)
	}
	release()
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u
}

// requestStatus reports the status of one request, or -1 when the transport itself failed —
// for this proxy that can only mean the listener is gone.
func requestStatus(t *testing.T, raw, method string) int {
	t.Helper()
	req, err := http.NewRequest(method, raw, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Logf("request %s failed: %v", raw, err)
		return -1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode
}

// TestReleaseRevokesTheSession is the difference between a stream URL and a share password.
func TestReleaseRevokesTheSession(t *testing.T) {
	body := testBody(1000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))

	u, release := mustOpen(t, b, "trk-rel")
	if n := b.Sessions(); n != 1 {
		t.Fatalf("Sessions() = %d, want 1", n)
	}
	release()
	release() // idempotent: a caller may defer it and still hand it to a teardown path
	if n := b.Sessions(); n != 0 {
		t.Errorf("Sessions() = %d after release, want 0", n)
	}
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Errorf("released session: status %d, want 404", s)
	}
}

// TestSessionCap bounds simultaneous streams, and proves the cap counts live sessions rather
// than everything ever minted.
func TestSessionCap(t *testing.T) {
	body := testBody(1000)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass), WithMaxSessions(2))

	u1, r1, err := b.Open("trk-1")
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	u2, r2, err := b.Open("trk-2")
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer r2()
	if s := requestStatus(t, u1, http.MethodGet); s != http.StatusOK {
		t.Fatalf("first session status %d, want 200", s)
	}
	if s := requestStatus(t, u2, http.MethodGet); s != http.StatusOK {
		t.Fatalf("second session status %d, want 200", s)
	}
	u3, r3, err := b.Open("trk-3")
	if !errors.Is(err, ErrTooManySessions) {
		t.Fatalf("third open err = %v, want ErrTooManySessions", err)
	}
	if u3 != "" || r3 != nil {
		t.Error("a refused open must not hand out a URL or a release")
	}
	r1()
	if _, rr, err := b.Open("trk-4"); err != nil {
		t.Errorf("open after a release: %v, want the slot reused", err)
	} else {
		rr()
	}
}

// TestConcurrentOpensRespectCap runs the cap from many goroutines: the number of sessions
// that can be streamed at once must never exceed the configured limit, even when the minting
// is raced.
func TestConcurrentOpensRespectCap(t *testing.T) {
	body := testBody(64)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	const cap = 3
	b := newBroker(t, davDealer(srv, testPass), WithMaxSessions(cap))

	var wg sync.WaitGroup
	var ok, refused atomic.Int64
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, release, err := b.Open(fmt.Sprintf("trk-%d", i))
			if err != nil {
				if !errors.Is(err, ErrTooManySessions) {
					t.Errorf("open %d: %v", i, err)
				}
				refused.Add(1)
				return
			}
			ok.Add(1)
			if s := b.Sessions(); s > cap {
				t.Errorf("Sessions() = %d exceeds the cap %d", s, cap)
			}
			time.Sleep(5 * time.Millisecond)
			release()
		}(i)
	}
	wg.Wait()
	if ok.Load() <= cap {
		t.Logf("granted %d, refused %d", ok.Load(), refused.Load())
	}
	if got := b.Sessions(); got != 0 {
		t.Errorf("Sessions() = %d after every release, want 0", got)
	}
}

// TestUpstreamDownIsACleanError: a dead NAS answers with a status, not with an empty 200. An
// empty success is what a decoder reports as "end of track" — silent music.
func TestUpstreamDownIsACleanError(t *testing.T) {
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return nil, 0, "", fmt.Errorf("webdav: Get %q: %w", "http://192.0.2.1/music/album.flac", webdav.ErrUnreachable)
	}))
	u, _ := mustOpen(t, b, "trk-dead")
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", "bytes=0-99")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		t.Fatal("a dead upstream answered successfully")
	}
	if len(body) > 64 {
		t.Errorf("error body = %d bytes, want a status text", len(body))
	}
	if strings.Contains(string(body), "192.0.2.1") {
		t.Error("the error body echoed the upstream host")
	}
}

// TestGoneObjectAnswers404 keeps "the album was deleted" apart from "the NAS is broken": the
// library stops retrying on the first one.
func TestGoneObjectAnswers404(t *testing.T) {
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return nil, 0, "", fmt.Errorf("%w: album.flac", ErrNotFound)
	}))
	u, _ := mustOpen(t, b, "trk-gone")
	if s := requestStatus(t, u, http.MethodGet); s != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", s)
	}
}

// TestMidStreamFailureIsNotACleanEOF is the truncation guard: once the headers are on the
// wire a dead upstream must break the response rather than end it.
func TestMidStreamFailureIsNotACleanEOF(t *testing.T) {
	size := int64(readChunk) + 2048
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return &flakyObject{size: size, failAt: int64(readChunk) - 1024}, size, "audio/flac", nil
	}))
	u, _ := mustOpen(t, b, "trk-flaky")
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	got, rerr := io.ReadAll(resp.Body)
	if rerr == nil {
		t.Fatalf("read finished cleanly after %d of %d bytes: a truncated body becomes a short track",
			len(got), size)
	}
	if int64(len(got)) >= size {
		t.Errorf("read %d bytes, expected the stream to stop at the failure", len(got))
	}
}

// flakyObject serves a virtual file and dies at a chosen offset, like a share whose handle
// goes away halfway through an album.
type flakyObject struct {
	size   int64
	failAt int64
}

func (o *flakyObject) ReadAt(p []byte, off int64) (int, error) {
	if off >= o.failAt {
		return 0, errors.New("webdav: connection reset by peer")
	}
	n := int64(len(p))
	if off+n > o.failAt {
		n = o.failAt - off
	}
	for i := int64(0); i < n; i++ {
		p[i] = byte('a' + (off+i)%26)
	}
	return int(n), nil
}

func (o *flakyObject) Close() error { return nil }

// memObject is a real file's semantics: short reads at the end report io.EOF.
type memObject struct{ data []byte }

func (o *memObject) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(o.data)) {
		return 0, io.EOF
	}
	n := copy(p, o.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (o *memObject) Close() error { return nil }

// TestUnknownSizeNeverClaimsALength: an upstream that will not state a length may be streamed
// until EOF, and a Range request to it degrades to a whole 200 exactly as RFC 7233 requires —
// the alternative is a 206 whose body is not the window.
func TestUnknownSizeNeverClaimsALength(t *testing.T) {
	data := testBody(400)
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return &memObject{data: data}, 0, "audio/flac", nil
	}))
	u, _ := mustOpen(t, b, "trk-unknown")
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", "bytes=0-99")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	// The handler promises no length; net/http may still compute one when the whole body
	// fits in its buffer before the response ends, which is honest. The property under test
	// is that a Range request never becomes a 206 the proxy cannot fill.
	if resp.Header.Get("Content-Range") != "" {
		t.Errorf("Content-Range = %q for an object of unknown length", resp.Header.Get("Content-Range"))
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(data) {
		t.Errorf("body = %d bytes, want the whole %d", len(got), len(data))
	}
}

// TestCredentialNeverLeaks checks every surface a secret could reach: the minted URL, the
// response headers, the error body, and the request the proxy makes upstream.
func TestCredentialNeverLeaks(t *testing.T) {
	body := testBody(2000)
	origin := &fakeDAV{body: body, badPassword: true}
	srv := httptest.NewServer(origin)
	defer srv.Close()
	// The dealer holds one password and the share refuses it: the resulting 401 quotes the
	// share path, and none of that may reach the caller.
	b := newBroker(t, davDealer(srv, "dealer-held-secret"))

	u, release := mustOpen(t, b, "trk-leak")
	defer release()
	for _, secret := range []string{"dealer-held-secret", testPass, testUser} {
		if strings.Contains(u, secret) {
			t.Errorf("stream URL %q contains %q", u, secret)
		}
	}
	if !strings.HasPrefix(u, "http://127.0.0.1:") {
		t.Errorf("stream URL %q is not loopback", u)
	}
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	// A caller that sends its own Authorization header must not have it replayed against the
	// share: the upstream credential belongs to the dealer alone.
	const canary = "caller-canary-token"
	req.Header.Set("Authorization", "Bearer "+canary)
	req.Header.Set("Range", "bytes=500-999")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	payload, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		t.Fatalf("a refused upstream credential answered %d", resp.StatusCode)
	}
	text := string(payload)
	for _, secret := range []string{"dealer-held-secret", testPass, canary, "/music/"} {
		if strings.Contains(text, secret) {
			t.Errorf("the %d-byte error body leaked %q: %s", len(payload), secret, text)
		}
	}
	for name, values := range resp.Header {
		for _, v := range append(values, name) {
			for _, secret := range []string{"dealer-held-secret", testPass, canary} {
				if strings.Contains(v, secret) {
					t.Errorf("header %q leaked %q", name, secret)
				}
			}
		}
	}
	origin.mu.Lock()
	auth := origin.lastAuth
	origin.mu.Unlock()
	if strings.Contains(auth, canary) {
		t.Error("the proxy forwarded the caller's Authorization header to the share")
	}
	if !strings.Contains(auth, "Basic ") {
		t.Errorf("the share saw %q: the dealer's own credential should be the only one", auth)
	}
}

// TestMethodGateAndLoopbackBind covers the two properties that stop this listener from
// becoming an open proxy: it answers nothing but reads, and only on this host.
func TestMethodGateAndLoopbackBind(t *testing.T) {
	body := testBody(100)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b := newBroker(t, davDealer(srv, testPass))
	if err := b.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := b.Start(); err != nil {
		t.Fatalf("second Start: %v, want idempotent", err)
	}
	addr := b.Addr()
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("Addr() = %q, want a loopback bind", addr)
	}
	u, _ := mustOpen(t, b, "trk-method")
	if !strings.HasPrefix(u, "http://"+addr) {
		t.Fatalf("Open returned %q, want the bound address %q", u, addr)
	}
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader("x"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", resp.StatusCode)
	}
	if allow := resp.Header.Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow = %q, want \"GET, HEAD\"", allow)
	}
	// A non-loopback dial must never succeed: the bind is the security property, so assert it
	// rather than trusting the literal in Start.
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Errorf("broker listens on %q, which is not loopback", host)
	}
}

// TestClientDisconnectCancelsUpstream is what stops a killed ffmpeg from streaming an album
// into a socket nobody is draining.
func TestClientDisconnectCancelsUpstream(t *testing.T) {
	var cancelled atomic.Bool
	var reads atomic.Int64
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return &hangingObject{ctx: ctx, reads: &reads, cancelled: &cancelled}, int64(readChunk) * 4, "audio/flac", nil
	}))
	u, _ := mustOpen(t, b, "trk-cancel")
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	// The first window arrives, so the handler is provably inside the copy loop when the
	// client hangs up.
	if _, err := resp.Body.Read(make([]byte, 4096)); err != nil {
		resp.Body.Close()
		cancel()
		t.Fatalf("first read: %v", err)
	}
	cancel()
	resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cancelled.Load() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the upstream context was not cancelled when the client hung up")
}

// hangingObject answers the first window and then blocks in ReadAt until its context is done,
// which is the only way to observe that the proxy threads the request context upstream.
type hangingObject struct {
	ctx       context.Context
	reads     *atomic.Int64
	cancelled *atomic.Bool
}

func (o *hangingObject) ReadAt(p []byte, off int64) (int, error) {
	if o.reads.Add(1) == 1 {
		for i := range p {
			p[i] = 'a'
		}
		return len(p), nil
	}
	select {
	case <-o.ctx.Done():
		o.cancelled.Store(true)
		return 0, o.ctx.Err()
	case <-time.After(5 * time.Second):
		for i := range p {
			p[i] = 'z'
		}
		return len(p), nil
	}
}

func (o *hangingObject) Close() error { return nil }

// TestShutdownStopsTheBroker: no lingering listener and no live authorisation after the
// server goes away.
func TestShutdownStopsTheBroker(t *testing.T) {
	body := testBody(100)
	srv := httptest.NewServer(&fakeDAV{body: body})
	defer srv.Close()
	b, err := New(davDealer(srv, testPass))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	u, _, err := b.Open("trk-shut")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	addr := b.Addr()
	if err := b.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if err := b.Shutdown(); err != nil {
		t.Errorf("second Shutdown: %v, want nil", err)
	}
	if n := b.Sessions(); n != 0 {
		t.Errorf("Sessions() = %d after Shutdown, want 0", n)
	}
	if _, _, err := b.Open("trk-after"); !errors.Is(err, ErrStopped) {
		t.Errorf("Open after Shutdown = %v, want ErrStopped", err)
	}
	if err := b.Start(); !errors.Is(err, ErrStopped) {
		t.Errorf("Start after Shutdown = %v, want ErrStopped", err)
	}
	conn, cerr := (&net.Dialer{Timeout: time.Second}).Dial("tcp", addr)
	if cerr == nil {
		conn.Close()
		t.Error("the loopback listener is still accepting after Shutdown")
	}
	if s := requestStatus(t, u, http.MethodGet); s == http.StatusOK || s == http.StatusPartialContent {
		t.Errorf("a request after Shutdown answered %d", s)
	}
}

// TestOpenRejectsUnsafeTrackIDs: a track id is one URL segment, and an id that can become two
// can address a session it was not minted for.
func TestOpenRejectsUnsafeTrackIDs(t *testing.T) {
	b := newBroker(t, DealerFunc(func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
		return &memObject{data: testBody(10)}, 10, "audio/flac", nil
	}))
	for _, id := range []string{"", "trk/1", "../etc/passwd", "trk 1", "trk%2f1", "..hidden", "trk\n1", "trk?a=b", strings.Repeat("x", 300)} {
		if _, _, err := b.Open(id); !errors.Is(err, ErrBadTrackID) {
			t.Errorf("Open(%q) = %v, want ErrBadTrackID", id, err)
		}
	}
	if n := b.Sessions(); n != 0 {
		t.Errorf("rejected opens left %d sessions behind", n)
	}
	// A real id round-trips, which is what the escape rules are traded against.
	if u, release, err := b.Open("trk-8f2a19c0-1"); err != nil {
		t.Errorf("Open(valid id) = %v", err)
	} else {
		if _, _, ok := splitTarget(mustURL(t, u).Path); !ok {
			t.Errorf("minted URL %q does not parse back into a session target", u)
		}
		release()
	}
}

// TestNoDealerIsNotABroker keeps a wiring mistake at construction time rather than at the
// first play, where the only symptom would be a stream that always answers 502.
func TestNoDealerIsNotABroker(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrNoDealer) {
		t.Fatalf("New(nil) = %v, want ErrNoDealer", err)
	}
}
