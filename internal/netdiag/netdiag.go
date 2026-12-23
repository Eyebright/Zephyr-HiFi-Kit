// Network diagnostics for the machine the server itself runs on.
//
// A terminal fills the 网络诊断 drawer with what its agent measured. The host has no
// agent to ask, so the same five probes run inside the server process and land in the
// same netdiag row, which is why one route serves both node kinds.
//
// The destinations are fixed by this package: the server's own listener and the two
// well-known multicast groups. A diagnostic that probes whatever the caller names is a
// port scanner wearing a console badge, so the caller supplies at most the server's own
// address, never a third-party host.
package netdiag

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"hifihub/server/internal/domain"
)

// probeTimeout bounds the two probes that can legitimately hang: a resolver with no
// upstream, and a TCP connect to a filtered port. The multicast probes use their own
// shorter read window because a machine with no mDNS responder on the LAN is normal,
// not a fault, and waiting five seconds for it would make the drawer feel broken.
const (
	probeTimeout   = 5 * time.Second
	multicastRead  = 1500 * time.Millisecond
	dnsServiceType = 12 // PTR, the qtype the agent's DNS-SD enumeration sends
)

// Run performs one diagnostic round at the given unix time against the server's own
// address. The returned state is exactly what an agent reports for the same command,
// so the stored row and the drawer do not branch on node kind.
func Run(ctx context.Context, at int64, serverURL string) (domain.NetDiagState, string) {
	host, port := HostPort(serverURL)
	probes := []domain.NetdiagResult{
		probeDNS(ctx, host),
		probeTCP(host, port),
		probeMDNS(ctx),
		probeSSDP(ctx),
		probeMulticast(ctx),
	}
	state := Shape(at, probes)
	return state, FormatLog(state)
}

// Shape assembles the payload from probes at a timestamp. Nil becomes an empty list so
// the drawer reads "no results" instead of a missing field.
func Shape(at int64, probes []domain.NetdiagResult) domain.NetDiagState {
	if probes == nil {
		probes = []domain.NetdiagResult{}
	}
	return domain.NetDiagState{At: at, Results: probes}
}

// FormatLog renders the human-readable transcript stored with the command.
func FormatLog(state domain.NetDiagState) string {
	var b strings.Builder
	fmt.Fprintf(&b, "网络诊断 @ %d\n", state.At)
	for _, p := range state.Results {
		status := "FAIL"
		if p.OK {
			status = "OK"
		}
		fmt.Fprintf(&b, "[%s] %s (%dms): %s\n", status, p.Name, p.MS, p.Detail)
	}
	return b.String()
}

// BuildDNSQuery constructs a minimal DNS query packet (QDCOUNT=1) for name. Pure, so a
// fixture can pin the wire format without opening a socket.
func BuildDNSQuery(name string, qtype uint16) []byte {
	buf := make([]byte, 0, 64)
	buf = append(buf, 0x12, 0x34) // transaction ID
	buf = append(buf, 0x00, 0x00) // flags: standard query
	buf = append(buf, 0x00, 0x01) // QDCOUNT
	buf = append(buf, 0x00, 0x00) // ANCOUNT
	buf = append(buf, 0x00, 0x00) // NSCOUNT
	buf = append(buf, 0x00, 0x00) // ARCOUNT
	for _, label := range strings.Split(name, ".") {
		if label == "" {
			continue
		}
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	buf = append(buf, 0x00) // root label
	buf = append(buf, byte(qtype>>8), byte(qtype))
	buf = append(buf, 0x00, 0x01) // QCLASS IN
	return buf
}

// BuildSSDPRequest constructs an SSDP M-SEARCH discovery request.
func BuildSSDPRequest() string {
	return "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 1\r\n" +
		"ST: ssdp:all\r\n" +
		"\r\n"
}

// HostPort extracts host and port from a server URL, defaulting the port by scheme
// (http=80, https=443) when the URL carries none.
func HostPort(serverURL string) (string, string) {
	u := serverURL
	scheme := "http"
	if i := strings.Index(u, "://"); i >= 0 {
		scheme = u[:i]
		u = u[i+3:]
	}
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	host, port, err := net.SplitHostPort(u)
	if err != nil {
		host, port = u, ""
	}
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host, port
}

func probeDNS(ctx context.Context, host string) domain.NetdiagResult {
	start := time.Now()
	cctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var r net.Resolver
	addrs, err := r.LookupHost(cctx, host)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return domain.NetdiagResult{Name: "dns", OK: false, Detail: err.Error(), MS: ms}
	}
	if len(addrs) == 0 {
		return domain.NetdiagResult{Name: "dns", OK: false, Detail: "no addresses", MS: ms}
	}
	return domain.NetdiagResult{Name: "dns", OK: true, Detail: strings.Join(addrs, ", "), MS: ms}
}

