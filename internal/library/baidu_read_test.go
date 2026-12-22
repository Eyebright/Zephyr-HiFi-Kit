package library

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// rangeHandler answers dlink requests from body honouring the Range header, so
// sequential Read and positioned ReadAt see exactly what Baidu's CDN serves.
// It also serves the xpan list/filemetas calls Open needs, and can be told to
// block every dlink read to stand in for a stalled CDN socket.
type rangeHandler struct {
	mu    sync.Mutex
	calls int
	body  []byte
	// block, when set, parks each dlink request until the request context dies.
	block bool
}

func (h *rangeHandler) RoundTrip(req *http.Request) (*http.Response, error) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	if strings.Contains(req.URL.RawQuery, "method=filemetas") {
		return okJSON(fmt.Sprintf(`{"errno":0,"list":[{"fs_id":456,"dlink":"https://dl.example/x?sign=abc","size":%d}]}`, len(h.body))), nil
	}
	if req.URL.Host != "dl.example" {
		return okJSON(listJSON(flacEntry(456, "/M/a.bin", int64(len(h.body))))), nil
	}
	if h.block {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	off, end := int64(0), int64(len(h.body))-1
	if r := req.Header.Get("Range"); strings.HasPrefix(r, "bytes=") {
		parts := strings.Split(strings.TrimPrefix(r, "bytes="), "-")
		off, _ = strconv.ParseInt(parts[0], 10, 64)
		if parts[1] != "" {
			end, _ = strconv.ParseInt(parts[1], 10, 64)
		}
	}
	if off > end || off >= int64(len(h.body)) {
		return &http.Response{StatusCode: http.StatusRequestedRangeNotSatisfiable, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}
	if end >= int64(len(h.body)) {
		end = int64(len(h.body)) - 1
	}
	return &http.Response{
		StatusCode: http.StatusPartialContent,
		Body:       io.NopCloser(strings.NewReader(string(h.body[off : end+1]))),
		Header:     make(http.Header),
	}, nil
}

// newRangeBaiduClient builds a baiduClient whose whole transport is the range
// handler. Unlike apiRecorder it serves byte windows, which sequential Read
// depends on; the token is fresh so no oauth call appears.
func newRangeBaiduClient(t *testing.T, body []byte) (*baiduClient, *rangeHandler) {
	t.Helper()
	rc, err := baiduNewClient(oauthToken{AccessToken: "tok-1", RefreshToken: "ref-1", ExpiresAt: time.Now().Add(24 * time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	bc := rc.(*baiduClient)
	h := &rangeHandler{body: body}
	bc.http = &http.Client{Transport: h}
	return bc, h
}

// TestBaiduObjectReadIsSequentialAndTerminates pins the root fix of the
// 2026-12 production hang: Read must advance an offset, serve the whole body
// exactly once across calls, and end with io.EOF. The old body
// (`return o.ReadAt(p, 0)`) made io.Copy loop forever.
func TestBaiduObjectReadIsSequentialAndTerminates(t *testing.T) {
	body := []byte("0123456789abcdefghij") // 20 bytes
	bc, _ := newRangeBaiduClient(t, body)
	ctx := t.Context()
	if _, err := bc.List(ctx, "M"); err != nil {
		t.Fatal(err)
	}
	obj, err := bc.Open(ctx, "M/a.bin")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer obj.Close()

	// io.Copy must terminate: the regression that hung the scan goroutine.
	var sb strings.Builder
	n, err := io.Copy(&sb, obj)
	if err != nil {
		t.Fatalf("io.Copy: %v", err)
	}
	if n != int64(len(body)) || sb.String() != string(body) {
		t.Fatalf("io.Copy read %d bytes %q, want %d %q", n, sb.String(), len(body), body)
	}
	// A Read past the end keeps answering EOF, never data.
	p := make([]byte, 4)
	for i := 0; i < 3; i++ {
		if rn, rerr := obj.Read(p); rn != 0 || rerr != io.EOF {
			t.Fatalf("read past end: %d %v", rn, rerr)
		}
	}
}

// TestBaiduObjectReadAdvancesOffsetInSmallCalls checks the cursor directly:
// repeated small Reads concatenate to the full body, and ReadAt stays an
// independent positioned read.
func TestBaiduObjectReadAdvancesOffsetInSmallCalls(t *testing.T) {
	body := []byte("abcdefghijklmnopqrstuvwxyz012345") // 32 bytes
	bc, _ := newRangeBaiduClient(t, body)
	ctx := t.Context()
	if _, err := bc.List(ctx, "M"); err != nil {
		t.Fatal(err)
	}
	obj, err := bc.Open(ctx, "M/a.bin")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer obj.Close()

	var got []byte
	p := make([]byte, 7)
	for {
		n, err := obj.Read(p)
		got = append(got, p[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read at offset %d: %v", len(got), err)
		}
		if n == 0 {
			t.Fatal("zero-byte read without EOF would spin io.Copy")
		}
	}
	if string(got) != string(body) {
		t.Fatalf("sequential reads = %q, want %q", got, body)
	}
	// ReadAt must stay independent of the sequential cursor.
	at := make([]byte, 5)
	if n, err := obj.ReadAt(at, 3); err != nil || n != 5 || string(at) != "defgh" {
		t.Fatalf("readat after sequential reads: %d %v %q", n, err, at)
	}
	if _, err := obj.ReadAt(at, int64(len(body))); err != io.EOF {
		t.Fatalf("readat past end: %v", err)
	}
}

// TestBaiduRangeRequestBoundToContext pins the second leg of the hang: a Range
// request must ride the context Open was called with, so cancelling the
// operation interrupts a stalled socket instead of pinning the scan lock.
func TestBaiduRangeRequestBoundToContext(t *testing.T) {
	body := []byte("0123456789")
	bc, _ := newRangeBaiduClient(t, body)
	if _, err := bc.List(t.Context(), "M"); err != nil {
		t.Fatal(err)
	}
	obj, err := bc.Open(t.Context(), "M/a.bin")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	bo := obj.(*baiduObject)
	// Re-root the object at a cancellable context and make every dlink read stall.
	readCtx, cancelRead := context.WithCancel(context.Background())
	bo.baseCtx = readCtx
	blocker := &rangeHandler{body: body, block: true}
	bo.http = &http.Client{Transport: blocker}

	done := make(chan error, 1)
	go func() {
		p := make([]byte, 4)
		_, err := bo.ReadAt(p, 0)
		done <- err
	}()
	// Give the request a moment to reach the blocking handler, then cancel.
	time.Sleep(50 * time.Millisecond)
	cancelRead()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked range read returned success after cancellation")
		}
		if !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("cancellation surfaced as %v, want a context canceled error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the base context did not interrupt the stalled range request (pre-fix behaviour)")
	}
}

// TestBaiduRangeRequestPerRequestTimeout proves a stalled socket dies on the
// per-request timeout even when the caller's context carries no deadline.
func TestBaiduRangeRequestPerRequestTimeout(t *testing.T) {
	old := baiduRangeTimeout
	baiduRangeTimeout = 80 * time.Millisecond
	t.Cleanup(func() { baiduRangeTimeout = old })

	body := []byte("0123456789")
	bc, _ := newRangeBaiduClient(t, body)
	if _, err := bc.List(t.Context(), "M"); err != nil {
		t.Fatal(err)
	}
	obj, err := bc.Open(t.Context(), "M/a.bin")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	bo := obj.(*baiduObject)
	bo.http = &http.Client{Transport: &rangeHandler{body: body, block: true}}

	start := time.Now()
	p := make([]byte, 4)
	if _, err := bo.ReadAt(p, 0); err == nil {
		t.Fatal("stalled range read succeeded")
	} else if !strings.Contains(err.Error(), "deadline exceeded") && !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("stalled read surfaced %v, want a timeout error", err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("per-request timeout did not fire: read took %v", el)
	}
}
