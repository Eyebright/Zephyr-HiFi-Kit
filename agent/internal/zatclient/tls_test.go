package zatclient

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/zat"
)

// testLeaf mints a throwaway self-signed leaf the way the server does, and returns it
// with the SPKI pin a terminal would have to be given.
func testLeaf(t *testing.T) (*tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: "zephyr-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pair.Leaf = leaf
	return &pair, zat.SPKIPin(leaf.RawSubjectPublicKeyInfo)
}

// testSource is the far end of one ZAT connection: it sniffs the first bytes exactly
// like the server does, upgrades only when it has a certificate, and records what
// reached it so a test can tell a handshake from a plaintext frame.
type testSource struct {
	t     *testing.T
	ln    net.Listener
	cert  *tls.Certificate
	mu    sync.Mutex
	heads [][]byte
	hello chan zat.Frame
}

func newTestSource(t *testing.T, cert *tls.Certificate) *testSource {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testSource{t: t, ln: ln, cert: cert, hello: make(chan zat.Frame, 4)}
	go s.acceptLoop()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *testSource) addr() string { return s.ln.Addr().String() }

func (s *testSource) acceptLoop() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serve(c)
	}
}

func (s *testSource) note(head []byte) {
	s.mu.Lock()
	s.heads = append(s.heads, head)
	s.mu.Unlock()
}

// sawTLS reports whether any connection opened with a TLS record header.
func (s *testSource) sawTLS() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.heads {
		if len(h) >= 2 && h[0] == 0x16 && h[1] == 0x03 {
			return true
		}
	}
	return false
}

// sawMagic reports whether any connection opened with the plaintext ZAT magic, which
// is what a downgrade to plaintext looks like from the source's side.
func (s *testSource) sawMagic() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.heads {
		if len(h) >= 4 && string(h[:4]) == zat.Magic {
			return true
		}
	}
	return false
}

func (s *testSource) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReaderSize(c, 4096)
	head, err := br.Peek(4)
	if err != nil {
		return
	}
	s.note(append([]byte(nil), head...))
	var wire net.Conn = &replayConn{Conn: c, r: br}
	if head[0] == 0x16 && head[1] == 0x03 {
		if s.cert == nil {
			return // an off source refuses the handshake, like the real one
		}
		tc := tls.Server(&replayConn{Conn: c, r: br}, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{*s.cert}})
		if err := tc.Handshake(); err != nil {
			return
		}
		wire = tc
	}
	fr, err := zat.ReadFrame(wire)
	if err != nil || fr.Type != zat.TypeHello {
		return
	}
	s.hello <- fr
	ack, err := zat.ControlFrame(zat.TypeHelloAck, 1, zat.HelloAck{ServerVersion: "zat-test", PrebufferMS: 200})
	if err != nil {
		return
	}
	_ = zat.WriteFrame(wire, ack)
	// Hold the session open until the client is done with it.
	_, _ = io.Copy(io.Discard, wire)
}

// replayConn hands the peeked prefix back, so the frame reader sees what the sniff
// consumed. The server module has its own copy; tests here cannot import it.
type replayConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *replayConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// helloWithin waits for a HELLO frame to reach the source.
func (s *testSource) helloWithin(t *testing.T, d time.Duration) (zat.Frame, bool) {
	t.Helper()
	select {
	case fr := <-s.hello:
		return fr, true
	case <-time.After(d):
		return zat.Frame{}, false
	}
}

func tlsClient(t *testing.T, addr, policy, pin string, onPin func(string)) *Client {
	t.Helper()
	c := New(addr, "test/0.1", func() (string, string) { return "n-1", "secret-1" },
		func() []zat.ALSADevice { return []zat.ALSADevice{{HW: "null"}} })
	c.WithPlayerFactory(func() player.Player { return &testPlayer{} })
	return c.WithTLS(policy, pin, onPin)
}

func TestOffDialsPlaintextOnly(t *testing.T) {
	src := newTestSource(t, nil)
	c := tlsClient(t, src.addr(), zat.TLSOff, "", nil)
	done := runClient(c)
	if _, ok := src.helloWithin(t, 3*time.Second); !ok {
		t.Fatal("no hello reached the source with policy off")
	}
	if src.sawTLS() {
		t.Fatal("policy off sent a tls handshake")
	}
	select {
	case err := <-done:
		t.Fatalf("connect ended early: %v", err)
	default:
	}
}

