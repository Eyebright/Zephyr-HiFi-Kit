package dlna

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

// The metadata document travels inside a SOAP envelope as text and reaches a device that
// renders it literally. A title from somebody's tag has to stay data: it cannot close the
// item, add an element, or escape out of an attribute.
func TestDIDLEscapesLibraryText(t *testing.T) {
	hostile := `</item></DIDL-Lite><script>alert("x")</script>`
	got := DIDL(Meta{
		Title:    hostile,
		Artist:   "Chet Baker & \"Everyone\"",
		Album:    "My 'Album'",
		Res:      "http://192.168.0.6:7900/aabbcc?x=1",
		Protocol: `http-get:*:audio/L16;rate=44100;channels=2:DLNA.ORG_OP=01`,
		ResSize:  44 + 1000,
		Duration: 3*time.Minute + 24*time.Second + 500*time.Millisecond,
	})
	if strings.Contains(got, "<script>") {
		t.Fatalf("unescaped payload: %s", got)
	}
	var root struct {
		XMLName xml.Name `xml:"DIDL-Lite"`
		Items   []struct {
			ID     string `xml:"id,attr"`
			Title  string `xml:"title"`
			Artist string `xml:"artist"`
			Res    string `xml:"res"`
		} `xml:"item"`
	}
	dec := xml.NewDecoder(strings.NewReader(got))
	dec.Strict = true
	if err := dec.Decode(&root); err != nil {
		t.Fatalf("document does not parse: %v\n%s", err, got)
	}
	if len(root.Items) != 1 {
		t.Fatalf("items = %d: %s", len(root.Items), got)
	}
	if root.Items[0].Title != hostile {
		t.Fatalf("title = %q", root.Items[0].Title)
	}
	if root.Items[0].Artist != `Chet Baker & "Everyone"` {
		t.Fatalf("artist = %q", root.Items[0].Artist)
	}
	if !strings.HasPrefix(root.Items[0].Res, "http://192.168.0.6:7900/aabbcc") {
		t.Fatalf("res = %q", root.Items[0].Res)
	}
	// The conventional prefixes are the contract: a device that looks for dc:title in the
	// default namespace shows an empty now-playing view.
	for _, want := range []string{`xmlns:dc="http://purl.org/dc/elements/1.1/"`, `<dc:title>`, `<upnp:artist>`, `duration="00:03:24.500"`, `size="1044"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

func TestDIDLDefaultsAndOmissions(t *testing.T) {
	got := DIDL(Meta{Res: "http://h/1", Protocol: "http-get:*:audio/mp3:*"})
	if !strings.Contains(got, "<dc:title>Track</dc:title>") {
		t.Fatalf("empty title not replaced: %s", got)
	}
	if strings.Contains(got, "upnp:artist") || strings.Contains(got, " size=") || strings.Contains(got, "duration=") {
		t.Fatalf("empty fields emitted: %s", got)
	}
}

func TestTimeStringAndClock(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{0, "00:00:00.000"},
		{-time.Second, "00:00:00.000"},
		{5 * time.Second, "00:00:05.000"},
		{2450 * time.Millisecond, "00:00:02.450"},
		{9*time.Second + 50*time.Millisecond, "00:00:09.050"},
		{3*time.Minute + 24*time.Second + 500*time.Millisecond, "00:03:24.500"},
		{time.Hour + 61*time.Minute + time.Second, "02:01:01.000"},
	} {
		if got := timeString(tc.d); got != tc.want {
			t.Fatalf("timeString(%v) = %q want %q", tc.d, got, tc.want)
		}
	}
	for _, tc := range []struct {
		v     string
		want  float64
		ok    bool
		label string
	}{
		{"0:03:24", 204, true, "short form"},
		{"00:03:24.500", 204.5, true, "millis"},
		{"01:00:00", 3600, true, "hour"},
		{"0:0:5", 5, true, "unpadded"},
		{"NOT_IMPLEMENTED", 0, false, "unsupported"},
		{"", 0, false, "empty"},
		{"noise", 0, false, "garbage"},
		{"1:2:3:4", 0, false, "too many parts"},
		{"00:03:24.500 ", 204.5, true, "trailing space"},
	} {
		got, ok := ClockSeconds(tc.v)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("%s %q = %v %v want %v %v", tc.label, tc.v, got, ok, tc.want, tc.ok)
		}
	}
	// A position is read back from the same form that is sent for a seek.
	if secs, ok := ClockSeconds(timeString(97 * time.Second)); !ok || secs != 97 {
		t.Fatalf("round trip = %v %v", secs, ok)
	}
}
