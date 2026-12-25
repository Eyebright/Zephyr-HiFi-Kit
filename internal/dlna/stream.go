package dlna

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A renderer is pulled at, not pushed at: the server names a URL, presses play, and the
// device fetches the bytes at its own rate. That needs an HTTP listener the device can
// reach, which is the one inbound-audio surface this product has ever had to build.
//
// It is a separate listener rather than a route on the management API. A renderer presents
// no session cookie and no node secret, so the request would have to be exempted from the
// authentication every other endpoint requires — and an exemption on the port that serves
// settings, mounts and audit logs is a hole in something that is not audio. On its own port
// the only thing that exists is a token this process handed out, and a wrong token has
// nowhere to go.

// maxPullSessions bounds simultaneous streams. A renderer pulls one track at a time, so the
// cap only ever trips when a release path is broken and old sessions pile up; refusing the
// next play is honest, queueing an unbounded number of open files is not.
const maxPullSessions = 8

// pullTTL is how long a minted URL stays fetchable without being released. A play always
// releases its own session, this is the backstop for a stream whose owner died — and it has
// to clear the longest track an album can contain, or a slow pull fails mid-side.
const pullTTL = 3 * time.Hour

// tokenBytes is the entropy in one pull URL. Sixteen bytes is what crypto/rand gives
// comfortably and enough that a LAN neighbour cannot guess a live session.
const tokenBytes = 16

// pullCopyWindow is how much of a stream one write to a renderer carries. A device prefetches
// ahead of the clock, so the serving side has to be limited by the decoder and not by how often
// it is asked for bytes.
const pullCopyWindow = 256 * 1024

// ErrPullUnsupported says this build has no pull listener, so a renderer cannot be played.
var ErrPullUnsupported = errors.New("dlna: no audio pull endpoint is configured")

// Stream is one audio object a renderer may fetch by byte range.
type Stream struct {
	// ContentType names the bytes. LPCM needs the rate and channel count inside the
	// header itself — unlike WAV it has no container to state them — so this string is
	// part of the contract with the decoder, not a cosmetic label.
	ContentType string
	// Length is the exact byte count. A renderer derives the timeline and its seek
	// bounds from it, so an unknown length is not servable: a chunked body plays until
	// the socket closes with no duration, and the device cannot seek at all.
	Length int64
	// Open returns a reader positioned at byte offset. A device that seeks reopens the
	// URL with a Range rather than telling the server where it went, so this is the only
	// seek notification available.
	Open func(offset int64) (io.ReadCloser, error)
}

// pullSession is one live stream plus the bookkeeping that bounds its lifetime.
type pullSession struct {
	stream   Stream
	expires  int64
	id       string
	inflight int
	// inflightSince marks the moment a connection became active again after the
	// listener was idle, so a fetch that has been streaming for a while can be
	// told apart from the burst of short probe opens a demuxer makes before it
	// either commits to playback or abandons the URI (measured on the DMP-A6:
	// probes finish inside ~0.6 s with 0.5–3 MB; real pulls run for minutes).
	inflightSince time.Time
	// longPull records that this session has streamed at least pullLongBytes
	// in total or held one connection for pullLongFor, i.e. the device really
	// started playing. The byte witness is CUMULATIVE across connections: an
	// FFmpeg-class renderer prefetches in many short ranged windows (0.5–3 MB
	// each, sub-second), none long enough alone to tell from a probe, but their
	// sum is unmistakable — and re-pushing over that healthy playback restarts
	// the track the listener is hearing.
	longPull bool
	served   int64
}

// pullLongBytes / pullLongFor are the two independent witnesses that a fetch is
// playback rather than a probe: volume carried or time connected.
const (
	pullLongBytes = 4 << 20
	pullLongFor   = 2 * time.Second
)

// Pulled reports whether the renderer behind url has actually started fetching
// this stream for playback, not merely probed it. The silent-start re-push uses
// it so a device that probed and abandoned still gets a second URI, while a
// device already streaming never has its playback interrupted.
func (b *Broker) Pulled(url string) bool {
	token := pullToken(url)
	b.mu.Lock()
	defer b.mu.Unlock()
	sess := b.sessions[token]
	if sess == nil {
		return false
	}
	if sess.longPull {
		return true
	}
	return sess.inflight > 0 && b.now().Sub(sess.inflightSince) >= pullLongFor
}

// pullToken extracts the session token from a minted pull URL (or a bare path).
func pullToken(url string) string {
	token := url
	if i := strings.Index(token, "://"); i >= 0 {
		rest := token[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			token = rest[j+1:]
		}
	}
	return strings.Trim(strings.SplitN(token, "?", 2)[0], "/")
}

// Broker owns the pull listener and the sessions minted onto it.
type Broker struct {
	ln  net.Listener
	srv *http.Server
	now func() time.Time

	mu       sync.Mutex
	sessions map[string]*pullSession
	// owner remembers which play minted a session so a new track on the same output
	// retires the previous stream instead of leaving it fetchable.
	owner map[string]string

	closeOnce sync.Once
}

