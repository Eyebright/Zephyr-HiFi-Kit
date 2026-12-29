package remotestream

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// throughputReport is one metered request as the callback delivers it.
type throughputReport struct {
	trackID string
	bytes   int64
	spent   time.Duration
}

// TestThroughputMeterReportsRealReads is the contract the library's rate estimate leans on:
// after a proxied body the host learns the track, how many upstream bytes moved, and how
// long the reads took. Free measurement is the whole point — the number must track the body.
func TestThroughputMeterReportsRealReads(t *testing.T) {
	body := testBody(readChunk*2 + 7)
	origin := &fakeDAV{body: body}
	srv := httptest.NewServer(origin)
	defer srv.Close()
	reports := make(chan throughputReport, 4)
	b := newBroker(t, davDealer(srv, testPass), WithThroughput(func(id string, n int64, d time.Duration) {
		reports <- throughputReport{id, n, d}
	}))

	u, _ := mustOpen(t, b, "trk-meter")
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("proxy get: %v", err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if len(got) != len(body) {
		t.Fatalf("body = %d bytes, want %d", len(got), len(body))
	}
	select {
	case r := <-reports:
		if r.trackID != "trk-meter" {
			t.Errorf("report track = %q, want trk-meter", r.trackID)
		}
		if r.bytes != int64(len(body)) {
			t.Errorf("report bytes = %d, want %d", r.bytes, len(body))
		}
		if r.spent <= 0 {
			t.Errorf("report spent = %v, want > 0", r.spent)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no throughput report after a full proxied body")
	}
	select {
	case extra := <-reports:
		t.Fatalf("second report for one request: %+v", extra)
	default:
	}
}

// TestThroughputMeterIgnoresTinyReads pins the noise filter: a kilobyte footer read says
// nothing about link speed and must not reach the callback.
func TestThroughputMeterIgnoresTinyReads(t *testing.T) {
	body := testBody(9000)
	origin := &fakeDAV{body: body}
	srv := httptest.NewServer(origin)
	defer srv.Close()
	var fired int
	done := make(chan struct{})
	b := newBroker(t, davDealer(srv, testPass), WithThroughput(func(string, int64, time.Duration) {
		fired++
		close(done)
	}))
	u, _ := mustOpen(t, b, "trk-small")
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	req.Header.Set("Range", "bytes=1000-1999")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy get: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	select {
	case <-done:
		t.Fatalf("callback fired for a %d-byte read (below the filter)", 1000)
	case <-time.After(200 * time.Millisecond):
	}
}
