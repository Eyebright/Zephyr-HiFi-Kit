// Package discover finds the management server again after its DHCP address
// changes. It browses the LAN for the _zephyr-audio._tcp advertisement and falls
// back to scanning the terminal's own /24. Either route is only a candidate list:
// a server is accepted when the /api/v1/discover reply carries an HMAC signed
// with this terminal's node secret, so a rogue LAN host or a rogue mDNS responder
// cannot redirect the agent.
package discover

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"sync"
	"time"

	"hifihub/agent/internal/serveraddr"
	"hifihub/zat"
)

// Settings wires discovery to the running agent.
type Settings struct {
	NodeID     func() string
	Secret     func() string
	CurrentURL func() string
	DataDir    string
	HTTPPort   int
	Interval   time.Duration
	Restart    func() error
	Logf       func(string, ...any)
	// ApplyTransport adopts a policy the server just advertised for the endpoint that
	// is already in use. It is a live, non-disrupting update: no restart, so a
	// terminal that is rendering audio keeps rendering it.
	ApplyTransport func(tlsMode, spki string)
	// MDNS browses _zephyr-audio._tcp first and only sweeps the /24 when that
	// yields nothing usable. Off means the agent behaves exactly as before.
	MDNS bool
}

type reply struct {
	ServerID string `json:"server_id"`
	ZATPort  int    `json:"zat_port"`
	HMAC     string `json:"hmac"`
	// ZATTLS and ZATSPKI are what the source will accept on the ZAT port. They ride
	// a second signature so a terminal predating TLS can still verify the first one;
	// without hmac_tls these fields are noise from an unauthenticated neighbour.
	ZATTLS  string `json:"zat_tls"`
	ZATSPKI string `json:"zat_spki"`
	HMACTLS string `json:"hmac_tls"`
}

// source is one verified server: where to reach it and how its ZAT transport is set.
type source struct {
	url     string
	zatAddr string
	tlsMode string
	spkki   string
}

// defaultServerPort is the port the management server listens on unless told
// otherwise. A terminal whose saved address names another port must still be able
// to find it: a push from a server that has since exited otherwise strands the
// agent on a subnet scan of a dead port.
const defaultServerPort = 8080

// Run probes the configured server and scans for it while unreachable.
func Run(ctx context.Context, s Settings) {
	if s.Interval <= 0 {
		s.Interval = 20 * time.Second
	}
	if s.HTTPPort <= 0 {
		s.HTTPPort = defaultServerPort
	}
	if s.Logf == nil {
		s.Logf = func(string, ...any) {}
	}
	for {
		discoverOnce(ctx, s)
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.Interval):
		}
	}
}

// scanPorts lists the ports to probe: the one the saved server address names,
// plus the well-known port when they differ. Without the fallback, a terminal
// pushed to a port that has since stopped listening could never leave that state.
func scanPorts(current int) []int {
	if current <= 0 || current == defaultServerPort {
		return []int{defaultServerPort}
	}
	return []int{current, defaultServerPort}
}

func discoverOnce(ctx context.Context, s Settings) {
	nodeID := s.NodeID()
	secret := s.Secret()
	if nodeID == "" || secret == "" {
		return
	}
	current := s.CurrentURL()
	if current != "" && healthy(ctx, current) {
		return
	}
	src, ok := resolveServer(ctx, s, nodeID, secret)
	if !ok {
		return
	}
	prev, _ := serveraddr.Load(s.DataDir)
	next := prev.WithTransport(src.url, src.zatAddr, src.tlsMode, src.spkki)
	if err := serveraddr.Save(s.DataDir, next); err != nil {
		s.Logf("discover: persist %s: %v", src.url, err)
	}
	// Same server, newly learned transport: adopt it without a restart so an
	// in-progress playback is untouched; the client picks it up on its next dial.
	if src.url == current {
		if next.ZATTLS != prev.ZATTLS || next.ZATSPKI != prev.ZATSPKI {
			s.Logf("discover: transport for %s is now %s (pinned key %s)", src.zatAddr, next.ZATTLS, pinLabel(next.ZATSPKI))
			if s.ApplyTransport != nil {
				s.ApplyTransport(next.ZATTLS, next.ZATSPKI)
			}
		}
		return
	}
	s.Logf("discover: server moved to %s", src.url)
	if s.Restart != nil {
		if err := s.Restart(); err != nil {
			s.Logf("discover: restart after switch: %v", err)
		}
	}
}

// pinLabel keeps a fingerprint readable in the log without printing an empty field as
// though a key were pinned.
func pinLabel(pin string) string {
	if pin == "" {
		return "unpinned"
	}
	return pin
}

