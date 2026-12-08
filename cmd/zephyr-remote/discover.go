package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"hifihub/zat/mdns"
)

// discoveredServer is one answered advertisement, confirmed by a /health reply.
//
// mDNS results are hints, not truth: the TXT records are unsigned and the SRV
// target may be stale, so nothing here is used until the HTTP probe on that
// address actually returns a Zephyr health document.
type discoveredServer struct {
	name     string
	base     string
	nodeID   string
	version  string
	playGate bool
}

// discover browses for _zephyr-audio._tcp and probes every answer.
//
// The browse never binds UDP/5353: zat/mdns queries from an ephemeral port with
// the unicast-response bit set, which is what lets this run on a Windows box
// where Bonjour and the DNS client already own the mDNS port.
type discoverOpts struct {
	iface     string
	window    time.Duration
	noSweep   bool // mDNS only
	onlySweep bool // skip mDNS
}

func discover(ctx context.Context, o discoverOpts) ([]discoveredServer, error) {
	window := o.window
	if window <= 0 {
		window = 2 * mdns.BrowseWindow
	}
	var entries []mdns.Entry
	var err error
	if !o.onlySweep {
		entries, err = mdns.Browse(ctx, window)
		// A multicast query is allowed to vanish: the retry is the whole reason a
		// second run finds a server the first one did not.
		if len(entries) == 0 && err == nil && ctx.Err() == nil {
			entries, err = mdns.Browse(ctx, window)
		}
	}
	if debugOn() {
		fmt.Fprintf(os.Stderr, "[debug] mDNS 应答 %d 条 err=%v\n", len(entries), err)
		for _, e := range entries {
			fmt.Fprintf(os.Stderr, "[debug]   instance=%q host=%q addr=%v zat=%d http=%d text=%v\n",
				e.Instance, e.Host, e.Addr, e.ZATPort, e.HTTPPort, e.Text)
		}
	}
	if err != nil {
		return nil, err
	}
	subnet, serr := ifaceSubnet(o.iface)
	if serr != nil {
		return nil, serr
	}
	candidates := candidateBases(entries, subnet)
	if debugOn() {
		for _, s := range candidates {
			fmt.Fprintf(os.Stderr, "[debug] 候选 %s (node=%s)\n", s.base, s.nodeID)
		}
	}
	out := probeAll(ctx, candidates)
	if len(out) > 0 || o.noSweep {
		return dedupeServers(out), nil
	}
	// mDNS answers nothing when an access point filters multicast, which is the
	// common Wi-Fi case. The sweep is the fallback, not a parallel path, so a
	// healthy LAN never pays for it.
	if !o.onlySweep {
		fmt.Fprintln(os.Stderr, "mDNS 无应答, 改用本网段扫描...")
	}
	return append(out, sweep(ctx)...), nil
}

// debugOn turns on the raw browse/probe trace. Discovery fails silently by
// design (a LAN with no responder is normal), so the only way to tell "nothing
// advertised" apart from "advertised but the probe was refused" is to ask.
func debugOn() bool { return strings.TrimSpace(os.Getenv("ZEPHYR_REMOTE_DEBUG")) != "" }

// candidateBases turns advertisements into probeable URLs. An entry may resolve
// to an A record, or only to a hostname, and either may omit the TXT http= hint,
// so a small set of bases per entry is tried rather than one guess.
func candidateBases(entries []mdns.Entry, subnet *net.IPNet) []discoveredServer {
	type key = string
	seen := map[key]bool{}
	var out []discoveredServer
	for _, e := range entries {
		if e.Addr != nil && subnet != nil && !subnet.Contains(e.Addr) {
			continue
		}
		hosts := []string{}
		if ip := e.Addr.String(); ip != "<nil>" {
			hosts = append(hosts, ip)
		}
		if h := strings.TrimSuffix(e.Host, ".local"); h != "" {
			if ips, err := net.LookupHost(h + ".local"); err == nil && len(ips) > 0 {
				hosts = append(hosts, ips[0])
			} else {
				hosts = append(hosts, h+".local")
			}
		}
		ports := []int{}
		if e.HTTPPort > 0 {
			ports = append(ports, e.HTTPPort)
		}
		for _, p := range []int{80, 8080} {
			if !containsInt(ports, p) {
				ports = append(ports, p)
			}
		}
		for _, h := range hosts {
			for _, p := range ports {
				base := fmt.Sprintf("http://%s", net.JoinHostPort(h, itoa(p)))
				if seen[base] {
					continue
				}
				seen[base] = true
				out = append(out, discoveredServer{
					base:   base,
					nodeID: txtValue(e.Text, "node="),
					name:   e.Instance,
				})
			}
		}
	}
	return out
}

// probeAll confirms candidates in parallel. A LAN usually has one server, so the
// fan-out is bounded by the answer count rather than a port range.
func probeAll(ctx context.Context, candidates []discoveredServer) []discoveredServer {
	type result struct {
		srv discoveredServer
		ok  bool
	}
	ch := make(chan result, len(candidates))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, cand := range candidates {
		wg.Add(1)
		go func(s discoveredServer) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			c, err := newClient(s.base)
			if err != nil {
				return
			}
			c.http.Timeout = 3 * time.Second
			if err := c.probe(pctx); err != nil {
				if debugOn() {
					fmt.Fprintf(os.Stderr, "[debug] 探测失败 %s: %v\n", s.base, err)
				}
				return
			}
			s.base = c.base
			// display_name is what the operator chose, so it wins over the DNS
			// instance label; the label is the fallback for an unnamed server.
			if c.name != "" {
				s.name = c.name
			}
			s.version = c.health.Version
			s.playGate = c.health.PlayGate
			ch <- result{srv: s, ok: true}
		}(cand)
	}
	wg.Wait()
	close(ch)
	var out []discoveredServer
	for r := range ch {
		if r.ok {
			out = append(out, r.srv)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].name != out[j].name {
			return out[i].name < out[j].name
		}
		return out[i].base < out[j].base
	})
	return out
}

// ifaceSubnet maps the -iface value (interface name or one of its addresses) to a
// v4 subnet so a multi-homed machine can ignore advertisements that arrived on
// another network. An empty value means "accept everything".
func ifaceSubnet(iface string) (*net.IPNet, error) {
	iface = strings.TrimSpace(iface)
	if iface == "" {
		return nil, nil
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	for _, ifi := range ifs {
		if !strings.EqualFold(ifi.Name, iface) {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return &net.IPNet{IP: n.IP.Mask(n.Mask), Mask: n.Mask}, nil
			}
		}
		return nil, fmt.Errorf("接口 %s 没有 IPv4 地址", iface)
	}
	// Accept a literal address instead of a name.
	if ip := net.ParseIP(iface); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return &net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}, nil
		}
	}
	return nil, fmt.Errorf("找不到网络接口 %q", iface)
}

func txtValue(text []string, prefix string) string {
	for _, kv := range text {
		if v, ok := strings.CutPrefix(strings.TrimSpace(kv), prefix); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func containsInt(list []int, v int) bool {
	for _, n := range list {
		if n == v {
			return true
		}
	}
	return false
}

func itoa(n int) string {
	return strings.TrimSpace(fmt.Sprintf("%d", n))
}
