// Package dlna finds UPnP/DLNA renderers on the local network and talks to them.
//
// A ZAT terminal is pushed at: the server streams PCM into it and therefore paces the
// audio. A DLNA renderer is the other way round — the server names a URL, presses play,
// and the device pulls bytes at its own rate. That makes the integration cheap enough to be
// worth having on a home server, and it is also why everything this package says about a
// running session has to be asked of the device rather than remembered.
//
// Discovery is M-SEARCH only. A NOTIFY listener would mean binding UDP/1900 on every
// interface — an inbound firewall rule, and a second lifetime story for a device that a
// periodic search finds anyway. Replies are followed by their LOCATION URL, and only
// private IPv4 hosts are ever fetched: an advertisement that arrived from the internet
// must not turn this process into an HTTP client of someone else's choosing.
package dlna

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// Renderer is one MediaRenderer this network answered for. The URLs are absolute and
// already resolved against the description, so a caller never has to know which of them
// came from a relative controlURL.
type Renderer struct {
	UDN     string
	Name    string
	Address string
	BaseURL string

	AVTransportURL       string
	RenderingControlURL  string
	ConnectionManagerURL string

	Caps Capabilities
	// CapsFetched records that the device was already asked what it accepts. Protocol
	// information comes from a SOAP request, so the discovery loop must not make it a
	// per-pass habit.
	CapsFetched bool

	DiscoveredAt int64
	ExpiresAt    int64
}

// nodeIDSalt keeps a renderer's derived identity out of the space an agent-generated machine
// id could occupy.
const nodeIDSalt = "dlna-renderer:"

// NodeID is this renderer's identity in the node table. The UDN is a device-chosen string
// that can contain anything a manufacturer thought pretty, so it is hashed rather than
// embedded, and every pass derives the same id from the same device.
func (r Renderer) NodeID() string {
	sum := sha256.Sum256([]byte(nodeIDSalt + r.UDN))
	return "dlna-" + hex.EncodeToString(sum[:8])
}

// HasService reports whether the renderer answered for one of the two services the
// server can drive. A device description without AVTransport is not playable no matter
// what its friendly name claims.
func (r Renderer) HasService(service string) bool {
	switch service {
	case ServiceAVTransport:
		return r.AVTransportURL != ""
	case ServiceRenderingControl:
		return r.RenderingControlURL != ""
	}
	return false
}

// Playable is the minimum a renderer must offer to be worth approving.
func (r Renderer) Playable() bool {
	return r.UDN != "" && r.AVTransportURL != "" && r.RenderingControlURL != ""
}

// Capabilities describes what one renderer said about the audio it will accept.
type Capabilities struct {
	Formats []string
	MaxRate int
	Gapless bool
	Raw     string
}

// formatLPCM is the uncompressed form every renderer must accept by the DLNA spec. It is
// the fallback the MVP streams as, so a device that advertises nothing is still usable.
const formatLPCM = "lpcm"

// canonicalFormats maps the MIME names a description or protocol-info string may use onto
// the short tokens stored in node_devices.formats.
var canonicalFormats = map[string]string{
	"audio/l16":       formatLPCM,
	"audio/x-l16":     formatLPCM,
	"audio/wav":       "wav",
	"audio/x-wav":     "wav",
	"audio/wave":      "wav",
	"audio/pnswav":    "wav",
	"audio/flac":      "flac",
	"audio/x-flac":    "flac",
	"flac":            "flac",
	"audio/mpeg":      "mp3",
	"audio/mp4a-latm": "aac",
	"audio/aac":       "aac",
	"audio/x-m4a":     "m4a",
	"video/mp4":       "m4a",
	"audio/ogg":       "ogg",
	"application/ogg": "ogg",
	"audio/x-aiff":    "aiff",
	"audio/aiff":      "aiff",
	"audio/x-dsf":     "dsf",
	"audio/x-dff":     "dff",
	"audio/x-dsd":     "dsd",
	"dff":             "dff",
	"dsf":             "dsf",
}

// canonicalFormat normalises one advertised MIME type. Unknown types are dropped rather
// than stored verbatim: the capability column feeds a format decision, and a token no
// encoder knows is worse than no token.
func canonicalFormat(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if i := strings.IndexAny(mime, ";"); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	return canonicalFormats[mime]
}

// FormatToken is the capability token a codec name maps onto, so a play can ask the same
// question the discovery loop asked: does this device take this file.
func FormatToken(mime string) string { return canonicalFormat(mime) }

// SupportsFormat reports whether an advertised format list accepts one token. It is the
// exported form of the check the candidate list uses, because the play path needs the same
// answer as the picker: an empty list means nothing was advertised, and the LPCM default is
// what the pull endpoint falls back to.
func SupportsFormat(formats []string, token string) bool { return supportsFormat(formats, token) }

// supportsFormat reports whether an advertised format list accepts one token. An empty
// list means nothing was advertised, and the LPCM default still plays, so it is treated as
// "unrestricted" rather than "nothing".
func supportsFormat(formats []string, token string) bool {
	if len(formats) == 0 {
		return true
	}
	for _, f := range formats {
		if f == token {
			return true
		}
	}
	return false
}

// PendingTTL is how long a renderer stays on the candidate list after it was last seen.
// Three passes means one lost M-SEARCH round — a switch that briefly dropped the
// multicast group, a device answering late — does not make the row blink in the console.
const PendingTTL = 3 * time.Minute

// DefaultInterval bounds how often the discovery loop searches. A renderer's IP can change
// with a DHCP lease and its description port can change with a reboot, so the loop re-reads
// both rather than trusting a sighting forever; a minute is often enough for that and rare
// enough that a house full of UPnP devices is not being polled like a monitoring system.
const DefaultInterval = time.Minute
