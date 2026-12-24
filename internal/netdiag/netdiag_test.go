package netdiag

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/domain"
)

func TestHostPortDefaultsByScheme(t *testing.T) {
	cases := []struct {
		url, host, port string
	}{
		{"http://zephyr.local:8090/", "zephyr.local", "8090"},
		{"https://example.test", "example.test", "443"},
		{"http://127.0.0.1", "127.0.0.1", "80"},
		{"zephyr.local:8090/api/v1", "zephyr.local", "8090"},
		{"https://a.b:8443/x?y=1#z", "a.b", "8443"},
		{"http://[::1]:9000", "::1", "9000"},
		{"", "", "80"},
	}
	for _, c := range cases {
		host, port := HostPort(c.url)
		if host != c.host || port != c.port {
			t.Errorf("HostPort(%q) = %q/%q, want %q/%q", c.url, host, port, c.host, c.port)
		}
	}
}

func TestBuildDNSQueryWireFormat(t *testing.T) {
	q := BuildDNSQuery("_services._dns-sd._udp.local.", dnsServiceType)
	want := []byte{
		0x12, 0x34, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		9, '_', 's', 'e', 'r', 'v', 'i', 'c', 'e', 's',
		7, '_', 'd', 'n', 's', '-', 's', 'd',
		4, '_', 'u', 'd', 'p',
		5, 'l', 'o', 'c', 'a', 'l',
		0x00,
		0x00, 0x0c, // PTR
		0x00, 0x01, // IN
	}
	if len(q) != len(want) {
		t.Fatalf("query length = %d, want %d (% x)", len(q), len(want), q)
	}
	for i := range want {
		if q[i] != want[i] {
			t.Fatalf("byte %d = %02x, want %02x (% x)", i, q[i], want[i], q)
		}
	}
}

func TestBuildSSDPRequestIsAddressedToTheGroup(t *testing.T) {
	req := BuildSSDPRequest()
	for _, line := range []string{"M-SEARCH * HTTP/1.1\r\n", "HOST: 239.255.255.250:1900\r\n", "MAN: \"ssdp:discover\"\r\n", "ST: ssdp:all\r\n"} {
		if !strings.Contains(req, line) {
			t.Errorf("request missing %q:\n%q", line, req)
		}
	}
	if !strings.HasSuffix(req, "\r\n\r\n") {
		t.Errorf("request must end with a blank line, got %q", req)
	}
}

func TestFormatLogReadsLikeTheAgentTranscript(t *testing.T) {
	state := Shape(1700000000, []domain.NetdiagResult{
		{Name: "dns", OK: true, Detail: "192.168.1.5", MS: 12},
		{Name: "mdns", OK: false, Detail: "no reply: i/o timeout", MS: 1500},
	})
	got := FormatLog(state)
	for _, want := range []string{"网络诊断 @ 1700000000", "[OK] dns (12ms): 192.168.1.5", "[FAIL] mdns (1500ms): no reply: i/o timeout"} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q, got:\n%s", want, got)
		}
	}
	if lines := strings.Count(got, "\n"); lines != 3 {
		t.Errorf("log has %d lines, want 3:\n%s", lines, got)
	}
}

// The stored payload goes through JSON into the drawer, where a null results list reads
// as a missing field rather than as "nothing measured yet".
func TestShapeKeepsResultsNonNull(t *testing.T) {
	if got := Shape(7, nil); got.Results == nil || len(got.Results) != 0 || got.At != 7 {
		t.Fatalf("Shape(7, nil) = %+v", got)
	}
}

// The probe set, in the order and under the names the drawer renders. Only the reachable
// probes are asserted green: whether a LAN has an mDNS responder is not something a test
// may depend on.
func TestRunReportsEveryProbeAgainstTheServerItself(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback listener:", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	state, log := Run(ctx, 1700000000, "http://"+ln.Addr().String())

	var names []string
	byName := map[string]domain.NetdiagResult{}
	for _, p := range state.Results {
		names = append(names, p.Name)
		byName[p.Name] = p
	}
	wantNames := []string{"dns", "tcp", "mdns", "ssdp", "multicast"}
	if strings.Join(names, ",") != strings.Join(wantNames, ",") {
		t.Fatalf("probes = %v, want %v", names, wantNames)
	}
	if state.At != 1700000000 {
		t.Errorf("at = %d", state.At)
	}
	for _, name := range wantNames {
		p := byName[name]
		if p.Detail == "" {
			t.Errorf("probe %s reported no detail: %+v", name, p)
		}
		if p.MS < 0 {
			t.Errorf("probe %s reported negative duration %d", name, p.MS)
		}
		if !strings.Contains(log, p.Name) {
			t.Errorf("log omits probe %s:\n%s", name, log)
		}
	}
	if !byName["dns"].OK {
		t.Errorf("resolving a loopback address failed: %+v", byName["dns"])
	}
	if !byName["tcp"].OK {
		t.Errorf("connecting to the server's own listener failed: %+v", byName["tcp"])
	}
}

// A probe must not outlive the request that asked for it, or a cancelled diagnostic would
// leave the server scanning the LAN in the background.
func TestRunHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	state, _ := Run(ctx, 1, "http://127.0.0.1:1")
	for _, p := range state.Results {
		if p.MS > 5000 {
			t.Errorf("probe %s ran %dms after cancellation", p.Name, p.MS)
		}
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Fatalf("Run took %v after cancellation", elapsed)
	}
}