func probeTCP(host, port string) domain.NetdiagResult {
	start := time.Now()
	addr := net.JoinHostPort(host, port)
	conn, err := net.DialTimeout("tcp", addr, probeTimeout)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return domain.NetdiagResult{Name: "tcp", OK: false, Detail: err.Error(), MS: ms}
	}
	_ = conn.Close()
	return domain.NetdiagResult{Name: "tcp", OK: true, Detail: "connected " + addr, MS: ms}
}

// probeMDNS asks the LAN's mDNS responders for the service enumeration pointer record.
func probeMDNS(ctx context.Context) domain.NetdiagResult {
	start := time.Now()
	addr := &net.UDPAddr{IP: net.ParseIP("224.0.0.251"), Port: 5353}
	conn, err := dialMulticast(ctx, addr)
	if err != nil {
		return domain.NetdiagResult{Name: "mdns", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()}
	}
	defer conn.Close()
	if _, err := conn.Write(BuildDNSQuery("_services._dns-sd._udp.local", dnsServiceType)); err != nil {
		return domain.NetdiagResult{Name: "mdns", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()}
	}
	return readReply(conn, "mdns", start, 1500)
}

// probeSSDP sends the standard discovery request to the SSDP multicast group.
func probeSSDP(ctx context.Context) domain.NetdiagResult {
	start := time.Now()
	addr := &net.UDPAddr{IP: net.ParseIP("239.255.255.250"), Port: 1900}
	conn, err := dialMulticast(ctx, addr)
	if err != nil {
		return domain.NetdiagResult{Name: "ssdp", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()}
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(BuildSSDPRequest())); err != nil {
		return domain.NetdiagResult{Name: "ssdp", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()}
	}
	return readReply(conn, "ssdp", start, 2048)
}

// probeMulticast only joins and leaves the group: it answers "can this machine take
// multicast at all", which is the failure a silent AirPlay/UPnP search actually means.
func probeMulticast(ctx context.Context) domain.NetdiagResult {
	start := time.Now()
	addr := &net.UDPAddr{IP: net.ParseIP("239.255.255.250"), Port: 1900}
	conn, err := net.ListenMulticastUDP("udp", nil, addr)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return domain.NetdiagResult{Name: "multicast", OK: false, Detail: err.Error(), MS: ms}
	}
	_ = conn.Close()
	return domain.NetdiagResult{Name: "multicast", OK: true, Detail: "joined 239.255.255.250:1900", MS: ms}
}

// dialMulticast gives up with the context rather than with the operating system's
// connect timeout, so a cancelled request never leaves a probe running.
func dialMulticast(ctx context.Context, addr *net.UDPAddr) (net.Conn, error) {
	d := net.Dialer{Timeout: probeTimeout}
	return d.DialContext(ctx, "udp", addr.String())
}

// readReply reports a missing reply as "no reply" rather than a bare io timeout, because
// a machine with no responder on the LAN is the common case an operator needs to read.
func readReply(conn net.Conn, name string, start time.Time, size int) domain.NetdiagResult {
	_ = conn.SetReadDeadline(time.Now().Add(multicastRead))
	buf := make([]byte, size)
	n, err := conn.Read(buf)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return domain.NetdiagResult{Name: name, OK: false, Detail: "no reply: " + err.Error(), MS: ms}
	}
	return domain.NetdiagResult{Name: name, OK: true, Detail: fmt.Sprintf("reply %d bytes", n), MS: ms}
}
