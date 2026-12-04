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
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"hifihub/zat/mdns"
)

func TestEntryTargetsBuildsProbeCandidates(t *testing.T) {
	e := mdns.Entry{
		Addr:    net.ParseIP("192.168.1.20"),
		ZATPort: 7800,
		Text:    []string{"port=7800", "http=9090", "node=srv-9"},
	}
	want := []target{{ip: "192.168.1.20", port: 9090}, {ip: "192.168.1.20", port: defaultServerPort}}
	if got := entryTargets(e); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
}

// The advertised ZAT port must never become a dial target on its own: a responder
// on the LAN could otherwise point the terminal at its own listener. Only the
// signed /api/v1/discover reply decides, so entryTargets yields HTTP probes.
func TestEntryTargetsNeverTrustsAdvertisedZATPort(t *testing.T) {
	e := mdns.Entry{Addr: net.ParseIP("10.0.0.5"), ZATPort: 1, Text: []string{"port=1"}}
	got := entryTargets(e)
	if len(got) == 0 {
		t.Fatal("no candidate produced")
	}
	for _, tg := range got {
		if tg.port == 1 {
			t.Fatalf("advertised ZAT port used as a probe target: %v", got)
		}
	}
}

// A record without a usable address cannot be probed, and an advertisement that
// points at this very machine's loopback must not turn into a fake candidate.
func TestEntryTargetsNeedsARoutableAddress(t *testing.T) {
	for _, ip := range []net.IP{nil, net.ParseIP("127.0.0.1"), net.ParseIP("0.0.0.0"),
		net.ParseIP("fe80::1"), net.IPv6zero} {
		e := mdns.Entry{Addr: ip, ZATPort: 7800, Text: []string{"http=9090"}}
		if got := entryTargets(e); got != nil {
			t.Fatalf("addr %v produced %v", ip, got)
		}
	}
}

// A candidate that answers with a reply the terminal's secret did not sign must be
// rejected, so a spoofed advertisement cannot redirect the agent.
func TestProbeTargetsRequiresSignature(t *testing.T) {
	const nodeID, secret = "node-1", "s3cret"
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(reply{ServerID: "evil", ZATPort: 7800, HMAC: "deadbeef"})
	})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	probePort := listenerPort(t, httpSrv)
	if _, ok := probeTargets(context.Background(), nodeID, secret,
		[]target{{ip: "127.0.0.1", port: probePort}}, nopLog); ok {
		t.Fatal("unsigned discovery reply accepted")
	}
}

// The same candidate with a correct signature is accepted and reports the signed
// ZAT port, which is what makes an mDNS hint safe to act on.
func TestProbeTargetsAcceptsSignedReply(t *testing.T) {
	const nodeID, secret, serverID = "node-1", "s3cret", "srv-9"
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mac := hmac.New(sha256.New, []byte(secret))
		fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, r.URL.Query().Get("nonce"), serverID, "127.0.0.1", 7800)
		_ = json.NewEncoder(w).Encode(reply{ServerID: serverID, ZATPort: 7800, HMAC: hex.EncodeToString(mac.Sum(nil))})
	})
	httpSrv := httptest.NewServer(srv)
	defer httpSrv.Close()
	probePort := listenerPort(t, httpSrv)
	src, ok := probeTargets(context.Background(), nodeID, secret,
		[]target{{ip: "127.0.0.1", port: probePort}}, nopLog)
	if !ok {
		t.Fatal("signed discovery reply rejected")
	}
	if want := "127.0.0.1:7800"; src.zatAddr != want {
		t.Fatalf("zat = %s, want %s", src.zatAddr, want)
	}
	if !strings.HasPrefix(src.url, "http://127.0.0.1:") {
		t.Fatalf("url = %s", src.url)
	}
}

func TestMDNSMissHintNamesTheFallback(t *testing.T) {
	hint := mdnsMissHint()
	if !strings.Contains(hint, "/24") {
		t.Fatalf("hint must show the fallback: %q", hint)
	}
	if runtime.GOOS == "android" && !strings.Contains(hint, "multicast") {
		t.Fatalf("android hint must mention the multicast lock: %q", hint)
	}
}

// TestBrowseTargetsIsTheFastPath advertises this host with the same wire code the
// server uses and checks the candidate list a terminal then probes. It needs a
// working multicast stack, so hosts that lack one skip instead of failing.
func TestBrowseTargetsIsTheFastPath(t *testing.T) {
	// Any free local port works: the point is that the TXT hint reaches the
	// candidate list, not that the endpoint answers.
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	httpPort, err := portOf(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	const instance = "zephyr-agent-test"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adv, err := mdns.Start(ctx, mdns.Params{Instance: instance, ZATPort: 7800, HTTPPort: httpPort, ProtoVersion: "1", Caps: []string{"flac"}})
	if err != nil {
		t.Skipf("mDNS unavailable here: %v", err)
	}
	defer adv.Stop()

	browseCtx, cancelBrowse := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelBrowse()
	var targets []target
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) && len(targets) == 0 {
		targets = browseTargets(browseCtx, nopLog)
		if len(targets) == 0 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if len(targets) == 0 {
		t.Skipf("no multicast loopback on this host: advertised %s, browsed nothing", instance)
	}
	for _, tg := range targets {
		if tg.port == httpPort {
			return
		}
	}
	t.Fatalf("browse did not offer the advertised http port %d: %v", httpPort, targets)
}

func listenerPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func portOf(addr string) (int, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(port)
}

var nopLog = func(string, ...any) {}
