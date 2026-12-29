// Package remotestream lets a decoder play a track that has no file.
//
// A WebDAV source is not a filesystem: internal/decode opens real files, and ffmpeg
// wants a path or a URL it can issue Range requests against. So instead of downloading
// an album to scratch first, the server points ffmpeg at its own loopback listener:
//
//	http://127.0.0.1:<random port>/<token>/<trackID>
//
// and every byte range ffmpeg asks for becomes exactly one range request to the NAS,
// answered by the Dealer the library injects (which is a WebDAV client holding the
// credential). Nothing is written to disk, no terminal ever sees the URL, and the share
// password never leaves the process that authenticates to it.
//
// Loopback-only is a security property rather than a niceness. A request is authorised
// by its token alone: there is no login, no session cookie, no expiry the client can
// refresh. Bind 127.0.0.1 and the URL is reachable only on this host; bind 0.0.0.0 and
// every share the user saved becomes an open proxy for the LAN. The random port is a
// second, cheaper barrier against a local process guessing a URL.
//
// The token is HMAC-SHA256(per-process key, session id) truncated to 16 bytes. A session
// dies when the play that opened it releases it, when its idle deadline passes (a killed
// ffmpeg never releases), or when the server stops.
package remotestream

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// defaultMaxSessions bounds simultaneous remote plays. Each one holds a TCP
	// listener connection, an upstream WebDAV connection and a read buffer, and the box
	// that could exceed the cap is a queue advancing track after track against a dead
	// NAS — refused is better than piled up.
	defaultMaxSessions = 8
	// defaultIdleTimeout is how long a session survives with no traffic. ffmpeg asks for
	// the next megabyte within a second of that window whenever it is alive, so the
	// timeout only ever collects a session whose player was killed; it is set well above
	// a pause, because the pump stops reading the pipe while a user is paused and the
	// decoder may still be mid-buffer.
	defaultIdleTimeout = 3 * time.Minute
	// tokenBytes is the width of the HMAC digest the URL carries: 128 bits, so guessing
	// a live session is not a matter of retries.
	tokenBytes = 16
	// readChunk is one upstream read. Small enough that eight sessions cost a couple of
	// megabytes of buffers, large enough that a seek-and-read decoder is not one HTTP
	// request per kilobyte.
	readChunk = 256 << 10
	// gcEvery bounds how long an unreleased (abandoned) session can outlive its decoder.
	gcEvery = time.Minute
)

// Errors this package produces. They are sentinels because the library has to tell them
// apart to write an operator-readable message: "the source vanished" and "too many
// streams at once" are different fixes.
var (
	// ErrNoDealer means New was called without anything to read through.
	ErrNoDealer = errors.New("remotestream: no dealer")
	// ErrStopped means the broker was shut down and cannot mint or serve sessions.
	ErrStopped = errors.New("remotestream: broker stopped")
	// ErrTooManySessions is the concurrency cap answering a new play.
	ErrTooManySessions = errors.New("remotestream: too many concurrent remote streams")
	// ErrBadTrackID rejects an id that cannot survive a URL segment. Track ids are
	// "trk-<uuid>"; a path separator or a control byte would turn the URL into two
	// segments and let a token address something the session was not minted for.
	ErrBadTrackID = errors.New("remotestream: track id is not URL-safe")
	// ErrNotFound is what a dealer reports for a remote object that is gone. The proxy
	// passes it on as a 404 rather than a 502, because a deleted album is not a broken
	// server and the library should stop treating it as one.
	ErrNotFound = errors.New("remotestream: remote object not found")
	// ErrNoRange is what a dealer reports when the upstream answered a Range request with
	// a whole 200 body. That server cannot be streamed from at all: a truncated body
	// played as an arbitrary window is corrupted audio, so the proxy refuses the request
	// instead of answering it.
	ErrNoRange = errors.New("remotestream: upstream ignores byte ranges")
)

// ReaderAtCloser is one opened remote object: positioned reads plus the release. The
// standard library has no ReadAt+Closer composition (io.ReadCloser is sequential), and
// positioned reads are the entire point — a decoder seeks.
type ReaderAtCloser interface {
	io.ReaderAt
	io.Closer
}

