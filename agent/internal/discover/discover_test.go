package discover

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func signedReply(nodeID, nonce, secret, serverID string, zatPort int) reply {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, nonce, serverID, "192.168.0.41", zatPort)
	return reply{ServerID: serverID, ZATPort: zatPort, HMAC: hex.EncodeToString(mac.Sum(nil))}
}

func TestVerifyDiscoveryReply(t *testing.T) {
	r := signedReply("node-1", "abc", "s3cret", "srv-9", 7800)
	if !verify("node-1", "abc", "192.168.0.41", r, "s3cret") {
		t.Fatal("valid signature rejected")
	}
	if verify("node-1", "abc", "192.168.0.41", r, "wrong") {
		t.Fatal("wrong secret accepted")
	}
	bad := r
	bad.ZATPort = 7801
	if verify("node-1", "abc", "192.168.0.41", bad, "s3cret") {
		t.Fatal("tampered port accepted")
	}
}

func TestScanPortsAlwaysIncludesWellKnownPort(t *testing.T) {
	if got := scanPorts(defaultServerPort); len(got) != 1 || got[0] != defaultServerPort {
		t.Fatalf("default port rescanned twice: %v", got)
	}
	if got := scanPorts(18090); len(got) != 2 || got[0] != 18090 || got[1] != defaultServerPort {
		t.Fatalf("wrong-port terminal must also probe %d: %v", defaultServerPort, got)
	}
	if got := scanPorts(0); len(got) != 1 || got[0] != defaultServerPort {
		t.Fatalf("unset port: %v", got)
	}
}

// A terminal left pointing at a port nobody listens on must still find its server
// on the well-known port; otherwise a bad address push becomes permanent.
func TestScanFallsBackToWellKnownPort(t *testing.T) {
	const host, nodeID, secret = "127.0.0.1", "node-1", "s3cret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mac := hmac.New(sha256.New, []byte(secret))
		fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, r.URL.Query().Get("nonce"), "srv-7", host, 7800)
		_ = json.NewEncoder(w).Encode(reply{ServerID: "srv-7", ZATPort: 7800, HMAC: hex.EncodeToString(mac.Sum(nil))})
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	live, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	dead, port, _ := net.SplitHostPort(ln.Addr().String())
	if dead != host {
		t.Fatalf("listener bound %s, want %s", dead, host)
	}
	ln.Close()
	deadPort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	found, ok := scan(context.Background(), nodeID, secret, []int{deadPort, live}, []string{host}, func(string, ...any) {})
	if !ok {
		t.Fatalf("scan missed the server reachable on %d while probing %d first", live, deadPort)
	}
	if want := fmt.Sprintf("http://%s:%d", host, live); found.url != want {
		t.Fatalf("found %s, want %s", found.url, want)
	}
	if found.zatAddr != "127.0.0.1:7800" {
		t.Fatalf("zat addr: %s", found.zatAddr)
	}
	// A reply without the TLS fields is a pre-TLS server: the terminal keeps its own
	// policy rather than adopting an "unknown" that would silently disable TLS.
	if found.tlsMode != "" || found.spkki != "" {
		t.Fatalf("legacy reply invented transport: %+v", found)
	}
}

// signedTransportReply adds the second signature the transport fields ride on. The
// endpoint signature is recomputed for host because the helpers above pin their own.
func signedTransportReply(nodeID, nonce, secret, serverID, host string, zatPort int, mode, spki string) reply {
	base := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(base, "%s|%s|%s|%s|%d", nodeID, nonce, serverID, host, zatPort)
	transport := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(transport, "%s|%s|%s|%s|%d|%s|%s", nodeID, nonce, serverID, host, zatPort, mode, spki)
	return reply{ServerID: serverID, ZATPort: zatPort, HMAC: hex.EncodeToString(base.Sum(nil)),
		ZATTLS: mode, ZATSPKI: spki, HMACTLS: hex.EncodeToString(transport.Sum(nil))}
}

func TestVerifyTransportSignature(t *testing.T) {
	const nodeID, nonce, secret, host = "node-1", "abc", "s3cret", "192.168.0.41"
	// No second signature means "server predates TLS", not "use plaintext".
	if verifyTransport(nodeID, nonce, host, signedReply(nodeID, nonce, secret, "srv-9", 7800), secret) {
		t.Fatal("transport accepted without hmac_tls")
	}
	r := signedTransportReply(nodeID, nonce, secret, "srv-9", host, 7800, "require", "sha256/AAAA")
	if !verifyTransport(nodeID, nonce, host, r, secret) {
		t.Fatal("valid transport signature rejected")
	}
	bad := r
	bad.ZATTLS = "off"
	if verifyTransport(nodeID, nonce, host, bad, secret) {
		t.Fatal("downgraded policy accepted")
	}
	bad = r
	bad.ZATSPKI = "sha256/EVIL"
	if verifyTransport(nodeID, nonce, host, bad, secret) {
		t.Fatal("swapped key accepted")
	}
	if verifyTransport(nodeID, nonce, host, r, "wrong") {
		t.Fatal("wrong secret accepted")
	}
}

// A server that advertises a transport the terminal cannot verify has to leave the
// configured policy alone, so a middlebox stripping hmac_tls cannot downgrade TLS.
func TestProbeTargetsIgnoresUnsignedTransport(t *testing.T) {
	const nodeID, secret = "node-1", "s3cret"
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := r.URL.Query().Get("nonce")
		mac := hmac.New(sha256.New, []byte(secret))
		fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, nonce, "srv-1", "127.0.0.1", 7800)
		_ = json.NewEncoder(w).Encode(reply{ServerID: "srv-1", ZATPort: 7800,
			HMAC: hex.EncodeToString(mac.Sum(nil)), ZATTLS: "off", ZATSPKI: "sha256/EVIL"})
	})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	src, ok := probeTargets(context.Background(), nodeID, secret,
		[]target{{ip: "127.0.0.1", port: listenerPort(t, httpSrv)}}, nopLog)
	if !ok {
		t.Fatal("signed endpoint reply rejected")
	}
	if src.tlsMode != "" || src.spkki != "" {
		t.Fatalf("unverified transport adopted: %+v", src)
	}
}

// The advertised policy and key are recorded verbatim once both signatures check,
// which is what lets a server move its ZAT port to TLS without touching each terminal.
func TestProbeTargetsAdoptsSignedTransport(t *testing.T) {
	const nodeID, secret = "node-1", "s3cret"
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := r.URL.Query().Get("nonce")
		_ = json.NewEncoder(w).Encode(signedTransportReply(nodeID, nonce, secret, "srv-1", "127.0.0.1",
			7800, "require", "sha256/AAAA"))
	})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	src, ok := probeTargets(context.Background(), nodeID, secret,
		[]target{{ip: "127.0.0.1", port: listenerPort(t, httpSrv)}}, nopLog)
	if !ok {
		t.Fatal("signed transport reply rejected")
	}
	if src.tlsMode != "require" || src.spkki != "sha256/AAAA" {
		t.Fatalf("transport = %+v", src)
	}
}
