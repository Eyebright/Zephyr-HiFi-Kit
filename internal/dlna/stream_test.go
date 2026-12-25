package dlna

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const pullData = "0123456789abcdefghij"

// testSource is a stream whose bytes live in memory. It records the offset of the last open
// so a test can tell a whole-object GET from a ranged reopen without sharing a slice across
// the handler's goroutine.
type testSource struct {
	data   []byte
	opens  atomic.Int32
	lastAt atomic.Int64
	failAt int64
}

// newPullSource defaults to a source that always opens; failAt is set explicitly by the one
// test that wants an opener which fails.
func newPullSource(data []byte) *testSource {
	return &testSource{data: data, failAt: -1}
}

func (s *testSource) stream(contentType string) Stream {
	return Stream{
		ContentType: contentType,
		Length:      int64(len(s.data)),
		Open: func(offset int64) (io.ReadCloser, error) {
			s.opens.Add(1)
			s.lastAt.Store(offset)
			if offset == s.failAt {
				return nil, errors.New("source is gone")
			}
			return io.NopCloser(bytes.NewReader(s.data[offset:])), nil
		},
	}
}

func newTestBroker(t *testing.T) *Broker {
	t.Helper()
	b, err := NewPullBroker("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// mint publishes a stream on this broker's loopback address and returns its URL with the
// release, so a test that wants to check the released behaviour can hold on to it.
func mint(t *testing.T, b *Broker, owner string, s Stream) (string, func()) {
	t.Helper()
	url, release, err := b.Mint(b.Addr(), owner, s)
	if err != nil {
		t.Fatal(err)
	}
	return url, release
}

func fetch(t *testing.T, method, url string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// A renderer that is handed a URL asks for the whole object, or for a window of it. Both
// answers have to carry exactly the bytes they promise: a body that disagrees with its
// Content-Length plays as a damaged track, and the device has no way to say so.
func TestPullServesWholeAndRanged(t *testing.T) {
	b := newTestBroker(t)
	src := newPullSource([]byte(pullData))
	url, release := mint(t, b, "a", src.stream("audio/wav"))
	defer release()

	resp, body := fetch(t, http.MethodGet, url, nil)
	if resp.StatusCode != http.StatusOK || string(body) != pullData {
		t.Fatalf("whole = %d %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(pullData)) {
		t.Fatalf("Content-Length = %q", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "audio/wav" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q", got)
	}
	if resp.TransferEncoding != nil {
		t.Fatalf("chunked transfer = %v", resp.TransferEncoding)
	}
	if src.lastAt.Load() != 0 {
		t.Fatalf("whole read opened at %d", src.lastAt.Load())
	}

	for _, tc := range []struct {
		header       string
		status       int
		want         string
		contentRange string
		start        int64
	}{
		{"bytes=10-", 206, "abcdefghij", "bytes 10-19/20", 10},
		{"bytes=4-7", 206, "4567", "bytes 4-7/20", 4},
		{"bytes=-4", 206, "ghij", "bytes 16-19/20", 16},
		{"bytes=0-0", 206, "0", "bytes 0-0/20", 0},
		{"bytes=0-99", 206, pullData, "bytes 0-19/20", 0},
		// A header this server will not honour becomes the whole object, never a guess.
		{"bytes=0-1,4-5", 200, pullData, "", 0},
		{"bytes=abc", 200, pullData, "", 0},
		{"bytes=9-3", 200, pullData, "", 0},
	} {
		src.lastAt.Store(-1)
		resp, body := fetch(t, http.MethodGet, url, map[string]string{"Range": tc.header})
		if resp.StatusCode != tc.status || string(body) != tc.want {
			t.Fatalf("range %q = %d %q want %d %q", tc.header, resp.StatusCode, body, tc.status, tc.want)
		}
		if got := resp.Header.Get("Content-Range"); got != tc.contentRange {
			t.Fatalf("range %q Content-Range = %q want %q", tc.header, got, tc.contentRange)
		}
		if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(tc.want)) {
			t.Fatalf("range %q Content-Length = %q want %d", tc.header, got, len(tc.want))
		}
		if src.lastAt.Load() != tc.start {
			t.Fatalf("range %q opened at %d want %d", tc.header, src.lastAt.Load(), tc.start)
		}
	}

	// A window past the end has to name the real length or a seeking device cannot recover.
	resp, _ = fetch(t, http.MethodGet, url, map[string]string{"Range": "bytes=999999-"})
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("past-end = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Range"); got != "bytes */20" {
		t.Fatalf("past-end Content-Range = %q", got)
	}

	// HEAD tells a probe the size without pulling the track.
	resp, body = fetch(t, http.MethodHead, url, nil)
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		t.Fatalf("head = %d %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(pullData)) {
		t.Fatalf("head Content-Length = %q", got)
	}
}

// The token is the only authorisation, so nothing may be reachable without one: not another
// path, not a retired session, not a method a file pull has no use for.
func TestPullRejectsUnknownAndReleased(t *testing.T) {
	b := newTestBroker(t)
	src := newPullSource([]byte(pullData))
	url, release := mint(t, b, "a", src.stream("audio/wav"))

	if resp, _ := fetch(t, http.MethodGet, "http://"+b.Addr()+"/deadbeef", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown token = %d", resp.StatusCode)
	}
	if resp, _ := fetch(t, http.MethodGet, "http://"+b.Addr()+"/"+strings.Repeat("00", tokenBytes), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("well-formed unknown token = %d", resp.StatusCode)
	}
	if resp, _ := fetch(t, http.MethodPost, url, nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", resp.StatusCode)
	}

	release()
	if resp, _ := fetch(t, http.MethodGet, url, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("released = %d", resp.StatusCode)
	}
	// A release is idempotent: teardown and a superseded play both reach it.
	release()
}

// One output has one stream. A queue that advanced must not leave the finished track
// fetchable, and releasing the old play must not close the new stream.
func TestPullMintReplacesPreviousStream(t *testing.T) {
	b := newTestBroker(t)
	src := newPullSource([]byte(pullData))
	first, releaseFirst := mint(t, b, "a", src.stream("audio/wav"))
	second, releaseSecond := mint(t, b, "a", Stream{
		ContentType: "audio/flac",
		Length:      5,
		Open: func(int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("flac!")), nil
		},
	})
	if _, body := fetch(t, http.MethodGet, second, nil); string(body) != "flac!" {
		t.Fatalf("second body = %q", body)
	}
	if resp, _ := fetch(t, http.MethodGet, first, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("superseded stream still fetchable: %d", resp.StatusCode)
	}
	releaseFirst()
	if _, body := fetch(t, http.MethodGet, second, nil); string(body) != "flac!" {
		t.Fatalf("the old release took the new stream down: %q", body)
	}
	releaseSecond()
	if resp, _ := fetch(t, http.MethodGet, second, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("released second = %d", resp.StatusCode)
	}
}

// An opener that cannot produce bytes must fail as a status, not as a short body: no headers
// have gone out yet, so the device can still treat this as a track it could not read.
func TestPullOpenFailureIsAStatus(t *testing.T) {
	b := newTestBroker(t)
	src := &testSource{data: []byte(pullData), failAt: 0}
	url, release := mint(t, b, "a", src.stream("audio/wav"))
	defer release()
	resp, body := fetch(t, http.MethodGet, url, nil)
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("failed open answered 200 with %q", body)
	}
	if got := resp.Header.Get("Content-Range"); got != "" {
		t.Fatalf("failed open promised a window %q", got)
	}
}

// A source that ends early is a broken file, not a shorter track. The connection has to fail
// rather than look like a clean end, or a damaged copy plays as an intermission.
func TestPullShortSourceAborts(t *testing.T) {
	b := newTestBroker(t)
	url, release := mint(t, b, "a", Stream{
		ContentType: "audio/wav",
		Length:      1 << 20,
		Open: func(int64) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(strings.Repeat("x", 4096))), nil
		},
	})
	defer release()
	resp, err := http.Get(url)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if err == nil {
		t.Fatal("a short body read as a complete track")
	}
}

