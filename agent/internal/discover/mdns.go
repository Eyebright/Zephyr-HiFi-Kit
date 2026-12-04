package discover

import (
	"context"
	"strconv"

	"hifihub/zat/mdns"
)

// browseTargets asks mDNS where the ZAT sources are. Nothing here is trusted: the
// TXT records only say which addresses to probe, and probeTargets accepts one
// after it signs a /api/v1/discover reply with this terminal's node secret.
//
// The browse is the reason the terminal can live next to avahi: mdns.Browse sends
// its PTR query from an ephemeral port with the unicast-response bit set, so it
// neither binds UDP/5353 nor needs to join the multicast group.
func browseTargets(ctx context.Context, logf func(string, ...any)) []target {
	entries, err := mdns.Browse(ctx, mdns.BrowseWindow)
	if err != nil {
		logf("discover: mdns browse failed: %v", err)
	}
	var out []target
	seen := map[string]bool{}
	for _, e := range entries {
		for _, t := range entryTargets(e) {
			key := t.ip + ":" + strconv.Itoa(t.port)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, t)
		}
	}
	return out
}

// entryTargets turns one advertisement into HTTP probe targets. The advertised ZAT
// port (e.ZATPort) is deliberately unused: the port the terminal dials has to come
// back signed, otherwise a responder on the LAN could point the terminal at an
// attacker-controlled listener.
func entryTargets(e mdns.Entry) []target {
	httpPort := mdns.TXTPort(e.Text, "http=", defaultServerPort)
	ip := e.Addr.To4()
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return nil
	}
	out := make([]target, 0, 2)
	for _, p := range scanPorts(httpPort) {
		out = append(out, target{ip: ip.String(), port: p})
	}
	return out
}