// Dealer turns a track id into an open remote object, its size and a content type. It is
// the only thing this package needs from the library, and keeping it an interface is what
// stops remotestream from importing internal/library — and with it the database, the key
// ring and the share passwords — so the proxy can be tested against a stub.
//
// The returned size is authoritative: an unknown size (0 or less) means the proxy streams
// the whole object with no Content-Length and cannot honour a Range.
type Dealer interface {
	OpenRemote(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error)
}

// DealerFunc adapts a plain function to Dealer, so a host can register a stream source
// without declaring a type for it. This is how internal/library wires itself in: the
// function closes over the mount whose credential it decrypts per request, and nothing else
// needs to be remembered.
type DealerFunc func(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error)

// OpenRemote makes DealerFunc a Dealer.
func (f DealerFunc) OpenRemote(ctx context.Context, trackID string) (ReaderAtCloser, int64, string, error) {
	return f(ctx, trackID)
}

// Option tunes a Broker. Defaults suit one server playing a queue.
type Option func(*Broker)

// WithMaxSessions sets the concurrent session cap (default 8).
func WithMaxSessions(n int) Option {
	return func(b *Broker) {
		if n > 0 {
			b.max = n
		}
	}
}

// WithIdleTimeout sets how long a session survives without traffic (default 3m).
func WithIdleTimeout(d time.Duration) Option {
	return func(b *Broker) {
		if d > 0 {
			b.idle = d
		}
	}
}

// WithThroughput installs a metering callback: after each range request the proxy reports
// how many upstream bytes it read and how long those reads took, so the host can learn the
// real link speed without a dedicated probe. The callback runs on the request goroutine and
// must not block.
func WithThroughput(fn func(trackID string, bytes int64, spent time.Duration)) Option {
	return func(b *Broker) {
		b.throughput = fn
	}
}

// WithReadAhead lets the proxy fetch ahead of the decoder: every served request keeps up
// to bank bytes of the object prefetched in memory across a few concurrent range reads.
// A host running cloud drives (Baidu's burst-then-throttle above all) should set it;
// zero (the default) keeps the strict on-demand behaviour.
func WithReadAhead(bank int64) Option {
	return func(b *Broker) {
		b.bank = bank
	}
}

// session is one authorised stream. The token is the map key and the only thing the URL
// carries; the id is what the HMAC was taken over, and the track is what the token is
// bound to.
type session struct {
	token   string
	trackID string
	// deadline is the idle expiry, pushed forward by every accepted request so a
	// forty-minute track outlives a three-minute window.
	deadline time.Time
}

// Broker owns the loopback listener and the session table.
type Broker struct {
	dealer Dealer
	key    []byte
	max    int
	idle   time.Duration
	// throughput is the optional metering callback; see WithThroughput.
	throughput func(trackID string, bytes int64, spent time.Duration)
	// bank is the read-ahead budget in bytes; zero means the proxy streams strictly
	// on demand. See WithReadAhead.
	bank int64

	mu       sync.Mutex
	lnt      net.Listener
	srv      *http.Server
	sessions map[string]*session
	// held counts the plays that still own a track's sessions, by track. A held session is
	// never collected for idleness; see Hold.
	held    map[string]int
	base    string
	stopped bool
	// background/janitor record the goroutines Start spawned, so a second Start is a
	// no-op rather than a second accept loop on the same listener.
	background, janitor bool
	// stop ends the janitor; closed once by Shutdown.
	stop chan struct{}
	// now is swapped by tests to move a session's deadline without sleeping.
	now func() time.Time
}

// New builds a broker. Nothing is bound yet: a server that never plays a remote track
// should not hold a listening socket, so Start is lazy (and Open starts it).
func New(dealer Dealer, opts ...Option) (*Broker, error) {
	if dealer == nil {
		return nil, ErrNoDealer
	}
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("remotestream: read session key: %w", err)
	}
	b := &Broker{dealer: dealer, key: key, max: defaultMaxSessions, idle: defaultIdleTimeout,
		sessions: make(map[string]*session, 4), now: time.Now}
	for _, opt := range opts {
		opt(b)
	}
	return b, nil
}

