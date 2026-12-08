package webdav

import (
	"context"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

// Defaults for a zero Config field. They are what a music source needs on a LAN
// behind a modest NAS: enough parallelism to keep a decoder fed, little enough
// that a PROPFIND storm does not take the box down.
const (
	defaultTimeout    = 10 * time.Second
	defaultMaxConns   = 4
	defaultListingMax = 20000

	// maxListingBody is one response's size budget. A share pointed at a whole
	// disk answers a Depth:1 PROPFIND with tens of megabytes of XML, which must
	// not be buffered into the server's heap.
	maxListingBody = 64 << 20
	// depth0ChildLimit bounds the degraded per-child probing in propfind.go, so
	// one refused folder cannot become thousands of requests.
	depth0ChildLimit = 512

	maxAttempts    = 3
	initialBackoff = 500 * time.Millisecond
	maxBackoff     = 8 * time.Second
	// maxRetryWait clamps a server's Retry-After. A NAS that says "come back in an
	// hour" must not park a scan for an hour.
	maxRetryWait    = 10 * time.Second
	idleReadTimeout = 30 * time.Second
	maxRedirects    = 3

	headCacheSize  = 64 << 10
	tailCacheSize  = 128
	readWindowSize = 1 << 20

	propfindBody       = `<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:allprop/></d:propfind>`
	allpropContentType = "application/xml; charset=utf-8"
)

// Config describes one mounted WebDAV music folder.
type Config struct {
	// BaseURL is scheme://host[:port][/root]. It must not carry userinfo, a query
	// or a fragment: net/http quotes the request URL in its error text, so a
	// password in the URL would reach the activity log. New rejects that shape.
	BaseURL string
	// RemotePath is the selected folder inside the server, "/"-prefixed and
	// "/"-separated. "" or "/" means the server root.
	RemotePath string
	Username   string
	Password   string
	// TLSMode is "verify" (the default when empty), "pin" or "insecure".
	TLSMode string
	// CertPin is base64(sha256(SPKI)) of the leaf certificate, required by
	// TLSMode "pin".
	CertPin string
	// Timeout bounds metadata requests (OPTIONS/PROPFIND/HEAD). Object bodies are
	// not bound by it; 0 selects 10s.
	Timeout time.Duration
	// MaxConns is MaxConnsPerHost on the shared transport; 0 selects 4.
	MaxConns int
	// ListingMax is how many entries one directory may report before the response
	// is refused with ErrListingTooLarge; 0 selects 20000.
	ListingMax int
}

// Client talks to one WebDAV server, confined to cfg.RemotePath. It is safe for
// concurrent use; the mount, credentials and TLS policy never change afterwards.
type Client struct {
	cfg     Config
	origin  string // scheme://host, no path
	root    string // cleaned RemotePath, "/" when the server root is mounted
	mount   string // absolute server path of the mount: the only place we may look
	meta    *http.Client
	data    *http.Client
	tr      *http.Transport
	sleep   func(time.Duration)
	listMax int
	digest  *digestState // cached Digest challenge for Digest auth

	mu         sync.Mutex
	incomplete bool
}

// New validates cfg and builds a client. Nothing is dialed: an unreachable server
// must not fail construction, or the settings dialog cannot save a source whose
// NAS is asleep.
func New(cfg Config) (*Client, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		return nil, ErrInvalidURL
	}
	u, err := url.Parse(base)
	if err != nil {
		// The parse error quotes the offending URL, so it is dropped rather than
		// wrapped: a pasted "https://user:secret@host" must not echo back.
		return nil, ErrInvalidURL
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, ErrInvalidURL
	}
	root := strings.TrimSpace(cfg.RemotePath)
	if root == "" {
		root = "/"
	}
	// A mount that is relative or backslash-separated cannot be resolved against
	// the URL path without guessing, and guessing is how a source ends up reading
	// the whole share instead of one folder.
	if !strings.HasPrefix(root, "/") || strings.Contains(root, `\`) {
		return nil, ErrInvalidURL
	}
	if _, ok := cleanRel(root[1:]); !ok {
		return nil, ErrInvalidURL
	}
	root = path.Clean(root)

	tlsCfg, err := newTLSConfig(strings.ToLower(strings.TrimSpace(cfg.TLSMode)), strings.TrimSpace(cfg.CertPin))
	if err != nil {
		return nil, err
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	conns := cfg.MaxConns
	if conns <= 0 {
		conns = defaultMaxConns
	}
	listMax := cfg.ListingMax
	if listMax <= 0 {
		listMax = defaultListingMax
	}

	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxConnsPerHost:       conns,
		MaxIdleConnsPerHost:   conns,
		IdleConnTimeout:       90 * time.Second,
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ExpectContinueTimeout: time.Second,
		// A WebDAV body here is audio bytes and XML. Transparent gzip makes byte
		// ranges disagree with Content-Length, which is precisely the silent FLAC
		// truncation this package must never hide.
		DisableCompression: true,
	}

	c := &Client{
		cfg:     cfg,
		origin:  u.Scheme + "://" + u.Host,
		root:    root,
		mount:   joinAbs(u.Path, root),
		tr:      tr,
		sleep:   time.Sleep,
		listMax: listMax,
		digest:  &digestState{},
	}
	c.meta = &http.Client{
		Transport: tr,
		Timeout:   timeout,
		// Following a redirect silently would move the PROPFIND to a resource other
		// than the folder we mounted, so callers see the 3xx instead.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	c.data = &http.Client{
		Transport: tr,
		// No client-wide Timeout: a long FLAC download legitimately outlasts any
		// fixed budget. Bodies are bounded by the caller's context and the idle
		// guard in object.go instead.
		Timeout:       0,
		CheckRedirect: c.followBounded,
	}
	return c, nil
}

// followBounded allows three redirects for GET/HEAD, which is how a server moves a
// file after a rename, and drops the credentials when the target host differs so
// the password never travels to a third-party host.
func (c *Client) followBounded(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return http.ErrUseLastResponse
	}
	if len(via) > 0 && via[0].URL.Host != req.URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}

// Close releases idle connections. The client must not be used afterwards.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.tr.CloseIdleConnections()
}

// Mount reports the cleaned absolute server path the client is confined to, so the
// UI can show what is actually mounted.
func (c *Client) Mount() string { return c.mount }

// Incomplete reports that the last ListTree could not read at least one folder.
// The caller must then treat the catalogue as partial and keep the source in a
// state where a later scan can fill the gaps.
func (c *Client) Incomplete() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.incomplete
}

func (c *Client) markIncomplete() {
	c.mu.Lock()
	c.incomplete = true
	c.mu.Unlock()
}

// Options returns the DAV capability tokens from the DAV header, e.g. "1", "2".
//
// "1" is the token that promises PROPFIND; without it we are looking at a plain
// HTTP server that answered OPTIONS politely, and the source must be refused
// rather than scanned and reported as an empty library.
func (c *Client) Options(ctx context.Context) ([]string, error) {
	resp, err := c.send(ctx, request{op: "options", method: http.MethodOptions, rel: "", dir: true})
	if err != nil {
		return nil, err
	}
	defer drain(resp)
	out := []string{}
	seen := map[string]bool{}
	for _, t := range strings.Split(resp.Header.Get("DAV"), ",") {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// Stat describes one resource with a Depth:0 PROPFIND.
func (c *Client) Stat(ctx context.Context, p string) (Entry, error) {
	want, ok := cleanRel(p)
	if !ok {
		return Entry{}, newError(KindPathEscape, "stat", p, "path escapes the mounted folder")
	}
	rows, err := c.propfindRows(ctx, "stat", want, "0", false)
	if err != nil {
		return Entry{}, err
	}
	for _, r := range rows {
		if !r.failed && !r.escaped && r.rel == want {
			return r.entry, nil
		}
	}
	// A gateway may answer with the canonical href of the same resource (an alias
	// root, or a trailing slash we did not ask for). With exactly one row there is
	// nothing else it can be describing.
	if len(rows) == 1 && !rows[0].failed && !rows[0].escaped {
		return rows[0].entry, nil
	}
	return Entry{}, newError(KindNotFound, "stat", want, "server returned no properties for this path")
}

// request is one logical HTTP call, held as data so a retry can rebuild it from
// scratch: an *http.Request cannot be reused once its body has been consumed.
type request struct {
	op     string
	method string
	rel    string
	dir    bool
	depth  string
	body   string
	header map[string]string
	// stream marks a body read: it uses the timeout-free client so a long download
	// is not killed by the metadata budget.
	stream bool
	// keepBody returns a depth-rejection response instead of draining it. A server
	// that answers 424 to Depth:1 still lists every child href in the body, and
	// those hrefs are what the degraded per-child probing needs.
	keepBody bool
}

// pathFor renders the request target. Directory listings ask for the trailing
// slash because Apache and lighttpd answer a slashless collection PROPFIND with a
// 301 that we refuse to follow, which would otherwise look like a broken source.
func (c *Client) pathFor(r request) string {
	full := c.mount
	if rel := strings.Trim(cleanRelOrRaw(r.rel), "/"); rel != "" {
		// A mount of "/" must not become "//album/x.flac": some appliances answer
		// that with a 404, and the error then looks like a missing file.
		if strings.HasSuffix(full, "/") {
			full += rel
		} else {
			full = full + "/" + rel
		}
	}
	if r.dir && !strings.HasSuffix(full, "/") {
		full += "/"
	}
	out := EncodePath(full)
	if out == "" {
		return "/"
	}
	return out
}

// cleanRelOrRaw keeps a caller path as given when it is already clean. The escape
// decision belongs to the response, not here: a real filename such as
// ".. hidden.flac" must survive, while traversal from an href must not.
func cleanRelOrRaw(p string) string {
	if clean, ok := cleanRel(p); ok {
		return clean
	}
	return p
}

func (c *Client) build(ctx context.Context, r request) (*http.Request, error) {
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.origin+c.pathFor(r), body)
	if err != nil {
		// Deliberately not wrapping err: its text embeds the full request URL.
		return nil, newError(KindInvalidURL, r.op, r.rel, "cannot build request URL")
	}
	// Credentials go in a header, never in the URL.
	// Try Digest auth first if we have a cached challenge; fall back to Basic.
	if auth := c.digest.get(c.pathFor(r), c.cfg.Username, c.cfg.Password, r.method); auth != "" {
		req.Header.Set("Authorization", auth)
	} else if c.cfg.Username != "" || c.cfg.Password != "" {
		req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	}
	if r.body != "" {
		req.Header.Set("Content-Type", allpropContentType)
	}
	if r.depth != "" {
		req.Header.Set("Depth", r.depth)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	return req, nil
}

// send performs an idempotent request with bounded retries. Every verb it serves
// (OPTIONS/PROPFIND/HEAD/GET) is safe to repeat, which is why a connection reset
// during the NAS's boot storm deserves another attempt instead of a failed scan.
func (c *Client) send(ctx context.Context, r request) (*http.Response, error) {
	var last *Error
	digestRetry := false
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			if err := c.pause(ctx, attempt, r, last); err != nil {
				return nil, err
			}
		}
		req, err := c.build(ctx, r)
		if err != nil {
			return nil, err
		}
		client := c.meta
		if r.stream {
			client = c.data
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, wrapError(KindUnreachable, r.op, r.rel, "request cancelled", ctxErr)
			}
			last = c.transportError(r.op, r.rel, err)
			if last.Kind == KindTLSUntrusted {
				// A certificate will not start trusting itself on the next try,
				// and repeating the handshake only buries the real message.
				return nil, last
			}
			continue
		}
		if resp.StatusCode < 300 {
			return resp, nil
		}
		if resp.StatusCode < 400 {
			// The metadata client never follows a redirect, and the data client
			// reaching here means it gave up after maxRedirects. Either way the
			// configured BaseURL probably misses a path component, which is worth
			// saying plainly instead of reporting an empty folder.
			e := statusError(r.op, resp.StatusCode, resp.Header, r.rel)
			e.Kind = KindForbidden
			e.Message = "server redirected the request; the configured URL is probably missing a path component"
			drain(resp)
			return nil, e
		}
		// Handle 401 with Digest challenge: parse the challenge, cache it, and retry once.
		// This retry does not count against maxAttempts because it is an auth negotiation,
		// not a transient failure.
		if resp.StatusCode == http.StatusUnauthorized && !digestRetry {
			if ch := parseDigestChallenge(resp.Header); ch != nil {
				c.digest.set(ch)
				digestRetry = true
				drain(resp)
				attempt-- // Do not count this as a real attempt.
				continue
			}
		}
		e := statusError(r.op, resp.StatusCode, resp.Header, r.rel)
		if r.keepBody && isDepthStatus(resp.StatusCode) {
			return resp, nil
		}
		drain(resp)
		if !retryableStatus(resp.StatusCode) {
			// 401 lands here: it is never retried, because a wrong password is a
			// user problem and hammering an auth endpoint invites a lockout.
			return nil, e
		}
		last = e
	}
	if last == nil {
		last = newError(KindUnreachable, r.op, r.rel, "request failed")
	}
	return nil, last
}

// isDepthStatus is the set of answers that mean "I will not do Depth:1" rather than
// "you are not allowed here": permission, a failed dependency on the child
// properties, and the storage guard some appliances use for large listings.
func isDepthStatus(status int) bool {
	return status == http.StatusForbidden ||
		status == http.StatusFailedDependency ||
		status == http.StatusInsufficientStorage
}

// retryableStatus is the transient half of the status taxonomy: the server or a
// proxy choked and asking again may work. 401/403/404/409/416 never become true
// by asking again.
func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		http.StatusInsufficientStorage:
		return true
	default:
		return false
	}
}

// pause waits before the next attempt. The server's Retry-After wins over our own
// backoff because the NAS knows its own spin-up time.
func (c *Client) pause(ctx context.Context, attempt int, r request, last *Error) error {
	if err := ctx.Err(); err != nil {
		return wrapError(KindUnreachable, r.op, r.rel, "cancelled while backing off", err)
	}
	c.sleep(backoff(attempt-2, last))
	if err := ctx.Err(); err != nil {
		return wrapError(KindUnreachable, r.op, r.rel, "cancelled while backing off", err)
	}
	return nil
}

// backoff is min(500ms*2^n, 8s) with +/-25% jitter. Jitter matters when several
// scans restart after the box wakes: without it every client retries in lockstep
// and the server never gets a quiet moment to finish booting.
func backoff(n int, last *Error) time.Duration {
	if last != nil && last.RetryAfter > 0 {
		return clampWait(last.RetryAfter, maxRetryWait)
	}
	d := initialBackoff
	for i := 0; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	if d > maxBackoff {
		d = maxBackoff
	}
	return time.Duration(float64(d) * (0.75 + rand.Float64()*0.5))
}

// transportError classifies a failure that never reached a status code. The cause
// is kept so errors.Is still sees context.Canceled, but Message replaces the text
// because *url.Error embeds the request URL.
func (c *Client) transportError(op, rel string, err error) *Error {
	e := &Error{Op: op, Path: rel, cause: err}
	switch {
	case errors.Is(err, errPinMismatch), isX509Error(err):
		e.Kind = KindTLSUntrusted
		e.Message = "server certificate was not accepted"
	case errors.Is(err, context.Canceled):
		e.Kind = KindUnreachable
		e.Message = "request cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		e.Kind = KindUnreachable
		e.Message = "request timed out"
	default:
		e.Kind = KindUnreachable
		e.Message = "connection failed"
	}
	return e
}

// drain consumes and closes a body we are discarding so the connection returns to
// the pool. An error page can be megabytes, hence the cap.
func drain(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	_ = resp.Body.Close()
}

// joinAbs builds an absolute server path from a URL path and a mount, tolerating
// an empty URL path.
func joinAbs(base, extra string) string {
	if extra == "" || extra == "/" {
		if base == "" {
			return "/"
		}
		return path.Clean(base)
	}
	if base == "" || base == "/" {
		return path.Clean(extra)
	}
	return path.Clean(strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(extra, "/"))
}
