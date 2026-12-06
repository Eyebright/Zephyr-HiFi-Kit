package webdav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// fileBody is a deterministic track image: a wrong window is visible as a content
// mismatch, not just a short read.
func fileBody(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	return b
}

// rangeServer serves one file, honouring Range exactly like a WebDAV backend.
func rangeServer(t *testing.T, data []byte, etag string) *fakeServer {
	t.Helper()
	return newFake(t, func(w http.ResponseWriter, r *http.Request) {
		from, to := int64(0), int64(len(data)-1)
		useRange := false
		if v := r.Header.Get("Range"); v != "" {
			spec := strings.TrimPrefix(v, "bytes=")
			i := strings.IndexByte(spec, '-')
			if i < 0 {
				http.Error(w, "bad range", http.StatusBadRequest)
				return
			}
			f, err1 := strconv.ParseInt(spec[:i], 10, 64)
			var t2 int64 = to
			if spec[i+1] != ' ' && spec[i+1] != 0 {
				if parsed, err2 := strconv.ParseInt(strings.TrimSpace(spec[i+1:]), 10, 64); err2 == nil {
					t2 = parsed
				}
			}
			if err1 != nil || f > to {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if t2 > to {
				t2 = to
			}
			from, to, useRange = f, t2, true
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", "audio/flac")
		if etag != "" {
			w.Header().Set("ETag", `"`+etag+`"`)
		}
		if useRange {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(data)))
			w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[from : to+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(data)
	})
}

func openFile(t *testing.T, f *fakeServer, rel string) *Object {
	t.Helper()
	c, _ := newTestClient(t, Config{BaseURL: f.base(), Username: testUser, Password: testPassword})
	o, err := c.Open(context.Background(), rel)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = o.Close(); c.Close() })
	return o
}

func countMethod(reqs []seenRequest, method string) int {
	n := 0
	for _, r := range reqs {
		if r.method == method {
			n++
		}
	}
	return n
}

func TestOpenReadsHead(t *testing.T) {
	data := fileBody(5000)
	f := rangeServer(t, data, "track-etag")
	c, _ := newTestClient(t, Config{BaseURL: f.base(), Username: testUser, Password: testPassword})
	o, err := c.Open(context.Background(), "album/song.flac")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if o.Size() != 5000 {
		t.Errorf("size = %d", o.Size())
	}
	if o.ETag() != "track-etag" {
		t.Errorf("etag = %q", o.ETag())
	}
	if o.Path() != "album/song.flac" {
		t.Errorf("path = %q", o.Path())
	}
	reqs := f.all()
	if len(reqs) != 1 || reqs[0].method != http.MethodHead {
		t.Errorf("Open must be a single HEAD, saw %d requests: %+v", len(reqs), reqs)
	}
	if reqs[0].target != "/album/song.flac" {
		t.Errorf("target = %q", reqs[0].target)
	}
}

func TestOpenMissingFile(t *testing.T) {
	f := newFake(t, statusHandler(http.StatusNotFound, "gone"))
	c, _ := newTestClient(t, f.config())
	_, err := c.Open(context.Background(), "nope.flac")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	assertNoPassword(t, err)
}

func TestOpenRejectsEscapingPath(t *testing.T) {
	f := newFake(t, statusHandler(http.StatusOK, ""))
	c, _ := newTestClient(t, Config{BaseURL: f.base() + "/music"})
	if _, err := c.Open(context.Background(), "../etc/passwd"); !errors.Is(err, ErrPathEscape) {
		t.Errorf("err = %v, want ErrPathEscape", err)
	}
	if f.count() != 0 {
		t.Error("the path must be refused before it is sent")
	}
}

