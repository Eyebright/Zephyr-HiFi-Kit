// Package mdns is the DNS-SD/mDNS subset this product needs to advertise and find
// ZAT sources and unregistered agents on a LAN: two service types, IPv4 only, four
// record kinds. It is a hint channel and never an authority — a terminal believes
// an address only after /api/v1/discover signs it with the node secret.
//
// BrowseType widens the reading half to a service type this package does not model.
// Only the name the query asks about changes: a caller looking for third-party
// hardware gets the same sockets, the same chase and the same untrusted records,
// because the alternative is a second DNS stack that has to rediscover why the query
// leaves from an ephemeral port.
//
// The sockets are opened by hand, on net + golang.org/x/{net,sys} +
// github.com/miekg/dns, because they must carry SO_REUSEADDR and SO_REUSEPORT.
// A Raspberry Pi OS image ships avahi on UDP/5353, and Linux lets two sockets
// share that port only when every one of them sets both options; a library that
// binds plainly therefore fails to start on exactly the machines this product
// targets, which is why no third-party mDNS stack is used here.
package mdns

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// Wire identity of the advertisement (PROTOCOL.md §14).
const (
	ServiceType = "_zephyr-audio._tcp"
	// AgentServiceType advertises an unregistered agent's pairing endpoint.
	AgentServiceType = "_zephyr-agent._tcp"
	Domain           = "local"
	// GroupIPv4 and Port are fixed by RFC 6762: every mDNS stack on the LAN
	// listens there, so the numbers are not configuration.
	GroupIPv4 = "224.0.0.251"
	Port      = 5353
	// FallbackInstance is used when the server has no discovery id.
	FallbackInstance = "zephyr-server"
	// MaxLabels is the DNS label limit for one instance name.
	MaxLabels = 63
	// DefaultTTL bounds how long another responder may cache our records. Long
	// enough that a terminal pairing once needs no second browse, short enough
	// that a DHCP change heals by itself.
	DefaultTTL = 120
	// goodbyePTRTTL is RFC 6762 §10.4's exception: a withdrawn PTR is announced
	// with TTL 10 rather than 0, so clients have time to drop the service instead
	// of re-resolving it against a dead address.
	goodbyePTRTTL = 10
	// ConflictWindow bounds the pre-registration browse. It has to stay short:
	// boot must not stall on a LAN with no responder, and the whole point of this
	// feature is a low-latency alternative to a /24 sweep.
	ConflictWindow = 700 * time.Millisecond
	// BrowseWindow is the terminal's whole fast path. It stays inside the
	// discovery interval budget so a stalled multicast cannot delay the sweep.
	BrowseWindow = 900 * time.Millisecond
	// announceBurst/announceGap: RFC 6762 §8.3 asks for repeated unsolicited
	// answers because a single multicast packet is easy to lose on a busy WiFi.
	announceBurst = 2
	announceGap   = time.Second
	// refreshGap re-announces well inside DefaultTTL so caches keep a live record
	// even when known-answer suppression stops our unicast replies.
	refreshGap = 60 * time.Second
	// bitCacheFlush is the top bit of a DNS class field that RFC 6762 §5.1/§5.4
	// reuses: on a record it claims ownership, so a responder replaces what it
	// holds instead of appending a second value; on a question it is the
	// unicast-response bit. miekg/dns has no name for it, so this package has one.
	bitCacheFlush = 0x8000
	// classMASK is the low half of a class field, the real DNS class once the bit
	// above is stripped. miekg/dns keeps it unexported.
	classMASK = bitCacheFlush - 1
	// maxMsg is the mDNS UDP payload ceiling (RFC 6762 §7, 9000 bytes).
	maxMsg = 9000
)

// Params describes what to advertise.
type Params struct {
	// Instance is usually the server's discovery id.
	Instance string
	// ServiceType selects ServiceType (also the empty default) or AgentServiceType.
	ServiceType string
	// Text overrides the audio discovery TXT fields when non-empty.
	Text []string
	// ZATPort is the SRV port for either service (the name is kept for compatibility).
	// HTTPPort is the audio port a terminal probes for the signed discover reply.
	ZATPort  int
	HTTPPort int
	// HostLabel defaults to the machine hostname; it only ever appears as
	// <label>.local, the SRV target.
	HostLabel    string
	ProtoVersion string
	Caps         []string
	// Interfaces limits the advertisement to named interfaces. Empty means every
	// multicast-capable interface the host has.
	Interfaces []net.Interface
	// Logf receives non-fatal diagnostics; nil is allowed.
	Logf func(string, ...any)
}