// NewPullBroker listens on addr. A port of 0 takes whatever the host offers, which is what
// the tests use and harmless in production because the URL is built from the bound address.
func NewPullBroker(addr string) (*Broker, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	b := &Broker{
		ln:       ln,
		now:      time.Now,
		sessions: map[string]*pullSession{},
		owner:    map[string]string{},
	}
	b.srv = &http.Server{Handler: b, ReadHeaderTimeout: defaultTimeout}
	go func() {
		if err := b.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Debug("dlna pull listener", "err", err)
		}
	}()
	return b, nil
}

// Close stops the listener. Sessions need no cleanup: after this nothing can be fetched,
// and the deferred release of each play drops the file handles.
func (b *Broker) Close() error {
	if b == nil {
		return nil
	}
	var err error
	b.closeOnce.Do(func() { err = b.srv.Close() })
	return err
}

// Addr is the bound listen address. A wildcard bind is reported as-is: the host part is not
// something a renderer can dial, so a play composes its URL from Port and the address this
// host reaches the device from.
func (b *Broker) Addr() string { return b.ln.Addr().String() }

// Port is the bound TCP port, which a play needs because the listener may have been asked for
// port 0 and taken whatever the host offered.
func (b *Broker) Port() int { return b.addrPort() }

func (b *Broker) addrPort() int {
	if tcp, ok := b.ln.Addr().(*net.TCPAddr); ok {
		return tcp.Port
	}
	return 0
}

// Mint publishes one stream for one output and returns its absolute URL plus the release.
//
// host is the address the device will dial, port included. The same stream is never handed
// out twice for one owner key: minting replaces it, because a renderer that moved on to the
// next track has no reason to keep the previous file open on a dying session.
func (b *Broker) Mint(host, ownerKey string, s Stream) (string, func(), error) {
	if s.Open == nil || s.Length <= 0 {
		return "", nil, errors.New("dlna: stream needs an opener and an exact length")
	}
	sum := make([]byte, tokenBytes)
	if _, err := rand.Read(sum); err != nil {
		return "", nil, err
	}
	token := hex.EncodeToString(sum)
	b.mu.Lock()
	b.pruneLocked()
	if prev := b.owner[ownerKey]; prev != "" {
		delete(b.owner, ownerKey)
		if sess := b.sessions[prev]; sess != nil {
			// Leave the row while a request is still reading through it; the handler
			// drops it when that read finishes. Marking it expired is what stops a
			// second connection from starting on a superseded track.
			sess.expires = 0
			if sess.inflight == 0 {
				delete(b.sessions, prev)
			}
		}
	}
	if len(b.sessions) >= maxPullSessions {
		b.mu.Unlock()
		return "", nil, errors.New("dlna: too many concurrent audio streams")
	}
	b.sessions[token] = &pullSession{
		stream:  s,
		expires: b.now().Add(pullTTL).Unix(),
		id:      ownerKey,
	}
	b.owner[ownerKey] = token
	b.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			b.mu.Lock()
			if sess := b.sessions[token]; sess != nil {
				sess.expires = 0
				if sess.inflight == 0 {
					delete(b.sessions, token)
				}
			}
			if b.owner[ownerKey] == token {
				delete(b.owner, ownerKey)
			}
			b.mu.Unlock()
		})
	}
	return pullURL(host, token), release, nil
}

// Rehost republishes a live session under a new host and returns its URL.
//
// A renderer that changed address mid-play keeps its token: the bytes it may already be
// fetching have not changed, only the place it dials. Minting again would hand out a second
// session for one track and revoke the one the device is reading.
func (b *Broker) Rehost(ownerKey, host string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	token := b.owner[ownerKey]
	sess := b.sessions[token]
	if sess == nil || sess.expires <= b.now().Unix() {
		return "", false
	}
	return pullURL(host, token), true
}

func pullURL(host, token string) string { return "http://" + host + "/" + token }