// TestReadAtCacheBehaviour asserts the request counts, not just the bytes: the head
// and tail caches exist to keep a decoding session off the network, and a silent
// regression there multiplies LAN traffic on every big library.
func TestReadAtCacheBehaviour(t *testing.T) {
	size := 200000
	data := fileBody(size)
	f := rangeServer(t, data, "e")
	o := openFile(t, f, "song.flac")

	// 1. A small read at 0 pays for the whole 64 KiB head window once.
	buf := make([]byte, 4)
	if n, err := o.ReadAt(buf, 0); n != 4 || err != nil {
		t.Fatalf("head read = %d, %v", n, err)
	}
	if !bytes.Equal(buf, data[:4]) {
		t.Error("head read returned wrong bytes")
	}
	if n := countMethod(f.all(), http.MethodGet); n != 1 {
		t.Errorf("%d GETs after the first read, want 1", n)
	}
	// 2. The same window is served from the cache: zero new requests.
	if n, err := o.ReadAt(buf, 8); n != 4 || err != nil {
		t.Fatalf("cached read = %d, %v", n, err)
	}
	if !bytes.Equal(buf, data[8:12]) {
		t.Error("cached bytes wrong")
	}
	if n := countMethod(f.all(), http.MethodGet); n != 1 {
		t.Errorf("%d GETs after a cached read, want still 1", n)
	}
	// 3. A read at the very end warms the 128-byte tail window once.
	tail := make([]byte, 8)
	if n, err := o.ReadAt(tail, int64(size)-8); n != 8 || err != nil {
		t.Fatalf("tail read = %d, %v", n, err)
	}
	if !bytes.Equal(tail, data[size-8:]) {
		t.Error("tail bytes wrong")
	}
	if n := countMethod(f.all(), http.MethodGet); n != 2 {
		t.Errorf("%d GETs after the tail read, want 2", n)
	}
	// A shorter read inside the same window is served from it. The buffer is 4
	// bytes because asking for 8 where 4 remain is a short read with io.EOF, which
	// is the io.ReaderAt contract, not a cache miss.
	tail4 := make([]byte, 4)
	if n, err := o.ReadAt(tail4, int64(size)-4); n != 4 || err != nil {
		t.Fatalf("cached tail read = %d, %v", n, err)
	}
	if !bytes.Equal(tail4, data[size-4:]) {
		t.Errorf("cached tail bytes wrong: %q", tail4)
	}
	if n := countMethod(f.all(), http.MethodGet); n != 2 {
		t.Errorf("%d GETs after a cached tail read, want still 2", n)
	}
	// 4. A mid-file read outside both windows is exactly one range request.
	mid := make([]byte, 64)
	if n, err := o.ReadAt(mid, 150000); n != 64 || err != nil {
		t.Fatalf("mid read = %d, %v", n, err)
	}
	if !bytes.Equal(mid, data[150000:150064]) {
		t.Error("mid bytes wrong")
	}
	reqs := f.all()
	if n := countMethod(reqs, http.MethodGet); n != 3 {
		t.Errorf("%d GETs, want 3", n)
	}
	if reqs[len(reqs)-1].rangeH != "bytes=150000-150063" {
		t.Errorf("Range = %q", reqs[len(reqs)-1].rangeH)
	}
}

func TestReadAtPastEOF(t *testing.T) {
	o := openFile(t, rangeServer(t, fileBody(100), "e"), "s.flac")
	buf := make([]byte, 8)
	if n, err := o.ReadAt(buf, 100); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("at EOF = %d, %v; want 0, io.EOF", n, err)
	}
	if n, err := o.ReadAt(buf, 5000); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("past EOF = %d, %v; want 0, io.EOF", n, err)
	}
	if _, err := o.ReadAt(buf, -1); err == nil {
		t.Error("a negative offset must be an error")
	}
	if n, err := o.ReadAt(nil, 0); n != 0 || err != nil {
		t.Errorf("empty read = %d, %v", n, err)
	}
}

func TestReadAtClampsToEOF(t *testing.T) {
	data := fileBody(1000)
	o := openFile(t, rangeServer(t, data, "e"), "s.flac")
	buf := make([]byte, 16)
	// A read that ends past EOF returns the short count with io.EOF, which is what
	// io.ReaderAt promises and what a decoder uses to find the last frame.
	n, err := o.ReadAt(buf, 990)
	if n != 10 || !errors.Is(err, io.EOF) {
		t.Errorf("short read = %d, %v; want 10, io.EOF", n, err)
	}
	if !bytes.Equal(buf[:n], data[990:]) {
		t.Error("short read returned the wrong bytes")
	}
}

// TestRangeIgnoredIsNotSilentlyAccepted is the anti-corruption rule: a 200 answer to
// a Range header means the body is the whole file. Reading it as a window would hand
// the decoder a valid-looking, wrong stream.
func TestRangeIgnoredIsNotSilentlyAccepted(t *testing.T) {
	data := fileBody(4096)
	var gets int
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Accept-Ranges", "bytes")
			return
		}
		gets++
		// The bug in question: ignore Range and send everything with a 200.
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	})
	c, _ := newTestClient(t, Config{BaseURL: f.base(), Username: testUser, Password: testPassword})
	o, err := c.Open(context.Background(), "s.flac")
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	buf := make([]byte, 16)
	if _, err := o.ReadAt(buf, 100); !errors.Is(err, ErrRangeUnsupported) {
		t.Fatalf("err = %v, want ErrRangeUnsupported", err)
	}
	assertNoPassword(t, err)
	if gets != 1 {
		t.Errorf("%d GETs, want the refusal remembered after the first", gets)
	}
	if _, err := o.ReadAt(buf, 100); !errors.Is(err, ErrRangeUnsupported) {
		t.Errorf("second read err = %v", err)
	}
	if gets != 1 {
		t.Errorf("%d GETs after the second read, want no further probing", gets)
	}
	// Sequential reading still works: one plain GET, streamed.
	n, err := o.Read(buf)
	if n != 16 || err != nil {
		t.Fatalf("stream read = %d, %v", n, err)
	}
	if !bytes.Equal(buf[:n], data[:n]) {
		t.Error("streamed bytes wrong")
	}
	if gets != 2 {
		t.Errorf("%d GETs, want exactly one streaming request", gets)
	}
}

