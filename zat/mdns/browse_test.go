package mdns

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// raopService stands in for a service type this package does not model. The fixture
// below is the shape an AirPlay renderer actually publishes, spelled with the wire
// conventions that matter here: an instance label built from a MAC address plus a
// device name that contains a space, an SRV target that is the device's own host
// rather than a hostname of this machine, and opaque key=value TXT strings.
const raopService = "_raop._tcp"

// raopLabel is the instance label the fixture below publishes, as the collector hands
// it back. A DNS name arrives in text form, so the characters a label may carry but a
// text name may not — the "@" and the space of a renderer name — come escaped. That
// spelling is canonical rather than an artefact: it is the same string the follow-up
// question is built from, and it packs back to the responder's own label bytes, which
// is what the wire assertion in TestCollectorResolvesForeignServiceTriple pins. A
// caller that wants the device name reads it from TXT.
const raopLabel = `aabbccddeeff\@living\ room`

func raopAdvertisement() *advertised {
	// Params.ZATPort is only the SRV port here; nothing ZAT-specific is rendered
	// because Params.Text is what the fixture wants to publish.
	return newAdvertised(Params{
		ServiceType: raopService,
		HostLabel:   "MMPTAABBCCDDEEFF",
		ZATPort:     7000,
		Text:        []string{"et=35", "md=AppleTV,3,1", "am=AppleTV4,1", "pk=b5abf8d0c4a1", "cn=0,1,2"},
	}, "AABBCCDDEEFF@Living Room", []net.IP{net.ParseIP("192.168.1.42")})
}

// The general browse is the only place a service type arrives as caller input, so both
// spellings a browser meets have to work: the constant form a package exports and the
// wire form a previous browse reported.
func TestNormalizeBrowseTypeAcceptsGeneralTypes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{raopService, raopService},
		{"_raop._tcp.local", raopService},
		{"_raop._tcp.local.", raopService},
		{"_AIRPLAY._TCP.local.", "_airplay._tcp"},
		{"  _printer._udp  ", "_printer._udp"},
		{"_companion-link._tcp.local", "_companion-link._tcp"},
		{ServiceType, ServiceType},
		{AgentServiceType, AgentServiceType},
	} {
		got, err := normalizeBrowseType(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("normalizeBrowseType(%q) = %q, %v, want %q", tc.in, got, err, tc.want)
		}
		// The normalised form is what the PTR question is built from, so an accepted
		// type must yield exactly one domain-suffixed FQDN and never ".local.local".
		if name := serviceName(got); name != dns.Fqdn(tc.want+"."+Domain) {
			t.Fatalf("normalizeBrowseType(%q) queries %s", tc.in, name)
		}
	}
	// A general browse of our own type asks the same question Browse does.
	if serviceName(ServiceType) != ServiceName() {
		t.Fatalf("the general path would browse a different name than Browse")
	}
}

// Refusing absurd input is not ceremony: an unvalidated name is pasted into a query,
// so a caller's typo could ask about a service nobody owns and then be handed back
// whatever a hostile responder attaches to it.
func TestNormalizeBrowseTypeRefusesMalformedTypes(t *testing.T) {
	for _, in := range []string{
		"", "   ", "local.", "_raop", "_raop.", "._tcp", "_raop._ip", "_raop._tcp.local.local",
		"_raop._tcp.example.com", "_raop.sub._tcp", "_raop._tcp..", "_raop ._tcp",
		"_raop/_tcp.local", "raop._tcp", "_\u4e26._tcp", "_" + strings.Repeat("x", MaxLabels),
	} {
		got, err := normalizeBrowseType(in)
		if err == nil {
			t.Fatalf("accepted %q as %q", in, got)
		}
		// The entry point has to fail before it opens a socket, the way the ZAT
		// browse does, so a mistyped type cannot put traffic on the LAN.
		entries, err := BrowseType(context.Background(), time.Second, in)
		if err == nil || len(entries) != 0 {
			t.Fatalf("BrowseType(%q) = %v, %v", in, entries, err)
		}
	}
}

// Widening the browse must not widen what may be advertised, or a mistyped service
// would let a node claim a service type PROTOCOL.md does not define.
func TestGeneralBrowseDoesNotWeakenZATValidation(t *testing.T) {
	for _, in := range []string{raopService, "_airplay._tcp", "_raop._tcp.local"} {
		if got, err := normalizeServiceType(in); err == nil {
			t.Fatalf("normalizeServiceType(%q) = %q, want a refusal", in, got)
		}
		if entries, err := BrowseService(context.Background(), 0, in); err == nil || len(entries) != 0 {
			t.Fatalf("BrowseService(%q) = %v, %v", in, entries, err)
		}
		if adv, err := Start(context.Background(), Params{ZATPort: 7800, ServiceType: in}); err == nil || adv != nil {
			t.Fatalf("Start(%q) = %v, %v", in, adv, err)
		}
	}
}

