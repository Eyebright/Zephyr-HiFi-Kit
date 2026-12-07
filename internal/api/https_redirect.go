package api

import (
	"hifihub/server/internal/config"
	"hifihub/server/internal/secure"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// BrowserHTTPSRedirectLive sends only browser document requests to the TLS listener.
//
// The narrow rule matters: terminals post JSON and pull artifact packages over
// cleartext and cannot be asked to trust an instance leaf, so they must keep
// working on the plain port. A console page, once loaded from https://..., makes
// every API call to that same origin, so redirecting the navigation is enough to
// move the whole browser session onto TLS without touching machine traffic.
//
// Loopback is exempt because the administrator context already trusts it, and a
// redirect there would break the documented 127.0.0.1 workflow.
//
// The switch is read per request rather than closed over at construction, so the
// console can turn it on and off without a restart. The boot-time gate stays inside:
// enabling the switch with no usable TLS listener is refused by the settings endpoint
// and, defensively, does nothing here.
func BrowserHTTPSRedirectLive(cfg config.Config, enabled func() bool) func(http.Handler) http.Handler {
	// An empty listen address means no TLS listener is actually open, so sending a
	// browser there would only produce a connection error.
	live := func() bool {
		return cfg.HTTPSEnabled && strings.TrimSpace(cfg.HTTPSAddr) != "" && enabled != nil && enabled()
	}
	if !cfg.HTTPSEnabled || strings.TrimSpace(cfg.HTTPSAddr) == "" {
		return func(next http.Handler) http.Handler { return next }
	}
	httpsHostPort := func(r *http.Request) string {
		_, port, err := net.SplitHostPort(cfg.HTTPSAddr)
		if err != nil || port == "" {
			return ""
		}
		name := trustedFrontHost(r)
		if name == "" {
			return ""
		}
		if port == "443" {
			return name
		}
		return net.JoinHostPort(name, port)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !live() || settingsLocalRequest(r) || !browserNavigation(r) {
				next.ServeHTTP(w, r)
				return
			}
			target := httpsHostPort(r)
			if target == "" {
				next.ServeHTTP(w, r)
				return
			}
			u := &url.URL{Scheme: "https", Host: target, Path: r.URL.Path, RawPath: r.URL.EscapedPath()}
			if r.URL.RawQuery != "" {
				u.RawQuery = r.URL.RawQuery
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Vary", "Accept")
			http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
		})
	}
}

func browserNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	accept := r.Header.Get("Accept")
	if accept == "" {
		return false
	}
	first := accept
	if comma := strings.Index(accept, ","); comma > 0 {
		first = accept[:comma]
	}
	return strings.Contains(first, "text/html") || strings.Contains(first, "application/xhtml+xml")
}

// trustedFrontHost keeps the Location header inside addresses this host actually
// answers on. A spoofed Host must not turn the redirect into a hop to somewhere
// else, so a name we cannot resolve locally falls back to an interface address.
func trustedFrontHost(r *http.Request) string {
	host := hostOnly(r.Host)
	if host == "localhost" || net.ParseIP(host) != nil {
		return host
	}
	lan := secure.LANAddresses()
	for _, ip := range lan {
		if ip.To4() != nil {
			return ip.String()
		}
	}
	if len(lan) > 0 {
		return lan[0].String()
	}
	return ""
}

func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}