func TestContentRangeMismatchIsMalformed(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "1000")
			w.Header().Set("Accept-Ranges", "bytes")
			return
		}
		w.Header().Set("Content-Range", "bytes 0-3/1000")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("xxxx"))
	})
	o := openFile(t, f, "s.flac")
	_, err := o.ReadAt(make([]byte, 4), 10)
	if !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v (%s), want malformed", err, Kind(err))
	}
}

func TestShortBodyIsMalformed(t *testing.T) {
	// A 206 whose body stops early must not be returned as a successful read: the
	// caller would decode a truncated frame and cache a corrupt file.
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", "1000")
			return
		}
		w.Header().Set("Content-Range", "bytes 10-13/1000")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("ab"))
	})
	o := openFile(t, f, "s.flac")
	if _, err := o.ReadAt(make([]byte, 4), 10); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
}

func TestReadSequentialWindows(t *testing.T) {
	size := 3<<20 + 10
	data := fileBody(size)
	f := rangeServer(t, data, "e")
	o := openFile(t, f, "big.flac")
	buf := make([]byte, 4096)
	var got []byte
	for {
		n, err := o.Read(buf)
		got = append(got, buf[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != size {
		t.Fatalf("read %d bytes, want %d", len(got), size)
	}
	if !bytes.Equal(got, data) {
		t.Error("sequential content mismatch")
	}
	// One 1 MiB window per megabyte plus the 10-byte remainder, not one request per
	// 4 KiB buffer fill.
	if n := countMethod(f.all(), http.MethodGet); n != 4 {
		t.Errorf("%d GETs, want 4 windows", n)
	}
	if n, err := o.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Errorf("read at EOF = %d, %v", n, err)
	}
}

func TestObjectCloseStopsReads(t *testing.T) {
	o := openFile(t, rangeServer(t, fileBody(1000), "e"), "s.flac")
	if err := o.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := o.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := o.ReadAt(make([]byte, 4), 0); err == nil {
		t.Error("a closed object must refuse reads")
	}
	if _, err := o.Read(make([]byte, 4)); err == nil {
		t.Error("a closed object must refuse sequential reads")
	}
}

func TestSmallFileHeadWindowIsOneRequest(t *testing.T) {
	data := fileBody(200) // smaller than both the head window and the file
	f := rangeServer(t, data, "e")
	o := openFile(t, f, "tiny.flac")
	buf := make([]byte, 64)
	if n, err := o.ReadAt(buf, 0); n != 64 || err != nil {
		t.Fatalf("read = %d, %v", n, err)
	}
	if n := countMethod(f.all(), http.MethodGet); n != 1 {
		t.Errorf("%d GETs, want 1", n)
	}
	// The tail of a tiny file is inside the same cached head window.
	if n, err := o.ReadAt(buf, 190); n != 10 || !errors.Is(err, io.EOF) {
		t.Errorf("tail of a small file = %d, %v", n, err)
	}
	if n := countMethod(f.all(), http.MethodGet); n != 1 {
		t.Errorf("%d GETs after reading the tail, want still 1", n)
	}
}

func TestOpenLearnsSizeFromContentRange(t *testing.T) {
	// A server that omits Content-Length on HEAD must not turn into a zero-byte
	// file: the size comes from the range probe instead.
	data := fileBody(1234)
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Accept-Ranges", "bytes")
			return
		}
		w.Header().Set("Content-Range", "bytes 0-0/1234")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[:1])
	})
	o := openFile(t, f, "unknown-length.flac")
	if o.Size() != 1234 {
		t.Errorf("size = %d, want 1234 from Content-Range", o.Size())
	}
}

// --- SupportsRange ---

func TestSupportsRange(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    bool
		gets    int
	}{
		{"206 proves it", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Accept-Ranges", "bytes")
				return
			}
			w.Header().Set("Content-Range", "bytes 0-0/100")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte{1})
		}, true, 1},
		{"200 means no", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Accept-Ranges", "bytes")
				return
			}
			_, _ = w.Write([]byte("whole file"))
		}, false, 1},
		{"explicit none skips the probe", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "none")
		}, false, 0},
		{"416 on an empty file still parses ranges", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Length", "0")
				return
			}
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		}, true, 1},
	}
	for _, tc := range cases {
		f := newFake(t, tc.handler)
		c, _ := newTestClient(t, Config{BaseURL: f.base(), Username: testUser, Password: testPassword})
		got, err := c.SupportsRange(context.Background(), "s.flac")
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			c.Close()
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
		if n := countMethod(f.all(), http.MethodGet); n != tc.gets {
			t.Errorf("%s: %d GETs, want %d", tc.name, n, tc.gets)
		}
		c.Close()
	}
}

func TestSupportsRangePropagatesNotFound(t *testing.T) {
	f := newFake(t, statusHandler(http.StatusNotFound, "gone"))
	c, _ := newTestClient(t, f.config())
	_, err := c.SupportsRange(context.Background(), "gone.flac")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}