// TXT returns a copy of non-empty Params.Text, or renders the audio discovery
// TXT records. `port` is the ZAT source port and
// `http` only says which port to probe; the ZAT port the terminal must dial comes
// back signed in the discover reply, so a hostile responder cannot redirect it.
func TXT(p Params) []string {
	if len(p.Text) > 0 {
		return append([]string(nil), p.Text...)
	}
	return []string{
		"port=" + strconv.Itoa(p.ZATPort),
		"ver=" + p.ProtoVersion,
		"caps=" + strings.Join(p.Caps, ","),
		"node=" + SanitizeInstance(p.Instance),
		"http=" + strconv.Itoa(p.HTTPPort),
	}
}

// SanitizeInstance makes an id usable as one DNS label.
func SanitizeInstance(id string) string {
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == '.':
			b.WriteRune('-')
		}
	}
	name := b.String()
	if name == "" {
		return FallbackInstance
	}
	if len(name) > MaxLabels {
		name = name[:MaxLabels]
	}
	return name
}

// PickName returns base when nobody else claimed it, else the first free
// "-<n>" suffix. Empty means every candidate name is taken.
func PickName(base string, taken map[string]bool) string {
	if !taken[base] {
		return base
	}
	for i := 2; i < 100; i++ {
		name := base + "-" + strconv.Itoa(i)
		if len(name) > MaxLabels {
			name = name[:MaxLabels]
		}
		if !taken[name] {
			return name
		}
	}
	return ""
}

// ServiceName is the audio FQDN a terminal browses.
func ServiceName() string { return serviceName(ServiceType) }

func normalizeServiceType(serviceType string) (string, error) {
	switch serviceType {
	case "", ServiceType:
		return ServiceType, nil
	case AgentServiceType:
		return AgentServiceType, nil
	default:
		return "", fmt.Errorf("mdns: unsupported service type %q", serviceType)
	}
}

// normalizeBrowseType is the validation a general browse applies. It is wider than
// normalizeServiceType on purpose: resolving third-party hardware means asking about
// a service this package has never heard of, and refusing that here would only push
// a second DNS stack into whatever module needs it. The shape check is what stays —
// "_name._tcp" plus an optional ".local" — because the answer is pasted straight into
// a query name, and a stray dot or label would re-parent the question onto some other
// service type and hand its records to us as if they were the ones we asked for.
//
// Both spellings a caller actually meets are accepted, since a browse that already ran
// reports the wire form while a constant gives the short one. The ZAT types keep their
// own stricter validator: advertising is not browsing, and a node must never be able
// to claim a service type the protocol does not define.
func normalizeBrowseType(serviceType string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(serviceType))
	name = strings.TrimSuffix(strings.TrimSuffix(name, "."), "."+Domain)
	service, transport, ok := strings.Cut(name, ".")
	if !ok || !dnsServiceLabel(service) {
		return "", fmt.Errorf("mdns: unsupported service type %q", serviceType)
	}
	// Only the two transports DNS-SD defines for instance names; the literal
	// comparison also rejects a transport that still carries a dot.
	if transport != "_tcp" && transport != "_udp" {
		return "", fmt.Errorf("mdns: unsupported transport in service type %q", serviceType)
	}
	return service + "." + transport, nil
}

