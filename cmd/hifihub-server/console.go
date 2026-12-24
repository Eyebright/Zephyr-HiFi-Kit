package main

// Console transports. A headless server has no local browser, yet the
// administrator context deliberately only accepts HTTPS or loopback. These two
// listeners are what makes management possible there: an encrypted console for a
// browser on another machine, and an owner-only control socket for the CLI, where
// the filesystem permission is the credential instead of a password on a network.

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/config"
	"hifihub/server/internal/secure"
	"hifihub/zat"
	"hifihub/zat/mdns"
)

type consoleTLS struct {
	srv  *http.Server
	ln   net.Listener
	cert *secure.Certificate
}

// openConsoleTLS binds the encrypted console endpoint. The leaf is created on
// first boot and reused, so the fingerprint an operator verifies once stays
// valid across restarts.
func openConsoleTLS(cfg config.Config, h http.Handler) (*consoleTLS, error) {
	if !cfg.HTTPSEnabled {
		return nil, nil
	}
	if strings.TrimSpace(cfg.HTTPSAddr) == "" {
		return nil, errors.New("https enabled without a listen address")
	}
	cert, err := consoleCertificate(cfg)
	if err != nil {
		return nil, err
	}
	tlsCfg := secure.TLSConfig()
	tlsCfg.Certificates = []tls.Certificate{cert.TLS}
	ln, err := net.Listen("tcp", cfg.HTTPSAddr)
	if err != nil {
		return nil, err
	}
	return &consoleTLS{
		srv:  &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, TLSConfig: tlsCfg},
		ln:   ln,
		cert: cert,
	}, nil
}

func (c *consoleTLS) serve() error {
	// An empty file pair is deliberate: the certificate already sits in TLSConfig,
	// which is also how an operator-supplied LAN CA pair reaches the listener.
	return c.srv.ServeTLS(c.ln, "", "")
}

func (c *consoleTLS) shutdown(ctx context.Context) error { return c.srv.Shutdown(ctx) }

// zatTLSCertificate is the leaf the ZAT source presents after sniffing a TLS
// ClientHello. Nothing is generated when the policy is off, which keeps a
// plaintext-only install byte-for-byte on the old path. The console is a TLS
// listener even when HIFIHUB_HTTPS is disabled, so the leaf is loaded from its own
// cache rather than from the console handle.
func zatTLSCertificate(cfg config.Config) (*secure.Certificate, error) {
	if cfg.ZATTLS == zat.TLSOff {
		return nil, nil
	}
	return consoleCertificate(cfg)
}

// consoleCertificate prefers an operator-issued pair because that is the only way
// to avoid a certificate warning entirely. A bad path or PEM falls back to the
// instance leaf rather than leaving a listener without TLS.
func consoleCertificate(cfg config.Config) (*secure.Certificate, error) {
	if strings.TrimSpace(cfg.ProvidedCert) != "" && strings.TrimSpace(cfg.ProvidedKey) != "" {
		cert, err := secure.LoadUserCertificate(cfg.ProvidedCert, cfg.ProvidedKey)
		if err == nil {
			return cert, nil
		}
		slog.Warn("configured TLS pair unusable, using the instance leaf certificate", "cert", cfg.ProvidedCert, "err", err)
	}
	return secure.LoadOrGenerate(cfg.DataDir, hostDNSNames(cfg), secure.LANAddresses(), time.Now())
}

// hostDNSNames keeps the machine hostname in the SAN set so the address a user
// copies from an ssh banner works without a name-mismatch warning, and adds the
// ".local" name the mDNS advertisement publishes this host under.
//
// Both names come from one configured value because they must describe the same
// host: a phone that reads <host>.local out of a multicast answer still checks that
// name against the leaf it is handed, so a SAN that disagrees with the advertisement
// turns a working discovery into a certificate warning. Adding a name only grows the
// set, and a reissue reuses the stored key, so terminals keep their SPKI pin.
func hostDNSNames(cfg config.Config) []string {
	name := cfg.MDNSHostname
	if name == "" || !validDNSName(name) {
		return nil
	}
	out := []string{name}
	// A label cannot carry a dot, so an FQDN hostname is published with hyphens and
	// the local name has to follow the same rule the responder applies.
	local := strings.ReplaceAll(name, ".", "-") + "." + mdns.Domain
	if local != name && validDNSName(local) {
		out = append(out, local)
	}
	return out
}

func validDNSName(name string) bool {
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			alnum := ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9'
			if !alnum && (ch != '-' || i == 0 || i == len(label)-1) {
				return false
			}
		}
	}
	return true
}

// consoleEndpoints lists the https URLs a browser can actually reach, which is
// what makes a first headless boot self-explanatory in the journal.
func consoleEndpoints(cfg config.Config) []string {
	_, port, err := net.SplitHostPort(cfg.HTTPSAddr)
	if err != nil {
		return nil
	}
	names := []string{"localhost"}
	for _, ip := range secure.LANAddresses() {
		names = append(names, ip.String())
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if port == "443" {
			out = append(out, "https://"+n)
			continue
		}
		out = append(out, "https://"+net.JoinHostPort(n, port))
	}
	return out
}

type controlSocket struct {
	srv  *http.Server
	ln   net.Listener
	path string
}

// openControlSocket serves the same handler on a Unix-domain socket. Nothing
// reaches it across the network: on POSIX the file mode is the credential, so the
// CLI authenticates as the operating system user rather than with a token that
// could be read off a wire or left in a log. On Windows the emulated socket has no
// portable mode, and the guarantee reduces to "same host" - the same bar the
// loopback console already applies.
func openControlSocket(cfg config.Config, h http.Handler) (*controlSocket, error) {
	path := strings.TrimSpace(cfg.ControlSocket)
	if path == "" {
		return nil, errors.New("control socket path not configured")
	}
	if probe, err := net.DialTimeout("unix", path, 300*time.Millisecond); err == nil {
		probe.Close()
		// Stealing a live socket would silently move the management channel of a
		// running instance; two servers must never share one data directory.
		return nil, fmt.Errorf("another server instance is already using %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(path); err != nil {
		return nil, err
	}
	// The mode has to be right at creation: a chmod after bind leaves a window in
	// which another local user could already have opened the socket.
	restore := restrictSocket(path)
	ln, err := net.Listen("unix", path)
	restore()
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		os.RemoveAll(path)
		return nil, err
	}
	return &controlSocket{srv: &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}, ln: ln, path: path}, nil
}

func (c *controlSocket) serve() error { return c.srv.Serve(loopbackListener{c.ln}) }

func (c *controlSocket) shutdown(ctx context.Context) error {
	err := c.srv.Shutdown(ctx)
	_ = c.ln.Close()
	// Only remove our own socket: a failed bind must not delete whatever a
	// different instance owns at that path.
	_ = os.RemoveAll(c.path)
	return err
}

// loopbackListener relabels socket peers as a loopback TCP peer. The
// administrator gate accepts loopback on its original terms, and a process that
// could open this file was already on this host as the owning user.
type loopbackListener struct{ net.Listener }

func (l loopbackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return loopbackConn{c}, nil
}

type loopbackConn struct{ net.Conn }

func (loopbackConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
}
