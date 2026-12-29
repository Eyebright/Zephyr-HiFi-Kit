package remotestream

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ServeHTTP answers one request for one session.
//
// The shape is deliberately that of a plain file server, because that is what ffmpeg
// expects to be talking to: 206 with Content-Range for a range, 200 with Content-Length
// for a whole object, Accept-Ranges always, and a status instead of a body when the
// upstream cannot answer. Two properties matter more than anything else here.
//
// First, a range request never quietly becomes a shorter body. If the upstream ignores
// Range, or dies part way, the response must fail — a 206 whose payload is really the
// first 200 KiB of the whole file plays as corrupt audio, and nothing downstream can tell.
// Second, the response must not carry a credential: the request that arrives here has no
// authorisation of its own (the token is the path), and the upstream request is built by
// the dealer, so no header is ever copied outward.
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		b.reject(w, http.StatusMethodNotAllowed)
		return
	}
	token, trackID, ok := splitTarget(r.URL.Path)
	if !ok {
		// Same answer as an unknown token: a probe must not learn which paths exist.
		b.reject(w, http.StatusNotFound)
		return
	}
	sess, status := b.authorize(token, trackID)
	if sess == nil {
		b.reject(w, status)
		return
	}
	// One object per request, on the client's own context: an ffmpeg that is killed
	// mid-track cancels the upstream WebDAV read instead of streaming a dead player's
	// album into a socket nobody is draining.
	obj, size, contentType, err := b.dealer.OpenRemote(r.Context(), trackID)
	if err != nil {
		b.upstreamError(w, err)
		return
	}
	// Meter the upstream reads for the host's link-speed estimate: one wrapper, one report
	// per request, only for reads big enough that the duration means something — a 4-byte
	// footer read is noise. The deferred Close runs first (LIFO) so a read-ahead bank has
	// joined its workers before the upstream is released; the counters it reports are pure
	// fields and stay readable after the close.
	if b.throughput != nil {
		metered := &meteredObject{ReaderAtCloser: obj}
		obj = metered
		defer func() {
			if metered.bytes >= readChunk/4 && metered.spent > 0 {
				b.throughput(trackID, metered.bytes, metered.spent)
			}
		}()
	}
	// The read-ahead bank sits above the meter, so cached hits never fake throughput and
	// every upstream byte — the decoder's or a worker's — lands in the estimate.
	if bank := b.bank; bank > 0 && size > 0 {
		if rd := newAhead(obj, size, bank); rd != nil {
			obj = rd
		}
	}
	defer obj.Close()
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	// The claim costs nothing and is what makes a decoder bother sending a Range when it
	// reopens after a seek. A mount that cannot honour it is refused before its session
	// is ever handed out, so this is never a promise the proxy will break.
	w.Header().Set("Accept-Ranges", "bytes")

	buf := make([]byte, readChunk)
	if size <= 0 {
		// Upstream gave no length: stream until EOF with no Content-Length, so a decoder
		// can read the track but cannot pretend it seeked. Refusing to guess a length is
		// the whole point — a wrong Content-Length truncates or invents audio.
		b.serveUnknown(w, r, obj, buf)
		return
	}
	start, end, ranged := b.selectRange(r.Header.Get("Range"), size)
	if ranged && start >= size {
		// 416 is the only correct answer to a window past the end, and it must name the
		// real total or the decoder cannot recover its position.
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		b.reject(w, http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if !ranged {
		start, end = 0, size-1
	}
	// Prime the first read BEFORE the status line goes out. This is what turns "the
	// upstream is gone" or "the upstream ignored my Range" into an HTTP failure: once a
	// 206 header is on the wire the only signal left is a broken connection.
	//
	// The read is clamped to the promised window, not to the buffer: an object that ends
	// inside this chunk returns every remaining byte, and writing more than Content-Length
	// makes net/http abort the response after the promised prefix — the decoder then reads
	// a truncated body, which is the exact corruption this package exists to prevent.
	want := end - start + 1
	if want > int64(len(buf)) {
		want = int64(len(buf))
	}
	head, err := obj.ReadAt(buf[:want], start)
	if err != nil && !errors.Is(err, io.EOF) {
		b.upstreamError(w, err)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	if ranged {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	if r.Method == http.MethodHead {
		return
	}
	written := int64(0)
	if head > 0 {
		n, werr := w.Write(buf[:head])
		if werr != nil {
			return
		}
		written = int64(n)
	}
	b.copyWindow(w, obj, start+written, end, buf)
}

// meteredObject accumulates the bytes and wall time a single request spends inside the
// upstream ReadAt. One object is opened per request and served from one goroutine, so the
// counters need no lock.
type meteredObject struct {
	ReaderAtCloser
	bytes int64
	spent time.Duration
}

func (m *meteredObject) ReadAt(p []byte, off int64) (int, error) {
	start := time.Now()
	n, err := m.ReaderAtCloser.ReadAt(p, off)
	m.spent += time.Since(start)
	m.bytes += int64(n)
	return n, err
}

// serveUnknown streams an object whose length upstream would not state, until EOF. The
// response is chunked: net/http does that for us the moment no Content-Length is set, and
// a short body is then an honest end of stream rather than a broken promise.
func (b *Broker) serveUnknown(w http.ResponseWriter, r *http.Request, obj ReaderAtCloser, buf []byte) {
	head, err := obj.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		b.upstreamError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	pos := int64(0)
	if head > 0 {
		if _, werr := w.Write(buf[:head]); werr != nil {
			return
		}
		pos = int64(head)
	}
	for {
		n, err := obj.ReadAt(buf, pos)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			pos += int64(n)
		}
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil || n == 0 {
			panic(http.ErrAbortHandler)
		}
	}
}

// copyWindow streams [from, end] after the primed head was written.
func (b *Broker) copyWindow(w http.ResponseWriter, obj ReaderAtCloser, from, end int64, buf []byte) {
	for pos := from; pos <= end; {
		want := int64(len(buf))
		if end-pos+1 < want {
			want = end - pos + 1
		}
		n, err := obj.ReadAt(buf[:want], pos)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // the player is gone; the deferred Close releases upstream
			}
			pos += int64(n)
		}
		if errors.Is(err, io.EOF) {
			return
		}
		// Headers are already out, so no status code is possible. Aborting the handler
		// closes the connection without completing the promised length: the decoder sees a
		// failed read, which is the truth, rather than a clean end of track. A zero-byte
		// read with no error would otherwise spin here forever.
		if err != nil || n == 0 {
			panic(http.ErrAbortHandler)
		}
	}
}

