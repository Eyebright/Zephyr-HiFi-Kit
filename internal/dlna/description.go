package dlna

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// deviceRoot mirrors the parts of an IGD-free UPnP device tree this server cares about.
// Only the first device is read: a MediaRenderer that nests a MediaServer inside itself is
// two roles, and the one being approved is the renderer.
type deviceRoot struct {
	XMLName xml.Name `xml:"root"`
	Spec    struct {
		Major string `xml:"major"`
		Minor string `xml:"minor"`
	} `xml:"specVersion"`
	Device deviceNode `xml:"device"`
}

type deviceNode struct {
	FriendlyName string `xml:"friendlyName"`
	Manufacturer string `xml:"manufacturer"`
	ModelName    string `xml:"modelName"`
	UDN          string `xml:"UDN"`
	ServiceList  struct {
		Services []serviceNode `xml:"service"`
	} `xml:"serviceList"`
}

type serviceNode struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

// parseDescription reads one device description and returns the renderer it describes.
//
// Control URLs are resolved against the description's own URL, because the spec allows
// either a root-relative path or a full URL, and devices ship doing both. A description
// without both services is rejected here rather than later: an entry in the candidate list
// that cannot be approved is noise the operator has to click past.
func parseDescription(raw []byte, location string) (Renderer, error) {
	var root deviceRoot
	if err := xml.Unmarshal(raw, &root); err != nil {
		return Renderer{}, fmt.Errorf("dlna: description: %w", err)
	}
	base, err := url.Parse(location)
	if err != nil {
		return Renderer{}, err
	}
	r := Renderer{
		Name: cleanName(root.Device.FriendlyName),
		UDN:  strings.TrimSpace(root.Device.UDN),
	}
	if r.UDN == "" {
		return Renderer{}, fmt.Errorf("dlna: description has no UDN")
	}
	for _, s := range root.Device.ServiceList.Services {
		switch strings.TrimSpace(s.ServiceType) {
		case ServiceAVTransport:
			r.AVTransportURL = resolve(base, s.ControlURL)
		case ServiceRenderingControl:
			r.RenderingControlURL = resolve(base, s.ControlURL)
		case ServiceConnectionManager:
			r.ConnectionManagerURL = resolve(base, s.ControlURL)
		case ServiceGapless:
			// Gapless is an extension service a device advertises by existing; there is no
			// capability flag to read, so its presence is the answer.
			r.Caps.Gapless = true
		}
	}
	r.BaseURL = base.Scheme + "://" + base.Host
	r.Address = base.Hostname()
	if r.Name == "" {
		// Plenty of devices ship an empty friendlyName. The model name is the next thing a
		// person would recognise, and an unnamed row in the approval list is not actionable.
		r.Name = cleanName(root.Device.ModelName)
	}
	if r.Name == "" {
		r.Name = "UPnP MediaRenderer"
	}
	if !r.Playable() {
		return Renderer{}, fmt.Errorf("dlna: %s is not an AVTransport renderer", r.Name)
	}
	return r, nil
}

// resolve turns a controlURL into an absolute URL.
func resolve(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if u.IsAbs() {
		return u.String()
	}
	return base.ResolveReference(u).String()
}

// cleanName keeps a friendly name to something a table cell can hold. Device names are free
// text typed by whoever set the device up, so they arrive with tabs, newlines from a broken
// XML entity, or a trailing " (2)".
func cleanName(v string) string {
	v = strings.Map(func(r rune) rune {
		switch {
		case r == '\t', r == '\n', r == '\r':
			return ' '
		case r < 0x20, r >= 0x7f && r <= 0x9f:
			return -1
		}
		return r
	}, v)
	v = strings.Join(strings.Fields(v), " ")
	return truncateRunes(v, 64)
}

// truncateRunes keeps whole runes that fit in max bytes. Device names are free text and
// often not ASCII; a byte cut would leave half a character that renders as mojibake.
func truncateRunes(v string, max int) string {
	if len(v) <= max {
		return v
	}
	end := 0
	for i, r := range v {
		size := utf8.RuneLen(r)
		if i+size > max {
			break
		}
		end = i + size
	}
	return v[:end]
}
