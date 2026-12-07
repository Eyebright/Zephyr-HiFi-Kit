package dlna

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// ssdpGroup and ssdpPort are the administratively-scoped multicast address and port
	// every UPnP device listens on.
	ssdpGroup = "239.255.255.250"
	ssdpPort  = 1900
	// rendererTarget is the search target for a playable device. Searching for ssdp:all
	// would find printers, TVs and bridges as well, and each of them costs a description
	// fetch to discover that it cannot be played.
	rendererTarget = "urn:schemas-upnp-org:device:MediaRenderer:1"
	// searchWindow is how long replies are collected. MX: 2 tells a device to answer within
	// two seconds; the extra second covers one that rounds up.
	searchWindow = 3 * time.Second
	// searchSlice bounds one read so a silent interface does not stall the others.
	searchSlice = 200 * time.Millisecond
	// maxSSDPDatagram is one SSDP reply. Advertisements are short headers; anything larger
	// is either fragmented (which a datagram socket will not reassemble usefully here) or
	// not SSDP at all.
	maxSSDPDatagram = 4096
	// maxDescriptionBody bounds a device description. Real ones are a few kilobytes; the cap
	// exists so a hostile or broken server cannot make this process allocate.
	maxDescriptionBody = 2 << 20
)

// advertisement is one SSDP reply that named a location.
type advertisement struct {
	USN      string
	Location string
	From     string
}

// Search sends one M-SEARCH round and collects the replies until the window closes.
//
// Every up, multicast-capable, non-loopback interface with an IPv4 address gets its own
// socket: on a machine with a wired link, a Wi-Fi link and a container bridge, the default
// route would otherwise find renderers on one segment only. Nothing is bound to UDP/1900, so
// discovery needs no inbound firewall rule — replies come back to the ephemeral port the
// request left from.
func Search(ctx context.Context) ([]advertisement, error) {
	conns, err := searchSockets()
	if err != nil {
		return nil, err
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	group := &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: ssdpPort}
	payload := []byte(searchRequest(rendererTarget))
	sent := 0
	for _, c := range conns {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if _, err := c.WriteTo(payload, group); err == nil {
			sent++
		}
	}
	if sent == 0 {
		return nil, errors.New("dlna: no interface could send a search")
	}
	return collect(ctx, conns)
}

// SearchHosts probes the named addresses directly, one M-SEARCH each, and collects the answers.
//
// Multicast is the ordinary way a renderer is found, and the ordinary way it is missed: a
// container bridge that does not forward the group, a switch that dropped it while a port
// renegotiated, or a device in standby that only answers something addressed to it. An
// operator who approved a renderer once has told this server where it lives, so the next pass
// asks that address rather than waiting for a self-report that may never come — which is also
// what wakes a device that powers its network stack down between plays.
//
// Only private addresses are dialled, for the same reason a multicast reply's LOCATION is
// checked: a stored row must not turn this process into a client of a host the LAN never named.
func SearchHosts(ctx context.Context, hosts []string) ([]advertisement, error) {
	if len(hosts) == 0 {
		return nil, nil
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	payload := []byte(searchRequest(rendererTarget))
	sent := 0
	for _, h := range hosts {
		ip := net.ParseIP(hostOnly(strings.TrimSpace(h)))
		if ip == nil || !ip.IsPrivate() || ctx.Err() != nil {
			continue
		}
		if _, err := c.WriteTo(payload, &net.UDPAddr{IP: ip, Port: ssdpPort}); err == nil {
			sent++
		}
	}
	if sent == 0 {
		return nil, errors.New("dlna: no remembered address could be probed")
	}
	return collect(ctx, []*net.UDPConn{c})
}

// collect reads one search window's replies from the given sockets, keyed so a device that
// answers both a multicast round and a direct probe is filed once.
func collect(ctx context.Context, conns []*net.UDPConn) ([]advertisement, error) {
	seen := map[string]advertisement{}
	buf := make([]byte, maxSSDPDatagram)
	deadline := time.Now().Add(searchWindow)
	for {
		wait := time.Until(deadline)
		if wait <= 0 {
			break
		}
		if wait > searchSlice {
			wait = searchSlice
		}
		for _, c := range conns {
			if ctx.Err() != nil {
				break
			}
			if err := c.SetReadDeadline(time.Now().Add(wait)); err != nil {
				continue
			}
			n, from, err := c.ReadFromUDP(buf)
			if err != nil || n <= 0 {
				continue
			}
			ad, ok := parseResponse(buf[:n])
			if !ok {
				continue
			}
			if from != nil {
				ad.From = from.IP.String()
			}
			if !isPrivateHost(ad.Location) && !isPrivateIP(ad.From) {
				// Neither end of the exchange is on this network, so this is not a renderer
				// the operator can have plugged in.
				continue
			}
			key := ad.USN
			if key == "" {
				key = ad.Location
			}
			seen[key] = ad
		}
	}
	out := make([]advertisement, 0, len(seen))
	for _, ad := range seen {
		out = append(out, ad)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Location < out[j].Location })
	return out, nil
}