// A play that never got released — a killed process, a renderer that stopped asking — must
// not keep a slot or a file handle forever, and the listener must not be an unbounded number
// of open streams.
func TestPullExpiryAndCap(t *testing.T) {
	b := newTestBroker(t)
	now := time.Now()
	b.now = func() time.Time { return now }
	src := newPullSource([]byte(pullData))
	url, release := mint(t, b, "a", src.stream("audio/wav"))
	defer release()

	now = now.Add(pullTTL + time.Second)
	if resp, _ := fetch(t, http.MethodGet, url, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expired = %d", resp.StatusCode)
	}

	now = time.Now()
	for i := 0; i < maxPullSessions; i++ {
		if _, _, err := b.Mint(b.Addr(), "device-"+strconv.Itoa(i), src.stream("audio/wav")); err != nil {
			t.Fatalf("mint %d: %v", i, err)
		}
	}
	if _, _, err := b.Mint(b.Addr(), "one-too-many", src.stream("audio/wav")); err == nil {
		t.Fatal("a ninth simultaneous stream was accepted")
	}
}

func TestPullRejectsUnusableStream(t *testing.T) {
	b := newTestBroker(t)
	if _, _, err := b.Mint(b.Addr(), "a", Stream{ContentType: "audio/wav"}); err == nil {
		t.Fatal("a stream with no length was minted")
	}
	if _, _, err := b.Mint(b.Addr(), "a", Stream{Length: 10}); err == nil {
		t.Fatal("a stream with no opener was minted")
	}
}

