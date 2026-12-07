package zatserver

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/server/internal/secure"
	"hifihub/zat"
)

// policyHarness returns a running source with the given transport policy and the
// leaf it will present. The certificate lives in its own temp directory so the
// store fixture stays unrelated to TLS material.
func policyHarness(t *testing.T, policy string) (*harness, *secure.Certificate) {
	t.Helper()
	h := setup(t)
	cert, err := secure.LoadOrGenerate(filepath.Join(t.TempDir(), "tls"), nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h.srv.WithTLS(policy, cert)
	return h, cert
}

func helloPayload(nodeID, secret string) zat.Frame {
	f, _ := zat.ControlFrame(zat.TypeHello, 1, zat.Hello{
		NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: zat.Caps{MaxChannels: 2},
	})
	return f
}

func dialPlain(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}

func dialSecure(t *testing.T, addr string) *tls.Conn {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: "localhost", InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	return conn
}

// wantFrame reads one frame and fails unless it has the expected type, returning the
// payload so callers can look at a code or decode an ack.
func wantFrame(t *testing.T, r io.Reader, want zat.Type) zat.Frame {
	t.Helper()
	fr, err := zat.ReadFrame(r)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if fr.Type != want {
		t.Fatalf("frame type = %s, want %s", fr.Type, want)
	}
	return fr
}

// TestAutoAcceptsPlaintext is the old-terminal guarantee: a sink that never heard of
// TLS reaches HELLO_ACK on the untouched path.
func TestAutoAcceptsPlaintext(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSAuto)
	id, secret := h.register(t, "pi-plain", true)
	conn := dialPlain(t, h.srv.Addr())
	if err := zat.WriteFrame(conn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	fr := wantFrame(t, conn, zat.TypeHelloAck)
	if fr.Flags&zat.FlagTLS != 0 {
		t.Fatalf("plaintext session flagged TLS: flags=%#x", fr.Flags)
	}
}

// TestAutoUpgradesTLS proves the sniff replays the ClientHello to the TLS stack and
// that the session keeps speaking ZAT frames afterwards, now flagged as encrypted.
func TestAutoUpgradesTLS(t *testing.T) {
	h, cert := policyHarness(t, zat.TLSAuto)
	id, secret := h.register(t, "pi-tls", true)
	conn := dialSecure(t, h.srv.Addr())
	if err := zat.WriteFrame(conn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	fr := wantFrame(t, conn, zat.TypeHelloAck)
	if fr.Flags&zat.FlagTLS == 0 {
		t.Fatalf("tls session missing FlagTLS: flags=%#x", fr.Flags)
	}
	if got := TLSLabel(conn); got != "tls1.3" {
		t.Fatalf("negotiated version = %s, want tls1.3", got)
	}
	if pin := h.srv.TLSPin(); pin == "" || pin != cert.SPKI() {
		t.Fatalf("advertised pin = %q, want %q", pin, cert.SPKI())
	}
	if e := h.srv.endpoint(id); e == nil || !e.secure {
		t.Fatal("endpoint not marked secure")
	}
}

// TestGarbageFirstBytesDisconnects: the sniff decides from four bytes, so anything
// that is neither a TLS record nor ZAT1 gets the socket taken away.
func TestGarbageFirstBytesDisconnects(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSAuto)
	conn := dialPlain(t, h.srv.Addr())
	if _, err := conn.Write([]byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := zat.ReadFrame(conn); !errors.Is(err, io.EOF) && err == nil {
		t.Fatalf("read after garbage = %v, want connection closed", err)
	}
}

// TestRequireRefusesPlaintext gives a legacy terminal a diagnosis instead of a reset:
// one ERROR frame carrying tls_required, then the source hangs up.
func TestRequireRefusesPlaintext(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSRequire)
	id, secret := h.register(t, "pi-legacy", true)
	conn := dialPlain(t, h.srv.Addr())
	if err := zat.WriteFrame(conn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	fr := wantFrame(t, conn, zat.TypeError)
	var ze zat.Error
	if err := zat.UnmarshalPayload(fr.Payload, &ze); err != nil {
		t.Fatal(err)
	}
	if ze.Code != zat.ErrTLSRequired {
		t.Fatalf("error code = %s, want %s", ze.Code, zat.ErrTLSRequired)
	}
	if _, err := zat.ReadFrame(conn); !errors.Is(err, io.EOF) && err == nil {
		t.Fatalf("read after refusal = %v, want connection closed", err)
	}
	if h.srv.endpoint(id) != nil {
		t.Fatal("refused plaintext established a session")
	}
	// The same source still accepts a terminal that upgrades.
	secureConn := dialSecure(t, h.srv.Addr())
	if err := zat.WriteFrame(secureConn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	wantFrame(t, secureConn, zat.TypeHelloAck)
}

func TestRequireConsumesSegmentedHelloBeforeRefusal(t *testing.T) {
	s := (&Server{}).WithTLS(zat.TLSRequire, nil)
	var frame bytes.Buffer
	if err := zat.WriteFrame(&frame, helloPayload("pi-segmented", "secret")); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	for _, conn := range []net.Conn{client, server} {
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	var writeErr error
	go func() {
		defer close(done)
		if _, writeErr = client.Write(frame.Bytes()[:zat.HeaderSize]); writeErr != nil {
			return
		}
		_, writeErr = client.Write(frame.Bytes()[zat.HeaderSize:])
	}()
	defer func() {
		client.Close()
		server.Close()
		<-done
	}()

	wire, secure, err := s.upgrade(t.Context(), server)
	server.Close()
	<-done
	if writeErr != nil {
		t.Fatalf("upgrade returned before consuming the complete HELLO: %v", writeErr)
	}
	if !errors.Is(err, errPlaintextRefused) {
		t.Fatalf("upgrade = %v, want errPlaintextRefused", err)
	}
	if wire != nil || secure {
		t.Fatalf("refused HELLO returned wire=%v secure=%v", wire, secure)
	}
}

func TestRequireRejectsMalformedHello(t *testing.T) {
	var frame bytes.Buffer
	if err := zat.WriteFrame(&frame, helloPayload("pi-malformed", "secret")); err != nil {
		t.Fatal(err)
	}
	badVersion := bytes.Clone(frame.Bytes()[:zat.HeaderSize])
	badVersion[4] = zat.Version + 1
	oversized := make([]byte, zat.HeaderSize)
	zat.EncodeHeader(oversized, zat.Header{
		Version: zat.Version, Type: zat.TypeHello, PayloadLen: zat.MaxPayload + 1,
	})
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"bad version", badVersion, zat.ErrBadVersion},
		{"oversized payload", oversized, zat.ErrPayloadTooBig},
		{"short header", frame.Bytes()[:zat.HeaderSize-1], zat.ErrShortHeader},
		{"truncated payload", frame.Bytes()[:frame.Len()-1], zat.ErrTruncated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := (&Server{}).WithTLS(zat.TLSRequire, nil)
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			for _, conn := range []net.Conn{client, server} {
				if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan struct{})
			var writeErr error
			go func() {
				defer close(done)
				defer client.Close()
				_, writeErr = client.Write(tc.data)
			}()
			defer func() {
				client.Close()
				server.Close()
				<-done
			}()

			wire, secure, err := s.upgrade(t.Context(), server)
			server.Close()
			<-done
			if writeErr != nil {
				t.Fatalf("write malformed HELLO: %v", writeErr)
			}
			if !errors.Is(err, tc.want) || err == tc.want {
				t.Fatalf("upgrade = %v, want wrapped %v", err, tc.want)
			}
			if errors.Is(err, errPlaintextRefused) {
				t.Fatalf("malformed HELLO marked as plaintext refusal: %v", err)
			}
			if wire != nil || secure {
				t.Fatalf("malformed HELLO returned wire=%v secure=%v", wire, secure)
			}
		})
	}
}

// TestOffNeverHandshakes pins the "off is byte-for-byte today's behaviour" claim: no
// handshake is accepted, and plaintext is served by the original code path.
func TestOffNeverHandshakes(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSOff)
	id, secret := h.register(t, "pi-off", true)
	if h.srv.TLSPolicy() != zat.TLSOff || h.srv.TLSPin() != "" {
		t.Fatalf("off policy reports %q pin %q", h.srv.TLSPolicy(), h.srv.TLSPin())
	}
	conn := dialPlain(t, h.srv.Addr())
	if err := zat.WriteFrame(conn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	wantFrame(t, conn, zat.TypeHelloAck)

	d := net.Dialer{Timeout: 2 * time.Second}
	raw, err := d.DialContext(t.Context(), "tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tc := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	if err := tc.Handshake(); err == nil {
		t.Fatal("tls handshake succeeded against an off source")
	}
}

// TestPinnedKeyMatchesTheLeaf is what an operator copies to the terminal: the pin the
// source advertises must be the one a client reads off the negotiated certificate.
func TestPinnedKeyMatchesTheLeaf(t *testing.T) {
	h, cert := policyHarness(t, zat.TLSRequire)
	id, secret := h.register(t, "pi-pin", true)
	conn := dialSecure(t, h.srv.Addr())
	defer conn.Close()
	if err := zat.WriteFrame(conn, helloPayload(id, secret)); err != nil {
		t.Fatal(err)
	}
	wantFrame(t, conn, zat.TypeHelloAck)
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		t.Fatal("no peer certificate")
	}
	if got := zat.SPKIPin(certs[0].RawSubjectPublicKeyInfo); got != h.srv.TLSPin() || got != cert.SPKI() {
		t.Fatalf("client-side pin = %s, server %s, leaf %s", got, h.srv.TLSPin(), cert.SPKI())
	}
}

