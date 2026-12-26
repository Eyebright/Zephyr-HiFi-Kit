package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// A held request must let go when the server's base context is cancelled, so
// http.Server.Shutdown does not burn its deadline. Before this wiring existed, every
// restart logged shutdown err="context deadline exceeded": the console's long poll and
// a streaming download kept the connection open, Shutdown waited, and the handlers were
// cut off without a chance to send STOP or release a pull session.
func TestBaseContextReleasesHeldRequestsForShutdown(t *testing.T) {
	baseCtx, cancelBase := context.WithCancel(context.Background())
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold); cancelBase() })

	reached := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(reached)
		select {
		case <-hold:
			_, _ = w.Write([]byte("done"))
		case <-r.Context().Done():
		}
	})

	srv := newHTTPServer(baseCtx, "127.0.0.1:0", h)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()

	reqCtx, reqCancel := context.WithCancel(context.Background())
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+"/hold", nil)
	if err != nil {
		t.Fatal(err)
	}
	respErr := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		respErr <- err
	}()

	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("the handler never saw the request")
	}

	// The handler is parked on a channel nothing will close: only the base-context
	// cancellation can free it.
	cancelBase()
	sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer scancel()
	start := time.Now()
	if err := srv.Shutdown(sctx); err != nil {
		t.Fatalf("shutdown after the base cancel failed: %v (waited %s)", err, time.Since(start))
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("shutdown waited %s; the held request should have been released by the base context", waited)
	}
	if err := <-respErr; err != nil {
		t.Fatalf("client: %v", err)
	}
}