// selectRange resolves a Range header against the object size. ranged=false means "serve
// the whole object", which is the RFC's sanctioned fallback for a header this server will
// not honour — and, unlike a truncated 206, never a lie about what the body contains.
//
// net/http parses ranges for its own ServeContent but exports nothing, and the shapes a
// decoder actually sends are few: "start-end", "start-", "-suffix". Anything else —
// a multi-range request (which would need a multipart body no audio demuxer reads), a
// non-numeric bound, an inverted window — is answered with the whole object rather than
// guessed at. A start past the end stays ranged so the caller can answer 416, which is the
// only way a seeking decoder learns the real length.
func (b *Broker) selectRange(v string, size int64) (start, end int64, ranged bool) {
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

// splitTarget takes "/<token>/<trackID>" apart. The path arrives already unescaped, so a
// token built with an encoded separator cannot reach a session it was not minted for; both
// halves must be single, well-formed segments.
func splitTarget(p string) (token, trackID string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if len(parts[0]) != tokenBytes*2 || !isHex(parts[0]) {
		return "", "", false
	}
	if !safeSegment(parts[1]) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

// upstreamError maps a dealer failure onto a status. Nothing from err is written to the
// response or to a log: the text can name a host or a path the operator typed, and an HTTP
// body here is reachable by anything on this machine that can open a socket.
func (b *Broker) upstreamError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoRange):
		// Its own status because a decoder must not retry this into exhaustion: 501 says
		// "this will never work", 502 says "ask again".
		b.reject(w, http.StatusNotImplemented)
	case errors.Is(err, ErrNotFound):
		b.reject(w, http.StatusNotFound)
	default:
		b.reject(w, http.StatusBadGateway)
	}
}

// reject writes a status with a body short enough that no detail can leak into it.
func (b *Broker) reject(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(http.StatusText(status)))
}
