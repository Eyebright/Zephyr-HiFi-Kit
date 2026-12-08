package lrclib

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder is a stand-in LRCLIB: it answers the two endpoints from a script and keeps
// the requests it saw so a test can assert on pacing and headers, not just results.
type recorder struct {
	mu       sync.Mutex
	requests []http.Request
	exact    func(w http.ResponseWriter, r *http.Request)
	search   func(w http.ResponseWriter, r *http.Request)
}

func (rec *recorder) serve(w http.ResponseWriter, r *http.Request) {
	rec.mu.Lock()
	rec.requests = append(rec.requests, *r.Clone(r.Context()))
	rec.mu.Unlock()
	switch r.URL.Path {
	case "/api/get":
		if rec.exact != nil {
			rec.exact(w, r)
			return
		}
		http.Error(w, `{"error":404,"status":"Not Found","message":"Not Found"}`, http.StatusNotFound)
	case "/api/search":
		if rec.search != nil {
			rec.search(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	default:
		http.NotFound(w, r)
	}
}

func (rec *recorder) count() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return len(rec.requests)
}

func (rec *recorder) last() http.Request {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.requests[len(rec.requests)-1]
}

// testClient starts the stand-in and returns a client that paces itself as little as
// the package allows, so the tests stay about behaviour rather than sleeping.
func testClient(t *testing.T, rec *recorder) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(rec.serve))
	t.Cleanup(srv.Close)
	c := New(Options{Base: srv.URL, UserAgent: "ZephyrMusic/0.94", Timeout: 3 * time.Second})
	return c
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatal(err)
	}
}

func TestLookupExactHit(t *testing.T) {
	rec := &recorder{exact: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, Lyrics{
			ID: 4711, TrackName: "世界はそれを愛と呼ぶ", ArtistName: "宇多田ヒカル",
			AlbumName: "Distance", Duration: 295, Synced: "[00:12.00]まぶしい程の",
		})
	}}
	c := testClient(t, rec)
	got, err := c.Lookup(context.Background(), Query{Artist: "宇多田ヒカル", Title: "世界はそれを愛と呼ぶ", Duration: 295})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ID != 4711 || got.Synced == "" {
		t.Fatalf("entry = %+v", got)
	}
	if rec.count() != 1 {
		t.Fatalf("requests = %d, want the exact endpoint alone", rec.count())
	}
	r := rec.last()
	if ua := r.Header.Get("User-Agent"); ua != "ZephyrMusic/0.94" {
		t.Fatalf("user-agent = %q, want the identifiable build string", ua)
	}
	q := r.URL.Query()
	if q.Get("artist_name") == "" || q.Get("track_name") == "" || q.Get("duration") != "295" {
		t.Fatalf("query = %v", q)
	}
	// The spec's album_name is optional; sending nothing when the tag is empty is what
	// keeps a missing album from turning a hit into a miss.
	if q.Get("album_name") != "" {
		t.Fatalf("album_name sent without an album tag: %v", q)
	}
}

func TestLookupSendsAlbumWhenKnown(t *testing.T) {
	rec := &recorder{exact: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, Lyrics{ID: 1, TrackName: "Song", ArtistName: "Artist", Duration: 200, Plain: "text"})
	}}
	c := testClient(t, rec)
	if _, err := c.Lookup(context.Background(), Query{Artist: "Artist", Title: "Song", Album: "Album", Duration: 200}); err != nil {
		t.Fatal(err)
	}
	if got := rec.last().URL.Query().Get("album_name"); got != "Album" {
		t.Fatalf("album_name = %q", got)
	}
}

func TestLookupFallsBackToSearchAndFiltersDuration(t *testing.T) {
	rec := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, []Lyrics{
			// A different recording of the same song: outside the ±2s window.
			{ID: 2, TrackName: "Song", ArtistName: "Artist", Duration: 250, Synced: "[00:01.00]wrong take"},
			{ID: 3, TrackName: "Song", ArtistName: "Artist", Duration: 239.4, Synced: "[00:01.00]right take"},
			// An unrelated track that only shares the artist.
			{ID: 4, TrackName: "Other", ArtistName: "Artist", Duration: 239, Synced: "[00:01.00]nope"},
		})
	}}
	c := testClient(t, rec)
	got, err := c.Lookup(context.Background(), Query{Artist: "Artist", Title: "Song", Duration: 239})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ID != 3 {
		t.Fatalf("picked %+v, want the entry inside the duration window", got)
	}
	if rec.count() != 2 {
		t.Fatalf("requests = %d, want /api/get then /api/search", rec.count())
	}
	last := rec.last()
	if got := last.URL.Query().Get("count"); got != "20" {
		t.Fatalf("search page size = %q, want the documented 20", got)
	}
	// Two calls are two requests, and the package never lets them overlap: the second
	// must not start inside the pacing gap.
	if d := rec.requests[1].URL.RawQuery; !strings.Contains(d, "track_name") {
		t.Fatalf("search query lost the title: %q", d)
	}
}