// Start binds 127.0.0.1:0 and begins serving in the background. It is idempotent, so the
// library can call it on the first remote play without knowing whether anyone already did.
func (b *Broker) Start() error {
	b.mu.Lock()
	err := b.startLocked()
	spawn, sweep := b.lnt != nil && !b.background, !b.janitor
	b.background, b.janitor = b.lnt != nil, true
	b.mu.Unlock()
	if err != nil {
		return err
	}
	if spawn {
		go func() { _ = b.serveLoop() }()
	}
	// The janitor is what keeps an abandoned session from outliving its decoder forever.
	// Open also collects, but a server whose last remote track stopped playing would
	// otherwise hold every token it ever minted — and a token is an authorisation.
	if sweep {
		go b.collectLoop()
	}
	return nil
}

func (b *Broker) startLocked() error {
	if b.stopped {
		return ErrStopped
	}
	if b.lnt != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		// Loopback is not optional: a broker that cannot bind has no safe place to
		// serve, and falling back to an arbitrary interface would expose every mount.
		return fmt.Errorf("remotestream: bind loopback: %w", err)
	}
	b.lnt = ln
	b.base = "http://" + ln.Addr().String()
	b.stop = make(chan struct{})
	b.srv = &http.Server{
		Handler:           b,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Silence is deliberate. net/http's error log quotes the request target, and
		// the target is "/<token>/<trackID>" — the token IS the authorisation, so a
		// malformed request line must not print a live credential into the server log.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	return nil
}

// collectLoop drops idle sessions until Shutdown. One ticker per server, sleeping through
// the vast majority of its life: the table is a handful of entries at most.
func (b *Broker) collectLoop() {
	tick := time.NewTicker(gcEvery)
	defer tick.Stop()
	for {
		select {
		case <-b.stopCh():
			return
		case now := <-tick.C:
			b.mu.Lock()
			b.collectLocked(now)
			b.mu.Unlock()
		}
	}
}

func (b *Broker) stopCh() chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop == nil {
		// A closed channel returns immediately: a broker that never started has nothing
		// to sweep.
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return b.stop
}

// Serve accepts connections until Shutdown, blocking like http.Server.Serve. The library
// uses Start; this exists for a host that wants to own the goroutine, and for tests that
// want an accept failure surfaced rather than discarded.
func (b *Broker) Serve() error {
	b.mu.Lock()
	err := b.startLocked()
	b.mu.Unlock()
	if err != nil {
		return err
	}
	return b.serveLoop()
}

// serveLoop runs the accept loop on whatever is already bound. ln is nil once Shutdown
// ran, which is the other way this call ends.
func (b *Broker) serveLoop() error {
	b.mu.Lock()
	srv, ln := b.srv, b.lnt
	b.mu.Unlock()
	if srv == nil || ln == nil {
		return nil
	}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Addr reports the bound "127.0.0.1:port", or "" before Start.
func (b *Broker) Addr() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lnt == nil {
		return ""
	}
	return b.lnt.Addr().String()
}

// Open authorises one track and returns the URL to stream it from plus the release that
// revokes it. The release must run exactly once when the last decoder that uses the URL is
// gone; it is idempotent, so a caller may hand it to a deferred close and still call it.
func (b *Broker) Open(trackID string) (string, func(), error) {
	if trackID == "" || !safeSegment(trackID) {
		return "", nil, ErrBadTrackID
	}
	if err := b.Start(); err != nil {
		return "", nil, err
	}
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return "", nil, ErrStopped
	}
	now := b.now()
	b.collectLocked(now)
	// The cap counts live sessions, which is why collect runs first: an hour of paused
	// streams must not be able to lock the next play out.
	if len(b.sessions) >= b.max {
		b.mu.Unlock()
		return "", nil, fmt.Errorf("%w (limit %d)", ErrTooManySessions, b.max)
	}
	token, err := b.mintLocked(trackID, now)
	base := b.base
	b.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	u := base + "/" + token + "/" + url.PathEscape(trackID)
	var once sync.Once
	return u, func() { once.Do(func() { b.revoke(token) }) }, nil
}

// Sessions reports how many sessions are currently authorised. It is the number the cap
// enforces, and it is exported for a status page and for tests.
func (b *Broker) Sessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

