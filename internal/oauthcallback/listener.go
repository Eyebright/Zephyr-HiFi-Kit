// Package oauthcallback provides a one-shot localhost HTTP listener that captures an
// OAuth2 authorization code from a redirect and shuts itself down.
//
// Cloud music sources (Baidu, OneDrive) use the authorization-code flow: the user's
// browser is sent to the provider's login page, which redirects back to a URL on this
// server. Because the server may be running on a headless NAS, the redirect target is
// always a loopback address and the listener is started on demand by the handler that
// initiates the flow.
package oauthcallback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"
)

// CallbackPort is the fixed loopback port the OAuth callback listener binds.
// Cloud providers (Baidu, OneDrive) require the redirect URI to be pre-registered
// and match exactly, so a random port is not usable. 18931 is high enough to avoid
// well-known services and low enough to be memorable for the security-settings page.
const CallbackPort = 18931

// Result is what the provider sent back. Code is non-empty on success; Error is the
// provider's error code when the user denies access or the request is malformed.
type Result struct {
	Code  string
	Error string
	State string
}

// Listener is a one-shot HTTP server. Start it before sending the user to the provider;
// Wait blocks until the callback arrives or the context expires.
type Listener struct {
	listener net.Listener
	server   http.Server
	result   chan Result
	once     sync.Once
}

// Start binds the fixed loopback port and starts serving. The returned RedirectURL is
// what the caller puts in the OAuth redirect_uri parameter — it always uses "localhost"
// so the registered URI is stable regardless of IPv4/IPv6 resolution.
//
// The listener tries 127.0.0.1 first and falls back to [::1] so that the redirect URL
// works regardless of how the browser resolves "localhost".
func Start() (*Listener, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", CallbackPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		addr = fmt.Sprintf("[::1]:%d", CallbackPort)
		ln, err = net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("oauthcallback: listen %d: %w", CallbackPort, err)
		}
	}
	l := &Listener{
		listener: ln,
		result:   make(chan Result, 1),
	}
	l.server.Handler = http.HandlerFunc(l.handle)
	l.server.BaseContext = func(_ net.Listener) context.Context { return context.Background() }
	go l.server.Serve(ln)
	return l, nil
}

// RedirectURL is the callback address the provider should redirect to.
// The URL always uses "localhost" as the host because OAuth providers register the
// redirect URI by name; the listener itself binds the numeric loopback so the port
// resolution is unambiguous on the wire.
func (l *Listener) RedirectURL() string {
	return fmt.Sprintf("http://localhost:%d/callback", CallbackPort)
}

// Wait blocks until the callback arrives, ctx expires, or timeout elapses. The server
// is shut down regardless of outcome; a second call returns the first result.
func (l *Listener) Wait(ctx context.Context, timeout time.Duration) (Result, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-l.result:
		l.shutdown()
		return r, nil
	case <-ctx.Done():
		l.shutdown()
		return Result{}, ctx.Err()
	case <-timer.C:
		l.shutdown()
		return Result{}, errors.New("oauthcallback: timed out waiting for authorization")
	}
}

func (l *Listener) shutdown() {
	l.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		l.server.Shutdown(ctx)
	})
}

func (l *Listener) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/callback" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	res := Result{
		Code:  q.Get("code"),
		Error: q.Get("error"),
		State: q.Get("state"),
	}
	// The provider sends the result to the user's browser, which is showing a popup or
	// a redirect. A plain-text confirmation is enough; the browser window will be closed
	// by the front-end script.
	if res.Code != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!DOCTYPE html><html><body><script>window.close()</script><p>授权成功，可以关闭此窗口。</p></body></html>`)
	} else {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		msg := "授权失败"
		if res.Error != "" {
			msg = "授权失败：" + res.Error
		}
		fmt.Fprintf(w, `<!DOCTYPE html><html><body><p>%s</p></body></html>`, msg)
	}
	// Non-blocking send: the channel has capacity 1, and a double callback (the user
	// clicking back) must not deadlock the handler.
	select {
	case l.result <- res:
	default:
	}
}
