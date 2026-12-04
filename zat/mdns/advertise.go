package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
)

// goodbyeGap separates the two goodbye packets. RFC 6762 §10.4 suggests a second
// copy because a single multicast datagram is easy to lose; the gap stays far below
// the library's usual one second so a controlled shutdown is not held up.
const goodbyeGap = 200 * time.Millisecond

// Advertiser owns one live advertisement: a responder that answers queries for the
// service and a publisher that keeps other caches warm.
type Advertiser struct {
	params   Params
	inst     *advertised
	name     string
	ifaces   []net.Interface
	pc       *ipv4.PacketConn
	logf     func(string, ...any)
	done     chan struct{}
	stopOnce sync.Once
}

// Start claims a collision-free instance name, binds UDP/5353 and announces the
// service. A failure is not fatal to the caller: port 5353 may be held by a stack
// that refuses to share it, or the host may have no multicast-capable interface.
// The server logs a warning and terminals keep using the signed /24 discovery.
func Start(ctx context.Context, p Params) (*Advertiser, error) {
	if p.ZATPort <= 0 || p.ZATPort > 65535 {
		return nil, errors.New("mdns: missing ZAT port")
	}
	serviceType, err := normalizeServiceType(p.ServiceType)
	if err != nil {
		return nil, err
	}
	p.ServiceType = serviceType
	p.Text = append([]string(nil), p.Text...)
	logf := p.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	base := SanitizeInstance(p.Instance)
	// The collision check browses from an ephemeral port, so it works even while
	// avahi owns 5353. An unreadable LAN just means we take the preferred name
	// without asking, which is the normal outcome on a home network.
	taken, _ := takenInstances(ctx, p.ServiceType)
	name := PickName(base, taken)
	if name == "" {
		return nil, fmt.Errorf("mdns: no free instance name for %q", base)
	}
	ifaceList := p.Interfaces
	if len(ifaceList) == 0 {
		ifaceList = multicastInterfaces()
	}
	if len(ifaceList) == 0 {
		return nil, errors.New("mdns: no multicast-capable interface")
	}
	addrs := interfaceAddrs(ifaceList)
	if len(addrs) == 0 {
		return nil, errors.New("mdns: no routable IPv4 address to advertise")
	}
	a := &Advertiser{
		params: p,
		inst:   newAdvertised(p, name, addrs),
		name:   name,
		logf:   logf,
		done:   make(chan struct{}),
	}
	pc, joined, err := openResponder(ifaceList, logf)
	if err != nil {
		return nil, err
	}
	a.pc, a.ifaces = pc, joined
	go a.serve()
	go a.announce()
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				a.Stop()
			case <-a.done:
			}
		}()
	}
	return a, nil
}

// Instance is the name actually announced, which differs from Params.Instance
// after a collision rename.
func (a *Advertiser) Instance() string {
	if a == nil {
		return ""
	}
	return a.name
}

// TXT renders the records of the live advertisement. `node` keeps the configured
// discovery id even after a collision rename: it has to match the `server_id` in
// the signed /api/v1/discover reply, while only the DNS instance name is free to
// grow a `-2` suffix.
func (a *Advertiser) TXT() []string {
	if a == nil {
		return nil
	}
	return TXT(a.params)
}

// serve answers the queries this advertisement can respond to. The loop ends when
// the socket closes, which is what Stop does.
func (a *Advertiser) serve() {
	buf := make([]byte, maxMsg)
	for {
		n, cm, from, err := a.pc.ReadFrom(buf)
		if err != nil {
			return
		}
		src, ok := from.(*net.UDPAddr)
		if !ok || n <= 0 {
			continue
		}
		q := new(dns.Msg)
		if q.Unpack(buf[:n]) != nil {
			continue
		}
		resp := a.inst.answer(q)
		if resp == nil {
			continue
		}
		// mDNS responses carry ID 0 (RFC 6762 §18); echoing the query id instead
		// also keeps a legacy unicast DNS-SD client such as `dig` happy.
		resp.Id = q.Id
		b, err := resp.Pack()
		if err != nil {
			a.logf("mdns: pack answer: %v", err)
			continue
		}
		if wantsUnicast(q) {
			if _, err := a.pc.WriteTo(b, nil, src); err != nil {
				a.logf("mdns: unicast answer to %s: %v", src, err)
			}
			continue
		}
		a.writeGroup(b, cm)
	}
}

// announce publishes the record set so a browser needs one packet, not a
// question/answer round-trip, and then repeats it well before the TTL expires.
func (a *Advertiser) announce() {
	ticker := time.NewTicker(refreshGap)
	defer ticker.Stop()
	for i := 0; i < announceBurst; i++ {
		if i > 0 {
			select {
			case <-time.After(announceGap):
			case <-a.done:
				return
			}
		}
		a.sendAll(a.inst.announce())
	}
	for {
		select {
		case <-a.done:
			return
		case <-ticker.C:
			a.sendAll(a.inst.announce())
		}
	}
}

// Stop withdraws the advertisement. Safe to call more than once.
func (a *Advertiser) Stop() {
	if a == nil {
		return
	}
	a.stopOnce.Do(func() {
		if a.pc != nil {
			for i := 0; i < announceBurst; i++ {
				if i > 0 {
					time.Sleep(goodbyeGap)
				}
				a.sendAll(a.inst.goodbye())
			}
		}
		close(a.done)
		if a.pc != nil {
			a.pc.Close()
		}
	})
}

func (a *Advertiser) sendAll(m *dns.Msg) {
	if m == nil {
		return
	}
	b, err := m.Pack()
	if err != nil {
		a.logf("mdns: pack: %v", err)
		return
	}
	a.multicast(b)
}

// multicast sends one packet out of every interface that joined the group, so a
// multi-homed server is reachable from each of its LANs.
func (a *Advertiser) multicast(b []byte) {
	dst := groupAddr()
	for _, ifi := range a.ifaces {
		if _, err := a.pc.WriteTo(b, &ipv4.ControlMessage{IfIndex: ifi.Index}, dst); err != nil {
			a.logf("mdns: send on %s: %v", ifi.Name, err)
		}
	}
}

// writeGroup answers a multicast query on the interface it arrived on. Without the
// incoming index the kernel picks the interface from the route, which on a
// multi-homed host can be the wrong LAN.
func (a *Advertiser) writeGroup(b []byte, cm *ipv4.ControlMessage) {
	var out *ipv4.ControlMessage
	if cm != nil {
		out = &ipv4.ControlMessage{IfIndex: cm.IfIndex}
	}
	if _, err := a.pc.WriteTo(b, out, groupAddr()); err != nil {
		a.logf("mdns: multicast answer: %v", err)
	}
}

// wantsUnicast reports whether any question asked for a unicast reply, which is how
// a browser that never bound 5353 gets an answer at all.
func wantsUnicast(q *dns.Msg) bool {
	for _, question := range q.Question {
		if question.Qclass&bitCacheFlush != 0 {
			return true
		}
	}
	return false
}
