package library

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// apiRecorder wraps a roundTripFunc and records every request it served, so the
// step-1 baidu fixes (numeric fs_ids via filemetas, dlink cache + refetch, web=
// pagination with 429/5xx backoff, search-based Stat) can assert on the exact
// call sequence.
type apiRecorder struct {
	mu       sync.Mutex
	requests []recordedRequest
	handler  func(*apiRecorder, *http.Request) (*http.Response, error)
}

type recordedRequest struct {
	path  string
	query string
	ua    string
}

func (r *apiRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.requests = append(r.requests, recordedRequest{path: req.URL.Path, query: req.URL.RawQuery, ua: req.Header.Get("User-Agent")})
	r.mu.Unlock()
	return r.handler(r, req)
}

func (r *apiRecorder) count(match func(recordedRequest) bool) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, q := range r.requests {
		if match(q) {
			n++
		}
	}
	return n
}

func (r *apiRecorder) all() []recordedRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRequest(nil), r.requests...)
}

// newRecordingBaiduClient builds a baiduClient whose transport is the recorder;
// the token is fresh, so no oauth/token calls appear unless forced.
func newRecordingBaiduClient(t *testing.T, h func(*apiRecorder, *http.Request) (*http.Response, error)) (*baiduClient, *apiRecorder) {
	t.Helper()
	rc, err := baiduNewClient(oauthToken{AccessToken: "tok-1", RefreshToken: "ref-1", ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	bc := rc.(*baiduClient)
	rec := &apiRecorder{handler: h}
	bc.http = &http.Client{Transport: rec}
	return bc, rec
}

func listJSON(entries ...string) string {
	if len(entries) == 0 {
		return `{"errno":0,"list":[],"has_more":0}`
	}
	return `{"errno":0,"list":[` + strings.Join(entries, ",") + `],"has_more":0}`
}

func flacEntry(fsID int64, p string, size int64) string {
	return fmt.Sprintf(`{"fs_id":%d,"path":"%s","server_filename":"%s","isdir":0,"size":%d,"server_mtime":1700000000,"server_ctime":1700000000}`,
		fsID, p, p[strings.LastIndex(p, "/")+1:], size)
}

func isXpan(want string) func(recordedRequest) bool {
	return func(q recordedRequest) bool { return strings.Contains(q.path, want) }
}

// TestBaiduOpenUsesNumericFsIDFilemetasAndCachesDlink pins the 2026-12-22
// step-1 fix: Open must resolve through the listing's numeric fs_id, ask
// xpan/multimedia?method=filemetas for the dlink (never the path-keyed metas
// that surfaced errno 31296), append access_token + pan.baidu.com UA to the
// dlink download, and reuse the cached dlink on the next Open.
func TestBaiduOpenUsesNumericFsIDFilemetasAndCachesDlink(t *testing.T) {
	body := []byte("0123456789")
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/rest/2.0/xpan/file":
			return okJSON(listJSON(flacEntry(456, "/M/a.flac", 10))), nil
		case strings.Contains(req.URL.RawQuery, "method=filemetas"):
			fsids := req.URL.Query().Get("fsids")
			if fsids != "[456]" {
				return nil, fmt.Errorf("filemetas fsids must be the numeric list fs_id, got %q", fsids)
			}
			return okJSON(`{"errno":0,"list":[{"fs_id":456,"dlink":"https://dl.example/x?sign=abc","size":10}]}`), nil
		case req.URL.Host == "dl.example":
			return &http.Response{StatusCode: http.StatusPartialContent, Body: io.NopCloser(strings.NewReader(string(body))), Header: make(http.Header)}, nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	ctx := t.Context()
	entries, err := bc.List(ctx, "M")
	if err != nil || len(entries) != 1 {
		t.Fatalf("list: %v %+v", err, entries)
	}
	obj, err := bc.Open(ctx, "M/a.flac")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := make([]byte, 4)
	if n, err := obj.ReadAt(p, 0); err != nil || n != 4 || string(p) != "0123" {
		t.Fatalf("readat: %d %v %q", n, err, p)
	}
	// Second Open of the same file must hit the dlink cache, not filemetas again.
	if _, err := bc.Open(ctx, "M/a.flac"); err != nil {
		t.Fatalf("second open: %v", err)
	}
	if n := rec.count(func(q recordedRequest) bool { return strings.Contains(q.query, "method=metas&") || strings.HasSuffix(q.query, "method=metas") }); n != 0 {
		t.Fatalf("path-keyed metas calls: %d, want none", n)
	}
	if n := rec.count(func(q recordedRequest) bool { return strings.Contains(q.query, "filemetas") }); n != 1 {
		t.Fatalf("filemetas calls: %d, want 1 (dlink cached ~50min)", n)
	}
	for _, q := range rec.all() {
		if q.path == "/x" {
			if q.ua != "pan.baidu.com" {
				t.Fatalf("dlink UA: %q", q.ua)
			}
			if !strings.Contains(q.query, "access_token=tok-1") {
				t.Fatalf("dlink missing access_token: %q", q.query)
			}
			if !strings.Contains(q.query, "sign=abc") {
				t.Fatalf("original dlink signature was dropped: %q", q.query)
			}
		}
	}
}

// TestBaiduDlinkRefetchedOnceOnExpiry: a dlink that 404s mid-stream (expired or
// token rotated) is invalidated, refetched once through filemetas and the read
// retried; a second bad status is reported.
func TestBaiduDlinkRefetchedOnceOnExpiry(t *testing.T) {
	dlinkCalls := 0
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/rest/2.0/xpan/file":
			return okJSON(listJSON(flacEntry(77, "/M/b.flac", 3))), nil
		case strings.Contains(req.URL.RawQuery, "method=filemetas"):
			return okJSON(fmt.Sprintf(`{"errno":0,"list":[{"fs_id":77,"dlink":"https://dl.example/y?attempt=%d","size":3}]}`, dlinkCalls+1)), nil
		case req.URL.Host == "dl.example":
			dlinkCalls++
			if dlinkCalls == 1 {
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: http.StatusPartialContent, Body: io.NopCloser(strings.NewReader("xyz")), Header: make(http.Header)}, nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	ctx := t.Context()
	if _, err := bc.List(ctx, "M"); err != nil {
		t.Fatal(err)
	}
	obj, err := bc.Open(ctx, "M/b.flac")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	p := make([]byte, 3)
	if n, err := obj.ReadAt(p, 0); err != nil || n != 3 || string(p) != "xyz" {
		t.Fatalf("readat after expiry: %d %v %q", n, err, p)
	}
	if n := rec.count(func(q recordedRequest) bool { return strings.Contains(q.query, "filemetas") }); n != 2 {
		t.Fatalf("filemetas calls: %d, want 2 (initial + one refetch)", n)
	}
}

// TestBaiduFilemetasBatchesNumericIDs exercises the multi-fs_id support of the
// batch call: 250 ids must fan out to three requests of at most 100 numeric ids.
func TestBaiduFilemetasBatchesNumericIDs(t *testing.T) {
	numeric := regexp.MustCompile(`^\[\d+(,\d+)*\]$`)
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		fsids := req.URL.Query().Get("fsids")
		if !numeric.MatchString(fsids) {
			return nil, fmt.Errorf("non-numeric fsids: %q", fsids)
		}
		var items []string
		for _, id := range strings.Split(strings.Trim(fsids, "[]"), ",") {
			if len(items) >= 100 {
				t.Errorf("batch larger than 100")
			}
			items = append(items, fmt.Sprintf(`{"fs_id":%s,"dlink":"https://dl.example/f?id=%s"}`, id, id))
		}
		return okJSON(`{"errno":0,"list":[` + strings.Join(items, ",") + `]}`), nil
	})
	ids := make([]int64, 250)
	for i := range ids {
		ids[i] = int64(1000 + i)
	}
	links, err := bc.fetchDlinks(t.Context(), ids)
	if err != nil {
		t.Fatalf("fetchDlinks: %v", err)
	}
	if len(links) != 250 {
		t.Fatalf("links: %d", len(links))
	}
	if n := rec.count(isXpan("xpan/multimedia")); n != 3 {
		t.Fatalf("filemetas requests: %d, want 3 chunks", n)
	}
	// The batch results feed the same cache Open consults: a follow-up dlinkFor
	// for any batched id must not hit the network again.
	before := len(rec.all())
	if _, err := bc.dlinkFor(t.Context(), 1111); err != nil {
		t.Fatal(err)
	}
	if len(rec.all()) != before {
		t.Fatal("batched dlink was not cached")
	}
}

