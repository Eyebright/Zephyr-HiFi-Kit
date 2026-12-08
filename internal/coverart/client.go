// Package coverart is the server's client for the two open databases that can name an
// album cover: MusicBrainz, which turns a tagged or searched album into an identifier,
// and the Cover Art Archive, which turns that identifier into pixels.
//
// Both services are shared infrastructure, so every rule that keeps them working for
// everyone else is enforced here rather than at the call site: one request in flight per
// client, a pacing gap with a floor the service asks for (MusicBrainz refuses more than
// one query a second per application), a meaningful User-Agent with a contact, and a
// cooldown that a 503 opens and later calls respect instead of retrying.
//
// The shape of this package follows internal/lrclib, the lyrics client, because the
// distinction that matters is the same one: ErrNotFound is an answer about the album and
// may be cached, ErrRateLimited is not an answer about anything and must never be.
package coverart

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
)

// The public deployments. An operator points a private mirror at them through
// HIFIHUB_COVERS_MB_BASE and HIFIHUB_COVERS_CAA_BASE.
const (
	MusicBrainzBase = "https://musicbrainz.org"
	ArchiveBase     = "https://coverartarchive.org"
)

// The pacing floors the two services document, and the ceiling that keeps a mistyped
// environment variable from stalling a fill pass. A caller that asks for less than the
// floor is raised to it: MusicBrainz answers a second query within the same second with
// 503, and every 503 that follows costs the library a day of retries.
const (
	MusicBrainzMinGap = 1050 * time.Millisecond
	ArchiveMinGap     = 150 * time.Millisecond
	MaxGap            = 30 * time.Second
)

// Defaults and bounds for one client.
const (
	DefaultMBTimeout  = 8 * time.Second
	DefaultCAATimeout = 12 * time.Second
	MBBodyLimit       = 1 << 20
	CAABodyLimit      = 8 << 20
	// FallbackCooldown is what a rate limit claims for itself when the response
	// carries no usable Retry-After.
	FallbackCooldown = 30 * time.Second
	MaxCooldown      = 30 * time.Minute
)

// ErrNotFound reports that the service has nothing for this query. It is a real answer
// about the album, so the caller may cache it as a miss.
var ErrNotFound = errors.New("coverart: no entry")

// ErrRateLimited reports that the service is throttling this server. It says nothing
// about whether the album has a cover, so the caller must keep what it had and try later
// instead of falling through to the next source.
var ErrRateLimited = errors.New("coverart: rate limited")

// Options configures a client. Zero values stand for the documented defaults.
type Options struct {
	Base      string
	UserAgent string
	// Gap overrides the pacing interval and is clamped into [minGap, MaxGap].
	Gap time.Duration
	// Timeout bounds one request.
	Timeout time.Duration
	// HTTPClient is optional; tests pass the one from an httptest server.
	HTTPClient *http.Client
}

// client is the polite transport both sources share. A lookup holds the mutex across its
// requests, so one server process never has two requests to the same service in flight,
// and the pacing plus the rate-limit cooldown are shared by every caller.
type client struct {
	base    string
	ua      string
	gap     time.Duration
	timeout time.Duration
	limit   int64
	http    *http.Client
	// mu is held across one request, which is what keeps the service from ever seeing
	// two of ours at once. The pacing and cooldown state sit behind their own mutex so
	// a caller that only wants to know how long we are sitting out is never made to wait
	// for a download to finish.
	mu        sync.Mutex
	stateMu   sync.Mutex
	nextAt    time.Time
	coolUntil time.Time
}

func newClient(o Options, defaultBase string, minGap, timeout time.Duration, limit int64) *client {
	base := strings.TrimRight(o.Base, "/")
	if base == "" {
		base = defaultBase
	}
	gap := o.Gap
	if gap <= 0 {
		gap = minGap
	}
	if gap < minGap {
		gap = minGap
	}
	if gap > MaxGap {
		gap = MaxGap
	}
	to := o.Timeout
	if to <= 0 {
		to = timeout
	}
	httpClient := o.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: to}
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "ZephyrMusic"
	}
	return &client{base: base, ua: ua, gap: gap, timeout: to, limit: limit, http: httpClient}
}

