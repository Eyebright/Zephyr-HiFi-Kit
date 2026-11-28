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

	foundURL, zat, ok := scan(context.Background(), nodeID, secret, []int{deadPort, live}, []string{host}, func(string, ...any) {})
	if !ok {
		t.Fatalf("scan missed the server reachable on %d while probing %d first", live, deadPort)
	}
	if want := fmt.Sprintf("http://%s:%d", host, live); foundURL != want {
		t.Fatalf("found %s, want %s", foundURL, want)
	}
	if zat != "127.0.0.1:7800" {
		t.Fatalf("zat addr: %s", zat)
	}
}
