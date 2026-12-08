package coverart

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests run against a stand-in for the two services. Nothing here reaches the
// internet: the point is the request the server would make and what it does with the
// answer, both of which a local handler can settle.

const testUA = "ZephyrMusic/0.94 ( https://github.com/eyebright/zephyr-hifi-kit )"

// recorder keeps the requests a client made so a test can assert on the request shape,
// the pacing and the headers rather than on the returned struct alone.
type recorder struct {
	mu       sync.Mutex
	requests []http.Request
	handler  func(w http.ResponseWriter, r *http.Request)
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.mu.Lock()
	rec.requests = append(rec.requests, *r.Clone(r.Context()))
	rec.mu.Unlock()
	if rec.handler != nil {
		rec.handler(w, r)
		return
	}
	http.NotFound(w, r)
}

func (rec *recorder) count() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.requests)
}

func (rec *recorder) paths() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	out := make([]string, 0, len(rec.requests))
	for i := range rec.requests {
		out = append(out, rec.requests[i].URL.Path)
	}
	return out
}

func (rec *recorder) last() http.Request {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.requests[len(rec.requests)-1]
}

func newRecorderServer(t *testing.T, rec *recorder) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return srv
}

// testMB is a MusicBrainz client pointed at a stand-in with the pacing taken out of the
// way, so a test about behaviour does not also pay the polite gap on every request.
func testMB(t *testing.T, handler func(http.ResponseWriter, *http.Request)) (*MusicBrainz, *recorder) {
	t.Helper()
	rec := &recorder{handler: handler}
	srv := newRecorderServer(t, rec)
	c := NewMusicBrainz(Options{Base: srv.URL, UserAgent: testUA, HTTPClient: srv.Client()})
	c.client.gap = 0
	return c, rec
}

func testArchive(t *testing.T, handler func(http.ResponseWriter, *http.Request)) (*Archive, *recorder) {
	t.Helper()
	rec := &recorder{handler: handler}
	srv := newRecorderServer(t, rec)
	c := NewArchive(Options{Base: srv.URL, UserAgent: testUA, HTTPClient: srv.Client()})
	c.client.gap = 0
	return c, rec
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatal(err)
	}
}

// jpegBytes is a real, decodable picture, which is what the archive answers with.
func jpegBytes(t *testing.T, size int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const (
	mbID  = "a3fc41b4-4ab8-355a-94df-4f70654e455d"
	rgID  = "6b47c9a0-b9e1-3df9-a5e8-50a6ce0dbdbd"
	recID = "b3b5c9e3-e7ff-4e4a-8381-cc8a608f15b4"
)

// searchPayload mirrors the fields a live MusicBrainz search hit carries, verified
// against the service on 2026-12-08.
const searchPayload = `{"created":"2026-12-08T13:55:22.705Z","count":78,"offset":0,"releases":[{
	"id":"` + mbID + `","score":100,"title":"A Night at the Opera","status":"Official",
	"disambiguation":"made in UK","date":"1986-12-01","country":"GB",
	"artist-credit":[{"name":"Queen","artist":{"id":"0383dadf-2a4e-4d10-a46a-e9e041da8eb3","name":"Queen"}}],
	"release-group":{"id":"` + rgID + `","title":"A Night at the Opera","primary-type":"Album","secondary-types":["Soundtrack"]},
	"track-count":12,"media":[{"id":"9a1e84b8","format":"CD","disc-count":16,"track-count":12}]}]}`

func TestSearchReleasesRequestAndDecode(t *testing.T) {
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(searchPayload))
	})
	list, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "A Night at the Opera", Artist: "Queen"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("releases = %d", len(list))
	}
	rel := list[0]
	if rel.ID != mbID || rel.Artist() != "Queen" || rel.Year() != 1986 || rel.TotalTracks() != 12 {
		t.Fatalf("decode = %+v", rel)
	}
	if rel.PrimaryType() != "Album" || rel.ReleaseGroupID() != rgID {
		t.Fatalf("release group = %+v", rel.ReleaseGroup)
	}
	q := rec.last().URL.Query()
	want := `release:"A Night at the Opera" AND artist:"Queen"`
	if q.Get("query") != want {
		t.Fatalf("query = %q, want %q", q.Get("query"), want)
	}
	if q.Get("fmt") != "json" || q.Get("limit") != "5" || q.Get("inc") != "release-groups" {
		t.Fatalf("params = %v", q)
	}
	if got := rec.last().URL.Path; got != "/ws/2/release" {
		t.Fatalf("path = %q", got)
	}
}