// RetryAfter reports how long the client is sitting out because of a rate limit. Zero
// means it is ready. Callers use it to log why a pass stopped early.
func (c *client) RetryAfter() time.Duration {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if d := time.Until(c.coolUntil); d > 0 {
		return d
	}
	return 0
}

// gate waits out the pacing gap and refuses a request while a rate-limit cooldown is
// still running. It is called with the request mutex held, so the gap is the only thing
// between one service and two of our requests.
func (c *client) gate(ctx context.Context) error {
	c.stateMu.Lock()
	if now := time.Now(); now.Before(c.coolUntil) {
		wait := c.coolUntil.Sub(now)
		c.stateMu.Unlock()
		return fmt.Errorf("%w: retry in %s", ErrRateLimited, wait.Round(time.Second))
	}
	due := time.Until(c.nextAt)
	c.stateMu.Unlock()
	if due > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(due):
		}
	}
	c.stateMu.Lock()
	c.nextAt = time.Now().Add(c.gap)
	c.stateMu.Unlock()
	return nil
}

// get performs one GET and turns the status codes into the package's results. Both
// services signal a rate limit with 503 (MusicBrainz never uses 429) and both may use
// 429 in future, so either code opens the cooldown.
func (c *client) get(ctx context.Context, path string, params url.Values, accept string) ([]byte, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.gate(ctx); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	target := c.base + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", c.ua)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("coverart: request %s: %w", path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, c.limit+1))
	if err != nil {
		return nil, "", fmt.Errorf("coverart: read %s: %w", path, err)
	}
	if int64(len(body)) > c.limit {
		return nil, "", fmt.Errorf("coverart: %s exceeded %d bytes", path, c.limit)
	}
	switch {
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable:
		wait := retryAfter(res.Header.Get("Retry-After"))
		c.stateMu.Lock()
		c.coolUntil = time.Now().Add(wait)
		c.stateMu.Unlock()
		return nil, "", fmt.Errorf("%w: retry in %s after %s", ErrRateLimited, wait.Round(time.Second), path)
	case res.StatusCode == http.StatusNotFound || res.StatusCode == http.StatusNoContent:
		return nil, "", ErrNotFound
	case res.StatusCode >= 300 && res.StatusCode < 400:
		// Only an un-followable redirect lands here; http.Client follows the ones
		// that carry a Location header.
		return nil, "", ErrNotFound
	case res.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("coverart: %s returned %d: %s", path, res.StatusCode, snippet(body))
	}
	return body, res.Header.Get("Content-Type"), nil
}

// getJSON fetches and decodes one JSON document.
func (c *client) getJSON(ctx context.Context, path string, params url.Values, out any) error {
	body, _, err := c.get(ctx, path, params, "application/json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("coverart: decode %s: %w", path, err)
	}
	return nil
}

// retryAfter reads either the delta-seconds or the HTTP-date form. Anything unreadable,
// negative or longer than MaxCooldown falls back to the default wait, so a broken header
// cannot park the client for a day.
func retryAfter(value string) time.Duration {
	v := strings.TrimSpace(value)
	if v == "" {
		return FallbackCooldown
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return FallbackCooldown
		}
		return clampWait(time.Duration(secs) * time.Second)
	}
	if when, err := http.ParseTime(v); err == nil {
		if d := time.Until(when); d > 0 {
			return clampWait(d)
		}
		return FallbackCooldown
	}
	return FallbackCooldown
}

func clampWait(d time.Duration) time.Duration {
	if d > MaxCooldown {
		return MaxCooldown
	}
	if d < MusicBrainzMinGap {
		return MusicBrainzMinGap
	}
	return d
}

func snippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 120 {
		return s[:120] + "…"
	}
	return s
}