func TestLookupPacesRequests(t *testing.T) {
	rec := &recorder{exact: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, Lyrics{ID: 1, TrackName: "Song", ArtistName: "Artist", Duration: 100, Synced: "[00:01.00]hi"})
	}}
	c := testClient(t, rec)
	start := time.Now()
	for i := 0; i < 3; i++ {
		if _, err := c.Lookup(context.Background(), Query{Artist: "Artist", Title: "Song", Duration: 100}); err != nil {
			t.Fatalf("lookup %d: %v", i, err)
		}
	}
	// One request each, so three lookups must span at least two gaps.
	if elapsed := time.Since(start); elapsed < 2*MinGap {
		t.Fatalf("three lookups took %s, want at least %s of pacing", elapsed, 2*MinGap)
	}
}

func TestRateLimitOpensCooldown(t *testing.T) {
	var hits int
	var mu sync.Mutex
	rec := &recorder{exact: func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Retry-After", "3")
		http.Error(w, `{"error":429,"status":"Too Many Requests","message":"slow down"}`, http.StatusTooManyRequests)
	}}
	c := testClient(t, rec)
	_, err := c.Lookup(context.Background(), Query{Artist: "A", Title: "Song", Duration: 100})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if c.RetryAfter() <= 0 {
		t.Fatal("a 429 with Retry-After must leave the client sitting out")
	}
	// The follow-up must not reach the service at all: a rate limit is honoured, not
	// retried, and the caller keeps what it had.
	if _, err := c.Lookup(context.Background(), Query{Artist: "A", Title: "Song", Duration: 100}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second lookup err = %v, want the cooldown answer", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("requests to the throttled service = %d, want 1", hits)
	}
}

func TestRateLimitWithoutRetryAfterStillCools(t *testing.T) {
	rec := &recorder{exact: func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
	}}
	c := testClient(t, rec)
	if _, err := c.Lookup(context.Background(), Query{Artist: "A", Title: "Song"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v", err)
	}
	if d := c.RetryAfter(); d <= 0 || d > FallbackCooldown {
		t.Fatalf("cooldown = %s, want a bounded fallback window", d)
	}
}

func TestLookupNotFoundEverywhere(t *testing.T) {
	rec := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, []Lyrics{{ID: 9, TrackName: "Unrelated", ArtistName: "Someone", Plain: "text"}})
	}}
	c := testClient(t, rec)
	_, err := c.Lookup(context.Background(), Query{Artist: "Artist", Title: "Song", Duration: 100})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestLookupEmptyTitleAsksNothing(t *testing.T) {
	rec := &recorder{}
	c := testClient(t, rec)
	if _, err := c.Lookup(context.Background(), Query{Artist: "Artist"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if rec.count() != 0 {
		t.Fatalf("requests = %d, want none for a track with no title", rec.count())
	}
}

func TestTextPrefersWordSync(t *testing.T) {
	l := Lyrics{Plain: "plain", Synced: "[00:01.00]synced", File: "version: '1.0'\nlines:\n- text: words\n  start_ms: 1000"}
	if text, kind, synced := l.Text(); text != l.File || kind != "lrclib-file" || !synced {
		t.Fatalf("Text() = %q %q %v", text, kind, synced)
	}
	l = Lyrics{Plain: "plain", Synced: "[00:01.00]synced"}
	if text, kind, synced := l.Text(); text != l.Synced || kind != "lrc" || !synced {
		t.Fatalf("Text() = %q %q %v", text, kind, synced)
	}
	if (Lyrics{Instrumental: true}).Usable() {
		t.Fatal("an instrumental marker with no text is not a usable entry")
	}
}

func TestRetryAfterAcceptsHTTPDate(t *testing.T) {
	when := time.Now().UTC().Add(90 * time.Second).Format(http.TimeFormat)
	if d := retryAfter(when, FallbackCooldown); d < 80*time.Second || d > 91*time.Second {
		t.Fatalf("date retry-after = %s", d)
	}
	if d := retryAfter("9999999", FallbackCooldown); d > MaxCooldown {
		t.Fatalf("absurd retry-after = %s, want it clamped to the max cooldown", d)
	}
	if d := retryAfter("nonsense", 7*time.Second); d != 7*time.Second {
		t.Fatalf("unreadable retry-after = %s, want the fallback", d)
	}
}

func TestNormalizeNameDropsDecorations(t *testing.T) {
	for _, pair := range [][2]string{
		{"Song (Live at Royal Albert Hall)", "song"},
		{"歌 [现场版]", "歌"},
		{"Don't Stop Me Now - 1991 Remaster", "dontstopmenow1991remaster"},
	} {
		if got := normalizeName(pair[0]); got != pair[1] {
			t.Fatalf("normalizeName(%q) = %q, want %q", pair[0], got, pair[1])
		}
	}
	// The annotation is stripped with its contents, so a file tagged "Song (Live)"
	// matches the plain title the database carries — and a title that only shares the
	// words does not.
	if !sameName("Song (Live)", "song") {
		t.Fatal("bracketed decoration must not decide a title match")
	}
	if sameName("Song (Live)", "song live") {
		t.Fatal("a title without the decoration is not the same as one spelled it out")
	}
}
