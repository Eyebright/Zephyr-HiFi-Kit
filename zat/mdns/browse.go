package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/miekg/dns"
)

// Browse asks the LAN which ZAT sources are advertising themselves.
//
// The query leaves an ephemeral local port and carries the RFC 6762 §5.4
// unicast-response bit, so replies come back to that port. That is what makes the
// terminal side coexist with whatever else owns UDP/5353 (avahi, Bonjour,
// systemd-resolved): it never binds the mDNS port and never needs a multicast
// group membership, it only needs to send one datagram to the group.
//
// Nothing in the result is trusted as an address to dial: entryTargets in the
// agent uses the records only as probe hints, and the server is accepted after it
// signs a /api/v1/discover reply with the node secret (PROTOCOL.md §4).
func Browse(ctx context.Context, window time.Duration) ([]Entry, error) {
	return BrowseService(ctx, window, ServiceType)
}

// BrowseService resolves advertisements of ServiceType or AgentServiceType.
// An empty serviceType selects the audio service, just like Browse. Results are
// untrusted discovery hints; callers must authenticate them before use.
func BrowseService(ctx context.Context, window time.Duration, serviceType string) ([]Entry, error) {
	c, err := browse(ctx, window, serviceType)
	return c.entries(), err
}

// TakenInstances browses the service type and returns the instance names already
// claimed. A LAN without a multicast responder yields an empty map and no error,
// which is the normal outcome on a single-server home network. Because the browse
// runs from an ephemeral port, this works even when avahi holds UDP/5353.
func TakenInstances(ctx context.Context) (map[string]bool, error) {
	return takenInstances(ctx, ServiceType)
}

func takenInstances(ctx context.Context, serviceType string) (map[string]bool, error) {
	c, err := browse(ctx, ConflictWindow, serviceType)
	out := make(map[string]bool, len(c.names))
	for _, name := range c.instanceNames() {
		out[name] = true
	}
	return out, err
}

func browse(ctx context.Context, window time.Duration, serviceType string) (*collector, error) {
	serviceType, err := normalizeServiceType(serviceType)
	if err != nil {
		return newCollector(), err
	}
	c := newServiceCollector(serviceType)
	if ctx == nil {
		ctx = context.Background()
	}
	if window <= 0 {
		window = BrowseWindow
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: 0})
	if err != nil {
		return c, fmt.Errorf("mdns: browse socket: %w", err)
	}
	defer conn.Close()
	group := &net.UDPAddr{IP: net.ParseIP(GroupIPv4), Port: Port}
	if err := sendQueries(conn, group, question(c.svcType, dns.TypePTR)); err != nil {
		return c, fmt.Errorf("mdns: browse PTR: %w", err)
	}
	deadline := time.Now().Add(window)
	buf := make([]byte, maxMsg)
	for {
		left := time.Until(deadline)
		select {
		case <-ctx.Done():
			left = 0
		default:
		}
		if left <= 0 {
			return c, nil
		}
		if err := conn.SetReadDeadline(time.Now().Add(left)); err != nil {
			return c, nil
		}
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return c, nil
			}
			select {
			case <-ctx.Done():
				return c, nil
			default:
			}
			return c, fmt.Errorf("mdns: browse read: %w", err)
		}
		m := new(dns.Msg)
		if m.Unpack(buf[:n]) != nil {
			continue
		}
		c.addMsg(m)
		if qs := c.followUp(); len(qs) > 0 {
			// One question per packet: RFC 6762 §5.4 discourages multi-question
			// queries and some stacks answer only the first one they see.
			for i := range qs {
				_ = sendQueries(conn, group, qs[i])
			}
		}
	}
}

func question(name string, typ uint16) dns.Question {
	return dns.Question{
		Name:   dns.Fqdn(name),
		Qtype:  typ,
		Qclass: dns.ClassINET | bitCacheFlush, // the QU bit on a question
	}
}

func sendQueries(conn *net.UDPConn, dst *net.UDPAddr, qs ...dns.Question) error {
	m := new(dns.Msg)
	m.Question = qs
	b, err := m.Pack()
	if err != nil {
		return err
	}
	_, err = conn.WriteTo(b, dst)
	return err
}