// Browsing an unknown service still has to travel the whole chase: a responder may
// answer a PTR with the pointer alone, and a caller cannot dial a speaker it has only
// a name for.
func TestCollectorResolvesForeignServiceTriple(t *testing.T) {
	a := raopAdvertisement()
	label := raopLabel
	c := newServiceCollector(raopService)

	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{a.ptr(DefaultTTL)}}))
	if names := c.instanceNames(); len(names) != 1 || names[0] != label {
		t.Fatalf("PTR not recorded: %v", names)
	}
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("an unresolved PTR produced a candidate: %+v", got)
	}
	qs := c.followUp()
	if len(qs) != 2 {
		t.Fatalf("follow-up questions = %d, want SRV+TXT: %v", len(qs), qs)
	}
	for _, q := range qs {
		// Chased under the browsed type, and with the instance label reattached
		// verbatim: an AirPlay name carries characters no ZAT id ever uses.
		if q.Name != label+"."+serviceName(raopService) {
			t.Fatalf("follow-up asked for %s", q.Name)
		}
	}
	// Reattaching it verbatim must not mean re-escaping it: the question has to carry
	// the responder's own label bytes, or the chase asks about a device nobody owns.
	wire, err := (&dns.Msg{Question: []dns.Question{qs[0]}}).Pack()
	if err != nil {
		t.Fatalf("pack follow-up: %v", err)
	}
	if !strings.Contains(string(wire), "aabbccddeeff@living room") {
		t.Fatalf("follow-up question put the text escapes on the wire: %x", wire)
	}
	if c.followUp() != nil {
		t.Fatal("the same follow-up would be sent twice, burning the browse window")
	}

	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: []dns.RR{a.srv(DefaultTTL), a.txt(DefaultTTL)}}))
	if got := c.entries(); len(got) != 0 {
		t.Fatalf("candidate without an address: %+v", got)
	}
	qs = c.followUp()
	if len(qs) != 1 || qs[0].Qtype != dns.TypeA || qs[0].Name != "mmptaabbccddeeff.local." {
		t.Fatalf("host lookup = %v, want the A record for the SRV target", qs)
	}

	c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true, Answer: a.aRecords(DefaultTTL)}))
	got := c.entries()
	if len(got) != 1 {
		t.Fatalf("entries = %d, want 1: %+v", len(got), got)
	}
	e := got[0]
	if e.Instance != label || e.ZATPort != 7000 || !e.Addr.Equal(net.ParseIP("192.168.1.42")) {
		t.Fatalf("entry = %+v", e)
	}
	// Both spellings of the target, because they serve different callers: Host for one
	// that compares hostnames, HostFQDN for one that has to name the device on the wire
	// (RAOP targets are only ever meaningful qualified).
	if e.Host != "mmptaabbccddeeff" || e.HostFQDN != "mmptaabbccddeeff.local." {
		t.Fatalf("host spellings = %q / %q", e.Host, e.HostFQDN)
	}
	// TXT strings stay as published: this package must not read keys it does not own.
	if strings.Join(e.Text, " ") != "et=35 md=AppleTV,3,1 am=AppleTV4,1 pk=b5abf8d0c4a1 cn=0,1,2" {
		t.Fatalf("TXT = %v", e.Text)
	}
	// The audio-only TXT hints must not be interpreted for a foreign service.
	if e.HTTPPort != 0 {
		t.Fatalf("HTTPPort = %d, want 0 outside the audio service", e.HTTPPort)
	}
	if qs := c.followUp(); len(qs) != 0 {
		t.Fatalf("a complete entry still asks for %d records: %v", len(qs), qs)
	}
}

// The "port=" fallback rescues a legacy audio advertisement that publishes no SRV. For
// any other service the SRV port is the only addressable fact a responder owns, so a
// TXT hint may never turn an instance into something the caller dials.
func TestGeneralBrowseNeverInfersAPortFromTXT(t *testing.T) {
	for _, serviceType := range []string{raopService, AgentServiceType} {
		a := newAdvertised(Params{ServiceType: serviceType, HostLabel: "dev", ZATPort: 0,
			Text: []string{"port=7000"}}, "inst", []net.IP{net.ParseIP("192.168.1.9")})
		c := newServiceCollector(serviceType)
		c.addMsg(roundTrip(t, &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true,
			Answer: append([]dns.RR{a.ptr(DefaultTTL), a.txt(DefaultTTL)}, a.aRecords(DefaultTTL)...)}))
		if e := c.srv["inst"]; e == nil || e.ZATPort != 0 {
			t.Fatalf("%s: port inferred from TXT: %+v", serviceType, e)
		}
		if got := c.entries(); len(got) != 0 {
			t.Fatalf("%s: address-less candidate offered: %+v", serviceType, got)
		}
	}
}

