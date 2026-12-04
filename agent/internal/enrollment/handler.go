package enrollment

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"hifihub/zat"
	wire "hifihub/zat/enrollment"
)

const MaxClaimBody = 8192

// ErrRegistered is deliberately shared with the core's serialized registration gate.
var ErrRegistered = errors.New("agent already registered")

// Handler uses an exact-path switch, not ServeMux: malformed paths never redirect
// a credential-bearing claim. It does not perform any outbound HTTP requests.
func Handler(probe wire.Probe, registered func() bool, claim func(wire.Claim) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch r.URL.Path {
		case wire.ProbePath:
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if registered() {
				http.Error(w, "agent already registered", http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(probe)
		case wire.ClaimPath:
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", http.MethodPost)
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			// Presence matters, including an empty or "null" Origin. No CORS headers
			// are served, and preflights cannot pass the method check above.
			for key := range r.Header {
				if strings.EqualFold(key, "Origin") {
					http.Error(w, "browser claims forbidden", http.StatusForbidden)
					return
				}
			}
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, MaxClaimBody)
			defer r.Body.Close()
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			var req wire.Claim
			if err := dec.Decode(&req); err != nil {
				badBody(w, err)
				return
			}
			if err := dec.Decode(new(any)); err != io.EOF {
				badBody(w, err)
				return
			}
			if req.Metadata != probe.Metadata || req.Metadata.Validate() != nil || ValidateClaim(req, r.RemoteAddr) != nil {
				http.Error(w, "invalid claim", http.StatusBadRequest)
				return
			}
			// Do not reject Registered here: the gate permits exactly one accepted
			// claim to be retried after a lost response, but never a token identity.
			if err := claim(req); err != nil {
				if errors.Is(err, ErrRegistered) {
					http.Error(w, "agent already registered", http.StatusConflict)
				} else {
					http.Error(w, "claim could not be persisted", http.StatusInternalServerError)
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(struct {
				OK bool `json:"ok"`
			}{true})
		default:
			http.NotFound(w, r)
		}
	})
}

func badBody(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		http.Error(w, "claim too large", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid claim body", http.StatusBadRequest)
}

// ValidateClaim accepts only bounded, unambiguous credentials and literal LAN
// endpoints belonging to the TCP peer. DNS, proxies and URL credentials are not
// enrollment authorities. Forwarded headers are intentionally ignored.
func ValidateClaim(c wire.Claim, remoteAddr string) error {
	invalid := errors.New("invalid enrollment claim")
	if !identifier(c.NodeID, 128) || len(c.Secret) < 16 || len(c.Secret) > 256 {
		return invalid
	}
	for _, ch := range c.Secret {
		if ch < 33 || ch > 126 {
			return invalid
		}
	}
	if len(c.ServerURL) > 2048 || len(c.ZATAddr) > 256 {
		return invalid
	}
	if c.ZATTLS != "" && c.ZATTLS != zat.TLSOff && c.ZATTLS != zat.TLSAuto && c.ZATTLS != zat.TLSRequire {
		return invalid
	}
	if c.ZATSPKI != "" {
		digest := strings.TrimPrefix(c.ZATSPKI, "sha256/")
		b, err := base64.StdEncoding.DecodeString(digest)
		if !strings.HasPrefix(c.ZATSPKI, "sha256/") || err != nil || len(b) != 32 || base64.StdEncoding.EncodeToString(b) != digest {
			return invalid
		}
	}
	remoteHost, remotePort, err := net.SplitHostPort(remoteAddr)
	if err != nil || !validPort(remotePort) {
		return invalid
	}
	peer, ok := localLiteral(remoteHost)
	if !ok {
		return invalid
	}
	u, err := url.Parse(c.ServerURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" ||
		u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.ContainsAny(c.ServerURL, "?#\\") {
		return invalid
	}
	host, ok := localLiteral(u.Hostname())
	if !ok || host != peer {
		return invalid
	}
	// Reject explicit empty/invalid ports as well as extra host syntax.
	if u.Host != u.Hostname() && u.Host != "["+u.Hostname()+"]" {
		h, p, err := net.SplitHostPort(u.Host)
		if err != nil || h != u.Hostname() || !validPort(p) {
			return invalid
		}
	}
	zh, zp, err := net.SplitHostPort(c.ZATAddr)
	if err != nil || !validPort(zp) {
		return invalid
	}
	zip, ok := localLiteral(zh)
	if !ok || zip != peer {
		return invalid
	}
	return nil
}

func identifier(s string, limit int) bool {
	if s == "" || len(s) > limit {
		return false
	}
	for _, ch := range s {
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}

func localLiteral(host string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	return ip, !ip.IsUnspecified() && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func validPort(p string) bool {
	if p == "" || len(p) > 5 {
		return false
	}
	for _, ch := range p {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(p)
	return err == nil && n > 0 && n <= 65535
}