// dnsServiceLabel reports whether label has the DNS-SD shape "_name". The leading
// underscore is what marks a service rather than a host, and the length bound is
// the one label limit the rest of the package states as MaxLabels.
func dnsServiceLabel(label string) bool {
	if len(label) < 2 || len(label) > MaxLabels || label[0] != '_' {
		return false
	}
	for i := 1; i < len(label); i++ {
		switch c := label[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func serviceName(serviceType string) string {
	if serviceType == "" {
		serviceType = ServiceType
	}
	return dns.Fqdn(serviceType + "." + Domain)
}

// hostName is the SRV target this machine advertises, or empty when the host has
// no usable name.
func hostName() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return SanitizeInstance(h)
}

// advertised is the record set one service instance owns on the LAN.
type advertised struct {
	label   string // instance label, may carry a collision suffix
	service string // <label>.<service type>.local.
	svcType string // <service type>.local.
	host    string // <host>.local.
	port    uint16
	text    []string
	addrs   []net.IP
}

func newAdvertised(p Params, label string, addrs []net.IP) *advertised {
	// The host label is checked before it reaches SanitizeInstance because that
	// function turns an empty id into FallbackInstance, and the fallback this needs
	// is the machine name, not a service name. <host>.local is where every A record
	// is published and what a browser dials once the console certificate lists it,
	// so an unnamed advertisement would resolve to nothing.
	host := hostName()
	if strings.TrimSpace(p.HostLabel) != "" {
		host = SanitizeInstance(p.HostLabel)
	}
	if host == "" {
		host = FallbackInstance + "-host"
	}
	return &advertised{
		label:   label,
		service: label + "." + serviceName(p.ServiceType),
		svcType: serviceName(p.ServiceType),
		host:    dns.Fqdn(host + "." + Domain),
		port:    uint16(p.ZATPort),
		text:    TXT(p),
		addrs:   addrs,
	}
}

// header marks the records as ours with the RFC 6762 §5.1 cache-flush bit, so a
// responder that already holds an older address of ours replaces it instead of
// keeping both. Readers must mask the bit back off.
func header(name string, typ uint16, ttl uint32) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: typ, Class: dns.ClassINET | bitCacheFlush, Ttl: ttl}
}

// sharedHeader is the same records without the cache-flush bit. A PTR under the
// service type is a shared record: several servers point at the same name, so
// flushing it would delete the other advertisements from a responder's cache.
func sharedHeader(name string, typ uint16, ttl uint32) dns.RR_Header {
	return dns.RR_Header{Name: name, Rrtype: typ, Class: dns.ClassINET, Ttl: ttl}
}

func (a *advertised) ptr(ttl uint32) *dns.PTR {
	return &dns.PTR{Hdr: sharedHeader(a.svcType, dns.TypePTR, ttl), Ptr: a.service}
}

func (a *advertised) srv(ttl uint32) *dns.SRV {
	return &dns.SRV{Hdr: header(a.service, dns.TypeSRV, ttl), Target: a.host, Port: a.port}
}

func (a *advertised) txt(ttl uint32) *dns.TXT {
	return &dns.TXT{Hdr: header(a.service, dns.TypeTXT, ttl), Txt: a.text}
}

func (a *advertised) aRecords(ttl uint32) []dns.RR {
	out := make([]dns.RR, 0, len(a.addrs))
	for _, ip := range a.addrs {
		if v4 := ip.To4(); v4 != nil {
			out = append(out, &dns.A{Hdr: header(a.host, dns.TypeA, ttl), A: v4})
		}
	}
	return out
}

// records is the full set in the order a browser wants to read it: the service
// type points at the instance, the instance names a host and port, the TXT
// carries the probe hints, and the A records resolve that host.
func (a *advertised) records(ttl uint32) []dns.RR {
	out := []dns.RR{a.ptr(ttl), a.srv(ttl), a.txt(ttl)}
	return append(out, a.aRecords(ttl)...)
}

// announce renders the unsolicited response that fills responder caches. The
// PTR/SRV/TXT/A set travels together so one packet is enough to reach the
// terminal, which is the whole reason mDNS beats a /24 sweep. Compress stays on:
// four records share two suffixes, and an expanded name would nearly double the
// datagram for no reason.
func (a *advertised) announce() *dns.Msg {
	return &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true, Answer: a.records(DefaultTTL)}
}

// goodbye withdraws the advertisement. Only the PTR keeps a non-zero TTL
// (goodbyePTRTTL); SRV, TXT and the host's A records all go out with TTL 0, since
// this host serves nothing else and a stale address would otherwise survive in
// every cache on the LAN until the TTL ran down.
func (a *advertised) goodbye() *dns.Msg {
	m := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true}
	m.Answer = append(m.Answer, a.ptr(goodbyePTRTTL), a.srv(0), a.txt(0))
	m.Answer = append(m.Answer, a.aRecords(0)...)
	return m
}

