package library

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/lrclib"
)

// provider is a stand-in LRCLIB: it answers both endpoints from a script and counts the
// requests, which is how these tests tell "cached" from "asked again".
type provider struct {
	mu       sync.Mutex
	hits     int
	lastForm url.Values
	exact    func(w http.ResponseWriter, r *http.Request)
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.hits++
	p.lastForm = r.URL.Query()
	ua := r.Header.Get("User-Agent")
	p.mu.Unlock()
	if !strings.HasPrefix(ua, "ZephyrMusic/") {
		http.Error(w, "unacceptable agent", http.StatusBadRequest)
		return
	}
	switch r.URL.Path {
	case "/api/get":
		if p.exact != nil {
			p.exact(w, r)
			return
		}
		http.Error(w, `{"error":404}`, http.StatusNotFound)
	case "/api/search":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	default:
		http.NotFound(w, r)
	}
}

func (p *provider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hits
}

func (p *provider) query() url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastForm
}

// entryHandler answers /api/get with one entry, exactly as the service serialises it.
func entryHandler(entry lrclib.Lyrics) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(entry)
	}
}

// startProvider mounts the stand-in and points the service at it. The pacing gap stays
// at the smallest value the client accepts so the suite does not spend its time asleep.
func startProvider(t *testing.T, p *provider) LyricsOptions {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(srv.Close)
	return LyricsOptions{Online: true, Base: srv.URL, UserAgent: "ZephyrMusic/test"}
}

func singleTrack(t *testing.T, s *Service, root, name string) Track {
	t.Helper()
	m := insertMounted(t, s, root)
	buildWAV(t, filepath.Join(root, name+".wav"))
	if _, err := s.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := s.ListTracks(m.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("tracks = %+v, %v", tracks, err)
	}
	return tracks[0]
}

// setTrackTags stands in for a file whose header carried the names: the lookup keys the
// provider on them, and a bare WAV has none.
func setTrackTags(t *testing.T, s *Service, id, artist, title, album string, durationMS int) {
	t.Helper()
	_, err := s.db.Exec(`UPDATE tracks SET artist=?, title=?, album=?, duration_ms=? WHERE id=?`,
		artist, title, album, durationMS, id)
	if err != nil {
		t.Fatal(err)
	}
}

func TestGetLyricsSidecarWinsOverProvider(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{exact: entryHandler(lrclib.Lyrics{ID: 1, Synced: "[00:09.00]from the internet"})}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "keeper")
	setTrackTags(t, s, tr.ID, "歌手", "keeper", "", 4000)
	if err := os.WriteFile(filepath.Join(root, "keeper.lrc"), []byte("[00:01.00]本地歌词"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceSidecar || len(got.Lines) != 1 || got.Lines[0].Text != "本地歌词" {
		t.Fatalf("lyrics = %+v", got)
	}
	// The file answered, so nothing was sent out: the levels are a fallback chain, not a
	// preference poll.
	if p.count() != 0 {
		t.Fatalf("provider requests = %d, want none when a sidecar exists", p.count())
	}
}

func TestGetLyricsProviderHitCachesResult(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{exact: entryHandler(lrclib.Lyrics{
		ID: 4242, TrackName: "蓝调", ArtistName: "歌手", Duration: 4,
		Synced: "[00:01.00]第一句\n[00:02.50]第二句",
	})}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "song")
	setTrackTags(t, s, tr.ID, "歌手", "蓝调", "唱片", 4000)

	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceOnline || !got.Synced || len(got.Lines) != 2 {
		t.Fatalf("lyrics = %+v", got)
	}
	if got.ProviderID != "4242" || got.FetchedAt == 0 {
		t.Fatalf("receipt = %q %d, want the entry id and a fetch time", got.ProviderID, got.FetchedAt)
	}
	q := p.query()
	if q.Get("artist_name") != "歌手" || q.Get("track_name") != "蓝调" || q.Get("album_name") != "唱片" {
		t.Fatalf("provider query = %v", q)
	}
	if q.Get("duration") != "4" {
		t.Fatalf("provider duration = %q, want the container length in seconds", q.Get("duration"))
	}
	// The second play must be served from the database alone.
	again, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Source != lyricsSourceOnline || again.Lines[1].Text != "第二句" {
		t.Fatalf("cached lyrics = %+v", again)
	}
	if p.count() != 1 {
		t.Fatalf("provider requests = %d, want the cached answer reused", p.count())
	}
}

