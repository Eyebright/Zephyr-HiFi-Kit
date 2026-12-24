package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/config"
	"hifihub/zat/mdns"
)

// closeSocket stops the channel and proves the inode is left clean, which is what
// lets the next boot bind the same path instead of refusing to start.
func closeSocket(t *testing.T, sock *controlSocket) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := sock.shutdown(ctx); err != nil {
		t.Errorf("control socket shutdown: %v", err)
	}
	if _, err := os.Stat(sock.path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket file left behind after shutdown: %v", err)
	}
}

func TestControlSocketServesHandlerAsLoopback(t *testing.T) {
	cfg := configWithSocket(filepath.Join(t.TempDir(), "admin.sock"))
	var remote, host string
	sock, err := openControlSocket(cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remote, host = r.RemoteAddr, r.Host
		fmt.Fprint(w, "ok")
	}))
	if err != nil {
		t.Skipf("unix sockets unavailable here: %v", err)
	}
	go sock.serve()

	info, err := os.Stat(sock.path)
	if err != nil {
		closeSocket(t, sock)
		t.Fatalf("stat socket: %v", err)
	}
	// Windows emulates AF_UNIX and reports a fixed mode, so the permission anchor
	// there is the NTFS ACL on the data directory instead.
	if runtime.GOOS != "windows" {
		if p := info.Mode().Perm(); p&0o077 != 0 {
			t.Fatalf("socket mode = %o, must not be reachable by group or world", p)
		}
	}

	// DisableKeepAlives matters: a pooled connection would keep Shutdown waiting.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock.path)
	}}}
	resp, err := client.Get("http://localhost/api/v1/settings/session")
	if err != nil {
		closeSocket(t, sock)
		t.Fatalf("control socket request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("body = %q", body)
	}
	// The administrator gate trusts loopback, so the socket has to present itself as
	// an on-host peer rather than a filesystem path that parses as no address.
	if !strings.HasPrefix(remote, "127.0.0.1:") {
		t.Fatalf("remote addr = %q, want a loopback peer", remote)
	}
	if host != "localhost" {
		t.Fatalf("host = %q", host)
	}
	closeSocket(t, sock)
}

func TestControlSocketRefusesToStealALiveChannel(t *testing.T) {
	sock, err := openControlSocket(configWithSocket(filepath.Join(t.TempDir(), "admin.sock")), http.NotFoundHandler())
	if err != nil {
		t.Skipf("unix sockets unavailable here: %v", err)
	}
	// A second instance sharing the data directory would move the management
	// channel out from under the first one, so it must fail instead of unlinking.
	if _, err := openControlSocket(configWithSocket(sock.path), http.NotFoundHandler()); err == nil {
		t.Fatal("second control socket bind must be refused while one is live")
	}
	closeSocket(t, sock)
}

func TestConsoleEndpointsOmitsStandardPort(t *testing.T) {
	cfg := configWithSocket("")
	cfg.HTTPSAddr = "0.0.0.0:443"
	for _, u := range consoleEndpoints(cfg) {
		if strings.Contains(u, ":443") {
			t.Fatalf("endpoint %q must not carry the default https port", u)
		}
	}
	cfg.HTTPSAddr = "0.0.0.0:8443"
	var loopback bool
	for _, u := range consoleEndpoints(cfg) {
		if !strings.Contains(u, ":8443") {
			t.Fatalf("endpoint %q must carry the console port", u)
		}
		loopback = loopback || strings.HasPrefix(u, "https://localhost:")
	}
	if !loopback {
		t.Fatal("loopback console URL must always be offered")
	}
}

func TestOpenConsoleTLSUsesGeneratedLeaf(t *testing.T) {
	dir := t.TempDir()
	if _, err := os.Stat(filepath.Join(dir, "tls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no certificate should exist before the first boot: %v", err)
	}
	cfg := configWithSocket("")
	cfg.DataDir = dir
	cfg.HTTPSAddr = "127.0.0.1:0"
	console, err := openConsoleTLS(cfg, http.NotFoundHandler())
	if err != nil {
		t.Fatalf("open console tls: %v", err)
	}
	if console == nil {
		t.Fatal("https-enabled config must open a console listener")
	}
	go console.serve()
	defer console.ln.Close()
	if console.cert == nil || console.cert.Fingerprint == "" || console.cert.Source != "generated" {
		t.Fatalf("certificate = %+v", console.cert)
	}
	for _, file := range []string{"console.pem", "console.key"} {
		if _, err := os.Stat(filepath.Join(dir, "tls", file)); err != nil {
			t.Fatalf("leaf material %s not persisted: %v", file, err)
		}
	}
	// The handshake proves the two things that are easy to get wrong: an empty
	// ServeTLS file pair still works because the leaf sits in TLSConfig, and the
	// self-signed leaf verifies for localhost - which is what a user trusts on a
	// phone by installing this one certificate.
	pool := x509.NewCertPool()
	pool.AddCert(console.cert.TLS.Leaf)
	conn, err := tls.Dial("tcp", console.ln.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "localhost"})
	if err != nil {
		t.Fatalf("tls handshake: %v", err)
	}
	defer conn.Close()
	if got := conn.ConnectionState().PeerCertificates[0].Subject.CommonName; got != "Zephyr HiFi Kit" {
		t.Fatalf("served common name = %q", got)
	}
}