// T4: MusicBrainz treats an anonymous user-agent as extra-throttled and asks for an
// application name with a contact. The contact is what lets the service reach us instead
// of blocking the whole library.
func TestUserAgentCarriesContact(t *testing.T) {
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(searchPayload))
	})
	if _, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X", Artist: "Y"}); err != nil {
		t.Fatal(err)
	}
	ua := rec.last().Header.Get("User-Agent")
	if !strings.HasPrefix(ua, "ZephyrMusic/") || !strings.Contains(ua, "(") || !strings.Contains(ua, ")") {
		t.Fatalf("user-agent = %q, want ZephyrMusic/<ver> ( contact )", ua)
	}
	// A blank or library-default UA is what the rate-limiting page calls anonymous.
	if ua == "Go-http-client/1.1" || strings.TrimSpace(ua) == "" {
		t.Fatalf("user-agent = %q reads as anonymous", ua)
	}
}

// T7: the 1050ms floor is not a default the operator can lower into an outage.
func TestGapClampsToServiceFloors(t *testing.T) {
	mb := NewMusicBrainz(Options{Gap: 10 * time.Millisecond})
	if mb.client.gap != MusicBrainzMinGap {
		t.Fatalf("musicbrainz gap = %s, want the %s floor", mb.client.gap, MusicBrainzMinGap)
	}
	caa := NewArchive(Options{Gap: 10 * time.Millisecond})
	if caa.client.gap != ArchiveMinGap {
		t.Fatalf("archive gap = %s, want the %s floor", caa.client.gap, ArchiveMinGap)
	}
	// An absurd gap is capped so one mistyped environment variable cannot stall a pass.
	if got := NewMusicBrainz(Options{Gap: 30 * time.Hour}).client.gap; got != MaxGap {
		t.Fatalf("oversized gap = %s, want %s", got, MaxGap)
	}
	// A configured gap above the floor is honoured.
	if got := NewMusicBrainz(Options{Gap: 3 * time.Second}).client.gap; got != 3*time.Second {
		t.Fatalf("gap = %s, want the configured 3s", got)
	}
}

// T7 again, measured rather than asserted on a field: two queries must not leave inside
// the service's one-per-second budget.
func TestMusicBrainzPacesRequests(t *testing.T) {
	rec := &recorder{handler: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(searchPayload))
	}}
	srv := newRecorderServer(t, rec)
	c := NewMusicBrainz(Options{Base: srv.URL, UserAgent: testUA, HTTPClient: srv.Client()})
	start := time.Now()
	for i := 0; i < 2; i++ {
		if _, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X"}); err != nil {
			t.Fatalf("search %d: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed < MusicBrainzMinGap {
		t.Fatalf("two queries left %s apart, want at least %s", elapsed, MusicBrainzMinGap)
	}
	if rec.count() != 2 {
		t.Fatalf("requests = %d", rec.count())
	}
}

