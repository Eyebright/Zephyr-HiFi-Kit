package api

import (
	"hifihub/server/internal/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func redirectHandler(cfg config.Config) http.Handler {
	// The middleware reads the switch per request; a boot-time test pins it to what the
	// environment said, which is the same thing a process with no stored row does.
	return BrowserHTTPSRedirectLive(cfg, func() bool { return cfg.RedirectHTTPS })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.URL.Path))
	}))
}

func TestBrowserHTTPSRedirectOnlyMovesBrowserNavigations(t *testing.T) {
	cfg := config.Config{ListenAddr: "0.0.0.0:8080", HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: true}
	h := redirectHandler(cfg)

	page := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/library?tab=albums", nil)
	page.RemoteAddr = "192.168.0.33:52100"
	page.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, page)
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://") || !strings.HasSuffix(loc, "/library?tab=albums") {
		t.Fatalf("location = %q, want the same document over https", loc)
	}
	if !strings.Contains(loc, ":8443") {
		t.Fatalf("location = %q, must carry the https port", loc)
	}

	// A terminal heartbeat is machine traffic: it must never be told to go trust a
	// certificate it cannot verify.
	agent := httptest.NewRequest(http.MethodPost, "http://192.168.0.16:8080/api/v1/nodes/p1/heartbeat", nil)
	agent.RemoteAddr = "192.168.0.12:40000"
	agent.Header.Set("Accept", "application/json")
	agentRec := httptest.NewRecorder()
	h.ServeHTTP(agentRec, agent)
	if agentRec.Code != http.StatusOK {
		t.Fatalf("terminal API redirected: %d", agentRec.Code)
	}

	xhr := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/api/v1/nodes", nil)
	xhr.RemoteAddr = "192.168.0.33:52100"
	xhr.Header.Set("Accept", "application/json, text/plain, */*")
	xhrRec := httptest.NewRecorder()
	h.ServeHTTP(xhrRec, xhr)
	if xhrRec.Code != http.StatusOK {
		t.Fatalf("console XHR from a stale http page redirected: %d", xhrRec.Code)
	}
}

func TestBrowserHTTPSRedirectKeepsLoopbackCleartext(t *testing.T) {
	cfg := config.Config{ListenAddr: "0.0.0.0:8080", HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: true}
	h := redirectHandler(cfg)
	for _, host := range []string{"localhost:8080", "127.0.0.1:8080", "[::1]:8080"} {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.RemoteAddr = "127.0.0.1:52100"
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s must stay on the trusted cleartext port, got %d", host, rec.Code)
		}
	}
	// The same browser on the same machine that asks for the LAN name is a remote
	// origin as far as the administrator gate is concerned, so it does redirect.
	lan := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/", nil)
	lan.RemoteAddr = "192.168.0.16:52100"
	lan.Header.Set("Accept", "text/html")
	lanRec := httptest.NewRecorder()
	h.ServeHTTP(lanRec, lan)
	if lanRec.Code != http.StatusPermanentRedirect {
		t.Fatalf("LAN self-call should reach the console over https, got %d", lanRec.Code)
	}
}

func TestBrowserHTTPSRedirectIgnoresSpoofedHost(t *testing.T) {
	cfg := config.Config{ListenAddr: "0.0.0.0:8080", HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: true}
	h := redirectHandler(cfg)
	req := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/", nil)
	req.RemoteAddr = "192.168.0.33:52100"
	req.Host = "attacker.example"
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "attacker.example") {
		t.Fatalf("spoofed Host leaked into the redirect: %s", loc)
	}
	if rec.Code != http.StatusPermanentRedirect && rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}

func TestBrowserHTTPSRedirectDisabledPaths(t *testing.T) {
	cases := map[string]config.Config{
		"https off":     {HTTPSEnabled: false, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: true},
		"redirect off":  {HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: false},
		"both off":      {HTTPSEnabled: false, RedirectHTTPS: false},
		"no https addr": {HTTPSEnabled: true, HTTPSAddr: "", RedirectHTTPS: true},
	}
	for name, cfg := range cases {
		h := redirectHandler(cfg)
		req := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/", nil)
		req.RemoteAddr = "192.168.0.33:52100"
		req.Host = "192.168.0.16:8080"
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected passthrough, got %d", name, rec.Code)
		}
	}
}

func TestBrowserHTTPSRedirectDropsStandardHTTPSPPort(t *testing.T) {
	cfg := config.Config{HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:443", RedirectHTTPS: true}
	req := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/settings", nil)
	req.RemoteAddr = "192.168.0.33:52100"
	req.Host = "192.168.0.16:8080"
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	redirectHandler(cfg).ServeHTTP(rec, req)
	if rec.Code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want 308", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "https://192.168.0.16/settings") {
		t.Fatalf("location = %q, must omit the default https port", loc)
	}
}

func TestBrowserHTTPSRedirectSkipsNonHTMLAccept(t *testing.T) {
	cfg := config.Config{HTTPSEnabled: true, HTTPSAddr: "0.0.0.0:8443", RedirectHTTPS: true}
	h := redirectHandler(cfg)
	for _, accept := range []string{"*/*", "", "image/webp", "application/json"} {
		req := httptest.NewRequest(http.MethodGet, "http://192.168.0.16:8080/cover.png", nil)
		req.RemoteAddr = "192.168.0.33:52100"
		req.Header.Set("Accept", accept)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("accept %q must not redirect, got %d", accept, rec.Code)
		}
	}
}