func TestGetLyricsWordSyncSurvivesTheRoundTrip(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	file := "version: '1.0'\nlines:\n- text: I wanna be alone\n  start_ms: 3610\n  end_ms: 6484\n  words:\n  - text: 'I '\n    start_ms: 3610\n  - text: 'wanna '\n    start_ms: 4010\n  - text: 'be alone'\n    start_ms: 4610\n"
	p := &provider{exact: entryHandler(lrclib.Lyrics{
		ID: 7, TrackName: "Alone", ArtistName: "Artist", Duration: 240,
		HasWordSync: true, File: file, Synced: "[00:03.610]I wanna be alone",
	})}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "alone")
	setTrackTags(t, s, tr.ID, "Artist", "Alone", "", 240000)

	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Synced || len(got.Lines) != 1 {
		t.Fatalf("lyrics = %+v", got)
	}
	line := got.Lines[0]
	if line.TimeMS != 3610 || line.Start != 3610 || line.Text != "I wanna be alone" {
		t.Fatalf("line = %+v", line)
	}
	if len(line.Words) != 3 || line.Words[0].Value != "I " || line.Words[0].Start != 3610 ||
		line.Words[0].End != 4010 || line.Words[2].Value != "be alone" || line.Words[2].End != 0 {
		t.Fatalf("words = %+v", line.Words)
	}
	// The cached row must carry the same word timing the live answer did.
	again, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got.Lines)
	c, _ := json.Marshal(again.Lines)
	if string(b) != string(c) {
		t.Fatalf("cached lines differ:\n%s\n%s", b, c)
	}
}

func TestGetLyricsUnreadableWordFileFallsBackToLineSync(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{exact: entryHandler(lrclib.Lyrics{
		ID: 8, TrackName: "Song", ArtistName: "Artist", Duration: 200,
		File:   "lines: [{text: hi, start_ms: 1}]\n",
		Synced: "[00:02.00]第二句",
	})}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "fallback")
	setTrackTags(t, s, tr.ID, "Artist", "Song", "", 200000)
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceOnline || len(got.Lines) != 1 || got.Lines[0].Text != "第二句" {
		t.Fatalf("lyrics = %+v", got)
	}
	if len(got.Lines[0].Words) != 0 {
		t.Fatalf("words = %+v, want none for the line-synced fallback", got.Lines[0].Words)
	}
}

func TestGetLyricsRateLimitMarksPendingAndWaits(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	var mu sync.Mutex
	throttled := true
	p := &provider{exact: func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		limited := throttled
		mu.Unlock()
		if limited {
			w.Header().Set("Retry-After", "1")
			http.Error(w, `{"error":429}`, http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(lrclib.Lyrics{ID: 9, Synced: "[00:01.00]后来有了"})
	}}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "throttled")
	setTrackTags(t, s, tr.ID, "Artist", "Song", "", 30000)

	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		// A provider that will not answer must not become the caller's problem.
		t.Fatalf("rate limit reached the caller: %v", err)
	}
	if got.Source != lyricsSourcePending || len(got.Lines) != 0 {
		t.Fatalf("lyrics = %+v, want a pending marker", got)
	}
	// Every further play must be answered from the row, not from the network, until the
	// cooldown the failure opened has passed.
	for i := 0; i < 3; i++ {
		again, err := s.GetLyrics(context.Background(), tr.ID)
		if err != nil || again.Source != lyricsSourcePending {
			t.Fatalf("repeat %d = %+v, %v", i, again, err)
		}
	}
	if p.count() != 1 {
		t.Fatalf("provider requests = %d, want the failure window respected", p.count())
	}
	var fetched int64
	if err := s.db.QueryRow(`SELECT fetched_at FROM track_lyrics WHERE track_id=?`, tr.ID).Scan(&fetched); err != nil || fetched == 0 {
		t.Fatalf("fetched_at = %d, err = %v", fetched, err)
	}
	// Two clocks hold a failed lookup back: the client's own rate-limit window, which the
	// Retry-After asked for, and the row's retry schedule. Outlast the first, then push the
	// second back and the song is asked about again — and this time the answer sticks.
	time.Sleep(1300 * time.Millisecond)
	if _, err := s.db.Exec(`UPDATE track_lyrics SET fetched_at=? WHERE track_id=?`,
		time.Now().Add(-lyricsFailureRetry-time.Minute).Unix(), tr.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	throttled = false
	mu.Unlock()
	got, err = s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceOnline || len(got.Lines) != 1 || got.Lines[0].Text != "后来有了" {
		t.Fatalf("after the cooldown = %+v", got)
	}
	if p.count() != 2 {
		t.Fatalf("provider requests = %d, want one retry after the window", p.count())
	}
}