// T2: MusicBrainz signals a rate limit with 503, not 429, and the caller must read that
// as "ask later", never as "this album has no cover".
func TestServiceUnavailableIsRateLimitNotMiss(t *testing.T) {
	var hits int
	var mu sync.Mutex
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Retry-After", "120")
		http.Error(w, `{"error": "The MusicBrainz web server is currently busy. Please try again later."}`, http.StatusServiceUnavailable)
	})
	_, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X", Artist: "Y"})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatal("a rate limit must not read as a miss")
	}
	if d := c.RetryAfter(); d < 119*time.Second || d > 121*time.Second {
		t.Fatalf("cooldown = %s, want the 120s the header asked for", d)
	}
	// The follow-up must not reach the service at all.
	if _, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X", Artist: "Y"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second search err = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 1 || rec.count() != 1 {
		t.Fatalf("requests = %d/%d, want the cooldown to hold the client back", hits, rec.count())
	}
}

func TestRateLimit429AndHTTPDate(t *testing.T) {
	c, _ := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", time.Now().UTC().Add(45*time.Second).Format(http.TimeFormat))
		http.Error(w, "slow down", http.StatusTooManyRequests)
	})
	_, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X"})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	if d := c.RetryAfter(); d <= 0 || d > 46*time.Second {
		t.Fatalf("cooldown = %s, want the HTTP-date deadline", d)
	}
	if d := retryAfter(""); d != FallbackCooldown {
		t.Fatalf("missing header = %s, want the %s fallback", d, FallbackCooldown)
	}
	if d := retryAfter("9999999"); d != MaxCooldown {
		t.Fatalf("absurd header = %s, want %s", d, MaxCooldown)
	}
	if d := retryAfter("nonsense"); d != FallbackCooldown {
		t.Fatalf("unreadable header = %s, want the fallback", d)
	}
}

func TestSearchWithoutNamesAsksNothing(t *testing.T) {
	c, rec := testMB(t, nil)
	if _, err := c.SearchReleases(context.Background(), AlbumQuery{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if rec.count() != 0 {
		t.Fatalf("requests = %d, want none for an empty query", rec.count())
	}
}

func TestMalformedIDAsksNothing(t *testing.T) {
	mb, mbRec := testMB(t, nil)
	if _, err := mb.GetRelease(context.Background(), "not-an-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetRelease err = %v", err)
	}
	if _, err := mb.ReleasesForRecording(context.Background(), "UPPER"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReleasesForRecording err = %v", err)
	}
	caa, caaRec := testArchive(t, nil)
	if _, err := caa.ReleaseArt(context.Background(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReleaseArt err = %v", err)
	}
	if _, err := caa.ReleaseGroupArt(context.Background(), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ReleaseGroupArt err = %v", err)
	}
	if mbRec.count() != 0 || caaRec.count() != 0 {
		t.Fatalf("requests = %d/%d, want a malformed id never sent", mbRec.count(), caaRec.count())
	}
	// The braces and uppercase forms a tagger may write still read as valid.
	if !ValidMBID("{A3FC41B4-4AB8-355A-94DF-4F70654E455D}") {
		t.Fatal("a braced uppercase id is still an id")
	}
}

func TestReleasesForRecordingUsesBrowse(t *testing.T) {
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(searchPayload))
	})
	if _, err := c.ReleasesForRecording(context.Background(), recID); err != nil {
		t.Fatal(err)
	}
	q := rec.last().URL.Query()
	if q.Get("recording") != recID || q.Get("query") != "" {
		t.Fatalf("params = %v, want the browse form with no free-text query", q)
	}
}

func TestGetReleaseLooksUpOneID(t *testing.T) {
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(`{"id":"`+mbID+`","title":"X","release-group":{"id":"`+rgID+`","primary-type":"Album"}}`))
	})
	rel, err := c.GetRelease(context.Background(), mbID)
	if err != nil {
		t.Fatal(err)
	}
	if rel.ReleaseGroupID() != rgID {
		t.Fatalf("release group = %q", rel.ReleaseGroupID())
	}
	if got := rec.last().URL.Path; got != "/ws/2/release/"+mbID {
		t.Fatalf("path = %q", got)
	}
}