func TestAutoUpgradesAndRecordsPin(t *testing.T) {
	cert, want := testLeaf(t)
	src := newTestSource(t, cert)
	var mu sync.Mutex
	var recorded string
	c := tlsClient(t, src.addr(), zat.TLSAuto, "", func(pin string) {
		mu.Lock()
		recorded = pin
		mu.Unlock()
	})
	done := runClient(c)
	fr, ok := src.helloWithin(t, 5*time.Second)
	if !ok {
		t.Fatal("no hello reached the tls source")
	}
	if fr.Flags&zat.FlagTLS == 0 {
		t.Fatalf("frames on an encrypted session missing FlagTLS: flags=%#x", fr.Flags)
	}
	if !src.sawTLS() {
		t.Fatal("auto did not attempt a handshake")
	}
	mu.Lock()
	got := recorded
	mu.Unlock()
	if got != want {
		t.Fatalf("trust-on-first-use recorded %q, want %q", got, want)
	}
	if c.TLSPin() != want {
		t.Fatalf("client pin = %q, want %q", c.TLSPin(), want)
	}
	select {
	case err := <-done:
		t.Fatalf("connect ended early: %v", err)
	default:
	}
}

// TestAutoFallsBackWhenSourceHasNoTLS is the upgrade path for an old server: the
// refused handshake costs a reconnect, then playback works exactly as before.
func TestAutoFallsBackWhenSourceHasNoTLS(t *testing.T) {
	src := newTestSource(t, nil)
	pinned := false
	c := tlsClient(t, src.addr(), zat.TLSAuto, "", func(string) { pinned = true })
	done := runClient(c)
	if _, ok := src.helloWithin(t, 5*time.Second); !ok {
		select {
		case err := <-done:
			t.Fatalf("connect ended: %v", err)
		default:
			t.Fatal("auto never reached the plaintext source")
		}
	}
	if !src.sawTLS() {
		t.Fatal("auto did not try tls first")
	}
	if !src.sawMagic() {
		t.Fatal("auto did not retry in plaintext")
	}
	if pinned {
		t.Fatal("trust-on-first-use recorded a pin for a plaintext session")
	}
	if c.TLSPin() != "" {
		t.Fatalf("plaintext session left a pin: %q", c.TLSPin())
	}
}

// TestPinnedAutoRefusesPlaintextFallback is the V6/T14 close: a terminal holding a
// pin has proof the source once spoke TLS, so a blocked TLS port (probe timeout or
// refused handshake) must cost the connection instead of downgrading to plaintext.
func TestPinnedAutoRefusesPlaintextFallback(t *testing.T) {
	cases := []struct {
		name string
		// silent hosts accept TCP and never answer the ClientHello (probe
		// timeout); a cert-less source refuses the handshake outright.
		silent bool
	}{
		{"refusing source", false},
		{"silent source", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var addr string
			if tc.silent {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
				done := make(chan struct{})
				defer close(done)
				go func() {
					for {
						conn, err := ln.Accept()
						if err != nil {
							return
						}
						go func() { <-done; _ = conn.Close() }()
					}
				}()
				addr = ln.Addr().String()
			} else {
				src := newTestSource(t, nil)
				addr = src.addr()
			}
			// The pin never matches anything here: the point is that the fallback
			// is refused before pin validation is even reached.
			c := tlsClient(t, addr, zat.TLSAuto, "sha256/aaa", nil)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, _, err := c.dial(ctx)
			if err == nil {
				conn.Close()
				t.Fatal("pinned auto dial succeeded against a source without tls")
			}
			if !errors.Is(err, errPinnedNoFallback) {
				t.Fatalf("dial error = %v, want the refused-downgrade reason", err)
			}
		})
	}
}

// TestPinnedAutoRefusesPlaintextFallbackViaRun pins the same rule at the reconnect
// loop level: no plaintext ZAT magic may ever reach the source while a pin is held.
func TestPinnedAutoRefusesPlaintextFallbackViaRun(t *testing.T) {
	src := newTestSource(t, nil)
	c := tlsClient(t, src.addr(), zat.TLSAuto, "sha256/aaa", nil)
	done := runClient(c)
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, errPinnedNoFallback) {
			t.Fatalf("connect error = %v, want the refused-downgrade reason", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("pinned auto never gave up on the plaintext source")
	}
	if src.sawMagic() {
		t.Fatal("pinned terminal downgraded to plaintext")
	}
}

func TestRequireRefusesAPlaintextSource(t *testing.T) {
	src := newTestSource(t, nil)
	c := tlsClient(t, src.addr(), zat.TLSRequire, "", nil)
	done := runClient(c)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("require connected to a plaintext source")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("require did not give up on a source without tls")
	}
	if src.sawMagic() {
		t.Fatal("require fell back to plaintext")
	}
}

func TestRequirePinMatchConnects(t *testing.T) {
	cert, pin := testLeaf(t)
	src := newTestSource(t, cert)
	c := tlsClient(t, src.addr(), zat.TLSRequire, pin, nil)
	if c.TLSPin() != pin {
		t.Fatalf("pin not normalised: %q", c.TLSPin())
	}
	done := runClient(c)
	fr, ok := src.helloWithin(t, 5*time.Second)
	if !ok {
		select {
		case err := <-done:
			t.Fatalf("connect ended: %v", err)
		default:
			t.Fatal("pinned client could not reach the source")
		}
	}
	if fr.Flags&zat.FlagTLS == 0 {
		t.Fatalf("expected FlagTLS on the hello, got %#x", fr.Flags)
	}
}