// ServeHTTP answers one pull request: HEAD or GET, whole or byte-ranged, and nothing else.
//
// The exact-length rule is what makes this safe to expose at all. A session is authorised by
// its token alone, so the response is limited to bytes this process already decided a
// specific device should have, addressed by a path that names no file.
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		rejectPull(w, http.StatusMethodNotAllowed)
		return
	}
	token := strings.TrimPrefix(r.URL.Path, "/")
	b.mu.Lock()
	sess := b.sessions[token]
	if sess != nil {
		if sess.expires <= b.now().Unix() && sess.inflight == 0 {
			delete(b.sessions, token)
			if b.owner[sess.id] == token {
				delete(b.owner, sess.id)
			}
			sess = nil
		} else {
			if sess.inflight == 0 {
				sess.inflightSince = b.now()
			}
			sess.inflight++
		}
	}
	b.mu.Unlock()
	if sess == nil {
		rejectPull(w, http.StatusNotFound)
		return
	}
	defer func() {
		b.mu.Lock()
		sess.inflight--
		drop := sess.inflight <= 0 && sess.expires <= b.now().Unix()
		if drop {
			delete(b.sessions, token)
			if b.owner[sess.id] == token {
				delete(b.owner, sess.id)
			}
		}
		b.mu.Unlock()
	}()

	w.Header().Set("Content-Type", sess.stream.ContentType)
	w.Header().Set("Accept-Ranges", "bytes")
	size := sess.stream.Length
	start, end, ranged := parseRange(r.Header.Get("Range"), size)
	// One audit line per pull request: renderer stop cases are decided by what
	// the device asked for and how the previous answer ended (full, partial,
	// aborted mid-copy), and nothing else on the LAN sees this exchange.
	asked := time.Now()
	short := token
	if len(short) > 8 {
		short = short[:8]
	}
	slog.Info("dlna pull request", "token", short, "method", r.Method,
		"range", r.Header.Get("Range"), "start", start, "end", end, "size", size,
		"ua", r.UserAgent(), "remote", r.RemoteAddr)
	if ranged && start >= size {
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		rejectPull(w, http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if !ranged {
		start, end = 0, size-1
	}
	body, err := sess.stream.Open(start)
	if err != nil {
		// Nothing has gone out yet, so a failure is still a status code rather than a
		// truncated body that plays as corrupt audio.
		slog.Debug("dlna pull open", "err", err)
		rejectPull(w, http.StatusNotFound)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	if ranged {
		w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	if r.Method == http.MethodHead {
		return
	}
	// The window is copied, not the stream: a body longer than Content-Length makes
	// net/http abort after the promised prefix, and a renderer reads that as a damaged
	// track. Copying fewer bytes than promised is the same lie in the other direction, so
	// a short read aborts the connection instead.
	//
	// The buffer is large rather than io.Copy's 32 KiB because a renderer empties its own
	// buffer faster than real time at the start of a track: a decoder that returns one block
	// per read has to be gathered into whole writes, or the device's pull outruns this side and
	// it recovers by stalling the timeline.
	copyStart := time.Now()
	written, err := io.CopyBuffer(w, io.LimitReader(body, end-start+1), make([]byte, pullCopyWindow))
	// Cumulative fetch witness, independent of how any one connection ended:
	// prefetching renderers close sockets themselves, and an error on a
	// multi-megabyte transfer is proof of playing, not a reason to re-push.
	b.mu.Lock()
	sess.served += written
	if sess.served >= pullLongBytes || time.Since(copyStart) >= pullLongFor {
		sess.longPull = true
	}
	b.mu.Unlock()
	if err != nil {
		slog.Info("dlna pull aborted", "token", short, "bytes", written, "want", end-start+1,
			"err", err, "ms", time.Since(asked).Milliseconds())
		return
	}
	if written != end-start+1 {
		panic(http.ErrAbortHandler)
	}
	slog.Info("dlna pull served", "token", short, "bytes", written, "ms", time.Since(asked).Milliseconds())
}

// parseRange resolves the three shapes a renderer actually sends. Anything else — a
// multi-range request, a bad number — means "serve the whole object", which is the RFC's
// sanctioned fallback and never a body that disagrees with its header.
func parseRange(v string, size int64) (start, end int64, ranged bool) {
	v = strings.TrimSpace(v)
	if v == "" || size <= 0 || !strings.HasPrefix(strings.ToLower(v), "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(v[len("bytes="):])
	if spec == "" || strings.ContainsRune(spec, ',') {
		return 0, 0, false
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, false
	}
	first, last := spec[:dash], spec[dash+1:]
	if first == "" {
		if last == "" {
			return 0, 0, false
		}
		n, err := strconv.ParseInt(last, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false
		}
		if n > size {
			n = size
		}
		return size - n, size - 1, true
	}
	start, err := strconv.ParseInt(first, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if start >= size {
		return start, 0, true
	}
	end = size - 1
	if last != "" {
		end, err = strconv.ParseInt(last, 10, 64)
		if err != nil || end < start {
			return 0, 0, false
		}
		if end >= size {
			end = size - 1
		}
	}
	return start, end, true
}

func (b *Broker) pruneLocked() {
	now := b.now().Unix()
	for token, sess := range b.sessions {
		if sess.expires <= now && sess.inflight == 0 {
			delete(b.sessions, token)
			if b.owner[sess.id] == token {
				delete(b.owner, sess.id)
			}
		}
	}
}

func rejectPull(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, http.StatusText(status))
}

// LocalAddressFor reports which of this host's addresses a device at targetIP is reachable
// through, which is the only address worth putting in a pull URL: a URL naming 127.0.0.1 or
// the address of a different interface plays as silence.
//
// It is a connected UDP socket read, not an interface scan. Routing decides the answer, so a
// multi-homed box or a VLAN gets the source address the kernel would actually use, and no
// packets leave the host — connecting a UDP socket only programs the route.
func LocalAddressFor(targetIP string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(targetIP))
	if ip == nil {
		return "", errors.New("dlna: renderer address has no host part")
	}
	conn, err := net.Dial("udp", net.JoinHostPort(ip.String(), "9"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	tcp, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || tcp.IP == nil {
		return "", errors.New("dlna: cannot determine the local address for the renderer")
	}
	return tcp.IP.String(), nil
}