// Hold keeps every session for one track alive past its idle deadline until the returned
// function runs.
//
// The deadline exists to collect a decoder that was killed without releasing, which is a
// leak; it does not describe a play that is merely paused. A paused terminal stops pulling
// ranges entirely — ffmpeg blocks on its own pipe and asks for nothing — so without a hold a
// five-minute pause turns the URL into a 404 and the user resumes into silence. Holding
// until the caller's release runs makes the session live exactly as long as the play that
// minted it, which is the promise the release already carries.
//
// Holds count per track, and the returned function is idempotent. A caller that never
// releases keeps one slot of the cap: that is the same leak a never-closed decoder is, and
// Shutdown collects both.
func (b *Broker) Hold(trackID string) func() {
	if trackID == "" {
		return func() {}
	}
	b.mu.Lock()
	if b.held == nil {
		b.held = make(map[string]int, 2)
	}
	b.held[trackID]++
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			// Shutdown nils the map; a release that arrives after the broker is gone has
			// nothing to undo, and writing to a nil map is a panic rather than a no-op.
			if b.held != nil {
				if b.held[trackID]--; b.held[trackID] <= 0 {
					delete(b.held, trackID)
				}
			}
			b.mu.Unlock()
		})
	}
}

// Shutdown stops accepting, drops every session and releases the listener. A decoder that
// is still streaming gets a closed connection, which is the honest answer: the server is
// going away, so its audio should stop rather than hang.
func (b *Broker) Shutdown() error {
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return nil
	}
	b.stopped = true
	srv, ln := b.srv, b.lnt
	b.sessions = nil
	b.held = nil
	b.mu.Unlock()
	var err error
	if srv != nil {
		// Close rather than a graceful Shutdown: waiting for an ffmpeg that is being
		// killed anyway would stall server exit for the whole idle timeout.
		err = srv.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	return err
}

func (b *Broker) baseURL() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.base
}

// mintLocked creates a session and returns its token. The id is random, so two plays of
// the same track get different tokens: a URL that leaks out of a log file authorises the
// one stream it came from, and dies with it.
func (b *Broker) mintLocked(trackID string, now time.Time) (string, error) {
	for attempt := 0; attempt < 4; attempt++ {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return "", fmt.Errorf("remotestream: read session id: %w", err)
		}
		token := b.tokenFor(trackID + "\x00" + hex.EncodeToString(id))
		if _, dup := b.sessions[token]; dup {
			continue
		}
		b.sessions[token] = &session{token: token, trackID: trackID, deadline: now.Add(b.idle)}
		return token, nil
	}
	return "", errors.New("remotestream: cannot allocate a session token")
}

// tokenFor is the HMAC that makes a token unforgeable. The key lives only in this process,
// so a token cannot be recomputed from a database dump or a captured URL.
func (b *Broker) tokenFor(id string) string {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte(id))
	return hex.EncodeToString(mac.Sum(nil)[:tokenBytes])
}

func (b *Broker) revoke(token string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, token)
}

// authorize resolves a token to its session and refreshes the idle deadline. A wrong
// token and an expired one are the same answer (not found) so the proxy cannot be used to
// probe which session ids once existed; a token that is valid for ANOTHER track is a
// distinct refusal, because that is someone rewriting a URL rather than guessing one.
func (b *Broker) authorize(token, trackID string) (sess *session, status int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped || b.sessions == nil {
		return nil, http.StatusNotFound
	}
	s, ok := b.sessions[token]
	if !ok {
		return nil, http.StatusNotFound
	}
	now := b.now()
	if !now.Before(s.deadline) && b.held[s.trackID] == 0 {
		delete(b.sessions, token)
		return nil, http.StatusNotFound
	}
	if s.trackID != trackID {
		return nil, http.StatusForbidden
	}
	s.deadline = now.Add(b.idle)
	return s, 0
}

// collectLocked drops sessions whose idle deadline passed. A session whose track is held is
// skipped: the play that holds it is still going, and its decoder simply has not asked for a
// byte in a while. Callers hold b.mu.
func (b *Broker) collectLocked(now time.Time) {
	for token, s := range b.sessions {
		if b.held[s.trackID] > 0 {
			continue
		}
		if !now.Before(s.deadline) {
			delete(b.sessions, token)
		}
	}
}

// safeSegment rejects anything that could not round-trip through one URL path segment.
// Compared with url.PathEscape's own set, this is deliberately stricter: the goal is that
// exactly one decoded segment survives, so no escaping trick can address another session.
func safeSegment(s string) bool {
	if len(s) > 200 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == '~':
		default:
			return false
		}
	}
	return !strings.HasPrefix(s, ".")
}