// searchSockets opens one send socket per local IPv4 address, falling back to a single
// wildcard socket when nothing usable is bound. The sockets inherit the default multicast
// hop limit of one, which is exactly what this wants: a search never leaves this link, so a
// device on the far side of a router cannot be probed from here and cannot answer.
func searchSockets() ([]*net.UDPConn, error) {
	var out []*net.UDPConn
	open := func(ip net.IP) {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err == nil {
			out = append(out, c)
		}
	}
	if list, err := net.Interfaces(); err == nil {
		for _, ifi := range list {
			if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
				continue
			}
			for _, addr := range ifiAddrs(ifi) {
				open(addr)
			}
		}
	}
	if len(out) == 0 {
		open(net.IPv4zero)
	}
	if len(out) == 0 {
		return nil, errors.New("dlna: no IPv4 interface to search from")
	}
	return out, nil
}

func ifiAddrs(ifi net.Interface) []net.IP {
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if v4 := ip.To4(); v4 != nil {
			out = append(out, v4)
		}
	}
	return out
}

func searchRequest(target string) string {
	return "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: " + ssdpGroup + ":" + fmt.Sprint(ssdpPort) + "\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 2\r\n" +
		"ST: " + target + "\r\n\r\n"
}

// parseResponse accepts the headers of one 200 reply.
func parseResponse(raw []byte) (advertisement, bool) {
	head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	lines := strings.Split(head, "\r\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "HTTP/1.") || !strings.Contains(lines[0], " 200") {
		return advertisement{}, false
	}
	var ad advertisement
	for _, line := range lines[1:] {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.ToUpper(strings.TrimSpace(name)) {
		case "LOCATION":
			ad.Location = value
		case "USN":
			ad.USN = value
		case "ST":
			// A device may answer with the root-device target when it is also a
			// MediaRenderer (an AV bridge, a TV). The description fetch settles it, so only
			// a target that cannot be a renderer is refused here.
			if strings.Contains(value, "MediaRenderer") || strings.Contains(value, "rootdevice") {
				continue
			}
			return advertisement{}, false
		}
	}
	if ad.Location == "" {
		return advertisement{}, false
	}
	return ad, true
}

// isPrivateHost reports whether a URL names an address on this network. A hostname is
// resolved rather than trusted: an advertisement that points at an internet name must not
// turn this process into an HTTP client of someone else's choosing. The transport re-checks
// at connect time; this exists so a reply that obviously comes from elsewhere costs nothing.
func isPrivateHost(v string) bool {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate()
	}
	ips, err := net.LookupHost(host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if parsed := net.ParseIP(ip); parsed != nil && parsed.IsPrivate() {
			return true
		}
	}
	return false
}

func isPrivateIP(v string) bool {
	ip := net.ParseIP(v)
	return ip != nil && ip.IsPrivate()
}

// lookupRenderer fetches the description behind one advertisement and fills in its service
// URLs. Protocol information is not fetched here: it costs a SOAP round trip per device, and
// a candidate the operator never approves does not need it.
func lookupRenderer(ctx context.Context, client *http.Client, location string) (Renderer, error) {
	raw, err := fetchDescription(ctx, client, location)
	if err != nil {
		return Renderer{}, err
	}
	return parseDescription(raw, location)
}

func fetchDescription(ctx context.Context, client *http.Client, location string) ([]byte, error) {
	if client == nil {
		client = newDescriptionClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("dlna: description %s: HTTP %d", urlHost(location), resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxDescriptionBody))
}

// NewHTTPClient builds the client every outbound request to a renderer uses: five seconds
// overall, a three-second connect, no redirects, and the private-address rule at dial time.
// It is exported because the playback side makes control calls too, and a stream endpoint
// that talks to devices with the default transport would happily follow an advertisement to
// an internet host.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: privateTransport(),
	}
}

// newDescriptionClient is the discovery-side name for the same client.
func newDescriptionClient() *http.Client { return NewHTTPClient() }

// dlnaDialer bounds one connect to a device that may be asleep.
var dlnaDialer = &net.Dialer{Timeout: 3 * time.Second}

// privateTransport resolves the destination before connecting and dials a private address
// only. Checking the LOCATION string is not enough because a name can point anywhere, so the
// lookup happens here and the connection goes straight to the address that passed — which
// also closes the window between a separate check and the dial it was guarding.
//
// Redirects are refused one level up for the same reason: a 302 would re-enter this dialer
// with a host the advertisement never named.
func privateTransport() http.RoundTripper {
	return &http.Transport{DialContext: dialPrivate}
}

func dialPrivate(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsPrivate() {
			return nil, fmt.Errorf("dlna: %s is not a local address", host)
		}
		return dlnaDialer.DialContext(ctx, network, addr)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if ip.IP.IsPrivate() {
			return dlnaDialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
		}
	}
	return nil, fmt.Errorf("dlna: %s has no local address", host)
}
