package mdns

import (
	"net"
	"sort"
	"strings"

	"github.com/miekg/dns"
)

// Bound retained state during a browse even if a peer floods distinct names.
// hosts is bounded by srv; queried holds at most two keys per PTR instance.
const (
	maxCollectorInstances = 256
	maxCollectorHosts     = 512
)

// collector folds mDNS responses into per-instance state. A browse sees packets in
// no particular order: a responder may answer a PTR with the service records glued
// on as additionals, or send the SRV/TXT/A later, and any record may be split over
// packets. Everything is therefore keyed by instance label and linked at the end.
type collector struct {
	names   map[string]bool   // instances a PTR pointed at
	srv     map[string]*Entry // instances with a resolved SRV/TXT
	hosts   map[string]string // instance -> SRV target FQDN
	addrs   map[string]net.IP // host FQDN -> IPv4, from A records
	queried map[string]bool   // instances already asked for directly
	svcType string
	domain  string
}

func newCollector() *collector { return newServiceCollector(ServiceType) }

func newServiceCollector(serviceType string) *collector {
	return &collector{
		names:   map[string]bool{},
		srv:     map[string]*Entry{},
		hosts:   map[string]string{},
		addrs:   map[string]net.IP{},
		queried: map[string]bool{},
		svcType: serviceName(serviceType),
		domain:  "." + Domain,
	}
}

// addMsg absorbs every record a message carries. Query messages are ignored: a
// probe or another responder's question is not information about an advertisement.
// Feeding the same records twice is harmless, so a caller may replay every packet
// it sees for the whole browse window.
func (c *collector) addMsg(m *dns.Msg) {
	if m == nil || !m.Response {
		return
	}
	for _, rr := range c.records(m) {
		switch rec := rr.(type) {
		case *dns.PTR:
			if !strings.EqualFold(rec.Hdr.Name, c.svcType) {
				continue
			}
			if label, ok := c.instanceLabel(rec.Ptr); ok && (c.names[label] || len(c.names) < maxCollectorInstances) {
				c.names[label] = true
			}
		case *dns.SRV:
			label, ok := c.instanceLabel(rec.Hdr.Name)
			if !ok {
				continue
			}
			host := strings.ToLower(rec.Target)
			e := c.entry(label)
			if e == nil {
				continue
			}
			e.Host = strings.TrimSuffix(strings.TrimSuffix(host, "."), c.domain)
			// Kept case-folded and qualified because this is the name the A question
			// is asked with; the wire may spell the same host in any case.
			e.HostFQDN = dns.Fqdn(host)
			e.ZATPort = int(rec.Port)
			c.hosts[label] = host
		case *dns.TXT:
			label, ok := c.instanceLabel(rec.Hdr.Name)
			if !ok {
				continue
			}
			e := c.entry(label)
			if e == nil {
				continue
			}
			e.Text = rec.Txt
			e.HTTPPort = TXTPort(rec.Txt, "http=", 0)
			if e.ZATPort == 0 && c.svcType == ServiceName() {
				// Preserve the audio TXT port fallback. Agents must supply a real,
				// non-zero SRV port rather than a TXT hint.
				e.ZATPort = TXTPort(rec.Txt, "port=", 0)
			}
		case *dns.A:
			name := strings.ToLower(rec.Hdr.Name)
			// Only in-domain hosts, so an unrelated A record in a passing response
			// cannot become an SRV target's address.
			if !strings.HasSuffix(name, c.domain+".") {
				continue
			}
			if _, ok := c.addrs[name]; !ok && len(c.addrs) < maxCollectorHosts {
				c.addrs[name] = rec.A
			}
		}
	}
}

// entry returns mutable instance state, or nil when the cache is full.
func (c *collector) entry(label string) *Entry {
	if e, ok := c.srv[label]; ok {
		return e
	}
	if len(c.srv) >= maxCollectorInstances {
		return nil
	}
	e := &Entry{Instance: label}
	c.srv[label] = e
	return e
}

// records is everything a message asserts, in the order the reader needs it:
// answers first, then the SRV/TXT/A a responder glues on as additionals.
func (c *collector) records(m *dns.Msg) []dns.RR {
	out := make([]dns.RR, 0, len(m.Answer)+len(m.Extra))
	out = append(out, m.Answer...)
	return append(out, m.Extra...)
}

// instanceLabel maps "<label>.<service type>.local." to "label". Anything
// deeper, shallower, or of another service is not ours. Wire names are fully
// qualified, so the root dot goes first.
//
// "Deeper" is the conservative half of the rule: a label that contains a dot cannot
// be told apart from a subdomain, so an instance whose name carries an escaped dot
// is dropped rather than guessed at. Third-party device names do hit this, and a
// general browse inherits the same bound — which is why the caller reads the display
// name from TXT instead of trusting a name that might be two labels wide.
func (c *collector) instanceLabel(name string) (string, bool) {
	lower := strings.TrimSuffix(strings.ToLower(name), ".")
	rest, ok := strings.CutSuffix(lower, "."+strings.TrimSuffix(c.svcType, "."))
	if !ok {
		return "", false
	}
	if rest == "" || strings.Contains(rest, ".") {
		return "", false
	}
	return rest, true
}

// entries returns only what a terminal can act on: an address and a port to probe.
// The A record is looked up here rather than when the SRV arrived, because the two
// records may come in either order, or in one packet.
func (c *collector) entries() []Entry {
	out := make([]Entry, 0, len(c.srv))
	for label, e := range c.srv {
		if e.ZATPort <= 0 {
			continue
		}
		v4 := c.addrs[c.hosts[label]].To4()
		if v4 == nil {
			continue
		}
		e.Addr = v4
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Instance < out[j].Instance })
	return out
}

// instanceNames returns every instance a PTR advertised, resolved or not: a
// collision check only needs the claimed name.
func (c *collector) instanceNames() []string {
	out := make([]string, 0, len(c.names))
	for n := range c.names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// followUp lists the questions a browse still needs: a bare PTR has to be chased
// with SRV+TXT, and an SRV whose target has no A record yet has to be chased with
// A. Each question is sent once per instance, because a responder that does not
// know the answer will never reply and re-asking only burns the window.
func (c *collector) followUp() []dns.Question {
	var out []dns.Question
	for _, label := range c.instanceNames() {
		e, ok := c.srv[label]
		switch {
		case !ok || e.ZATPort <= 0 || e.Text == nil:
			if c.queried["srv:"+label] {
				continue
			}
			c.queried["srv:"+label] = true
			name := label + "." + c.svcType
			out = append(out, question(name, dns.TypeSRV), question(name, dns.TypeTXT))
		case c.hosts[label] != "" && c.addrs[c.hosts[label]] == nil:
			if c.queried["a:"+label] {
				continue
			}
			c.queried["a:"+label] = true
			out = append(out, question(c.hosts[label], dns.TypeA))
		}
	}
	return out
}
