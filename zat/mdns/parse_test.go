package mdns

import (
	"net"
	"strings"
	"testing"

	"github.com/miekg/dns"
)

// roundTrip forces the collector to read what a browser reads off the wire, name
// compression included, instead of the in-memory objects.
func roundTrip(t *testing.T, m *dns.Msg) *dns.Msg {
	t.Helper()
	wire, err := m.Pack()
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	back := new(dns.Msg)
	if err := back.Unpack(wire); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	return back
}

// stateSize counts everything the collector remembers, so a test can say "this
// packet was noise" without depending on which internal map would have grown.
func stateSize(c *collector) int {
	return len(c.names) + len(c.srv) + len(c.hosts) + len(c.addrs)
}

func TestCollectorParsesOnePacketAnnouncement(t *testing.T) {
	c := newCollector()
	c.addMsg(roundTrip(t, testAdvertised().announce()))
	got := c.entries()
	if len(got) != 1 {
		t.Fatalf("entries = %d, want 1: %+v", len(got), got)
	}
	e := got[0]
	if e.Instance != "srv-9" || e.Host != "hifi-pi" || e.ZATPort != 7800 || e.HTTPPort != 9090 {
		t.Fatalf("entry = %+v", e)
	}
	if !e.Addr.Equal(net.ParseIP("192.168.1.20")) {
		t.Fatalf("addr = %v", e.Addr)
	}
	if strings.Join(e.Text, " ") != "port=7800 ver=1 caps=flac,alac node=srv-9 http=9090" {
		t.Fatalf("text = %v", e.Text)
	}
	if names := c.instanceNames(); len(names) != 1 || names[0] != "srv-9" {
		t.Fatalf("instance names = %v", names)
	}
	if qs := c.followUp(); len(qs) != 0 {
		t.Fatalf("complete entry still asks for %d records", len(qs))
	}
}

// A responder may answer a PTR with nothing but the pointer. The browser has to
// chase SRV/TXT and then the A record, or it never learns an address to probe.
func TestCollectorChasesRecordsAcrossPackets(t *testing.T) {
	a := testAdvertised()
	c := newCollector()

	ptrOnly := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true, Answer: []dns.RR{a.ptr(DefaultTTL)}}
	c.addMsg(roundTrip(t, ptrOnly))
	if names := c.instanceNames(); len(names) != 1 || names[0] != "srv-9" {
		t.Fatalf("PTR not recorded: %v", names)
	}
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("an unresolvable PTR produced a candidate: %+v", got)
	}
	qs := c.followUp()
	if len(qs) != 2 {
		t.Fatalf("follow-up questions = %d, want SRV+TXT: %v", len(qs), qs)
	}
	for _, q := range qs {
		if q.Name != "srv-9."+ServiceName() {
			t.Fatalf("follow-up asked for %s", q.Name)
		}
	}
	if c.followUp() != nil {
		t.Fatal("the same follow-up would be sent twice, burning the browse window")
	}

	srvTxt := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true, Answer: []dns.RR{a.srv(DefaultTTL), a.txt(DefaultTTL)}}
	c.addMsg(roundTrip(t, srvTxt))
	if e := c.srv["srv-9"]; e == nil || e.ZATPort != 7800 || e.Text == nil || e.Host != "hifi-pi" {
		t.Fatalf("SRV/TXT not recorded: %+v", e)
	}
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("candidate without an address: %+v", got)
	}
	qs = c.followUp()
	if len(qs) != 1 || qs[0].Qtype != dns.TypeA || qs[0].Name != "hifi-pi.local." {
		t.Fatalf("host lookup = %v, want the A record for hifi-pi.local.", qs)
	}

	host := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true, Answer: a.aRecords(DefaultTTL)}
	c.addMsg(roundTrip(t, host))
	got := c.entries()
	if len(got) != 1 || !got[0].Addr.Equal(net.ParseIP("192.168.1.20")) || got[0].ZATPort != 7800 {
		t.Fatalf("entries after the chase = %+v", got)
	}
}

func TestCollectorLinksAddressInEitherOrder(t *testing.T) {
	a := testAdvertised()
	c := newCollector()
	// A first, SRV second: the pointer is only resolvable when both are in.
	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: a.aRecords(DefaultTTL)}))
	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{a.srv(DefaultTTL), a.txt(DefaultTTL), a.ptr(DefaultTTL)}}))
	got := c.entries()
	if len(got) != 1 || !got[0].Addr.Equal(net.ParseIP("192.168.1.20")) {
		t.Fatalf("entries = %+v", got)
	}
}

