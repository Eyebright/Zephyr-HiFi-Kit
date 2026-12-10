// Package oauthcallback provides a one-shot localhost HTTP listener that captures an
// OAuth2 authorization code from a redirect and shuts itself down.
//
// Cloud music sources (Baidu, OneDrive) use the authorization-code flow: the user's
// browser is sent to the provider's login page, which redirects back to a URL on this
// server. The redirect target must match, host and port, what is registered in the
// provider console - for Baidu that is http://zephyr.local:18931/callback - so the
// listener binds every interface and is started on demand by the handler that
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

// CallbackPort is the fixed port the OAuth callback listener binds.
// Cloud providers (Baidu, OneDrive) require the redirect URI to be pre-registered
// and match exactly, so a random port is not usable. 18931 is high enough to avoid
// well-known services and low enough to be memorable for the security-settings page.
const CallbackPort = 18931

// callbackHost is the hostname in the registered redirect URI. It must match the
// 回调地址 entered in the provider console (Baidu open platform app "zephyrmusic"),
// otherwise the provider refuses the authorization request. zephyr.local is the
// mDNS name every device on the LAN resolves to this server; "localhost" only
// worked while the browser ran on the server host itself.
const callbackHost = "zephyr.local"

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

// Start binds the fixed callback port on every interface and starts serving. The
// returned RedirectURL is what the caller puts in the OAuth redirect_uri parameter —
// the provider redirects the user's browser (which may be on any LAN device) straight
// back to this host, so a loopback-only bind is not enough.
//
// The wildcard bind also answers loopback requests, so the console keeps working when
// opened from the server host itself.
func Start() (*Listener, error) {
	addr := fmt.Sprintf(":%d", CallbackPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// IPv6-less kernels can reject the dual-stack wildcard; IPv4 is all the
		// LAN callback needs.
		addr = fmt.Sprintf("0.0.0.0:%d", CallbackPort)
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

// RedirectURL is the callback address the provider should redirect to. The host is
// the mDNS name registered in the provider console, so the URI is stable no matter
// which LAN address the server currently holds; Start binds every interface so the
// browser request reaches it.
func (l *Listener) RedirectURL() string {
	return fmt.Sprintf("http://%s:%d/callback", callbackHost, CallbackPort)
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