// TestBaiduListPaginationSendsWebAndBacksOffOn429And5xx pins item 2: every page
// carries web=web, and transient 429/5xx answers retry the SAME page with
// growing delays instead of aborting the walk or skipping entries.
func TestBaiduListPaginationSendsWebAndBacksOffOn429And5xx(t *testing.T) {
	oldDelay := baiduListRetryDelay
	baiduListRetryDelay = time.Millisecond
	t.Cleanup(func() { baiduListRetryDelay = oldDelay })
	var calls int
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("rate limited")), Header: make(http.Header)}, nil
		case 2:
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("bad gateway")), Header: make(http.Header)}, nil
		case 3:
			return okJSON(`{"errno":0,"list":[` + flacEntry(1, "/M/a.flac", 10) + `],"has_more":1}`), nil
		case 4:
			return okJSON(listJSON(flacEntry(2, "/M/b.flac", 20))), nil
		}
		return nil, fmt.Errorf("unexpected request %d: %s", calls, req.URL)
	})
	entries, err := bc.List(t.Context(), "M")
	if err != nil {
		t.Fatalf("list through 429+500: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries: %+v", entries)
	}
	all := rec.all()
	if len(all) != 4 {
		t.Fatalf("requests: %d, want 4 (2 retries + 2 pages)", len(all))
	}
	// Retries keep the same start offset; only the successful page advances it.
	starts := []string{all[0].query, all[1].query, all[2].query, all[3].query}
	for i, q := range starts {
		if !strings.Contains(q, "web=web") {
			t.Fatalf("request %d lacks web=web: %q", i, q)
		}
		want := "start=0"
		if i == 3 {
			want = "start=1"
		}
		if !strings.Contains(q, want) {
			t.Fatalf("request %d should carry %s: %q", i, want, q)
		}
	}
	// Page entries landed in the fs_id cache used by Open.
	if _, fsID, ok := bc.cachedPath("/M/a.flac"); !ok || fsID != 1 {
		t.Fatal("listed entry was not cached for Open")
	}
}