// TestSniffClassification covers the four-byte decision directly, including the
// replay: a connection handed back by upgrade must still yield the peeked bytes.
func TestSniffClassification(t *testing.T) {
	if !isTLSRecord([]byte{0x16, 0x03, 0x03, 0x00}) {
		t.Fatal("a TLS record header was not recognised")
	}
	if isTLSRecord([]byte("ZAT1")) || isTLSRecord(nil) || isTLSRecord([]byte{0x16}) {
		t.Fatal("non-TLS bytes recognised as a TLS record")
	}

	s := &Server{}
	s.WithTLS(zat.TLSAuto, nil)
	head := []byte("ZAT1abc")
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() { _, _ = a.Write(head) }()
	wire, secure, err := s.upgrade(t.Context(), b)
	if err != nil {
		t.Fatalf("upgrade of a plaintext magic: %v", err)
	}
	if secure {
		t.Fatal("plaintext magic reported as tls")
	}
	defer wire.Close()
	got := make([]byte, len(head))
	if _, err := io.ReadFull(wire, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, head) {
		t.Fatalf("replayed bytes = % x, want % x", got, head)
	}

	// require refuses the same plaintext branch, and unrecognised bytes get no
	// session at all.
	required := &Server{}
	required.WithTLS(zat.TLSRequire, nil)
	c, d := net.Pipe()
	defer c.Close()
	defer d.Close()
	for _, conn := range []net.Conn{c, d} {
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	var writeErr error
	go func() {
		defer close(done)
		writeErr = zat.WriteFrame(c, helloPayload("pi-sniff", "secret"))
	}()
	defer func() {
		c.Close()
		d.Close()
		<-done
	}()
	if _, _, err := required.upgrade(t.Context(), d); !errors.Is(err, errPlaintextRefused) {
		t.Fatalf("require with plaintext = %v, want errPlaintextRefused", err)
	}
	d.Close()
	<-done
	if writeErr != nil {
		t.Fatalf("write plaintext HELLO: %v", writeErr)
	}
	e, f := net.Pipe()
	defer e.Close()
	defer f.Close()
	go func() { _, _ = e.Write([]byte("junk")) }()
	if _, _, err := (&Server{}).upgrade(t.Context(), f); err == nil {
		t.Fatal("unexpected first bytes accepted")
	}
}

// deadlineConn records the deadlines a socket was handed, because a live endpoint's
// deadlines are invisible from the outside: the only way to prove a session stays
// writable is to look at what the upgrade left armed.
type deadlineConn struct {
	net.Conn
	readAt, writeAt time.Time
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	if err := c.Conn.SetDeadline(t); err != nil {
		return err
	}
	c.readAt, c.writeAt = t, t
	return nil
}

func (c *deadlineConn) SetReadDeadline(t time.Time) error {
	if err := c.Conn.SetReadDeadline(t); err != nil {
		return err
	}
	c.readAt = t
	return nil
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	if err := c.Conn.SetWriteDeadline(t); err != nil {
		return err
	}
	c.writeAt = t
	return nil
}

// TestTLSUpgradeLeavesTheEndpointWritable pins the asymmetry that a plaintext session
// never has to worry about: the handshake window bounds both directions, so unless the
// write half is released when the HELLO window starts, every control frame after those
// seconds fails with a stale deadline and the terminal can never be told to play.
func TestTLSUpgradeLeavesTheEndpointWritable(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSRequire)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	raw, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()

	br := bufio.NewReaderSize(raw, sniffBufferSize)
	cli := tls.Client(client, &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "localhost", InsecureSkipVerify: true})
	done := make(chan error, 1)
	go func() { done <- cli.HandshakeContext(t.Context()) }()
	if _, err := br.Peek(sniffBytes); err != nil {
		t.Fatal(err)
	}
	spy := &deadlineConn{Conn: raw}
	wire, err := h.srv.serveTLS(t.Context(), spy, br)
	if err != nil {
		t.Fatalf("serveTLS: %v", err)
	}
	defer wire.Close()
	if err := <-done; err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	if !spy.writeAt.IsZero() {
		t.Fatalf("authenticated endpoint keeps a write deadline: %v", spy.writeAt)
	}
	if spy.readAt.IsZero() {
		t.Fatal("the HELLO read window was dropped along with it")
	}
}

// TestRequireLeavesLocalEndpointAlone documents the one sink that never touches the
// transport: the in-process output has no socket to upgrade.
func TestRequireLeavesLocalEndpointAlone(t *testing.T) {
	h := setupLocal(t)
	cert, err := secure.LoadOrGenerate(filepath.Join(t.TempDir(), "tls"), nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h.srv.WithTLS(zat.TLSRequire, cert)
	local := h.srv.endpoint(node.LocalNodeID).local
	sink := &fakeLocalSink{align: 4}
	local.factory = func(localaudio.Open) (localaudio.Sink, error) { return sink, nil }
	trackID, pcm := h.addWAVTrack(t, 2000)
	if _, err := h.srv.StartPlay(t.Context(), node.LocalNodeID, trackID); err != nil {
		t.Fatalf("local StartPlay under require: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := h.srv.Status(node.LocalNodeID)
		if !st.Playing && sink.closes > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(sink.pcm, pcm) {
		t.Fatalf("local pcm = %d bytes, want %d", len(sink.pcm), len(pcm))
	}
}