func TestGetLyricsDefinitiveMissIsRecheckedMonthly(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "obscure")
	setTrackTags(t, s, tr.ID, "Artist", "Obscure", "", 120000)

	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceNone {
		t.Fatalf("lyrics = %+v, want a cached miss", got)
	}
	// /api/get then /api/search: both levels asked, one miss recorded.
	if p.count() != 2 {
		t.Fatalf("provider requests = %d", p.count())
	}
	if _, err := s.GetLyrics(context.Background(), tr.ID); err != nil {
		t.Fatal(err)
	}
	if p.count() != 2 {
		t.Fatalf("provider requests = %d, want the miss reused", p.count())
	}
	if _, err := s.db.Exec(`UPDATE track_lyrics SET fetched_at=? WHERE track_id=?`,
		time.Now().Add(-lyricsMissRetry-24*time.Hour).Unix(), tr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetLyrics(context.Background(), tr.ID); err != nil {
		t.Fatal(err)
	}
	if p.count() != 4 {
		t.Fatalf("provider requests = %d, want the month-old miss re-asked", p.count())
	}
}

func TestGetLyricsMissYieldsToALaterSidecar(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "waiting")
	setTrackTags(t, s, tr.ID, "Artist", "Waiting", "", 60000)
	if got, err := s.GetLyrics(context.Background(), tr.ID); err != nil || got.Source != lyricsSourceNone {
		t.Fatalf("first = %+v, %v", got, err)
	}
	requests := p.count()
	// A user drops a .ttml next to the file: the cached miss must not hide it, and the
	// local level must be the one that answers.
	doc := `<tt xmlns="http://www.w3.org/ns/ttml"><body><p begin="00:00:05.000">窗外卖芋头</p></body></tt>`
	if err := os.WriteFile(filepath.Join(root, "waiting.ttml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != lyricsSourceSidecar || len(got.Lines) != 1 || got.Lines[0].TimeMS != 5000 {
		t.Fatalf("after the sidecar arrived = %+v", got)
	}
	if p.count() != requests {
		t.Fatalf("provider requests grew to %d, want the local file to answer", p.count())
	}
}

func TestGetLyricsWithoutProviderStaysOffline(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{}
	srv := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(srv.Close)
	// Online is the flag that matters: base and agent without it change nothing.
	s.SetLyricsOptions(LyricsOptions{Base: srv.URL, UserAgent: "ZephyrMusic/test"})
	tr := singleTrack(t, s, root, "quiet")
	setTrackTags(t, s, tr.ID, "Artist", "Quiet", "", 9000)
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil || got.Source != lyricsSourceNone {
		t.Fatalf("lyrics = %+v, %v", got, err)
	}
	if p.count() != 0 {
		t.Fatalf("provider requests = %d, want no traffic while the level is off", p.count())
	}
	// Without a provider there is nothing to retry, so the negative row must not carry a
	// fetch time that would make it expire on a timer.
	var fetched int64
	if err := s.db.QueryRow(`SELECT fetched_at FROM track_lyrics WHERE track_id=?`, tr.ID).Scan(&fetched); err != nil {
		t.Fatal(err)
	}
	if fetched != 0 {
		t.Fatalf("fetched_at = %d, want 0 so the row stands until the file changes", fetched)
	}
}

