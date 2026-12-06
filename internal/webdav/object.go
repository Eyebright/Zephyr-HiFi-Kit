package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// errObjectClosed stops reads after Close without pretending to be a protocol
// error: a use-after-close is a caller bug, and wrapping it in *Error would let a
// scan mistake it for a dead source.
var errObjectClosed = errors.New("webdav: object already closed")

// Object is an opened remote file. Size and ETag come from the HEAD that created
// it, so a later conditional download can detect a track the user re-ripped while
// we were scanning.
//
// Reads are bound to the context passed to Open: cancelling it aborts every
// in-flight request for this object. A decoder that must outlive the call that
// opened the file should pass a longer-lived context to Open.
type Object struct {
	c      *Client
	rel    string
	ctx    context.Context
	size   int64
	etag   string
	ranges bool

	mu       sync.Mutex
	closed   bool
	head     []byte
	headDone bool
	tail     []byte
	tailDone bool
	// sequential window state
	pos      int64
	win      []byte
	winStart int64
	stream   *body
}

// Size reports the advertised length in bytes.
func (o *Object) Size() int64 { return o.size }

// ETag reports the weak-prefix-stripped entity tag, empty when the server omits it.
func (o *Object) ETag() string { return o.etag }

// Path reports the mount-relative path this object was opened for.
func (o *Object) Path() string { return o.rel }

// Open describes a file with HEAD and returns something readable.
func (c *Client) Open(ctx context.Context, p string) (*Object, error) {
	want, ok := cleanRel(p)
	if !ok {
		return nil, newError(KindPathEscape, "open", p, "path escapes the mounted folder")
	}
	resp, err := c.send(ctx, request{op: "open", method: http.MethodHead, rel: want})
	if err != nil {
		return nil, err
	}
	drain(resp)
	// The header is read directly: for a HEAD response net/http may leave
	// ContentLength at -1 rather than -1-with-body semantics, and guessing here
	// would make every seek off the end of a track silently short.
	size, _ := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("Content-Length")), 10, 64)
	if size < 0 {
		size = 0
	}
	if size == 0 {
		// Some gateways omit Content-Length on HEAD; a one-byte range probe learns
		// the total from Content-Range instead of opening the whole file.
		if n, ok := c.probeSize(ctx, want); ok {
			size = n
		}
	}
	// Accept-Ranges is a claim, and an absent claim is not a refusal: several
	// WebDAV stacks support ranges and never say so. Only an explicit "none"
	// disables the attempt.
	ar := strings.ToLower(strings.TrimSpace(resp.Header.Get("Accept-Ranges")))
	return &Object{
		c:      c,
		rel:    want,
		ctx:    ctx,
		size:   size,
		etag:   normalizeETag(resp.Header.Get("ETag")),
		ranges: ar != "none",
	}, nil
}

// probeSize asks for one byte and reads the total out of Content-Range.
func (c *Client) probeSize(ctx context.Context, rel string) (int64, bool) {
	resp, err := c.send(ctx, request{
		op:     "open",
		method: http.MethodGet,
		rel:    rel,
		header: map[string]string{"Range": "bytes=0-0"},
		stream: true,
	})
	if err != nil {
		return 0, false
	}
	defer drain(resp)
	v := resp.Header.Get("Content-Range")
	i := strings.LastIndexByte(v, '/')
	if i < 0 || i == len(v)-1 {
		return 0, false
	}
	n, cerr := strconv.ParseInt(strings.TrimSpace(v[i+1:]), 10, 64)
	if cerr != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// SupportsRange reports whether the server really answers a Range request with a
// 206.
//
// The Accept-Ranges header alone is not enough: a proxy that strips Range returns
// 200 with the whole body, and a caller that trusted the header would then read a
// truncated file as if it were the track. The 1-byte probe costs one small request
// and settles it.
func (c *Client) SupportsRange(ctx context.Context, p string) (bool, error) {
	want, ok := cleanRel(p)
	if !ok {
		return false, newError(KindPathEscape, "range", p, "path escapes the mounted folder")
	}
	resp, err := c.send(ctx, request{op: "range", method: http.MethodHead, rel: want})
	if err != nil {
		return false, err
	}
	drain(resp)
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "none") {
		return false, nil
	}
	probe, err := c.send(ctx, request{
		op:     "range",
		method: http.MethodGet,
		rel:    want,
		header: map[string]string{"Range": "bytes=0-0"},
		stream: true,
	})
	if err != nil {
		var e *Error
		// 416 on an empty file still proves the server parsed the range.
		if errors.As(err, &e) && e.Status == http.StatusRequestedRangeNotSatisfiable {
			return true, nil
		}
		return false, err
	}
	defer drain(probe)
	switch probe.StatusCode {
	case http.StatusPartialContent:
		return true, nil
	case http.StatusOK:
		return false, nil
	default:
		return false, statusError("range", probe.StatusCode, probe.Header, want)
	}
}