// TestPinMismatchIsRejectedWithoutDowngrade is the whole point of pinning: a source
// that finishes a handshake with a different key is an attack, not a server that
// happens to lack TLS, so neither auto nor require may continue.
func TestPinMismatchIsRejectedWithoutDowngrade(t *testing.T) {
	cert, _ := testLeaf(t)
	_, other := testLeaf(t)
	for _, policy := range []string{zat.TLSRequire, zat.TLSAuto} {
		t.Run(policy, func(t *testing.T) {
			src := newTestSource(t, cert)
			c := tlsClient(t, src.addr(), policy, other, nil)
			done := runClient(c)
			select {
			case err := <-done:
				if !errors.Is(err, errPinMismatch) {
					t.Fatalf("connect error = %v, want a pinned key mismatch", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("mismatched pin did not fail the connection")
			}
			if _, ok := src.helloWithin(t, 500*time.Millisecond); ok {
				t.Fatal("hello was accepted with the wrong key")
			}
			if src.sawMagic() {
				t.Fatal("a mismatched pin downgraded to plaintext")
			}
		})
	}
}

// TestSetTLSIsTheLiveUpdatePath covers what discovery and a server push use: the new
// policy and key are adopted without rebuilding the client, and an advertisement that
// states no policy cannot silently drop the terminal back to plaintext.
func TestSetTLSIsTheLiveUpdatePath(t *testing.T) {
	c := New("127.0.0.1:1", "test", func() (string, string) { return "n", "s" }, nil)
	c.WithTLS(zat.TLSAuto, "", nil)
	c.SetTLS("require", "aaa")
	if c.TLSPolicy() != zat.TLSRequire || c.TLSPin() != "sha256/aaa" {
		t.Fatalf("after advertise = %s/%s", c.TLSPolicy(), c.TLSPin())
	}
	c.SetTLS("", "")
	if c.TLSPolicy() != zat.TLSRequire {
		t.Fatalf("an empty policy reset the mode to %s", c.TLSPolicy())
	}
	if c.TLSPin() != "" {
		t.Fatalf("an empty key left a stale pin: %q", c.TLSPin())
	}
	// Explicit opt-out is still honoured, and junk is ignored rather than guessed.
	c.SetTLS("off", "")
	if c.TLSPolicy() != zat.TLSOff {
		t.Fatalf("explicit off ignored: %s", c.TLSPolicy())
	}
	c.SetTLS("maybe", "")
	if c.TLSPolicy() != zat.TLSOff {
		t.Fatalf("unknown policy changed the mode to %s", c.TLSPolicy())
	}
}

// TestAutoProbeGivesUpOnASilentHost bounds the opportunistic attempt: a host that
// accepts the TCP connection and never answers has to cost the probe window, not the
// full handshake timeout, before the plaintext re-dial runs.
func TestAutoProbeGivesUpOnASilentHost(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dials := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case dials <- struct{}{}:
			default:
			}
			go func() { <-done; _ = conn.Close() }()
		}
	}()
	c := tlsClient(t, ln.Addr().String(), zat.TLSAuto, "", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	conn, encrypted, err := c.dial(ctx)
	if err != nil {
		t.Fatalf("auto dial against a silent host: %v", err)
	}
	defer conn.Close()
	close(done)
	if encrypted {
		t.Fatal("a host that never answered reported an encrypted session")
	}
	if took := time.Since(start); took > tlsProbeTimeout+3*time.Second {
		t.Fatalf("opportunistic probe took %s, want the %s window", took, tlsProbeTimeout)
	}
	<-dials // the probe connection
	select {
	case <-dials:
	case <-time.After(5 * time.Second):
		t.Fatal("no plaintext re-dial after the probe timed out")
	}
}

func TestTLSPolicyDefaultsToPlaintext(t *testing.T) {
	c := New("127.0.0.1:1", "test", func() (string, string) { return "n", "s" }, nil)
	if c.TLSPolicy() != zat.TLSOff {
		t.Fatalf("default policy = %s, want off", c.TLSPolicy())
	}
	c.WithTLS("  REQUIRE ", "", nil)
	if c.TLSPolicy() != zat.TLSRequire {
		t.Fatalf("policy = %s, want require", c.TLSPolicy())
	}
	c.WithTLS("nonsense", "sha256/aaa", nil)
	if c.TLSPolicy() != zat.TLSOff {
		t.Fatalf("unknown policy = %s, want off", c.TLSPolicy())
	}
	// A pin copied without its algorithm prefix still compares equal.
	c.WithTLS(zat.TLSRequire, "aaa", nil)
	if c.TLSPin() != "sha256/aaa" {
		t.Fatalf("pin = %q, want the sha256 prefix restored", c.TLSPin())
	}
}
