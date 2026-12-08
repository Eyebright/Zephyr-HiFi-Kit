// Package lrclib is a small, deliberate client for LRCLIB (https://lrclib.net),
// the open community lyrics database. It is the only online lyrics source the
// server uses: no reverse-engineered vendor endpoints, no scraping of a login
// wall. LRCLIB asks that callers identify themselves and stay under a modest
// request rate, so every request carries a recognisable User-Agent, lookups are
// serialised with a fixed gap between them, and a 429 opens a cooldown window
// that later calls respect instead of retrying immediately.
package lrclib

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// DefaultBase is the public deployment. An operator can point a private mirror at
// it through HIFIHUB_LRCLIB_BASE.
const DefaultBase = "https://lrclib.net"

// SearchLimit is the page size of the fuzzy fallback. LRCLIB caps a page at 20
// rows, which is also what the operator of the service asks callers to use.
const SearchLimit = 20

// DurationTolerance is how far a candidate may sit from the length the container
// reports and still be the same recording. Two seconds covers the lead-out and
// encoder-padding differences between a rip and the entry LRCLIB matched.
const DurationTolerance = 2

// Request pacing. LRCLIB accepts a few requests a second; the gap is clamped into
// the 200-500ms band the service documents so a burst of track changes cannot read
// as an attack, and a 429 never grows into an unbounded wait.
const (
	MinGap         = 200 * time.Millisecond
	MaxGap         = 500 * time.Millisecond
	DefaultGap     = 300 * time.Millisecond
	DefaultTimeout = 6 * time.Second
	MaxCooldown    = 5 * time.Minute
	// FallbackCooldown is what a rate limit claims for itself when the response
	// carries no usable Retry-After.
	FallbackCooldown = 30 * time.Second
)

// maxBody caps a decoded payload. Lyrics are a few dozen kilobytes; anything
// larger is a misconfigured mirror, not a song.
const maxBody = 4 << 20

// ErrNotFound reports that LRCLIB has no entry for the query. It is a normal
// answer for an ordinary song, so callers cache it rather than treating it as a
// failure.
var ErrNotFound = errors.New("lrclib: no entry")

// ErrRateLimited reports that the service is throttling this server. The caller
// must keep whatever it had and try later: a rate limit is not an answer about the
// song, so it must not be cached as a miss.
var ErrRateLimited = errors.New("lrclib: rate limited")

// Query is one lyrics lookup. Duration is in seconds and 0 when the container
// could not say; a candidate is then accepted on its names alone.
type Query struct {
	Artist   string
	Title    string
	Album    string
	Duration int
}

