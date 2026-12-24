package web

// Gzip compresses text responses for clients that announce gzip support.
// The console ships megabytes of JSON on some routes and megabytes of plain
// JavaScript/CSS on every cold load, and the LAN link the product runs on
// still benefits: the CPU cost of best-speed deflate is trivial next to the
// time the browser spends parsing the payload.
//
// Rules, in order of importance:
//   - Range reads (media covers), live streams (SSE), already-encoded bodies
//     and /dl/ artifacts pass through untouched: compressing a stream would
//     buffer it, and double-compressing an artifact would only burn CPU.
//   - The decision waits for the handler's own Content-Type when it has one;
//     otherwise the first bytes are sniffed, so http.ServeContent keeps
//     working exactly as before.
//   - A compressed response drops Content-Length (the gzip size differs) and
//     every response carries Vary: Accept-Encoding, so shared caches keyed by
//     URL alone never hand a gzipped body to a plain client.

import (
	"compress/gzip"
	"net/http"
	"strings"
	"sync"
)

// sniffLen is what http.DetectContentType itself looks at.
const sniffLen = 512

var gzipPool = sync.Pool{New: func() any {
	// BestSpeed keeps a large JSON write at deflate level 1: far smaller than
	// the raw payload, far cheaper than level 6.
	g, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed)
	return g
}}

type gzipWriter struct {
	rw        http.ResponseWriter
	req       *http.Request
	header    http.Header
	buf       []byte // buffered first chunk until the decision is made
	gz        *gzip.Writer
	state     int // 0 undecided, 1 plain, 2 gzip
	wroteHead bool
}

const (
	gzUndecided = 0
	gzPlain     = 1
	gzEncoded   = 2
)

func (g *gzipWriter) Header() http.Header { return g.header }

func (g *gzipWriter) WriteHeader(code int) {
	if g.wroteHead {
		return
	}
	if g.state == gzUndecided {
		g.decide(code, nil)
	}
	g.wroteHead = true
	if g.state == gzEncoded {
		// Content-Encoding must go on before the status line is written.
		g.startWriter()
		g.rw.Header().Set("Content-Encoding", "gzip")
		g.rw.Header().Del("Content-Length")
	}
	g.rw.WriteHeader(code)
}

// decide picks the passthrough or the compressor. body may be empty (header
// driven decision) or the first buffered bytes for content sniffing.
func (g *gzipWriter) decide(code int, body []byte) {
	h := g.rw.Header()
	ctype := h.Get("Content-Type")
	switch {
	case code != http.StatusOK && code != http.StatusNonAuthoritativeInfo:
		g.state = gzPlain
	case g.req.Header.Get("Range") != "":
		g.state = gzPlain
	case !strings.Contains(strings.ToLower(g.req.Header.Get("Accept-Encoding")), "gzip"):
		g.state = gzPlain
	case h.Get("Content-Encoding") != "":
		g.state = gzPlain
	case strings.HasPrefix(g.req.URL.Path, "/dl/"):
		// Agent artifacts are already bz2/zip containers.
		g.state = gzPlain
	case strings.Contains(strings.ToLower(ctype), "text/event-stream"):
		// Server-sent streams must flush byte-for-byte, never through deflate.
		g.state = gzPlain
	}
	if g.state == gzPlain {
		return
	}
	// Compressible types: text of any flavour plus the JSON APIs. Everything
	// binary (covers, icons, audio) stays raw. An unset type is sniffed from
	// the first bytes, matching what ServeContent would report.
	probe := ctype
	if probe == "" && len(body) > 0 {
		probe = http.DetectContentType(body)
	}
	if probe == "" {
		g.state = gzPlain // zero-length body: nothing to gain
		return
	}
	base := strings.ToLower(strings.TrimSpace(strings.Split(probe, ";")[0]))
	if strings.HasPrefix(base, "text/") || strings.HasSuffix(base, "+json") ||
		strings.HasSuffix(base, "/json") || base == "application/javascript" ||
		base == "application/x-javascript" || base == "application/xml" {
		g.state = gzEncoded
	} else {
		g.state = gzPlain
	}
}

func (g *gzipWriter) Write(p []byte) (int, error) {
	if !g.wroteHead && len(g.buf)+len(p) < sniffLen && len(g.buf) < sniffLen {
		// Defer the header until enough bytes exist to sniff or the handler
		// flushes/finishes.
		g.buf = append(g.buf, p...)
		return len(p), nil
	}
	if !g.wroteHead {
		g.decide(http.StatusOK, append(g.buf, p...))
		g.WriteHeader(http.StatusOK)
	}
	if g.state == gzEncoded {
		if len(g.buf) > 0 {
			if _, err := g.gz.Write(g.buf); err != nil {
				return 0, err
			}
			g.buf = g.buf[:0]
		}
		n, err := g.gz.Write(p)
		return n, err
	}
	if len(g.buf) > 0 {
		if _, err := g.rw.Write(g.buf); err != nil {
			return 0, err
		}
		g.buf = g.buf[:0]
	}
	return g.rw.Write(p)
}

func (g *gzipWriter) Flush() {
	if !g.wroteHead {
		// A handler that flushes before the header wants a live stream: never
		// buffer or recompress mid-stream, and only gzip the well-known text
		// APIs that set their Content-Type up front.
		if ct := g.rw.Header().Get("Content-Type"); ct == "" {
			g.state = gzPlain
		}
		g.WriteHeader(http.StatusOK)
	}
	if len(g.buf) > 0 {
		if g.state == gzEncoded {
			_, _ = g.gz.Write(g.buf)
		} else {
			_, _ = g.rw.Write(g.buf)
		}
		g.buf = g.buf[:0]
	}
	if g.state == gzEncoded {
		_ = g.gz.Flush()
		return
	}
	if f, ok := g.rw.(http.Flusher); ok {
		f.Flush()
	}
}

func Gzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Vary on every response, plain or compressed: caches in front of the
		// server (the SW, proxies) must key entries by encoding.
		if !strings.Contains(w.Header().Get("Vary"), "Accept-Encoding") {
			if v := w.Header().Get("Vary"); v != "" {
				w.Header().Add("Vary", "Accept-Encoding")
			} else {
				w.Header().Set("Vary", "Accept-Encoding")
			}
		}
		g := &gzipWriter{rw: w, req: r, header: w.Header()}
		next.ServeHTTP(g, r)
		// Handlers that never flushed a small body end here: decide from the
		// buffered bytes (or their Content-Type), then route the tail through
		// the same state machine Write uses, so a gzip-marked response is
		// always actually gz-encoded.
		if !g.wroteHead {
			g.decide(http.StatusOK, g.buf)
			g.WriteHeader(http.StatusOK)
		}
		if g.state == gzEncoded {
			if len(g.buf) > 0 {
				_, _ = g.gz.Write(g.buf)
				g.buf = g.buf[:0]
			}
			_ = g.gz.Close()
			gzipPool.Put(g.gz)
			return
		}
		if len(g.buf) > 0 {
			_, _ = g.rw.Write(g.buf)
		}
	})
}

// startWriter prepares the pooled gzip writer; kept out of Write so the
// decision path stays obvious.
func (g *gzipWriter) startWriter() {
	g.gz = gzipPool.Get().(*gzip.Writer)
	g.gz.Reset(g.rw)
}