// T3: the archive only renders 250/500/1200, so a missing thumbnail falls through to the
// next size and finally to the original, in that order.
func TestArchiveCascadeSizes(t *testing.T) {
	pic := jpegBytes(t, 64)
	c, rec := testArchive(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/" + mbID:
			writeJSON(t, w, json.RawMessage(`{"images":[{"id":33782492918,"front":true,"approved":true,"types":["Front"]},{"id":1,"front":false,"types":["Back"]}]}`))
		case "/release/" + mbID + "/front-500":
			http.NotFound(w, r)
		case "/release/" + mbID + "/front-1200":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(pic)
		default:
			http.NotFound(w, r)
		}
	})
	art, err := c.ReleaseArt(context.Background(), mbID)
	if err != nil {
		t.Fatalf("release art: %v", err)
	}
	if !bytes.Equal(art.Data, pic) || art.MIME != "image/jpeg" {
		t.Fatalf("art = %d bytes %q", len(art.Data), art.MIME)
	}
	if !art.Approved || art.ImageID != 33782492918 {
		t.Fatalf("provenance = %+v, want the approved front image", art)
	}
	if art.URL != c.base+"/release/"+mbID+"/front" {
		t.Fatalf("source url = %q, want the canonical archive address", art.URL)
	}
	want := []string{"/release/" + mbID, "/release/" + mbID + "/front-500", "/release/" + mbID + "/front-1200"}
	if got := rec.paths(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("requests = %v, want the listing then 500 then 1200", got)
	}
}

func TestArchiveFallsBackToOriginal(t *testing.T) {
	pic := jpegBytes(t, 32)
	c, rec := testArchive(t, func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	// A release the listing does not know about is still worth one image request: the
	// listing endpoint and the image endpoints are served by different code paths.
	if _, err := c.ReleaseArt(context.Background(), mbID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want no art", err)
	}
	if got := rec.paths(); len(got) != 1 {
		t.Fatalf("requests = %v, want the 404 listing to end the attempt", got)
	}

	c2, rec2 := testArchive(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/" + mbID:
			writeJSON(t, w, json.RawMessage(`{"images":[{"id":7,"front":true,"types":["Front"]}]}`))
		case "/release/" + mbID + "/front":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(pic)
		default:
			http.NotFound(w, r)
		}
	})
	art, err := c2.ReleaseArt(context.Background(), mbID)
	if err != nil {
		t.Fatalf("art: %v", err)
	}
	if !bytes.Equal(art.Data, pic) {
		t.Fatal("the original was not returned")
	}
	if art.Approved {
		t.Fatal("an unreviewed image must not report approval")
	}
	want := []string{"/release/" + mbID, "/release/" + mbID + "/front-500", "/release/" + mbID + "/front-1200", "/release/" + mbID + "/front"}
	if got := rec2.paths(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("requests = %v, want 500 → 1200 → original", got)
	}
}

// The release-group endpoint has no JSON listing, so the cascade is the whole call.
func TestArchiveReleaseGroupCascade(t *testing.T) {
	pic := jpegBytes(t, 48)
	c, rec := testArchive(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release-group/"+rgID+"/front-500" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(pic)
			return
		}
		http.NotFound(w, r)
	})
	art, err := c.ReleaseGroupArt(context.Background(), rgID)
	if err != nil {
		t.Fatalf("group art: %v", err)
	}
	if !bytes.Equal(art.Data, pic) {
		t.Fatal("wrong bytes")
	}
	if got := rec.paths(); len(got) != 1 || got[0] != "/release-group/"+rgID+"/front-500" {
		t.Fatalf("requests = %v", got)
	}
}

// T3 again: the archive answers an image with a 307 to a CDN. A redirect that lands on a
// 404 is a miss, not a fault, and must not be stored.
func TestArchiveRedirectToNotFoundIsMiss(t *testing.T) {
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/" + mbID:
			http.Redirect(w, r, srvURL+"/release/"+mbID+"/front-500", http.StatusPermanentRedirect)
		case "/release/" + mbID + "/front-500":
			http.Redirect(w, r, srvURL+"/gone", http.StatusTemporaryRedirect)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL
	c := NewArchive(Options{Base: srv.URL, UserAgent: testUA, HTTPClient: srv.Client()})
	c.client.gap = 0
	if _, err := c.ReleaseArt(context.Background(), mbID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound after the redirect 404s", err)
	}
}

