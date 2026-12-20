package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sweepPorts are the HTTP ports a remote guesses at when it has neither an mDNS answer
// nor an explicit -server. The default {80, 8080} covers the standard install (80) and
// the historical binding the agent's own fallback sweep probes (8080).
// ZEPHYR_REMOTE_SWEEP_PORTS overrides the table with a comma-separated list so a
// deployment on non-standard ports still sweeps. Anything else has to come from
// mDNS or -server.
var sweepPorts = resolveSweepPorts(os.Getenv("ZEPHYR_REMOTE_SWEEP_PORTS"))

// resolveSweepPorts parses a comma-separated port list, dropping blanks and invalid
// entries; an empty or wholly-invalid value falls back to the conservative defaults.
func resolveSweepPorts(raw string) []int {
	var ports []int
	seen := map[int]bool{}
	for _, f := range strings.Split(raw, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		p, err := strconv.Atoi(f)
		if err != nil || p <= 0 || p > 65535 || seen[p] {
			continue
		}
		seen[p] = true
		ports = append(ports, p)
	}
	if len(ports) == 0 {
		return []int{80, 8080}
	}
	return ports
}

const (
	sweepDialTimeout = 250 * time.Millisecond
	sweepProbeBudget = 4 * time.Second
	sweepWorkers     = 96
)

// sweepSubnets returns the /24s this machine is attached to, skipping the
// interfaces where a sweep would be meaningless or rude: loopback, the link-local
// APIPA range, and the Hyper-V virtual switches.
func sweepSubnets() []*net.IPNet {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []*net.IPNet
	for _, ifi := range ifs {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		if strings.HasPrefix(strings.ToLower(ifi.Name), "vethernet") ||
			strings.Contains(strings.ToLower(ifi.Name), "loopback") {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := n.IP.To4()
			if v4 == nil || v4.IsLinkLocalUnicast() {
				continue
			}
			// A /24 window keeps the candidate list at 254 addresses regardless of
			// how wide the real mask is; a server outside it is reachable by
			// -server, which is the honest answer for a routed network.
			out = append(out, &net.IPNet{IP: v4.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)})
		}
	}
	return out
}

// sweep is the fallback discovery for the case this LAN actually hits: Wi-Fi
// access points that filter multicast, so no mDNS answer ever arrives. It is the
// same strategy the agent uses (internal precedent: agent/internal/discover
// falls back to a /24 sweep when the browse comes up empty).
//
// A TCP connect is checked before any HTTP request so the sweep costs the network
// almost nothing: 254 hosts x 2 ports, and only the handful with an open port get
// a real request.
func sweep(ctx context.Context) []discoveredServer {
	nets := sweepSubnets()
	if len(nets) == 0 {
		if debugOn() {
			fmt.Fprintln(os.Stderr, "[debug] 本机没有可扫描的 IPv4 网段")
		}
		return nil
	}
	own := localAddrs()
	type host struct{ ip net.IP }
	var jobs []host
	seen := map[string]bool{}
	for _, n := range nets {
		for i := 1; i <= 254; i++ {
			ip := append(net.IP{}, n.IP...)
			ip[3] = byte(i)
			key := ip.String()
			if seen[key] || own[key] {
				continue
			}
			seen[key] = true
			jobs = append(jobs, host{ip: ip})
		}
	}
	if debugOn() {
		fmt.Fprintf(os.Stderr, "[debug] 扫描 %d 个地址 x %d 端口\n", len(jobs), len(sweepPorts))
	}

	sctx, cancel := context.WithTimeout(ctx, sweepProbeBudget)
	defer cancel()

	open := make(chan string, len(jobs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, sweepWorkers)
	for _, j := range jobs {
		wg.Add(1)
		go func(ip net.IP) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-sctx.Done():
				return
			}
			for _, port := range sweepPorts {
				if sctx.Err() != nil {
					return
				}
				addr := net.JoinHostPort(ip.String(), itoa(port))
				d, err := net.DialTimeout("tcp", addr, sweepDialTimeout)
				if err != nil {
					continue
				}
				_ = d.Close()
				open <- "http://" + addr
			}
		}(j.ip)
	}
	go func() { wg.Wait(); close(open) }()

	var out []discoveredServer
	for base := range open {
		c, err := newClient(base)
		if err != nil {
			continue
		}
		c.http.Timeout = 1500 * time.Millisecond
		if err := c.probe(sctx); err != nil {
			continue
		}
		out = append(out, discoveredServer{
			base:     c.base,
			name:     c.name,
			version:  c.health.Version,
			playGate: c.health.PlayGate,
		})
	}
	return dedupeServers(out)
}

// localAddrs are the addresses of this machine, so a sweep never probes itself.
func localAddrs() map[string]bool {
	out := map[string]bool{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			out[n.IP.String()] = true
		}
	}
	return out
}

func dedupeServers(in []discoveredServer) []discoveredServer {
	seen := map[string]bool{}
	var out []discoveredServer
	for _, s := range in {
		if seen[s.base] {
			continue
		}
		seen[s.base] = true
		out = append(out, s)
	}
	return out
}