// TestBaiduStatUsesSearchNotFullParentScan pins the other half of item 2:
// resolving one path must be one filtered request, not a paged parent listing.
func TestBaiduStatUsesSearchNotFullParentScan(t *testing.T) {
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if q.Get("search") != "b.flac" {
			// A paged fallback (no search filter) would mean the fast path broke.
			return nil, fmt.Errorf("stat fell back to unfiltered parent scan: %q", req.URL.RawQuery)
		}
		if !strings.Contains(req.URL.RawQuery, "web=web") {
			return nil, fmt.Errorf("search request lacks web=web: %q", req.URL.RawQuery)
		}
		return okJSON(listJSON(flacEntry(88, "/M/sub/b.flac", 42))), nil
	})
	entry, err := bc.Stat(t.Context(), "M/sub/b.flac")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if entry.Name != "b.flac" || entry.Size != 42 {
		t.Fatalf("entry: %+v", entry)
	}
	if n := len(rec.all()); n != 1 {
		t.Fatalf("stat requests: %d, want exactly 1", n)
	}
	// Stat also primed the cache Open reads: an Open now skips resolution.
	if _, fsID, ok := bc.cachedPath("/M/sub/b.flac"); !ok || fsID != 88 {
		t.Fatal("stat result was not cached")
	}
}

