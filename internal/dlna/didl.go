package dlna

import (
	"encoding/xml"
	"strconv"
	"strings"
	"time"
)

// DIDL-Lite is the metadata document a renderer is told about a track, carried as the text of
// CurrentURIMetaData. It is XML inside an XML element, which is why it is built here with
// escaping rather than by interpolation: a title from a library owner's tag can otherwise
// close the item and put elements of its own into the device's now-playing view.
//
// The namespaces are declared with the conventional prefixes because that is what consumer
// devices parse with. Go's encoder would emit valid XML under generated prefixes, and a
// renderer that looks for "dc:title" literally would then show an empty track.
type Meta struct {
	ID       string
	Title    string
	Artist   string
	Album    string
	Res      string
	Protocol string
	ResSize  int64
	Duration time.Duration
	ArtURL   string
}

const (
	didlNamespace = "urn:schemas-didl-org:objects-metadata:"
	dcNamespace   = "http://purl.org/dc/elements/1.1/"
	upnpNamespace = "urn:schemas-upnp-org:metadata-1-0/upnp/"
)

// DIDL renders one item document. An empty title is replaced rather than omitted: a renderer
// with nothing to display often shows the URL, which tells the user nothing and leaks the
// session token onto their screen.
func DIDL(m Meta) string {
	var b strings.Builder
	b.WriteString(`<DIDL-Lite xmlns="`)
	b.WriteString(didlNamespace)
	b.WriteString(`" xmlns:dc="`)
	b.WriteString(dcNamespace)
	b.WriteString(`" xmlns:upnp="`)
	b.WriteString(upnpNamespace)
	b.WriteString(`"><item id="`)
	writeAttr(&b, orDefault(m.ID, "0"))
	b.WriteString(`" parentID="0" restricted="1">`)
	element(&b, "dc:title", orDefault(m.Title, "Track"))
	element(&b, "upnp:class", "object.item.audioItem.musicTrack")
	if m.Artist != "" {
		element(&b, "upnp:artist", m.Artist)
	}
	if m.Album != "" {
		element(&b, "upnp:album", m.Album)
	}
	if m.ArtURL != "" {
		element(&b, "upnp:albumArtURI", m.ArtURL)
	}
	b.WriteString(`<res protocolInfo="`)
	writeAttr(&b, m.Protocol)
	b.WriteString(`"`)
	if m.ResSize > 0 {
		b.WriteString(` size="`)
		b.WriteString(strconv.FormatInt(m.ResSize, 10))
		b.WriteString(`"`)
	}
	if m.Duration > 0 {
		b.WriteString(` duration="`)
		b.WriteString(timeString(m.Duration))
		b.WriteString(`"`)
	}
	b.WriteString(`>`)
	writeText(&b, m.Res)
	b.WriteString(`</res></item></DIDL-Lite>`)
	return b.String()
}

func element(b *strings.Builder, name, value string) {
	b.WriteString("<")
	b.WriteString(name)
	b.WriteString(">")
	writeText(b, value)
	b.WriteString("</")
	b.WriteString(name)
	b.WriteString(">")
}

func writeText(b *strings.Builder, v string) {
	_ = xml.EscapeText(b, []byte(v))
}

// writeAttr escapes one attribute value. EscapeText covers the quotes, so a title cannot
// break out of protocolInfo either.
func writeAttr(b *strings.Builder, v string) {
	writeText(b, v)
}

// timeString is the UPnP clock form, HH:MM:SS.mmm, which is what both the res duration
// attribute and the seek/position arguments use.
func timeString(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalMS := d.Milliseconds()
	h := totalMS / 3_600_000
	m := (totalMS / 60_000) % 60
	s := (totalMS / 1000) % 60
	ms := totalMS % 1000
	return pad2(h) + ":" + pad2(m) + ":" + pad2(s) + "." + pad3(int(ms))
}

// parseTimeSeconds reads a UPnP clock string back into seconds. Devices answer with
// "0:03:24", "00:03:24.500" and — unhelpfully, for a track that is not playing — "NOT_IMPLEMENTED".
func parseTimeSeconds(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	if v == "" || strings.EqualFold(v, "NOT_IMPLEMENTED") {
		return 0, false
	}
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimPrefix(strings.TrimPrefix(v, "-"), "+")
	var frac float64
	if i := strings.IndexByte(v, '.'); i >= 0 {
		// The fraction is a sub-second position, which is what makes an extrapolated
		// timeline agree with the device between two polls. It is read as a decimal
		// fraction, not as a millisecond count: "00:00:01.5" is one and a half seconds.
		digits := v[i+1:]
		v = v[:i]
		if digits != "" {
			n, err := strconv.ParseFloat("0."+digits, 64)
			if err != nil {
				return 0, false
			}
			frac = n
		}
	}
	parts := strings.Split(v, ":")
	if len(parts) > 3 {
		return 0, false
	}
	var total float64
	for _, p := range parts {
		n, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return 0, false
		}
		total = total*60 + n
	}
	if neg {
		total = -(total + frac)
	} else {
		total += frac
	}
	return total, true
}

func pad2(v int64) string {
	if v < 10 {
		return "0" + strconv.FormatInt(v, 10)
	}
	return strconv.FormatInt(v, 10)
}

func pad3(v int) string {
	switch {
	case v >= 100:
		return strconv.Itoa(v)
	case v >= 10:
		return "0" + strconv.Itoa(v)
	default:
		return "00" + strconv.Itoa(v)
	}
}

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