func TestValidDNSNameRejectsUnusableHostnames(t *testing.T) {
	for _, name := range []string{"localhost", "hifi-nas", "nas.local", "a1"} {
		if !validDNSName(name) {
			t.Fatalf("%q should be a valid dns name", name)
		}
	}
	for _, name := range []string{"", "-lead", "trail-", "under_score", "two..dots", "with space", strings.Repeat("a", 64)} {
		if validDNSName(name) {
			t.Fatalf("%q must be rejected before it reaches the SAN set", name)
		}
	}
}

// The ".local" SAN must be exactly the name the responder publishes, or a phone that
// resolved the multicast answer still gets a TLS warning: the responder sanitizes
// dots into hyphens before appending ".local", and the certificate has to agree.
func TestHostDNSNamesMirrorsTheMDNSHostLabel(t *testing.T) {
	cases := []struct {
		hostname string
		want     []string
	}{
		{"hifi-pi", []string{"hifi-pi", "hifi-pi.local"}},
		{"nas.example.com", []string{"nas.example.com", "nas-example-com.local"}},
		// A user who types the .local form still gets the sanitized name the
		// responder publishes, alongside the literal one they configured.
		{"hifi-pi.local", []string{"hifi-pi.local", "hifi-pi-local.local"}},
		{"", nil},
		{"-lead", nil},
		{"two..dots", nil},
	}
	for _, tc := range cases {
		got := hostDNSNames(config.Config{MDNSHostname: tc.hostname})
		if len(got) != len(tc.want) {
			t.Fatalf("hostDNSNames(%q) = %v, want %v", tc.hostname, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("hostDNSNames(%q) = %v, want %v", tc.hostname, got, tc.want)
			}
		}
		for _, name := range got {
			if name == tc.hostname || !strings.HasSuffix(name, "."+mdns.Domain) {
				continue
			}
			label := strings.TrimSuffix(name, "."+mdns.Domain)
			if mdns.SanitizeInstance(tc.hostname) != label {
				t.Fatalf("local SAN %q is not the name the responder would publish for %q", name, tc.hostname)
			}
		}
	}
}

func configWithSocket(path string) config.Config {
	return config.Config{ListenAddr: "127.0.0.1:0", HTTPSEnabled: true, HTTPSAddr: "127.0.0.1:8443", RedirectHTTPS: true, ControlSocket: path}
}

func TestConfigNodeAuthDefaults(t *testing.T) {
	t.Setenv("HIFIHUB_DATA_DIR", t.TempDir())
	for _, value := range []string{"", "true", "1", "invalid"} {
		t.Setenv("HIFIHUB_NODE_AUTH", value)
		if config.Load().NodeAuthGrace {
			t.Fatalf("node auth must be enforced for %q", value)
		}
	}
	for _, value := range []string{"false", "0"} {
		t.Setenv("HIFIHUB_NODE_AUTH", value)
		if !config.Load().NodeAuthGrace {
			t.Fatalf("explicit %q must allow legacy grace", value)
		}
	}
}

func TestConfigTLSDefaults(t *testing.T) {
	t.Setenv("HIFIHUB_LISTEN", "127.0.0.1:9000")
	t.Setenv("HIFIHUB_DATA_DIR", filepath.Join(t.TempDir(), "data"))
	cfg := config.Load()
	if !cfg.HTTPSEnabled {
		t.Fatal("the console needs TLS by default")
	}
	if cfg.HTTPSAddr != "127.0.0.1:8443" {
		t.Fatalf("https addr = %q, must mirror the cleartext bind host", cfg.HTTPSAddr)
	}
	// The TLS listener comes up, but nothing is pushed onto it: an untrusted
	// self-signed leaf is a dead end on phones, so cleartext stays usable unless
	// the operator asks for the jump.
	if cfg.RedirectHTTPS {
		t.Fatal("browser navigation must not be forced to https by default")
	}
	if !cfg.AdminAllowHTTP {
		t.Fatal("management must answer a private-network request over cleartext by default")
	}
	if cfg.PlayPairing {
		t.Fatal("per-device pairing must be opt-in for a home LAN")
	}
	if !strings.HasSuffix(cfg.ControlSocket, "admin.sock") {
		t.Fatalf("control socket = %q", cfg.ControlSocket)
	}
	t.Setenv("HIFIHUB_HTTPS_REDIRECT", "true")
	t.Setenv("HIFIHUB_PLAY_PAIRING", "true")
	t.Setenv("HIFIHUB_ADMIN_ALLOW_HTTP", "false")
	hardened := config.Load()
	if !hardened.RedirectHTTPS {
		t.Fatal("HIFIHUB_HTTPS_REDIRECT=true must still move browsers to https")
	}
	if !hardened.PlayPairing {
		t.Fatal("HIFIHUB_PLAY_PAIRING=true must re-enable the pairing gate")
	}
	if hardened.AdminAllowHTTP {
		t.Fatal("HIFIHUB_ADMIN_ALLOW_HTTP=false must return management to https-or-loopback")
	}
}
