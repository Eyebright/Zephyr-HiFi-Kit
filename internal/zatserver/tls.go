package zatserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	"hifihub/server/internal/secure"
	"hifihub/zat"
)

// Transport policies are zat.TLSOff / zat.TLSAuto / zat.TLSRequire. The source
// cannot tell a TLS client from a plaintext one until it looks at the first bytes,
// so all three policies share the same sniffing step and only differ in what they
// refuse.
const (
	// sniffBytes is enough to classify both first messages: a TLS record starts
	// with content type 0x16 (handshake) and version 0x03xx, a ZAT frame starts
	// with the ASCII magic "ZAT1".
	sniffBytes = 4
	// sniffBufferSize holds a whole ClientHello (typically ~300-500 bytes) so the
	// handshake never has to go back to the socket for bytes already seen.
	sniffBufferSize = 4096
	// handshakeTimeout bounds the TLS exchange the way the HELLO deadline bounds
	// the plaintext one, so a half-open connection cannot pin a worker.
	handshakeTimeout = 10 * time.Second
)

// errPlaintextRefused marks the one rejection that deserves an ERROR frame on the
// wire: an old terminal must learn that the source went TLS-only rather than
// seeing a bare connection reset.
var errPlaintextRefused = errors.New("plaintext refused")

// tlsState is the server's prepared TLS material. config stays nil when TLS cannot
// be offered, and reason then says why in the log.
type tlsState struct {
	policy string
	config *tls.Config
	spki   string
	reason string
}

// WithTLS sets the transport policy and the leaf the handshake presents. The
// certificate is the platform's own (operator pair or the generated console leaf),
// so no second key material appears on the host. A nil certificate, or a policy of
// off, leaves the source exactly as it behaved before TLS existed.
func (s *Server) WithTLS(policy string, cert *secure.Certificate) *Server {
	s.tls = tlsState{policy: zat.TLSMode(policy, zat.TLSAuto)}
	if s.tls.policy == zat.TLSOff {
		s.tls.reason = "policy off"
		return s
	}
	if cert == nil || len(cert.TLS.Certificate) == 0 {
		s.tls.reason = "no certificate"
		return s
	}
	s.tls.spki = cert.SPKI()
	s.tls.config = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert.TLS},
	}
	return s
}

// TLSPolicy reports the effective policy.
func (s *Server) TLSPolicy() string {
	if s.tls.policy == "" {
		return zat.TLSAuto
	}
	return s.tls.policy
}

// TLSPin reports the SPKI pin of the presented leaf, empty when TLS is off.
func (s *Server) TLSPin() string { return s.tls.spki }

// upgrade classifies the connection from its first bytes and returns the stream the
// frames must be read from. That stream is a wrapper replaying the peeked header, so
// a caller must never read from the raw connection afterwards.
//
// Nothing about the ZAT framing changes: the same HELLO follows the handshake when
// the client is TLS-capable, which is what lets one source serve upgraded and
// legacy terminals at the same time.
func (s *Server) upgrade(ctx context.Context, conn net.Conn) (net.Conn, bool, error) {
	br := bufio.NewReaderSize(conn, sniffBufferSize)
	head, err := br.Peek(sniffBytes)
	if err != nil {
		return nil, false, fmt.Errorf("peek first bytes: %w", err)
	}
	if isTLSRecord(head) {
		plain, err := s.serveTLS(ctx, conn, br)
		if err != nil {
			return nil, false, err
		}
		return plain, true, nil
	}
	if bytes.HasPrefix(head, []byte(zat.Magic)) {
		if s.TLSPolicy() == zat.TLSRequire {
			// Consume the frame so unread HELLO bytes cannot reset the refusal response.
			if _, err := zat.ReadFrame(br); err != nil {
				return nil, false, fmt.Errorf("read plaintext frame before refusal: %w", err)
			}
			return nil, false, fmt.Errorf("%w: this source requires TLS", errPlaintextRefused)
		}
		return &peekedConn{Conn: conn, r: br}, false, nil
	}
	return nil, false, fmt.Errorf("unexpected first bytes % x", head)
}

func (s *Server) serveTLS(ctx context.Context, conn net.Conn, br *bufio.Reader) (net.Conn, error) {
	if s.tls.config == nil {
		reason := s.tls.reason
		if reason == "" {
			reason = "tls unavailable"
		}
		return nil, fmt.Errorf("tls client refused: %s", reason)
	}
	tc := tls.Server(&peekedConn{Conn: conn, r: br}, s.tls.config)
	if err := tc.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		_ = tc.Close()
		return nil, fmt.Errorf("handshake deadline: %w", err)
	}
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = tc.Close()
		return nil, fmt.Errorf("handshake: %w", err)
	}
	// The handshake window armed both directions, so release the write half before the
	// HELLO window starts: a plaintext session is bounded on reads only, and an endpoint
	// that stopped being writable seconds after connecting can play nothing at all.
	if err := tc.SetWriteDeadline(time.Time{}); err != nil {
		_ = tc.Close()
		return nil, fmt.Errorf("hello window: %w", err)
	}
	if err := tc.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		_ = tc.Close()
		return nil, fmt.Errorf("hello deadline: %w", err)
	}
	return tc, nil
}

func isTLSRecord(head []byte) bool {
	return len(head) >= 2 && head[0] == 0x16 && head[1] == 0x03
}

// The transport a node was last seen using, recorded for the console. These describe
// an observation, not a policy: the terminal's own off/auto/require setting stays on
// the terminal.
const (
	TransportEncrypted   = "tls"
	TransportPlaintext   = "plain"
	TransportUnsupported = "unsupported"
)

// ObservedTransport classifies a session that has just been authenticated. The
// encrypted case needs no cooperation from the peer: a tls.Conn on this side can only
// be the result of a finished handshake. The two plaintext cases do need the caps bit,
// because "this terminal chose plaintext" and "this terminal cannot do otherwise" are
// the same bytes on the wire and very different things to an operator.
func ObservedTransport(conn net.Conn, caps zat.Caps) string {
	if _, ok := conn.(*tls.Conn); ok {
		return TransportEncrypted
	}
	if caps.TLS {
		return TransportPlaintext
	}
	return TransportUnsupported
}

// TLSLabel renders what an operator wants to see in the connect log.
func TLSLabel(conn net.Conn) string {
	tc, ok := conn.(*tls.Conn)
	if !ok {
		return ""
	}
	st := tc.ConnectionState()
	switch st.Version {
	case tls.VersionTLS13:
		return "tls1.3"
	case tls.VersionTLS12:
		return "tls1.2"
	default:
		return fmt.Sprintf("tls%04x", st.Version)
	}
}

// peekedConn hands back the bytes the sniffer already consumed. net.Conn methods are
// promoted, so deadlines and address lookups still reach the socket; only Read is
// redirected through the buffered reader.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