// answer renders what this advertisement may say to a query, or nil when the
// query asks for something else. Known-answer suppression (RFC 6762 §7.1) keeps a
// responder that already holds our records from being answered twice.
func (a *advertised) answer(q *dns.Msg) *dns.Msg {
	if q == nil || q.Response {
		return nil
	}
	have := knownAnswers(q)
	r := &dns.Msg{MsgHdr: dns.MsgHdr{Response: true, Authoritative: true}, Compress: true}
	r.Question = q.Question
	say := func(rrs ...dns.RR) {
		for _, rr := range rrs {
			if !suppressed(have, rr) {
				r.Answer = append(r.Answer, rr)
			}
		}
	}
	additionals := func() {
		for _, rr := range append([]dns.RR{a.srv(DefaultTTL), a.txt(DefaultTTL)}, a.aRecords(DefaultTTL)...) {
			if !suppressed(have, rr) {
				r.Extra = append(r.Extra, rr)
			}
		}
	}
	for _, question := range q.Question {
		name := strings.ToLower(question.Name)
		switch {
		case name == a.svcType && (question.Qtype == dns.TypePTR || question.Qtype == dns.TypeANY):
			say(a.ptr(DefaultTTL))
			additionals()
		case name == a.service:
			switch question.Qtype {
			case dns.TypeSRV, dns.TypeANY:
				say(a.srv(DefaultTTL))
			}
			switch question.Qtype {
			case dns.TypeTXT, dns.TypeANY:
				say(a.txt(DefaultTTL))
			}
			if question.Qtype == dns.TypeSRV || question.Qtype == dns.TypeANY {
				r.Extra = append(r.Extra, a.aRecords(DefaultTTL)...)
			}
		case name == a.host && (question.Qtype == dns.TypeA || question.Qtype == dns.TypeANY):
			say(a.aRecords(DefaultTTL)...)
		}
	}
	if len(r.Answer) == 0 {
		return nil
	}
	return r
}

// knownAnswers indexes the records a query already holds; RFC 6762 puts them in
// the answer, authority and additional sections of the query itself.
func knownAnswers(q *dns.Msg) map[string]uint32 {
	out := map[string]uint32{}
	seen := func(rrs []dns.RR) {
		for _, rr := range rrs {
			key := recordKey(rr)
			if t, ok := out[key]; !ok || t < rr.Header().Ttl {
				out[key] = rr.Header().Ttl
			}
		}
	}
	seen(q.Answer)
	seen(q.Ns)
	seen(q.Extra)
	return out
}

// recordKey ignores the class: the cache-flush bit says who owns a record, not
// which record it is, and names are case-insensitive.
func recordKey(rr dns.RR) string {
	h := rr.Header()
	return strings.ToLower(h.Name) + "/" + dns.TypeToString[h.Rrtype]
}

func suppressed(have map[string]uint32, rr dns.RR) bool {
	if len(have) == 0 {
		return false
	}
	// A known answer only suppresses when it will outlive what we would say.
	return have[recordKey(rr)] >= rr.Header().Ttl
}

// Entry is one advertisement a browse resolved far enough to act on.
type Entry struct {
	// Instance is the DNS instance label, which may differ from the server's
	// discovery id after a collision rename. It is the label in DNS text form:
	// characters a label may carry but a text name may not come escaped, which only
	// ever shows up on third-party services, because a ZAT id is sanitized before it
	// is published. The escaped form is the queryable one, so it is what a caller
	// that has to ask about this instance again must use.
	Instance string
	// Host is the SRV target without its .local suffix.
	Host string
	// HostFQDN is the same SRV target as a browser has to re-query it: fully
	// qualified and lowercased, so it is a complete DNS name rather than a label.
	// Both forms are kept because they answer different callers — ZAT compares Host
	// against a hostname, while a third-party service such as RAOP only ever names
	// a device by its whole "<label>.local." SRV target.
	HostFQDN string
	Addr     net.IP
	// ZATPort is the SRV port for either service, with the legacy TXT fallback
	// allowed only for audio discovery. A general browse gets the SRV port here and
	// never the TXT fallback, which is ZAT-specific.
	ZATPort int
	// HTTPPort is the TXT "http=" hint, 0 when absent.
	HTTPPort int
	// Text is the TXT character-strings exactly as they came off the wire, so a
	// caller can read keys this package does not know. A long value may arrive
	// split over more than one string, which is legal and why no parsing happens here.
	Text []string
}

// TXTPort reads a numeric key from TXT records, def when absent or malformed.
func TXTPort(text []string, key string, def int) int {
	for _, kv := range text {
		v, ok := strings.CutPrefix(strings.TrimSpace(kv), key)
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 || n > 65535 {
			return def
		}
		return n
	}
	return def
}
