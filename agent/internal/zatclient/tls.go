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

// errPinnedNoFallback marks the refused downgrade of a terminal that holds a pin:
// the pin is proof the source once spoke TLS, so a failed handshake is an outage or
// an attack (a blocked TLS port forces the old plaintext path), never an old server.
var errPinnedNoFallback = errors.New("pinned source refused tls, plaintext downgrade blocked")

// errDialFailed marks a connection-level failure to reach the source (no socket was
// ever established). The reconnect loop uses it to tell "the address is not reachable"
// apart from a session that connected and later dropped, so a hot endpoint switch that
// lands on a dead address can fall back to a full restart after enough tries.
var errDialFailed = errors.New("zat dial failed")

// WithTLS sets the transport policy ("off", "auto", "require"), the SPKI pin the
// source's certificate must match, and a callback that records the peer's pin after
// the first unpinned handshake so trust-on-first-use survives a restart.
// An empty policy is off: a terminal upgraded from a state file written before TLS
// existed keeps exactly the behaviour it had.
func (c *Client) WithTLS(policy, pin string, onPin func(string)) *Client {
	c.mu.Lock()
	c.tlsPolicy = zat.TLSMode(policy, zat.TLSOff)
	c.tlsPin = zat.CanonicalPin(pin)
	c.onPin = onPin
	c.endpointGeneration++
	c.mu.Unlock()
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
	c.endpointGeneration++
	c.mu.Unlock()
}

// SetEndpoint atomically replaces the address, transport and endpoint-specific
// pin persistence callback. Enrollment calls this before publishing credentials.
// Like SetTLS, an established audio session is not interrupted.
func (c *Client) SetEndpoint(addr, policy, pin string, onPin func(string)) {
	c.mu.Lock()
	c.addr, c.tlsPolicy, c.tlsPin = addr, zat.TLSMode(policy, zat.TLSOff), zat.CanonicalPin(pin)
	c.onPin = onPin
	c.endpointGeneration++
	c.mu.Unlock()
}

// Endpoint returns a consistent snapshot of the next dial's endpoint.
func (c *Client) Endpoint() (addr, policy, pin string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addr, zat.TLSMode(c.tlsPolicy, zat.TLSOff), c.tlsPin
}

type dialEndpoint struct {
	addr, policy, pin string
	generation        uint64
	onPin             func(string)
}

func (c *Client) dialEndpoint() dialEndpoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	return dialEndpoint{c.addr, zat.TLSMode(c.tlsPolicy, zat.TLSOff), c.tlsPin, c.endpointGeneration, c.onPin}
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
	ep := c.dialEndpoint()
	conn, secure, err := c.dialAt(ctx, ep)
	if err != nil {
		return nil, false, err
	}
	c.mu.Lock()
	current := c.endpointGeneration == ep.generation
	c.mu.Unlock()
	if !current {
		conn.Close()
		return nil, false, errors.New("ZAT endpoint changed during dial")
	}
	return conn, secure, nil
}

func (c *Client) dialAt(ctx context.Context, ep dialEndpoint) (net.Conn, bool, error) {
	switch ep.policy {
	case zat.TLSRequire:
		conn, err := c.dialTLS(ctx, tlsHandshakeTimeout, ep)
		if err != nil {
			return nil, false, err
		}
		return conn, true, nil
	case zat.TLSAuto:
		// The probe window covers the TCP connect as well: a source that is gone
		// (or a firewall that drops the SYN) must not cost the full dial timeout
		// before the plaintext retry runs.
		probeCtx, cancel := context.WithTimeout(ctx, tlsProbeTimeout)
		conn, err := c.dialTLS(probeCtx, tlsProbeTimeout, ep)
		cancel()
		if err == nil {
			return conn, true, nil
		}
		if errors.Is(err, errPinMismatch) {
			return nil, false, err
		}
		// A held pin proves this source once completed a TLS handshake, so a probe
		// timeout or handshake failure is a downgrade to refuse, not to work around:
		// an attacker who blocks the TLS port must not inherit a plaintext session.
		// Only the unpinned first contact (TOFU) may fall back.
		if ep.pin != "" {
			return nil, false, fmt.Errorf("%w: %s: %v", errPinnedNoFallback, ep.addr, err)
		}
		log.Printf("zat client: source %s did not take a TLS handshake, continuing in plaintext: %v", ep.addr, err)
		plain, perr := dialPlain(ctx, ep.addr)
		if perr != nil {
			return nil, false, perr
		}
		return plain, false, nil
	default:
		plain, err := dialPlain(ctx, ep.addr)
		return plain, false, err
	}
}

func dialPlain(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("dial %s: %w", addr, err)
		}
		return nil, fmt.Errorf("dial %s: %w: %v", addr, errDialFailed, err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	return conn, nil
}

func (c *Client) dialTLS(ctx context.Context, timeout time.Duration, ep dialEndpoint) (net.Conn, error) {
	conn, err := dialPlain(ctx, ep.addr)
	if err != nil {
		return nil, err
	}
	host, _, err := net.SplitHostPort(ep.addr)
	if err != nil {
		host = ep.addr
	}
	tc := tls.Client(conn, tlsConfig(host, ep.pin))
	_ = tc.SetDeadline(time.Now().Add(timeout))
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		if errors.Is(err, errPinMismatch) {
			return nil, fmt.Errorf("%w: refusing to trust a different key on %s", errPinMismatch, ep.addr)
		}
		return nil, fmt.Errorf("tls handshake with %s: %w", ep.addr, err)
	}
	// The caller arms the HELLO window; a handshake deadline left in place would
	// kill an idle keepalive connection.
	_ = tc.SetDeadline(time.Time{})
	c.recordPin(tc, ep)
	return tc, nil
}

func tlsConfig(host, want string) *tls.Config {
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
func (c *Client) recordPin(tc *tls.Conn, ep dialEndpoint) {
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return
	}
	pin := zat.SPKIPin(certs[0].RawSubjectPublicKeyInfo)
	c.mu.Lock()
	first := c.endpointGeneration == ep.generation && c.tlsPin == ""
	if first {
		c.tlsPin = pin
	}
	c.mu.Unlock()
	if first && ep.onPin != nil {
		ep.onPin(pin)
	}
}