// ReadAt reads len(b) bytes starting at off, with one Range GET per call unless a
// warm cache covers the request.
//
// The 64 KiB head cache exists because every audio format reads its header twice
// (ID3v2 then the frame stream, FLAC's STREAMINFO then the first frame) and a decoder
// that seeks back to 0 would otherwise re-fetch it over the LAN. The 128-byte tail
// cache exists because MP3 and AIFF keep their last frame and length tables at the
// end, and probing the tail happens on nearly every file.
func (o *Object) ReadAt(b []byte, off int64) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return 0, errObjectClosed
	}
	if off < 0 {
		return 0, fmt.Errorf("webdav: negative read offset %d", off)
	}
	if len(b) == 0 {
		return 0, nil
	}
	if off >= o.size {
		return 0, io.EOF
	}
	end := off + int64(len(b))
	short := end > o.size
	if short {
		end = o.size
	}

	if n := o.fromCaches(b, off, end); n == len(b) || (n > 0 && short) {
		return n, shortEOF(short, n, len(b))
	}
	// Warm the head cache when the read fits inside it, so the extra bytes cost
	// nothing on the next access instead of becoming a second request now.
	if off == 0 && !o.headDone && end <= headCacheSize {
		window := int64(headCacheSize)
		if window > o.size {
			window = o.size
		}
		data, err := o.load(0, window)
		if err != nil {
			return 0, err
		}
		o.head, o.headDone = data, true
		n := copy(b, o.head[off:end])
		return n, shortEOF(short, n, len(b))
	}
	if end == o.size && !o.tailDone && end-off <= tailCacheSize {
		start := o.size - int64(tailCacheSize)
		if start < 0 {
			start = 0
		}
		data, err := o.load(start, o.size)
		if err != nil {
			return 0, err
		}
		o.tail, o.tailDone = data, true
		n := copy(b, o.tail[off-start:])
		return n, shortEOF(short, n, len(b))
	}

	data, err := o.load(off, end)
	if err != nil {
		return 0, err
	}
	n := copy(b, data)
	o.remember(off, data)
	return n, shortEOF(short, n, len(b))
}

// fromCaches copies whatever the warm head/tail windows already hold, so a covered
// read issues zero requests.
func (o *Object) fromCaches(b []byte, off, end int64) int {
	if o.head != nil && off < int64(len(o.head)) && end <= int64(len(o.head)) {
		return copy(b, o.head[off:end])
	}
	if o.tail != nil {
		base := o.size - int64(len(o.tail))
		if off >= base && end <= o.size {
			return copy(b, o.tail[off-base:end-base])
		}
	}
	return 0
}

// remember opportunistically fills a cache window from a read that already crossed
// it, so a decoder that read 64 KiB from 0 does not need a second request later.
func (o *Object) remember(off int64, data []byte) {
	if off == 0 && !o.headDone && len(data) <= headCacheSize {
		o.head = append([]byte(nil), data...)
		o.headDone = len(data) >= headCacheSize || int64(len(data)) >= o.size
	}
}

func shortEOF(short bool, n, want int) error {
	if short && n < want {
		return io.EOF
	}
	return nil
}

// Read implements the sequential fast path with a 1 MiB window, so a whole-file
// copy costs one request per megabyte instead of one per read call. A short window
// at the end of the file is fine: the next call fetches the next window, and the
// final one reports io.EOF.
func (o *Object) Read(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return 0, errObjectClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	if !o.ranges {
		return o.readStream(b)
	}
	if o.pos >= o.size {
		return 0, io.EOF
	}
	if o.win != nil && o.pos < o.winStart+int64(len(o.win)) {
		n := copy(b, o.win[o.pos-o.winStart:])
		o.pos += int64(n)
		return n, nil
	}
	want := int64(readWindowSize)
	if o.size-o.pos < want {
		want = o.size - o.pos
	}
	// The window is fetched at its full size regardless of how small b is: a
	// caller copying the file with a 4 KiB buffer must not pay one request per
	// buffer fill.
	data, err := o.load(o.pos, o.pos+want)
	if err != nil {
		return 0, err
	}
	o.win, o.winStart = data, o.pos
	n := copy(b, o.win)
	o.pos += int64(n)
	return n, nil
}

// readStream serves a server that will not do ranges by streaming one plain GET.
// Seeking is impossible in that mode, which is why ReadAt refuses: a decoder that
// needs offsets must copy the file first, not read a wrong window.
func (o *Object) readStream(b []byte) (int, error) {
	if o.stream == nil {
		body, err := o.start(0, o.size, false)
		if err != nil {
			return 0, err
		}
		o.stream = body
	}
	n, err := o.stream.Read(b)
	o.pos += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, o.classifyReadError(err)
	}
	if errors.Is(err, io.EOF) {
		o.pos = o.size
	}
	return n, err
}

// Close releases the streaming body if one is open. It is safe to call twice.
func (o *Object) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	o.closed = true
	if o.stream != nil {
		err := o.stream.Close()
		o.stream = nil
		return err
	}
	return nil
}