// Lyrics is one LRCLIB entry. Text fields arrive as the service stored them:
// Synced is LRC (sometimes enhanced with per-word <mm:ss.mmm> tags), Plain is the
// unsynchronised text, and File is the YAML lyric document the newer entries carry
// when HasWordSync is set, which is the only form with word-level timing.
type Lyrics struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	AlbumName    string  `json:"albumName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	HasWordSync  bool    `json:"hasWordSync"`
	Plain        string  `json:"plainLyrics"`
	Synced       string  `json:"syncedLyrics"`
	File         string  `json:"lyricsfile"`
}

// Text returns the richest text the entry carries, preferring word timing over
// line timing and line timing over plain text. kind names the format so the caller
// knows which parser the text needs.
func (l Lyrics) Text() (text string, kind string, synced bool) {
	if strings.TrimSpace(l.File) != "" {
		return l.File, "lrclib-file", true
	}
	if strings.TrimSpace(l.Synced) != "" {
		return l.Synced, "lrc", true
	}
	if strings.TrimSpace(l.Plain) != "" {
		return l.Plain, "lrc", false
	}
	return "", "", false
}

// Usable reports whether an entry is worth returning at all. An instrumental
// marker with no text is not: it says the song has no lyrics, which the caller
// records as a miss rather than as empty lyrics.
func (l Lyrics) Usable() bool {
	text, _, _ := l.Text()
	return text != ""
}

// Options configures a Client. Zero values stand for the documented defaults.
type Options struct {
	Base      string
	UserAgent string
	Gap       time.Duration
	Timeout   time.Duration
	// HTTPClient is optional; tests pass the one from an httptest server.
	HTTPClient *http.Client
}

// Client talks to one LRCLIB deployment. A lookup holds the mutex across its
// requests, so one server process never has two LRCLIB requests in flight, and the
// pacing plus the rate-limit cooldown are shared by every caller.
type Client struct {
	base      string
	ua        string
	gap       time.Duration
	timeout   time.Duration
	http      *http.Client
	mu        sync.Mutex
	nextAt    time.Time
	coolUntil time.Time
}

// New builds a client from Options, clamping the pacing into the band the service
// accepts.
func New(o Options) *Client {
	base := strings.TrimRight(o.Base, "/")
	if base == "" {
		base = DefaultBase
	}
	gap := o.Gap
	switch {
	case gap <= 0:
		gap = DefaultGap
	case gap < MinGap:
		gap = MinGap
	case gap > MaxGap:
		gap = MaxGap
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	httpClient := o.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "ZephyrMusic"
	}
	return &Client{base: base, ua: ua, gap: gap, timeout: timeout, http: httpClient}
}

// Lookup asks the exact-match endpoint first and falls back to the fuzzy search.
// It returns ErrNotFound when neither answers, and ErrRateLimited when the service
// is throttling this server.
func (c *Client) Lookup(ctx context.Context, q Query) (Lyrics, error) {
	if strings.TrimSpace(q.Title) == "" {
		return Lyrics{}, ErrNotFound
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	l, err := c.exact(ctx, q)
	if errors.Is(err, ErrNotFound) {
		if gateErr := c.gate(ctx); gateErr != nil {
			return Lyrics{}, gateErr
		}
		return c.fuzzy(ctx, q)
	}
	return l, err
}

// RetryAfter reports how long the client is sitting out because of a rate limit.
// Zero means it is ready. Callers use it to log why a lookup was skipped.
func (c *Client) RetryAfter() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := time.Until(c.coolUntil); d > 0 {
		return d
	}
	return 0
}

// gate waits out the pacing gap, and refuses a request while a rate-limit
// cooldown is still running. It runs under the mutex, so requests stay serial.
func (c *Client) gate(ctx context.Context) error {
	now := time.Now()
	if now.Before(c.coolUntil) {
		return fmt.Errorf("%w: retry in %s", ErrRateLimited, c.coolUntil.Sub(now).Round(time.Second))
	}
	if now.Before(c.nextAt) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.nextAt.Sub(now)):
		}
	}
	c.nextAt = time.Now().Add(c.gap)
	return nil
}

// exact is GET /api/get: the endpoint the caller uses when it knows the names,
// with the duration giving the service its ±2s window. album_name is only sent when
// the tag carried one — the endpoint matches without it, and a wrong album name
// would turn a hit into a miss.
func (c *Client) exact(ctx context.Context, q Query) (Lyrics, error) {
	if err := c.gate(ctx); err != nil {
		return Lyrics{}, err
	}
	params := url.Values{"artist_name": {q.Artist}, "track_name": {q.Title}}
	if strings.TrimSpace(q.Album) != "" {
		params.Set("album_name", q.Album)
	}
	if q.Duration > 0 {
		params.Set("duration", strconv.Itoa(q.Duration))
	}
	body, err := c.fetch(ctx, "/api/get", params)
	if err != nil {
		return Lyrics{}, err
	}
	var l Lyrics
	if err := json.Unmarshal(body, &l); err != nil {
		return Lyrics{}, fmt.Errorf("lrclib: decode /api/get: %w", err)
	}
	if !c.accepts(l, q) || !l.Usable() {
		return Lyrics{}, ErrNotFound
	}
	return l, nil
}

// fuzzy is GET /api/search, the fallback when the exact query found nothing. The
// service matches names loosely and ignores duration here, so the ±2s window and the
// name comparison are applied to the returned page locally.
func (c *Client) fuzzy(ctx context.Context, q Query) (Lyrics, error) {
	params := url.Values{"artist_name": {q.Artist}, "track_name": {q.Title}, "count": {strconv.Itoa(SearchLimit)}}
	body, err := c.fetch(ctx, "/api/search", params)
	if err != nil {
		return Lyrics{}, err
	}
	var list []Lyrics
	if err := json.Unmarshal(body, &list); err != nil {
		return Lyrics{}, fmt.Errorf("lrclib: decode /api/search: %w", err)
	}
	best, bestScore := Lyrics{}, -1
	for _, l := range list {
		if !l.Usable() || !c.accepts(l, q) {
			continue
		}
		score := scoreMatch(l, q)
		if score > bestScore {
			best, bestScore = l, score
		}
	}
	if bestScore < 0 {
		return Lyrics{}, ErrNotFound
	}
	return best, nil
}

// accepts applies the ±2s duration window. A client that cannot state a length
// takes the service's word for it.
func (c *Client) accepts(l Lyrics, q Query) bool {
	if q.Duration <= 0 || l.Duration <= 0 {
		return true
	}
	diff := l.Duration - float64(q.Duration)
	if diff < 0 {
		diff = -diff
	}
	return diff <= float64(DurationTolerance)
}

// scoreMatch ranks a candidate: the title is what must be right, the artist is
// next, and an album agreement only breaks a tie. Entries with richer timing score
// above ones with less.
func scoreMatch(l Lyrics, q Query) int {
	score := 0
	switch {
	case sameName(l.TrackName, q.Title) || sameName(l.Name, q.Title):
		score += 8
	default:
		return -1
	}
	if q.Artist != "" && (sameName(l.ArtistName, q.Artist) || containsName(l.ArtistName, q.Artist)) {
		score += 4
	} else if q.Artist != "" {
		// A different artist on the same title is how a covers collection answers;
		// it is not the song the library is holding.
		return -1
	}
	if q.Album != "" && sameName(l.AlbumName, q.Album) {
		score += 2
	}
	if strings.TrimSpace(l.File) != "" {
		score += 2
	} else if strings.TrimSpace(l.Synced) != "" {
		score += 1
	}
	return score
}

// fetch performs one GET and turns the status codes into the package's results.
func (c *Client) fetch(ctx context.Context, path string, params url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("lrclib: request %s: %w", path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("lrclib: read %s: %w", path, err)
	}
	switch {
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable:
		c.coolUntil = time.Now().Add(retryAfter(res.Header.Get("Retry-After"), FallbackCooldown))
		return nil, fmt.Errorf("%w: retry in %s", ErrRateLimited, c.coolUntil.Sub(time.Now()).Round(time.Second))
	case res.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("lrclib: %s returned %d: %s", path, res.StatusCode, snippet(body))
	}
	return body, nil
}

// retryAfter reads either the delta-seconds or the HTTP-date form. Anything
// unreadable, negative or longer than MaxCooldown falls back to the default wait,
// so a broken header cannot park the client for a day.
func retryAfter(value string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(value)
	if v == "" {
		return fallback
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return fallback
		}
		return clampWait(time.Duration(secs) * time.Second)
	}
	if when, err := http.ParseTime(v); err == nil {
		if d := time.Until(when); d > 0 {
			return clampWait(d)
		}
		return fallback
	}
	return fallback
}

func clampWait(d time.Duration) time.Duration {
	if d > MaxCooldown {
		return MaxCooldown
	}
	if d < MinGap {
		return MinGap
	}
	return d
}

// sameName compares two titles the way a library has to: a tag written
// "Come On (Feat. Nobody)" names the same song as "Come On", and the case, the
// spacing and the punctuation of a rip are not the service's fault.
func sameName(a, b string) bool {
	x, y := normalizeName(a), normalizeName(b)
	return x != "" && x == y
}

// containsName covers the compound credits LRCLIB stores, where the artist field
// is "Foo, Bar" or "Foo & Bar" and the tag only carries one of them.
func containsName(list, want string) bool {
	x, y := normalizeName(want), normalizeName(list)
	if x == "" || y == "" {
		return false
	}
	for _, part := range strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ';' || r == '&' || r == '/' || r == '、' || r == '，' || r == '＆'
	}) {
		if normalizeName(part) == x {
			return true
		}
	}
	return strings.Contains(y, x)
}

func normalizeName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	// Drop the bracketed annotations a release puts on a title, then everything
	// that is not a letter or a digit: CJK titles keep their characters, so the
	// comparison stays meaningful there.
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch r {
		case '(', '[', '{', '【', '（', '《', '〈':
			depth++
		case ')', ']', '}', '】', '）', '》', '〉':
			if depth > 0 {
				depth--
			}
		default:
			if depth > 0 {
				continue
			}
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || isLetter(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func isLetter(r rune) bool {
	return r > 127 && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func snippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}
