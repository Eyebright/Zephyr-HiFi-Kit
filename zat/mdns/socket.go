package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"

	"golang.org/x/net/ipv4"
)

// openResponder binds UDP/5353 with the reuse options set before the bind, then
// joins the mDNS group on every interface it can. Partial success is the normal
// case: a down or multicast-incapable interface is skipped, and the advertisement
// keeps working on the ones that joined.
func openResponder(ifaces []net.Interface, logf func(string, ...any)) (*ipv4.PacketConn, []net.Interface, error) {
	lc := net.ListenConfig{Control: reuseControl}
	anyAddr := net.JoinHostPort("0.0.0.0", strconv.Itoa(Port))
	conn, err := lc.ListenPacket(context.Background(), "udp4", anyAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("mdns: bind %s: %w", anyAddr, err)
	}
	udp, ok := conn.(*net.UDPConn)
	if !ok {
		conn.Close()
		return nil, nil, errors.New("mdns: bound a non-UDP socket")
	}
	pc := ipv4.NewPacketConn(udp)
	// Loopback on: two processes on one machine (the server and a test terminal,
	// or two servers on a dev box) must see each other's announcements.
	if err := pc.SetMulticastLoopback(true); err != nil {
		logf("mdns: multicast loopback: %v", err)
	}
	// RFC 6762 §3: mDNS packets carry a hop limit of 255 so they never leave the link.
	if err := pc.SetMulticastTTL(255); err != nil {
		logf("mdns: multicast ttl: %v", err)
	}
	if err := pc.SetControlMessage(ipv4.FlagInterface, true); err != nil {
		logf("mdns: interface control messages: %v", err)
	}
	group := &net.UDPAddr{IP: groupIP()}
	var joined []net.Interface
	for _, ifi := range ifaces {
		if err := pc.JoinGroup(&ifi, group); err != nil {
			logf("mdns: join "+GroupIPv4+" on %s: %v", ifi.Name, err)
			continue
		}
		joined = append(joined, ifi)
	}
	if len(joined) == 0 {
		pc.Close()
		return nil, nil, fmt.Errorf("mdns: could not join %s on any interface", GroupIPv4)
	}
	return pc, joined, nil
}

func groupIP() net.IP { return net.ParseIP(GroupIPv4).To4() }

func groupAddr() *net.UDPAddr { return &net.UDPAddr{IP: groupIP(), Port: Port} }

// multicastInterfaces lists the interfaces an announcement can leave through.
func multicastInterfaces() []net.Interface {
	list, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []net.Interface
	for _, ifi := range list {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		out = append(out, ifi)
	}
	return out
}

// interfaceAddrs collects the IPv4 addresses a terminal can dial, one A record per
// address. Link-local and loopback are skipped: they are reachable from this host
// only, so advertising them just adds a probe that always fails.
func interfaceAddrs(ifaces []net.Interface) []net.IP {
	var out []net.IP
	seen := map[string]bool{}
	for _, ifi := range ifaces {
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() || v4.IsLinkLocalUnicast() {
				continue
			}
			if !seen[v4.String()] {
				seen[v4.String()] = true
				out = append(out, v4)
			}
		}
	}
	return out
}