// load fetches exactly [off, end) in a single range request.
func (o *Object) load(off, end int64) ([]byte, error) {
	if !o.ranges && !(off == 0 && end >= o.size) {
		return nil, newError(KindRangeUnsupported, "read", o.rel, "server does not support byte ranges")
	}
	body, err := o.start(off, end, off != 0 || end < o.size)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	buf := make([]byte, end-off)
	if _, err := io.ReadFull(body, buf); err != nil {
		if body.stalled.Load() {
			return nil, newError(KindUnreachable, "read", o.rel, "transfer stalled: no bytes for 30s")
		}
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			return nil, newError(KindMalformed, "read", o.rel, "server sent fewer bytes than the range promised")
		}
		return nil, o.classifyReadError(err)
	}
	return buf, nil
}

func (o *Object) classifyReadError(err error) error {
	if o.ctx.Err() != nil {
		return wrapError(KindUnreachable, "read", o.rel, "read cancelled", o.ctx.Err())
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return newError(KindMalformed, "read", o.rel, "transfer ended early")
	}
	return wrapError(KindUnreachable, "read", o.rel, "read failed", err)
}

// start sends the GET and hands back an idle-guarded body.
func (o *Object) start(off, end int64, useRange bool) (*body, error) {
	ctx, cancel := context.WithCancel(o.ctx)
	r := request{op: "read", method: http.MethodGet, rel: o.rel, stream: true}
	if useRange {
		r.header = map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", off, end-1)}
	}
	resp, err := o.c.send(ctx, r)
	if err != nil {
		cancel()
		return nil, err
	}
	if useRange {
		if err := o.checkRangeResponse(resp, off, end-1); err != nil {
			drain(resp)
			cancel()
			return nil, err
		}
	}
	b := &body{rc: resp.Body, cancel: cancel}
	// The idle guard is a timer, not a goroutine: SetReadDeadline is not reachable
	// through net/http, but cancelling the request context from a timer does
	// interrupt a blocked body read, and resetting it per chunk keeps the cost at
	// one timer per in-flight request.
	b.timer = time.AfterFunc(idleReadTimeout, func() {
		b.stalled.Store(true)
		cancel()
	})
	return b, nil
}

// checkRangeResponse is the anti-corruption gate: a 200 in answer to a Range header
// means the body is the whole file, and treating the first len(b) bytes of it as an
// arbitrary window would hand a decoder a valid-looking, wrong stream.
//
// It writes o.ranges without taking o.mu: it only runs from start(), which is
// reached through ReadAt/Read, and those already hold the lock.
func (o *Object) checkRangeResponse(resp *http.Response, from, to int64) error {
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		// Remember the refusal so the rest of this object's reads stop asking, and
		// so a sequential reader falls back to streaming.
		o.ranges = false
		return newError(KindRangeUnsupported, "read", o.rel, "server ignored the Range header and returned the whole file")
	default:
		return statusError("read", resp.StatusCode, resp.Header, o.rel)
	}
	if ce := strings.TrimSpace(resp.Header.Get("Content-Encoding")); ce != "" && !strings.EqualFold(ce, "identity") {
		return newError(KindMalformed, "read", o.rel, "server transformed the response body (Content-Encoding "+ce+")")
	}
	if v := resp.Header.Get("Content-Range"); v != "" && !rangeMatches(v, from, to, o.size) {
		return newError(KindMalformed, "read", o.rel, "Content-Range disagrees with the requested range")
	}
	return nil
}

// rangeMatches validates "bytes 12-34/5678". A missing or unparsable value is
// accepted: the byte count read from the body is the stronger check, and refusing
// every server that formats this header oddly would break more sources than it
// saves.
func rangeMatches(v string, from, to, size int64) bool {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(strings.ToLower(v), "bytes ") {
		return false
	}
	spec := strings.TrimSpace(v[len("bytes "):])
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return false
	}
	gotFrom, err1 := strconv.ParseInt(strings.TrimSpace(spec[:dash]), 10, 64)
	rest := strings.TrimSpace(spec[dash+1:])
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return false
	}
	gotTo, err2 := strconv.ParseInt(strings.TrimSpace(rest[:slash]), 10, 64)
	total := strings.TrimSpace(rest[slash+1:])
	if err1 != nil || err2 != nil {
		return false
	}
	if total != "*" && size > 0 {
		if n, err := strconv.ParseInt(total, 10, 64); err == nil && n != size {
			return false
		}
	}
	return gotFrom == from && gotTo == to
}

// body couples a response body to the per-request context so Close releases the
// connection and the idle timer stops counting.
type body struct {
	rc      io.ReadCloser
	cancel  context.CancelFunc
	timer   *time.Timer
	stalled atomic.Bool
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.timer.Reset(idleReadTimeout)
	}
	if err != nil {
		b.timer.Stop()
	}
	return n, err
}

func (b *body) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel()
	return err
}