// A browse result becomes a probe target, so records that are not ours must not
// leak in: another service type, a nested instance label, and queries on the wire.
func TestCollectorIgnoresForeignMessages(t *testing.T) {
	c := newCollector()
	a := testAdvertised()

	query := new(dns.Msg)
	query.Question = []dns.Question{question(ServiceName(), dns.TypePTR)}
	before := stateSize(c)
	c.addMsg(roundTrip(t, query))
	c.addMsg(nil)
	if stateSize(c) != before {
		t.Fatal("a query changed the state")
	}

	foreign := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{
		&dns.PTR{Hdr: header("_roon-ts._tcp.local.", dns.TypePTR, DefaultTTL), Ptr: "Roon._roon-ts._tcp.local."},
		&dns.SRV{Hdr: header("nested.deeper._roon-ts._tcp.local.", dns.TypeSRV, DefaultTTL), Target: "n.local.", Port: 4},
		&dns.TXT{Hdr: header("other._zephyr-audio._tcp.local.", dns.TypeTXT, DefaultTTL), Txt: []string{"http=1"}},
		&dns.A{Hdr: header("gateway.local.", dns.TypeA, DefaultTTL), A: net.ParseIP("192.168.1.1")},
	}}
	c.addMsg(roundTrip(t, foreign))
	// Another service's PTR may never name an instance, and nothing without an SRV
	// may name a host, so no candidate can come out of this packet.
	if names := c.instanceNames(); len(names) != 0 {
		t.Fatalf("foreign PTR counted: %v", names)
	}
	if len(c.hosts) != 0 {
		t.Fatalf("foreign SRV counted: %v", c.hosts)
	}
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("foreign services became candidates: %+v", got)
	}

	// Our own instance, but pointed at by a service type we do not own.
	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{
		&dns.PTR{Hdr: header("_other._tcp.local.", dns.TypePTR, DefaultTTL), Ptr: "srv-9." + ServiceName()},
	}}))
	if len(c.entries()) != 0 {
		t.Fatal("a PTR from another service type counted")
	}
	// Same instance, correct service type: now it counts.
	c.addMsg(roundTrip(t, a.announce()))
	if got := c.entries(); len(got) != 1 || got[0].Instance != "srv-9" {
		t.Fatalf("entries = %+v", got)
	}
}

// Repeated packets are the norm on a LAN: several interfaces, several responders,
// and the periodic re-announcement all deliver the same records.
func TestCollectorIsIdempotent(t *testing.T) {
	a := testAdvertised()
	c := newCollector()
	c.addMsg(roundTrip(t, a.announce()))
	before := stateSize(c)
	if len(c.entries()) != 1 {
		t.Fatalf("first announcement produced %+v", c.entries())
	}
	for i := 0; i < 3; i++ {
		c.addMsg(roundTrip(t, a.announce()))
		if stateSize(c) != before {
			t.Fatalf("repeating the same records grew the state (%d)", i)
		}
		if qs := c.followUp(); len(qs) != 0 {
			t.Fatalf("a repeat re-opened lookups, which would spam the LAN: %v", qs)
		}
	}
	got := c.entries()
	if len(got) != 1 {
		t.Fatalf("entries = %d, want 1: %+v", len(got), got)
	}
	if names := c.instanceNames(); len(names) != 1 {
		t.Fatalf("instance names = %v", names)
	}
}

func TestCollectorTakesPortsFromTXTWhenSRVIsAbsent(t *testing.T) {
	c := newCollector()
	msg := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{
		txtRecord("srv-9." + ServiceName()),
	}}
	c.addMsg(roundTrip(t, msg))
	e := c.srv["srv-9"]
	if e == nil {
		t.Fatal("no state for the instance")
	}
	if e.ZATPort != 7800 || e.HTTPPort != 9090 {
		t.Fatalf("ports from TXT = %d/%d, want 7800/9090", e.ZATPort, e.HTTPPort)
	}
	// No address means nothing to dial, so it must not reach the candidate list.
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("address-less entry offered: %+v", got)
	}
}

// txtRecord is the TXT record of the test advertisement, spelled out so the test shows
// which fields the parser is expected to read.
func txtRecord(name string) *dns.TXT {
	return &dns.TXT{Hdr: header(name, dns.TypeTXT, DefaultTTL), Txt: TXT(Params{
		Instance: "srv-9", ZATPort: 7800, HTTPPort: 9090, ProtoVersion: "1", Caps: []string{"flac", "alac"},
	})}
}