func TestGetLyricsAsksOnAlbumCredit(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{exact: entryHandler(lrclib.Lyrics{ID: 7, Synced: "[00:05.00]唱片版歌词"})}
	s.SetLyricsOptions(startProvider(t, p))
	tr := singleTrack(t, s, root, "concerto")
	setTrackTags(t, s, tr.ID, "", "Concerto in A", "唱片集", 0)
	if _, err := s.db.Exec(`UPDATE tracks SET album_artist='乐团', composer='作曲家' WHERE id=?`, tr.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil || got.Source != lyricsSourceOnline || len(got.Lines) != 1 {
		t.Fatalf("lyrics = %+v, %v", got, err)
	}
	// A track with no per-former artist is the normal shape of a classical or compilation
	// release, so the album credit is what gets queried rather than giving up.
	if q := p.query(); q.Get("artist_name") != "乐团" {
		t.Fatalf("artist_name = %q, want the album artist", q.Get("artist_name"))
	}
}

func TestGetLyricsUnattributedTrackAsksNothing(t *testing.T) {
	root := t.TempDir()
	s, _ := newService(t, &fakeRunner{}, root)
	p := &provider{exact: entryHandler(lrclib.Lyrics{ID: 8, Synced: "[00:01.00]wrong song"})}
	s.SetLyricsOptions(startProvider(t, p))
	// No credits at all: a title-only query would return some unrelated song's words, so
	// the track is cached as a miss without touching the network.
	tr := singleTrack(t, s, root, "untitled")
	got, err := s.GetLyrics(context.Background(), tr.ID)
	if err != nil || got.Source != lyricsSourceNone {
		t.Fatalf("lyrics = %+v, %v", got, err)
	}
	if p.count() != 0 {
		t.Fatalf("provider requests = %d, want none without an artist to match", p.count())
	}
}

func TestPickLocalLyricsPrefersTimingThenSource(t *testing.T) {
	// Both levels answered with timed text: the file's own tags win over a sidecar.
	got, ok := pickLocalLyrics("trk-1", []lyricCandidate{
		{lyricsSourceEmbedded, "[00:01.00]内嵌"}, {lyricsSourceSidecar, "[00:02.00]侧车"},
	})
	if !ok || got.Source != lyricsSourceEmbedded || got.Lines[0].Text != "内嵌" {
		t.Fatalf("pick = %+v %v", got, ok)
	}
	// A sidecar with timing beats embedded text that has none.
	got, _ = pickLocalLyrics("trk-1", []lyricCandidate{
		{lyricsSourceEmbedded, "只有文字"}, {lyricsSourceSidecar, "[00:02.00]侧车"},
	})
	if got.Source != lyricsSourceSidecar || !got.Synced {
		t.Fatalf("pick = %+v", got)
	}
	// Nothing usable: the caller moves to the next level.
	if _, ok := pickLocalLyrics("trk-1", []lyricCandidate{{lyricsSourceEmbedded, "   "}}); ok {
		t.Fatal("blank text is not lyrics")
	}
}

func TestParseLyricsTextKeepsWordTiming(t *testing.T) {
	lines, synced := parseLyricsText("[00:03.610]<00:03.610>I <00:04.010>wanna <00:04.610>be alone\n")
	if !synced || len(lines) != 1 {
		t.Fatalf("lines = %+v synced=%v", lines, synced)
	}
	if lines[0].Text != "I wanna be alone" {
		t.Fatalf("display text = %q", lines[0].Text)
	}
	if len(lines[0].Words) != 3 {
		t.Fatalf("words = %+v", lines[0].Words)
	}
	if lines[0].Words[0].Start != 3610 || lines[0].Words[0].End != 4010 {
		t.Fatalf("first word = %+v", lines[0].Words[0])
	}
	if lines[0].Words[2].End != 0 {
		t.Fatalf("last word = %+v, want an open end", lines[0].Words[2])
	}
	// A stamp written as tenths of a second is the same instant.
	tenths, _ := parseLyricsText("[00:03.6]<00:03.6>I\n")
	if len(tenths) != 1 || tenths[0].TimeMS != 3600 || tenths[0].Words[0].Start != 3600 {
		t.Fatalf("tenths = %+v", tenths)
	}
}
