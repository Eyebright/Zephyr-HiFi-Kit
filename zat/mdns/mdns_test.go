package mdns

import (
	"bytes"
	"context"
	"net"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func testAdvertised() *advertised {
	p := Params{
		Instance:     "srv-9",
		ZATPort:      7800,
		HTTPPort:     9090,
		ProtoVersion: "1",
		Caps:         []string{"flac", "alac"},
		HostLabel:    "hifi-pi",
	}
	return newAdvertised(p, "srv-9", []net.IP{net.ParseIP("192.168.1.20")})
}

func TestTXTRendersDiscoveryFields(t *testing.T) {
	got := TXT(Params{Instance: "srv.9", ZATPort: 7800, HTTPPort: 8080, ProtoVersion: "1", Caps: []string{"flac", "alac"}})
	want := []string{"port=7800", "ver=1", "caps=flac,alac", "node=srv-9", "http=8080"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("TXT = %v, want %v", got, want)
	}
}

func TestTXTOverrideIsCopiedAndEmptyPreservesAudio(t *testing.T) {
	p := Params{Instance: "srv-9", ZATPort: 7800, HTTPPort: 9090}
	want := TXT(p)
	p.Text = []string{}
	if got := TXT(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("empty Text changed audio TXT: %v", got)
	}
	p.Text = []string{"node=unregistered", "pairing=1"}
	got := TXT(p)
	if !reflect.DeepEqual(got, p.Text) {
		t.Fatalf("custom TXT = %v, want %v", got, p.Text)
	}
	got[0] = "changed"
	if p.Text[0] != "node=unregistered" {
		t.Fatal("TXT returned the caller's slice")
	}
	p.Text[1] = "changed"
	if got[1] != "pairing=1" {
		t.Fatal("TXT retained the caller's slice")
	}
}

func TestServiceTypeValidation(t *testing.T) {
	for _, serviceType := range []string{"", ServiceType, AgentServiceType} {
		want := serviceType
		if want == "" {
			want = ServiceType
		}
		if got, err := normalizeServiceType(serviceType); err != nil || got != want {
			t.Fatalf("normalize %q = %q, %v", serviceType, got, err)
		}
	}
	if ServiceName() != "_zephyr-audio._tcp.local." {
		t.Fatalf("legacy service name changed: %s", ServiceName())
	}
	for _, serviceType := range []string{"_other._tcp", "_zephyr-agent._udp", AgentServiceType + ".local."} {
		if _, err := normalizeServiceType(serviceType); err == nil {
			t.Fatalf("accepted unsupported service %q", serviceType)
		}
		// Invalid types must fail before either API opens a socket.
		if entries, err := BrowseService(context.Background(), 0, serviceType); err == nil || len(entries) != 0 {
			t.Fatalf("BrowseService(%q) = %v, %v", serviceType, entries, err)
		}
		if adv, err := Start(context.Background(), Params{ZATPort: 7800, ServiceType: serviceType}); err == nil || adv != nil {
			t.Fatalf("Start(%q) = %v, %v", serviceType, adv, err)
		}
	}
}

func testAgentAdvertised() *advertised {
	return newAdvertised(Params{
		Instance: "srv-9", ServiceType: AgentServiceType, ZATPort: 17890,
		HostLabel: "agent-pi", Text: []string{"node=unregistered", "http=17891", "port=9999"},
	}, "srv-9", []net.IP{net.ParseIP("192.168.1.21")})
}

func TestAgentAdvertisementAndServiceQueryIsolation(t *testing.T) {
	agent := testAgentAdvertised()
	fqdn := "srv-9._zephyr-agent._tcp.local."
	m := roundTrip(t, agent.announce())
	if ptr := m.Answer[0].(*dns.PTR); ptr.Hdr.Name != "_zephyr-agent._tcp.local." || ptr.Ptr != fqdn {
		t.Fatalf("agent PTR = %v", ptr)
	}
	if srv := m.Answer[1].(*dns.SRV); srv.Hdr.Name != fqdn || srv.Port != 17890 || srv.Target != "agent-pi.local." {
		t.Fatalf("agent SRV = %v", srv)
	}
	if txt := m.Answer[2].(*dns.TXT); txt.Hdr.Name != fqdn || !reflect.DeepEqual(txt.Txt, agent.text) {
		t.Fatalf("agent TXT = %v", txt)
	}
	if addr := m.Answer[3].(*dns.A); addr.Hdr.Name != "agent-pi.local." || !addr.A.Equal(agent.addrs[0]) {
		t.Fatalf("agent A = %v", addr)
	}
	audio := testAdvertised()
	for _, a := range []*advertised{audio, agent} {
		other := agent
		if a == agent {
			other = audio
		}
		for _, typ := range []uint16{dns.TypePTR, dns.TypeSRV, dns.TypeTXT} {
			own, foreign := a.service, other.service
			if typ == dns.TypePTR {
				own, foreign = a.svcType, other.svcType
			}
			if a.answer(&dns.Msg{Question: []dns.Question{question(own, typ)}}) == nil {
				t.Fatalf("%s did not answer its own %s", a.svcType, dns.TypeToString[typ])
			}
			if a.answer(&dns.Msg{Question: []dns.Question{question(foreign, typ)}}) != nil {
				t.Fatalf("%s answered another service's %s", a.svcType, dns.TypeToString[typ])
			}
		}
	}
}

func TestTXTPort(t *testing.T) {
	cases := []struct {
		text []string
		key  string
		def  int
		want int
	}{
		{[]string{"http=9090"}, "http=", 8080, 9090},
		{[]string{"port=7800", "http=9090"}, "http=", 8080, 9090},
		{[]string{"port=7800", "http=9090"}, "port=", 8080, 7800},
		{[]string{"  http=9090  "}, "http=", 8080, 9090},
		{[]string{"http = 9090"}, "http=", 8080, 8080},
		{nil, "http=", 8080, 8080},
		{[]string{"http="}, "http=", 8080, 8080},
		{[]string{"http=abc"}, "http=", 8080, 8080},
		{[]string{"http=0"}, "http=", 8080, 8080},
		{[]string{"http=70000"}, "http=", 8080, 8080},
		{[]string{"node=srv"}, "http=", 8080, 8080},
	}
	for _, c := range cases {
		if got := TXTPort(c.text, c.key, c.def); got != c.want {
			t.Fatalf("TXTPort(%v, %q, %d) = %d, want %d", c.text, c.key, c.def, got, c.want)
		}
	}
}

func TestSanitizeInstance(t *testing.T) {
	cases := map[string]string{
		"srv-9":                           "srv-9",
		"192.168.1.7:8080":                "192-168-1-78080",
		"a b/c":                           "abc",
		"":                                FallbackInstance,
		strings.Repeat("x", MaxLabels+20): strings.Repeat("x", MaxLabels),
	}
	for in, want := range cases {
		if got := SanitizeInstance(in); got != want {
			t.Fatalf("SanitizeInstance(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickNameSkipsClaimedNames(t *testing.T) {
	if got := PickName("srv-9", nil); got != "srv-9" {
		t.Fatalf("free base renamed to %q", got)
	}
	if got := PickName("srv-9", map[string]bool{"srv-9": true}); got != "srv-9-2" {
		t.Fatalf("first suffix = %q, want srv-9-2", got)
	}
	taken := map[string]bool{"srv-9": true, "srv-9-2": true, "srv-9-3": true}
	if got := PickName("srv-9", taken); got != "srv-9-4" {
		t.Fatalf("next free = %q, want srv-9-4", got)
	}
	full := map[string]bool{}
	for i := 0; i < 200; i++ {
		full[strings.Repeat("y", MaxLabels)] = true
		full[strings.Repeat("z", MaxLabels)] = true
	}
	if got := PickName(strings.Repeat("z", MaxLabels), full); got != "" {
		t.Fatalf("exhausted names returned %q", got)
	}
}

// The announcement has to fit one datagram and be readable by any responder, which
// is what name compression buys. Checking the suffix count instead of a byte length
// pins the property itself: a missing pointer repeats the suffix literally.
func TestAnnounceCompressesSharedNames(t *testing.T) {
	a := testAdvertised()
	m := a.announce()
	wire, err := m.Pack()
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	if n := bytes.Count(wire, []byte("_zephyr-audio")); n != 1 {
		t.Fatalf("service suffix written %d times, want 1 (name compression missing): %d bytes", n, len(wire))
	}
	// dns.Msg only compresses when told to, so a dropped flag is invisible in the
	// parsed result: it has to show up in the datagram size.
	plain := a.announce()
	plain.Compress = false
	uncompressed, err := plain.Pack()
	if err != nil {
		t.Fatalf("pack uncompressed: %v", err)
	}
	if len(wire) >= len(uncompressed) {
		t.Fatalf("compressed announcement is %d bytes, uncompressed %d: no pointers used", len(wire), len(uncompressed))
	}
	back := new(dns.Msg)
	if err := back.Unpack(wire); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	if !back.Response || !back.Authoritative {
		t.Fatalf("announcement must be an authoritative response, got header %+v", back.MsgHdr)
	}
	if len(back.Answer) != 4 {
		t.Fatalf("answers = %d, want PTR+SRV+TXT+A: %v", len(back.Answer), back.Answer)
	}
	ptr, ok := back.Answer[0].(*dns.PTR)
	if !ok || ptr.Hdr.Name != ServiceName() || ptr.Ptr != "srv-9."+ServiceName() {
		t.Fatalf("bad PTR: %v", back.Answer[0])
	}
	srv, ok := back.Answer[1].(*dns.SRV)
	if !ok || srv.Port != 7800 || srv.Target != "hifi-pi.local." {
		t.Fatalf("bad SRV: %v", back.Answer[1])
	}
	txt, ok := back.Answer[2].(*dns.TXT)
	if !ok || strings.Join(txt.Txt, " ") != "port=7800 ver=1 caps=flac,alac node=srv-9 http=9090" {
		t.Fatalf("bad TXT: %v", back.Answer[2])
	}
	recA, ok := back.Answer[3].(*dns.A)
	if !ok || !recA.A.Equal(net.ParseIP("192.168.1.20")) {
		t.Fatalf("bad A: %v", back.Answer[3])
	}
	for _, rr := range back.Answer {
		if rr.Header().Ttl != DefaultTTL {
			t.Fatalf("%s ttl = %d, want %d", dns.TypeToString[rr.Header().Rrtype], rr.Header().Ttl, DefaultTTL)
		}
	}
}

// RFC 6762 §5.1: the cache-flush bit belongs on records we own, never on the
// service-type PTR, where it would delete the other servers' advertisements from a
// responder's cache.
func TestAnnounceMarksOwnershipCorrectly(t *testing.T) {
	a := testAdvertised()
	for _, rr := range a.announce().Answer {
		flush := rr.Header().Class&bitCacheFlush != 0
		if rr.Header().Rrtype == dns.TypePTR {
			if flush {
				t.Fatalf("shared PTR must not set the cache-flush bit: %v", rr)
			}
			continue
		}
		if !flush {
			t.Fatalf("%s should claim ownership of its name: %v", dns.TypeToString[rr.Header().Rrtype], rr)
		}
		if rr.Header().Class&classMASK != dns.ClassINET {
			t.Fatalf("%s lost its class: %d", dns.TypeToString[rr.Header().Rrtype], rr.Header().Class)
		}
	}
}

func TestGoodbyeWithdrawsEveryRecord(t *testing.T) {
	a := testAdvertised()
	wire, err := a.goodbye().Pack()
	if err != nil {
		t.Fatalf("pack: %v", err)
	}
	back := new(dns.Msg)
	if err := back.Unpack(wire); err != nil {
		t.Fatalf("unpack: %v", err)
	}
	if len(back.Answer) != 4 {
		t.Fatalf("goodbye records = %d, want 4: %v", len(back.Answer), back.Answer)
	}
	for _, rr := range back.Answer {
		want := uint32(0)
		if rr.Header().Rrtype == dns.TypePTR {
			want = goodbyePTRTTL
		}
		if rr.Header().Ttl != want {
			t.Fatalf("%s ttl = %d, want %d (RFC 6762 §10.4)", dns.TypeToString[rr.Header().Rrtype], rr.Header().Ttl, want)
		}
	}
}

func TestAnswerIgnoresOtherNames(t *testing.T) {
	a := testAdvertised()
	q := new(dns.Msg)
	q.SetQuestion("_other._tcp.local.", dns.TypePTR)
	if a.answer(q) != nil {
		t.Fatal("answered a foreign service type")
	}
	q2 := new(dns.Msg)
	q2.SetQuestion("other-server."+ServiceName(), dns.TypeSRV)
	if a.answer(q2) != nil {
		t.Fatal("answered another instance's SRV")
	}
	q3 := new(dns.Msg)
	q3.SetQuestion("gateway.local.", dns.TypeA)
	if a.answer(q3) != nil {
		t.Fatal("answered a foreign host A")
	}
	resp := new(dns.Msg)
	resp.Response = true
	if a.answer(resp) != nil {
		t.Fatal("answered a response, which would loop")
	}
}

// A browser that never binds 5353 asks by unicast, so one question must yield the
// whole record set: PTR plus the SRV/TXT/A it points at.
func TestAnswerPTRCarriesServiceRecords(t *testing.T) {
	a := testAdvertised()
	q := new(dns.Msg)
	q.Question = []dns.Question{question(ServiceName(), dns.TypePTR)}
	resp := a.answer(q)
	if resp == nil {
		t.Fatal("PTR query not answered")
	}
	if len(resp.Answer) != 1 || resp.Answer[0].Header().Rrtype != dns.TypePTR {
		t.Fatalf("answers = %v, want the PTR only", resp.Answer)
	}
	if !strings.EqualFold(resp.Answer[0].(*dns.PTR).Ptr, "srv-9."+ServiceName()) {
		t.Fatalf("PTR target = %s", resp.Answer[0].(*dns.PTR).Ptr)
	}
	types := map[uint16]int{}
	for _, rr := range resp.Extra {
		types[rr.Header().Rrtype]++
	}
	for _, typ := range []uint16{dns.TypeSRV, dns.TypeTXT, dns.TypeA} {
		if types[typ] == 0 {
			t.Fatalf("missing %s in additionals, which forces the browser into a second round-trip: %v", dns.TypeToString[typ], resp.Extra)
		}
	}
	if len(resp.Question) != 1 || resp.Question[0].Name != ServiceName() {
		t.Fatalf("question not echoed: %v", resp.Question)
	}
}

func TestAnswerDirectAndHostQueries(t *testing.T) {
	a := testAdvertised()
	srv := new(dns.Msg)
	srv.Question = []dns.Question{question("srv-9."+ServiceName(), dns.TypeSRV)}
	resp := a.answer(srv)
	if resp == nil || len(resp.Answer) != 1 || resp.Answer[0].Header().Rrtype != dns.TypeSRV {
		t.Fatalf("SRV query answer = %v", resp)
	}
	if len(resp.Extra) != 1 || resp.Extra[0].Header().Rrtype != dns.TypeA {
		t.Fatalf("SRV answer should carry the host A record, got %v", resp.Extra)
	}
	txt := new(dns.Msg)
	txt.Question = []dns.Question{question("srv-9."+ServiceName(), dns.TypeTXT)}
	resp = a.answer(txt)
	if resp == nil || len(resp.Answer) != 1 || resp.Answer[0].Header().Rrtype != dns.TypeTXT {
		t.Fatalf("TXT query answer = %v", resp)
	}
	host := new(dns.Msg)
	host.Question = []dns.Question{question("hifi-pi.local.", dns.TypeA)}
	resp = a.answer(host)
	if resp == nil || len(resp.Answer) != 1 {
		t.Fatalf("A query answer = %v", resp)
	}
	if got := resp.Answer[0].(*dns.A).A.String(); got != "192.168.1.20" {
		t.Fatalf("A answer = %s", got)
	}
}

// RFC 6762 §7.1: a responder that already holds a record with time left on it must
// not be told the same thing again. Without this, every re-announcement on a LAN
// with several mDNS stacks is amplified by each of them answering everyone.
func TestAnswerSuppressesKnownAnswers(t *testing.T) {
	a := testAdvertised()
	q := new(dns.Msg)
	q.Question = []dns.Question{question("srv-9."+ServiceName(), dns.TypeSRV)}
	q.Answer = []dns.RR{a.srv(DefaultTTL)}
	resp := a.answer(q)
	if resp != nil {
		t.Fatalf("known SRV with a full TTL still answered: %v", resp.Answer)
	}
	// The same record with almost no time left must be refreshed, not skipped.
	q2 := new(dns.Msg)
	q2.Question = []dns.Question{question("srv-9."+ServiceName(), dns.TypeSRV)}
	stale := a.srv(30)
	q2.Answer = []dns.RR{stale}
	resp = a.answer(q2)
	if resp == nil || len(resp.Answer) != 1 {
		t.Fatalf("expiring SRV not refreshed: %v", resp)
	}
}

func TestWantsUnicast(t *testing.T) {
	qu := new(dns.Msg)
	qu.Question = []dns.Question{question(ServiceName(), dns.TypePTR)}
	if !wantsUnicast(qu) {
		t.Fatal("a browser using an ephemeral port needs the unicast reply")
	}
	qm := new(dns.Msg)
	qm.SetQuestion(ServiceName(), dns.TypePTR)
	if wantsUnicast(qm) {
		t.Fatal("multicast question must get a multicast answer")
	}
}

func TestQuestionSetsUnicastBit(t *testing.T) {
	q := question(ServiceName(), dns.TypePTR)
	if q.Qclass&bitCacheFlush == 0 {
		t.Fatalf("question class %d is missing the QU bit", q.Qclass)
	}
	if q.Qclass&classMASK != dns.ClassINET {
		t.Fatalf("question lost its class: %d", q.Qclass)
	}
	m := new(dns.Msg)
	m.Question = []dns.Question{q}
	wire, err := m.Pack()
	if err != nil {
		t.Fatalf("pack query: %v", err)
	}
	back := new(dns.Msg)
	if err := back.Unpack(wire); err != nil {
		t.Fatalf("unpack query: %v", err)
	}
	if back.Question[0].Qclass != q.Qclass {
		t.Fatalf("QU bit did not survive the wire: %d", back.Question[0].Qclass)
	}
}

func TestBrowseWindowLeavesRoomForTheSweep(t *testing.T) {
	if BrowseWindow >= 2*time.Second || ConflictWindow >= 2*time.Second {
		t.Fatalf("windows must stay inside one discovery cycle: browse=%s conflict=%s", BrowseWindow, ConflictWindow)
	}
	if strconv.Itoa(Port) != "5353" || GroupIPv4 != "224.0.0.251" {
		t.Fatalf("mDNS wire identity changed: %s:%d", GroupIPv4, Port)
	}
}

// The whole point of advertising a host name is that "<host>.local" resolves: the
// SRV target and every A record must carry the same FQDN, or a browser that
// followed the announcement would dial a name nothing answers for.
func TestAdvertisedARecordsShareTheSRVTarget(t *testing.T) {
	a := newAdvertised(Params{Instance: "srv-9", HostLabel: "mm.upper", ZATPort: 7800,
		HTTPPort: 9090, ProtoVersion: "1"}, "srv-9",
		[]net.IP{net.ParseIP("192.168.1.20"), net.ParseIP("10.0.0.5")})
	if a.host != "mm-upper.local." {
		t.Fatalf("host FQDN = %q, want the sanitized label under %s", a.host, Domain)
	}
	if got := a.srv(DefaultTTL).Target; got != a.host {
		t.Fatalf("SRV target %q does not match the A-record owner %q", got, a.host)
	}
	recs := a.aRecords(DefaultTTL)
	if len(recs) != 2 {
		t.Fatalf("A records = %d, want one per IPv4 address", len(recs))
	}
	for _, rr := range recs {
		if rr.Header().Name != a.host {
			t.Fatalf("A record published under %q, want %q", rr.Header().Name, a.host)
		}
	}
	for _, rr := range a.announce().Answer {
		if rr.Header().Rrtype == dns.TypeA && rr.Header().Name != a.host {
			t.Fatalf("announcement carries an A record for %q, not the advertised host", rr.Header().Name)
		}
	}
	// A query for the host name must be answerable, which is what turns the SRV
	// target into a connectable address.
	q := new(dns.Msg)
	q.Question = []dns.Question{question(a.host, dns.TypeA)}
	resp := a.answer(q)
	if resp == nil || len(resp.Answer) != 2 {
		t.Fatalf("A query for the advertised host = %v", resp)
	}
}

// Without an explicit HostLabel the advertisement still has to own a name, or every
// A record would be published under the empty label. The machine hostname is the
// fallback, and only a host with no name at all drops to the synthetic one.
func TestAdvertisedHostFallsBackToMachineName(t *testing.T) {
	a := newAdvertised(Params{Instance: "srv-9", ZATPort: 7800, HTTPPort: 9090,
		ProtoVersion: "1"}, "srv-9", []net.IP{net.ParseIP("192.168.1.20")})
	want := hostName()
	if want == "" {
		want = FallbackInstance + "-host"
	}
	if a.host != dns.Fqdn(want+"."+Domain) {
		t.Fatalf("unnamed advertisement owns %q, want the machine name %q", a.host, dns.Fqdn(want+"."+Domain))
	}
}