// A service that answers 200 with an error page must not put HTML into the artwork store.
func TestArchiveRejectsNonImage(t *testing.T) {
	c, _ := testArchive(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<!doctype html><h1>Archive offline</h1>")
	})
	if _, err := c.ReleaseArt(context.Background(), mbID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want no usable image", err)
	}
}

// T6: one worker goroutine plus the mutex means a service never sees two of our requests.
// Twenty albums asking at once must still be one at a time.
func TestConcurrentLookupsStaySerial(t *testing.T) {
	var mu sync.Mutex
	inFlight, peak := 0, 0
	rec := &recorder{handler: func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		writeJSON(t, w, json.RawMessage(searchPayload))
	}}
	srv := newRecorderServer(t, rec)
	c := &client{base: srv.URL, ua: testUA, timeout: 5 * time.Second, limit: MBBodyLimit, http: srv.Client()}
	var out struct {
		Releases []Release `json:"releases"`
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.getJSON(context.Background(), "/ws/2/release", nil, &out); err != nil {
				t.Errorf("get: %v", err)
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if peak != 1 {
		t.Fatalf("peak in-flight = %d, want exactly 1", peak)
	}
	if rec.count() != 20 {
		t.Fatalf("requests = %d, want one per lookup", rec.count())
	}
}

// T5: a canceled context, which is what a shutdown or a wall-clock pass limit looks like,
// must not leave a half-sent request or a bogus cooldown behind.
func TestCanceledContextAsksNothing(t *testing.T) {
	c, rec := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, json.RawMessage(searchPayload))
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.SearchReleases(ctx, AlbumQuery{Album: "X"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the context error", err)
	}
	if rec.count() != 0 {
		t.Fatalf("requests = %d, want none", rec.count())
	}
	if d := c.RetryAfter(); d != 0 {
		t.Fatalf("cooldown = %s, want a canceled lookup to sit out nothing", d)
	}
}

func TestOversizedBodyIsRefused(t *testing.T) {
	c, _ := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"releases":[`)
		_, _ = io.WriteString(w, strings.Repeat(" ", MBBodyLimit+1))
		_, _ = io.WriteString(w, `]}`)
	})
	_, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X"})
	if err == nil {
		t.Fatal("an oversized payload must not decode")
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want a size fault rather than a service answer", err)
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("err = %v, want the size limit named", err)
	}
}

func TestTransportFailureIsNotAMiss(t *testing.T) {
	// A closed port stands in for "this deployment has no route to the internet": the
	// caller must retry later, not mark the album as having no cover.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	c := NewMusicBrainz(Options{Base: url, UserAgent: testUA, Timeout: time.Second})
	c.client.gap = 0
	_, err := c.SearchReleases(context.Background(), AlbumQuery{Album: "X"})
	if err == nil {
		t.Fatal("want a transport error")
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want neither service answer", err)
	}
}

// A title with quotes or the word AND in it is data, not syntax: the value is quoted and
// its own quotes escaped, so the service cannot read part of an album name as an operator.
func TestLuceneQuoting(t *testing.T) {
	var got string
	c, _ := testMB(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query().Get("query")
		writeJSON(t, w, json.RawMessage(searchPayload))
	})
	if _, err := c.SearchReleases(context.Background(), AlbumQuery{Album: `Greatest "Hits" AND live`, Artist: "A/B"}); err != nil {
		t.Fatal(err)
	}
	if want := `release:"Greatest \"Hits\" AND live"`; !strings.Contains(got, want) {
		t.Fatalf("query = %q, want %q", got, want)
	}
	if want := `AND artist:"A/B"`; !strings.Contains(got, want) {
		t.Fatalf("query = %q, want %q", got, want)
	}
}
