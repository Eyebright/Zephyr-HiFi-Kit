package zatserver

import (
	"io"
	"testing"

	"hifihub/zat"
)

// capsHello is helloPayload with the caps the terminal reports, which is the only
// thing that tells a plaintext session from an agent that has no TLS at all.
func capsHello(nodeID, secret string, caps zat.Caps) zat.Frame {
	f, _ := zat.ControlFrame(zat.TypeHello, 1, zat.Hello{
		NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: caps,
	})
	return f
}

// TestHelloRecordsTransport feeds the node list and the security page their three
// states. Two of them arrive as identical bytes on the wire, so the recording is only
// correct if the caps bit is read as well as the socket.
func TestHelloRecordsTransport(t *testing.T) {
	cases := []struct {
		name   string
		secure bool
		caps   zat.Caps
		want   string
		alias  string
	}{
		{"encrypted", true, zat.Caps{MaxChannels: 2, TLS: true}, TransportEncrypted, "node-tls"},
		{"capable but plaintext", false, zat.Caps{MaxChannels: 2, TLS: true}, TransportPlaintext, "node-plain"},
		{"predates the transport", false, zat.Caps{MaxChannels: 2}, TransportUnsupported, "node-legacy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := policyHarness(t, zat.TLSAuto)
			id, secret := h.register(t, tc.alias, true)
			var conn io.ReadWriter = dialPlain(t, h.srv.Addr())
			if tc.secure {
				conn = dialSecure(t, h.srv.Addr())
			}
			if err := zat.WriteFrame(conn, capsHello(id, secret, tc.caps)); err != nil {
				t.Fatal(err)
			}
			// The transport is recorded before the ack is written, so an ack on the
			// wire means the node row is already annotated.
			wantFrame(t, conn, zat.TypeHelloAck)
			n, err := h.nodes.Get(id)
			if err != nil {
				t.Fatal(err)
			}
			if n.ZATTLSMode != tc.want {
				t.Fatalf("recorded transport = %q, want %q", n.ZATTLSMode, tc.want)
			}
		})
	}
}

// A session that never completes authentication must leave the last known transport
// alone, or a terminal that failed to prove itself would read as a downgrade.
func TestRejectedHelloKeepsRecordedTransport(t *testing.T) {
	h, _ := policyHarness(t, zat.TLSAuto)
	id, _ := h.register(t, "node-kept", true)
	if err := h.nodes.SetTransport(id, TransportEncrypted); err != nil {
		t.Fatal(err)
	}
	conn := dialPlain(t, h.srv.Addr())
	if err := zat.WriteFrame(conn, capsHello(id, "not-the-secret", zat.Caps{MaxChannels: 2, TLS: true})); err != nil {
		t.Fatal(err)
	}
	wantFrame(t, conn, zat.TypeError)
	n, err := h.nodes.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	if n.ZATTLSMode != TransportEncrypted {
		t.Fatalf("a rejected hello changed the transport to %q", n.ZATTLSMode)
	}
}