// A broker with no listener is a valid state — DLNA discovery without a pull port — and must
// answer with an error rather than a URL nothing serves.
func TestPullCloseIsIdempotent(t *testing.T) {
	b := newTestBroker(t)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	var nilBroker *Broker
	if err := nilBroker.Close(); err != nil {
		t.Fatalf("nil close: %v", err)
	}
}

func TestParseRangeForms(t *testing.T) {
	for _, tc := range []struct {
		v          string
		start, end int64
		ranged     bool
	}{
		{"bytes=5-9", 5, 9, true},
		{"bytes=5-", 5, 19, true},
		{"bytes=-5", 15, 19, true},
		{"bytes=0-199", 0, 19, true},
		{"bytes=20-", 20, 0, true},
		{"BYTES=3-4", 3, 4, true},
		{" bytes=2-3 ", 2, 3, true},
		{"bytes=-0", 0, 0, false},
		{"bytes=9-3", 0, 0, false},
		{"bytes=0-1,2-3", 0, 0, false},
		{"bytes=", 0, 0, false},
		{"bytes=", 0, 0, false},
		{"items=0-1", 0, 0, false},
		{"", 0, 0, false},
	} {
		start, end, ranged := parseRange(tc.v, 20)
		if ranged != tc.ranged {
			t.Fatalf("%q ranged = %v want %v", tc.v, ranged, tc.ranged)
		}
		if !tc.ranged {
			continue
		}
		if start != tc.start || end != tc.end {
			t.Fatalf("%q = %d-%d want %d-%d", tc.v, start, end, tc.start, tc.end)
		}
	}
	// An object of unknown size cannot be windowed at all.
	if _, _, ranged := parseRange("bytes=5-9", 0); ranged {
		t.Fatal("a zero-length object was windowed")
	}
}

// The silent-start witness must tell a demuxer's short probe opens from real
// playback: a few bytes served quickly is not pulling, while a connection that
// carried a long window is.
func TestPulledDistinguishesProbeFromPlayback(t *testing.T) {
	b := newTestBroker(t)
	small := newPullSource([]byte(pullData))
	smallURL, releaseSmall := mint(t, b, "probe-owner", small.stream("audio/wav"))
	defer releaseSmall()
	if _, _ = fetch(t, http.MethodGet, smallURL, nil); b.Pulled(smallURL) {
		t.Fatal("a 20-byte fetch must not count as playback")
	}
	// a HEAD is not a fetch at all
	head, releaseHead := mint(t, b, "head-owner", newPullSource([]byte(pullData)).stream("audio/wav"))
	defer releaseHead()
	if _, _ = fetch(t, http.MethodHead, head, nil); b.Pulled(head) {
		t.Fatal("HEAD must not count as playback")
	}
	// a completed fetch over the byte threshold is playback, even fast
	big := make([]byte, pullLongBytes+1024)
	for i := range big {
		big[i] = byte(i)
	}
	bigURL, releaseBig := mint(t, b, "big-owner", newPullSource(big).stream("audio/wav"))
	defer releaseBig()
	if _, body := fetch(t, http.MethodGet, bigURL, nil); len(body) != len(big) {
		t.Fatalf("big fetch returned %d bytes", len(body))
	}
	if !b.Pulled(bigURL) {
		t.Fatal("a completed multi-megabyte fetch must count as playback")
	}
	// unknown URLs are never pulled
	if b.Pulled("http://x:7900/nosuchtoken") {
		t.Fatal("unknown token reported as pulled")
	}
}