func healthy(ctx context.Context, base string) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/api/v1/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// resolveServer turns discovery into a candidate list and verifies it. An mDNS
// answer is tried first because one multicast round-trip beats 253 HTTP probes,
// but the TXT record is never trusted: each candidate still has to answer
// /api/v1/discover with a reply signed by this terminal's secret. An empty browse,
// a host that cannot bind UDP/5353, and a candidate that fails verification all
// end in the same /24 sweep the agent has always used.
func resolveServer(ctx context.Context, s Settings, nodeID, secret string) (source, bool) {
	if s.MDNS {
		candidates := browseTargets(ctx, s.Logf)
		if len(candidates) > 0 {
			s.Logf("discover: mdns offered %d candidate endpoint(s)", len(candidates))
			if src, ok := probeTargets(ctx, nodeID, secret, candidates, s.Logf); ok {
				return src, true
			}
			s.Logf("discover: no mdns candidate passed the signed check, scanning the /24")
		} else {
			s.Logf("%s", mdnsMissHint())
		}
	}
	return scan(ctx, nodeID, secret, scanPorts(s.HTTPPort), candidateIPs(), s.Logf)
}

// mdnsMissHint names why a browse can come back empty on this platform, so the
// log distinguishes "nothing advertised" from "multicast is blocked here".
func mdnsMissHint() string {
	if runtime.GOOS == "android" {
		return "discover: no mdns answer (an android app needs a multicast lock and a free UDP/5353), scanning the /24"
	}
	return "discover: no mdns answer (no responder, or UDP/5353 is held by another daemon), scanning the /24"
}

// target is one signed-discover probe.
type target struct {
	ip   string
	port int
}

func scan(ctx context.Context, nodeID, secret string, ports []int, ips []string, logf func(string, ...any)) (source, bool) {
	targets := make([]target, 0, len(ips)*len(ports))
	for _, p := range ports {
		for _, ip := range ips {
			targets = append(targets, target{ip: ip, port: p})
		}
	}
	logf("discover: probing %d hosts on %v", len(ips), ports)
	return probeTargets(ctx, nodeID, secret, targets, logf)
}

// probeTargets asks every candidate to sign a discovery reply and returns the
// first one that proves it knows this terminal's secret.
func probeTargets(ctx context.Context, nodeID, secret string, targets []target, logf func(string, ...any)) (source, bool) {
	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return source{}, false
	}
	nonce := hex.EncodeToString(nonceRaw)
	client := &http.Client{Timeout: 700 * time.Millisecond}
	type result struct {
		src  source
		done bool
	}
	found := make(chan result, 1)
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-scanCtx.Done():
				return
			}
			defer func() { <-sem }()
			u := fmt.Sprintf("http://%s:%d/api/v1/discover?node_id=%s&nonce=%s",
				t.ip, t.port, url.QueryEscape(nodeID), url.QueryEscape(nonce))
			req, err := http.NewRequestWithContext(scanCtx, http.MethodGet, u, nil)
			if err != nil {
				return
			}
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return
			}
			var r reply
			if json.NewDecoder(resp.Body).Decode(&r) != nil {
				return
			}
			if !verify(nodeID, nonce, t.ip, r, secret) {
				return
			}
			src := source{
				url:     fmt.Sprintf("http://%s:%d", t.ip, t.port),
				zatAddr: net.JoinHostPort(t.ip, strconv.Itoa(r.ZATPort)),
			}
			// The transport fields are only believed when the same secret signed them;
			// a stripped or forged pair leaves them empty and the configured policy
			// stands, so a downgrade attempt cannot switch a terminal to plaintext.
			if verifyTransport(nodeID, nonce, t.ip, r, secret) {
				src.tlsMode = zat.TLSMode(r.ZATTLS, "")
				src.spkki = zat.CanonicalPin(r.ZATSPKI)
			}
			select {
			case found <- result{src: src, done: true}:
				cancel()
			default:
			}
		}(t)
	}
	go func() { wg.Wait(); close(found) }()
	for r := range found {
		if r.done {
			return r.src, true
		}
	}
	return source{}, false
}

// verify checks the server's HMAC over this terminal's id, nonce and the
// discovered ZAT port.
func verify(nodeID, nonce, host string, r reply, secret string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s|%s|%s|%s|%d", nodeID, nonce, r.ServerID, host, r.ZATPort)
	want, err := hex.DecodeString(r.HMAC)
	if err != nil {
		return false
	}
	return hmac.Equal(mac.Sum(nil), want)
}

// verifyTransport checks the second signature that covers the TLS advertisement. A
// source that predates TLS sends no hmac_tls, which is a legitimate "unknown" rather
// than an attack, so the caller keeps whatever policy it already had.
func verifyTransport(nodeID, nonce, host string, r reply, secret string) bool {
	if r.HMACTLS == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s|%s|%s|%s|%d|%s|%s", nodeID, nonce, r.ServerID, host, r.ZATPort, r.ZATTLS, r.ZATSPKI)
	want, err := hex.DecodeString(r.HMACTLS)
	if err != nil {
		return false
	}
	return hmac.Equal(mac.Sum(nil), want)
}

func candidateIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
				continue
			}
			mask := ipnet.Mask
			if len(mask) != 4 {
				continue
			}
			network := ip.Mask(mask)
			// Scan the /24 containing this interface address; larger LANs still
			// cover the usual flat home network without a 65k-host probe.
			prefix := network[:3]
			for host := 1; host < 254; host++ {
				cand := net.IPv4(prefix[0], prefix[1], prefix[2], byte(host))
				s := cand.String()
				if s == ip.String() || seen[s] {
					continue
				}
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}
