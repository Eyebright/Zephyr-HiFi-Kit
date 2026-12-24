package web

// Compression contract for the console transport: text payloads shrink for
// clients that announce gzip, and everything that must stay byte-exact (live
// streams, range reads, already-encoded artifacts, binaries) passes through
// untouched with Vary set so no cache ever mixes the two encodings.

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serveGzipped(t *testing.T, h http.Handler, path, acceptEncoding, rangeHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func gunzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	if err := zr.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return out
}

func echo(contentType string, body []byte, flush bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		if flush {
			if f, ok := w.(http.Flusher); ok {
				_, _ = w.Write(body)
				f.Flush()
				return
			}
		}
		_, _ = w.Write(body)
	})
}

func TestGzipCompressesTextPayloads(t *testing.T) {
	payload := []byte(strings.Repeat("console bootstrap; ", 80))
	for _, ct := range []string{"application/json", "text/javascript; charset=utf-8", "text/css", "text/html", "application/manifest+json"} {
		h := Gzip(echo(ct, payload, false))
		rec := serveGzipped(t, h, "/x", "gzip, deflate, br", "")
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("%s: content-encoding = %q", ct, got)
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(strings.ToLower(got), "accept-encoding") {
			t.Fatalf("%s: vary = %q", ct, got)
		}
		if rec.Header().Get("Content-Length") != "" {
			t.Fatalf("%s: stale Content-Length survived compression", ct)
		}
		if !bytes.Equal(gunzip(t, rec.Body.Bytes()), payload) {
			t.Fatalf("%s: round-trip body mismatch", ct)
		}
	}
}

// A handler that writes a sub-sniff-size body without ever flushing or
// calling WriteHeader still ends up properly gzipped (and not a
// Content-Encoding:gzip response carrying raw bytes).
func TestGzipSmallBufferedBodyIsEncoded(t *testing.T) {
	payload := []byte(`{"ok":true}`)
	h := Gzip(echo("application/json", payload, false))
	rec := serveGzipped(t, h, "/api", "gzip", "")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("content-encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), payload) {
		t.Fatal("small buffered JSON did not round-trip")
	}
}

// Same small body but no declared Content-Type: sniffing must classify the
// JSON and compress it.
func TestGzipSniffsUntypedBody(t *testing.T) {
	payload := []byte(`{"tracks":[` + strings.Repeat("1,", 200) + `1]}`)
	rec := serveGzipped(t, Gzip(echo("", payload, false)), "/api", "gzip", "")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("content-encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), payload) {
		t.Fatal("sniffed JSON did not round-trip")
	}
}

func TestGzipPassthroughRules(t *testing.T) {
	payload := []byte(strings.Repeat("x", 4000))
	cases := []struct {
		name, ct, path, encoding, rangeHdr string
	}{
		{"no gzip requested", "application/json", "/api", "deflate, br", ""},
		{"blank accept", "application/json", "/api", "", ""},
		{"range read", "image/jpeg", "/artwork/x", "gzip", "bytes=0-99"},
		{"event stream", "text/event-stream", "/api/v1/events", "gzip", ""},
		{"artifact path", "application/zip", "/dl/agent.bin", "gzip", ""},
		{"binary type", "image/png", "/pwa-icon-192.png", "gzip", ""},
		{"already encoded", "application/json", "/api", "gzip", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				if tc.name == "already encoded" {
					w.Header().Set("Content-Encoding", "gzip")
				}
				_, _ = w.Write(payload)
			}))
			rec := serveGzipped(t, h, tc.path, tc.encoding, tc.rangeHdr)
			if got := rec.Header().Get("Content-Encoding"); got != "" && tc.name != "already encoded" {
				t.Fatalf("unexpected content-encoding %q", got)
			}
			if !bytes.Equal(rec.Body.Bytes(), payload) {
				t.Fatal("passthrough must preserve bytes exactly")
			}
			if got := rec.Header().Get("Vary"); !strings.Contains(strings.ToLower(got), "accept-encoding") {
				t.Fatalf("vary = %q", got)
			}
		})
	}
}

func TestGzipErrorStatusPassthrough(t *testing.T) {
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"not_found"}`))
	}))
	rec := serveGzipped(t, h, "/api", "gzip", "")
	if rec.Code != http.StatusNotFound || rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("status %d encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
}

// Streaming JSON (Content-Type set, flush per chunk) must stay decodable as a
// single gzip stream from the first flush to the end.
func TestGzipStreamedBodyRoundTrips(t *testing.T) {
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		f := w.(http.Flusher)
		_, _ = w.Write([]byte(`{"a":` + strings.Repeat("1,", 600) + `}`))
		f.Flush()
	}))
	rec := serveGzipped(t, h, "/api", "gzip", "")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("content-encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), []byte(`{"a":`+strings.Repeat("1,", 600)+`}`)) {
		t.Fatal("streamed gzip body did not round-trip")
	}
}

// A handler that flushes before setting any Content-Type is a live stream:
// never buffer, never mark gzip.
func TestGzipUntypedFlushStaysPlain(t *testing.T) {
	h := Gzip(echo("", []byte("hello world"), true))
	rec := serveGzipped(t, h, "/stream", "gzip", "")
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("untyped flushed stream must not be gzipped")
	}
	if rec.Body.String() != "hello world" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestGzipVaryNotDuplicated(t *testing.T) {
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Vary", "Accept-Encoding")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	if got := serveGzipped(t, h, "/api", "gzip", "").Header().Get("Vary"); got != "Accept-Encoding" {
		t.Fatalf("vary = %q", got)
	}
}

// The embedded console served through the real handler compresses for gzip
// clients and stays byte-identical for plain ones.
func TestGzipOverRealConsoleHandler(t *testing.T) {
	h := Gzip(Handler())
	rec := serveGzipped(t, h, "/app.js", "gzip", "")
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("content-encoding = %q", rec.Header().Get("Content-Encoding"))
	}
	plain := serveGzipped(t, Handler(), "/app.js", "", "")
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), plain.Body.Bytes()) {
		t.Fatal("gzipped console asset differs from the source bytes")
	}
	etagGz := rec.Header().Get("ETag")
	if etagGz == "" || etagGz != plain.Header().Get("ETag") {
		t.Fatalf("ETag must survive compression: %q vs %q", etagGz, plain.Header().Get("ETag"))
	}
	// An If-None-Match hit keeps the 304 empty even through the layer.
	req := httptest.NewRequest(http.MethodGet, "/app.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("If-None-Match", etagGz)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("revalidation through gzip: status %d body %d bytes", rec.Code, rec.Body.Len())
	}
}
