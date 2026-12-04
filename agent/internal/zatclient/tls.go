package zatclient

// The sink dials out, so it decides the transport before a single protocol byte is
// exchanged: a TLS record is what the source sniffs to tell the two paths apart.
// A self-signed LAN leaf has no CA path a terminal could validate, so trust comes
// from the pinned SubjectPublicKeyInfo instead of the chain.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"net"
	"time"

	"hifihub/zat"
)

const (
	// tlsHandshakeTimeout bounds a handshake the terminal cannot walk away from.
	tlsHandshakeTimeout = 10 * time.Second
	// tlsProbeTimeout bounds the opportunistic attempt: a source that does not
	// speak TLS is expected to refuse outright, and a network that swallows the
	// ClientHello must not stall playback for ten seconds before the plaintext
	// retry happens.
	tlsProbeTimeout = 2 * time.Second
)

// errPinMismatch marks the one TLS failure that must never downgrade: the source
// completed a handshake with a key nobody pinned. Everything else is a source that
// simply does not speak TLS, which "auto" is allowed to work around.
var errPinMismatch = errors.New("pinned key mismatch")

// WithTLS sets the transport policy ("off", "auto", "require"), the SPKI pin the
// source's certificate must match, and a callback that records the peer's pin after
// the first unpinned handshake so trust-on-first-use survives a restart.
// An empty policy is off: a terminal upgraded from a state file written before TLS
// existed keeps exactly the behaviour it had.
func (c *Client) WithTLS(policy, pin string, onPin func(string)) *Client {
	c.mu.Lock()
	c.tlsPolicy = zat.TLSMode(policy, zat.TLSOff)
	c.tlsPin = zat.CanonicalPin(pin)
	c.mu.Unlock()
	c.onPin = onPin
	return c
}

// SetTLS adopts a policy and key the server advertised for the endpoint this client
// already points at. A live session keeps the transport it negotiated: the change
// takes effect on the next dial, which is the boundary where switching is safe and
// where an in-progress playback cannot be broken.
func (c *Client) SetTLS(policy, pin string) {
	c.mu.Lock()
	if p := zat.TLSMode(policy, ""); p != "" {
		c.tlsPolicy = p
	}
	c.tlsPin = zat.CanonicalPin(pin)
	c.mu.Unlock()
}

// TLSPolicy reports the effective policy.
func (c *Client) TLSPolicy() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return zat.TLSMode(c.tlsPolicy, zat.TLSOff)
}

// TLSPin reports the key the terminal currently trusts ("" = unpinned).
func (c *Client) TLSPin() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tlsPin
}

// Transport reports the policy in force, the key that policy verifies against, and
// whether the session on the wire right now is encrypted. The three legitimately
// disagree: "auto" over a plaintext link means the source refused the handshake,
// which is a working state rather than a failure to report as one.
func (c *Client) Transport() (policy, pin string, encrypted bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.cur
	return zat.TLSMode(c.tlsPolicy, zat.TLSOff), c.tlsPin, s != nil && s.secure
}

// dial opens the transport the policy allows and reports whether it is encrypted.
// A failed TLS attempt costs a fresh connection rather than a reuse: the source
// reads the ClientHello as a malformed frame and drops that socket, so the plaintext
// retry has to re-dial to land on the untouched code path old terminals use.
func (c *Client) dial(ctx context.Context) (net.Conn, bool, error) {
	switch c.TLSPolicy() {
	case zat.TLSRequire:
		conn, err := c.dialTLS(ctx, tlsHandshakeTimeout)
		if err != nil {
			return nil, false, err
		}
		return conn, true, nil
	case zat.TLSAuto:
		// The probe window covers the TCP connect as well: a source that is gone
		// (or a firewall that drops the SYN) must not cost the full dial timeout
		// before the plaintext retry runs.
		probeCtx, cancel := context.WithTimeout(ctx, tlsProbeTimeout)
		conn, err := c.dialTLS(probeCtx, tlsProbeTimeout)
		cancel()
		if err == nil {
			return conn, true, nil
		}
		if errors.Is(err, errPinMismatch) {
			return nil, false, err
		}
		log.Printf("zat client: source %s did not take a TLS handshake, continuing in plaintext: %v", c.addr, err)
		plain, perr := c.dialPlain(ctx)
		if perr != nil {
			return nil, false, perr
		}
		return plain, false, nil
	default:
		plain, err := c.dialPlain(ctx)
		return plain, false, err
	}
}

func (c *Client) dialPlain(ctx context.Context) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", c.addr, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	return conn, nil
}

func (c *Client) dialTLS(ctx context.Context, timeout time.Duration) (net.Conn, error) {
	conn, err := c.dialPlain(ctx)
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(c.addr)
	if err != nil {
		host = c.addr
	}
	tc := tls.Client(conn, c.tlsConfig(host))
	_ = tc.SetDeadline(time.Now().Add(timeout))
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		if errors.Is(err, errPinMismatch) {
			return nil, fmt.Errorf("%w: refusing to trust a different key on %s", errPinMismatch, c.addr)
		}
		return nil, fmt.Errorf("tls handshake with %s: %w", c.addr, err)
	}
	// The caller arms the HELLO window; a handshake deadline left in place would
	// kill an idle keepalive connection.
	_ = tc.SetDeadline(time.Time{})
	c.recordPin(tc)
	return tc, nil
}

func (c *Client) tlsConfig(host string) *tls.Config {
	want := c.TLSPin()
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		ServerName: host,
		// Chain validation cannot be the trust test here: the leaf is per-host and
		// self-signed, or issued by a LAN CA no terminal ships in its trust store.
		// VerifyPeerCertificate is where the decision actually happens.
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error { return pinAcceptable(raw, want) },
	}
}

// pinAcceptable runs inside the handshake, before a single audio byte is trusted.
// An unpinned terminal accepts any key (trust-on-first-use); once a pin exists the
// peer must present it, and nothing short of that key is negotiable.
func pinAcceptable(raw [][]byte, want string) error {
	if want == "" {
		return nil
	}
	for _, der := range raw {
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		if zat.SPKIPin(leaf.RawSubjectPublicKeyInfo) == want {
			return nil
		}
	}
	return fmt.Errorf("%w: expected %s", errPinMismatch, want)
}

// recordPin stores the observed leaf key the first time a session is encrypted with
// nothing pinned. Later handshakes are then compared against it, which is what turns
// opportunistic encryption into a detectable downgrade.
func (c *Client) recordPin(tc *tls.Conn) {
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return
	}
	pin := zat.SPKIPin(certs[0].RawSubjectPublicKeyInfo)
	c.mu.Lock()
	first := c.tlsPin == ""
	if first {
		c.tlsPin = pin
	}
	c.mu.Unlock()
	if first && c.onPin != nil {
		c.onPin(pin)
	}
}