// TestBaiduOpenResolvesUnlistedPath keeps the remote_playback route working on
// a fresh client that never listed anything: Open goes through the Stat search
// fast path instead of the removed path metas call.
func TestBaiduOpenResolvesUnlistedPath(t *testing.T) {
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/rest/2.0/xpan/file":
			if req.URL.Query().Get("search") != "c.flac" {
				return nil, fmt.Errorf("unexpected list request: %q", req.URL.RawQuery)
			}
			return okJSON(listJSON(flacEntry(99, "/M/c.flac", 5))), nil
		case strings.Contains(req.URL.RawQuery, "method=filemetas"):
			if req.URL.Query().Get("fsids") != "[99]" {
				return nil, fmt.Errorf("fsids: %q", req.URL.Query().Get("fsids"))
			}
			return okJSON(`{"errno":0,"list":[{"fs_id":99,"dlink":"https://dl.example/c?sign=1","size":5}]}`), nil
		case req.URL.Host == "dl.example":
			return &http.Response{StatusCode: http.StatusPartialContent, Body: io.NopCloser(strings.NewReader("hello")), Header: make(http.Header)}, nil
		default:
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
	})
	obj, err := bc.Open(t.Context(), "M/c.flac")
	if err != nil {
		t.Fatalf("open unlisted: %v", err)
	}
	if obj.Size() != 5 {
		t.Fatalf("size: %d", obj.Size())
	}
	p := make([]byte, 5)
	if n, err := obj.ReadAt(p, 0); err != nil || string(p) != "hello" {
		t.Fatalf("read: %d %v", n, err)
	}
	if n := rec.count(func(q recordedRequest) bool { return strings.Contains(q.query, "method=metas&") || strings.HasSuffix(q.query, "method=metas") }); n != 0 {
		t.Fatalf("path metas calls: %d", n)
	}
}

// TestBaiduListPageSendsWindowAndPrimesFsIDCache pins the live-browse fast path:
// one xpan/file request carrying start/limit/web=web for the requested window,
// has_more translated verbatim, and the page's entries cached so Open of any of
// them needs no further resolution call.
func TestBaiduListPageSendsWindowAndPrimesFsIDCache(t *testing.T) {
	bc, rec := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/rest/2.0/xpan/file" {
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
		q := req.URL.Query()
		if q.Get("start") != "5" || q.Get("limit") != "2" || q.Get("web") != "web" {
			return nil, fmt.Errorf("window params: %q", req.URL.RawQuery)
		}
		return okJSON(`{"errno":0,"list":[` + flacEntry(11, "/M/w1.flac", 4) + `,` + flacEntry(12, "/M/w2.flac", 4) + `],"has_more":1}`), nil
	})
	entries, hasMore, err := bc.ListPage(t.Context(), "M", 5, 2)
	if err != nil || len(entries) != 2 || !hasMore {
		t.Fatalf("window: %v %+v %v", err, entries, hasMore)
	}
	if _, fsID, ok := bc.cachedPath("/M/w1.flac"); !ok || fsID != 11 {
		t.Fatal("paged entry was not cached for Open")
	}
	if n := rec.count(func(q recordedRequest) bool { return strings.Contains(q.path, "xpan/file") }); n != 1 {
		t.Fatalf("requests: %d, want exactly 1", n)
	}
}

// TestBaiduErrnoSurfacesUpstreamFields pins item 3's error contract: errno,
// show_msg and request_id must survive into the reported error verbatim so the
// first scan failure stays diagnosable (the 31296 forensics depended on it).
func TestBaiduErrnoSurfacesUpstreamFields(t *testing.T) {
	bc, _ := newRecordingBaiduClient(t, func(r *apiRecorder, req *http.Request) (*http.Response, error) {
		return okJSON(`{"errno":31296,"show_msg":"内部错误，请重试","request_id":4147943027005779866}`), nil
	})
	_, err := bc.List(t.Context(), "M")
	if err == nil {
		t.Fatal("errno 31296 accepted")
	}
	msg := err.Error()
	for _, want := range []string{"errno 31296", "show_msg=内部错误，请重试", "request_id=4147943027005779866"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error lost %q: %s", want, msg)
		}
	}
	// The detail classifier must still route it to the errno branch.
	if d := baiduDetail(err); !strings.Contains(d, "errno") {
		t.Fatalf("detail: %q", d)
	}
}