// A browse reads every response on the group, so the service type is the only thing
// separating the speakers a caller is looking for from the ZAT sources and cast devices
// that share the LAN. One mixed packet, several browsers, no cross-talk in either
// direction.
func TestCollectorIsolatesGeneralBrowseFromOtherServices(t *testing.T) {
	m := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true}, Compress: true}
	m.Answer = append(m.Answer, raopAdvertisement().records(DefaultTTL)...)
	m.Answer = append(m.Answer, testAdvertised().records(DefaultTTL)...)
	// A service that is nested one label too deep to attribute to an instance, plus an
	// A record belonging to nobody on this packet.
	m.Answer = append(m.Answer,
		&dns.PTR{Hdr: sharedHeader("_airplay._tcp.local.", dns.TypePTR, DefaultTTL), Ptr: "Living.Room._airplay._tcp.local."},
		&dns.SRV{Hdr: header("Living.Room._airplay._tcp.local.", dns.TypeSRV, DefaultTTL), Target: "ap-tv.local.", Port: 7001},
		&dns.TXT{Hdr: header("Living.Room._airplay._tcp.local.", dns.TypeTXT, DefaultTTL), Txt: []string{"deviceid=aa:bb:cc:dd:ee:ff"}},
		&dns.A{Hdr: header("gateway.local.", dns.TypeA, DefaultTTL), A: net.ParseIP("192.168.1.1")},
	)
	wire := roundTrip(t, m)

	for _, tc := range []struct {
		serviceType, instance, host, text string
		port                              int
	}{
		{raopService, raopLabel, "mmptaabbccddeeff",
			"et=35 md=AppleTV,3,1 am=AppleTV4,1 pk=b5abf8d0c4a1 cn=0,1,2", 7000},
		{ServiceType, "srv-9", "hifi-pi", "port=7800 ver=1 caps=flac,alac node=srv-9 http=9090", 7800},
		{"_airplay._tcp", "", "", "", 0},
		{"_printer._udp", "", "", "", 0},
	} {
		c := newServiceCollector(tc.serviceType)
		c.addMsg(wire)
		got := c.entries()
		if tc.instance == "" {
			// A type nobody on this packet advertised may not even remember a name.
			if len(got) != 0 || len(c.names) != 0 {
				t.Fatalf("%s adopted someone else's records: %+v %v", tc.serviceType, got, c.instanceNames())
			}
			continue
		}
		if len(got) != 1 {
			t.Fatalf("%s entries = %+v, want 1", tc.serviceType, got)
		}
		e := got[0]
		if e.Instance != tc.instance || e.Host != tc.host || e.HostFQDN != tc.host+"."+Domain+"." || e.ZATPort != tc.port {
			t.Fatalf("%s entry = %+v, want %q/%q:%d", tc.serviceType, e, tc.instance, tc.host, tc.port)
		}
		if strings.Join(e.Text, " ") != tc.text {
			t.Fatalf("%s TXT crossed services: %v", tc.serviceType, e.Text)
		}
		// Everything on the packet resolved on the first read, so no browser here owes
		// the LAN a follow-up, and nothing may chase a name outside its own type.
		if qs := c.followUp(); len(qs) != 0 {
			t.Fatalf("%s chased %v", tc.serviceType, qs)
		}
	}
}

// TestBrowseTypeResolvesAnAdvertisementOverTheWire is the coexistence proof for the
// general entry point: a service published by a responder holding UDP/5353 is found by
// a query from an ephemeral port. Without the unicast-response bit the reply would go
// to the group and this browser, which never joined it, would see nothing.
func TestBrowseTypeResolvesAnAdvertisementOverTheWire(t *testing.T) {
	quiet := func(string, ...any) {}
	if _, _, err := openResponder(multicastInterfaces(), quiet); err != nil {
		t.Skipf("cannot bind UDP/5353 here: %v", err)
	}
	instance := "zat-type-" + strconv.Itoa(os.Getpid())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	adv, err := Start(ctx, Params{Instance: instance, ZATPort: 17803, HTTPPort: 18083, Logf: t.Logf})
	if err != nil {
		t.Skipf("cannot advertise on this host: %v", err)
	}
	defer adv.Stop()
	// The wire spelling on purpose: it is what a caller that already browsed once
	// holds, and the general path has to accept it.
	serviceType := ServiceType + "." + Domain
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		bctx, cancelBrowse := context.WithTimeout(ctx, 2*BrowseWindow+time.Second)
		entries, _ := BrowseType(bctx, 2*BrowseWindow, serviceType)
		cancelBrowse()
		for _, e := range entries {
			if e.Instance != adv.Instance() {
				continue
			}
			if e.ZATPort != 17803 || e.HTTPPort != 18083 || e.Addr.To4() == nil || e.HostFQDN == "" {
				t.Fatalf("wire browse entry = %+v", e)
			}
			return
		}
	}
	t.Skipf("no multicast loopback on this host: advertised %s, browsed nothing", adv.Instance())
}
