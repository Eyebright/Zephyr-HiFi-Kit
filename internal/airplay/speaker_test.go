package airplay

import (
	"net"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// The parsers are where a LAN's generosity turns into this server's data: an instance label
// that is not what the spec says, a TXT record split over two character strings, a name with a
// control character in it. Each test below states the sighting and the value that must survive
// it, because the alternative is discovering the answer at the speaker.

func TestParseRAOPEntry(t *testing.T) {
	ad := parseEntry(ServiceRAOP, entryView{
		Instance: "0011320A1B2C@客厅 HomePod",
		Host:     "mm0011320a1b2c.local",
		Addr:     net.ParseIP("192.168.0.31"),
		Port:     7000,
		Text:     []string{"et=raw,rsa", "md=0,1,2", "am=AirportExpress", "pw=1"},
	})
	if ad.name != "客厅 HomePod" {
		t.Fatalf("name = %q, want the label after the '@'", ad.name)
	}
	if ad.text["pw"] != "1" || ad.text["et"] != "raw,rsa" {
		t.Fatalf("text = %+v", ad.text)
	}
	sp := speaker(&ad, nil)
	if sp.ID != "airplay:00:11:32:0a:1b:2c" {
		t.Fatalf("id = %q", sp.ID)
	}
	if !sp.Secured {
		t.Fatal("pw=1 did not mark the speaker as passcode-protected")
	}
	if !sp.Playable() {
		t.Fatalf("a resolved address and port should be drivable: %+v", sp)
	}
}

func TestParseAirPlayEntryKeepsInstanceLabelAsName(t *testing.T) {
	// An AirPlay 2 instance label is the device name, not a MAC, so reading it the RAOP way
	// would show "001132…" where an operator expects "书房".
	ad := parseEntry(ServiceAirPlay, entryView{
		Instance: "书房", Host: "apple-tv.local", Addr: net.ParseIP("192.168.0.44"), Port: 7000,
		Text: []string{"model=AppleTV6,2", "deviceid=aa:bb:cc:dd:ee:ff"},
	})
	if ad.name != "书房" {
		t.Fatalf("name = %q", ad.name)
	}
	sp := speaker(nil, &ad)
	if sp.ID != "airplay:aa:bb:cc:dd:ee:ff" {
		t.Fatalf("id from deviceid = %q", sp.ID)
	}
	if sp.Model != "AppleTV6,2" || !sp.AirPlay2 {
		t.Fatalf("speaker = %+v", sp)
	}
}

func TestSpeakerMergesBothServicesOfOneDevice(t *testing.T) {
	raop := parseEntry(ServiceRAOP, entryView{
		Instance: "001132AA1122@Kitchen", Host: "mm001132aa1122.local", Port: 7000,
		Text: []string{"am=AudioAccessory5,1", "pk=0011", "cn=0,1"},
	})
	ap := parseEntry(ServiceAirPlay, entryView{
		Instance: "Kitchen", Host: "mm001132aa1122.local",
		Addr: net.ParseIP("192.168.0.52"), Port: 7001,
		Text: []string{"model=AudioAccessory5,1", "deviceid=00:11:32:aa:11:22"},
	})
	sp := speaker(&raop, &ap)
	if sp.ID != "airplay:00:11:32:aa:11:22" {
		t.Fatalf("two services produced two ids: %q", sp.ID)
	}
	// The AirPlay 2 port wins because that is the route the sidecar would take, and the address
	// comes from whichever record resolved one — here only the AirPlay answer did.
	if sp.Port != 7001 || sp.Address != "192.168.0.52" {
		t.Fatalf("address = %s:%d", sp.Address, sp.Port)
	}
	if sp.Name != "Kitchen" || sp.Model != "AudioAccessory5,1" {
		t.Fatalf("name/model = %q / %q", sp.Name, sp.Model)
	}
	if sp.RAOP.PK != "0011" || sp.RAOP.CN != "0,1" {
		t.Fatalf("raop fields = %+v", sp.RAOP)
	}
	if sp.MaxRate != DefaultRate || !reflect.DeepEqual(sp.Formats, []string{"pcm_s16le"}) {
		t.Fatalf("capabilities = %+v", sp)
	}
}

func TestSpeakerUnresolvedAddressIsListedButNotDrivable(t *testing.T) {
	// A browse answer with no A record is the common partial sighting. Listing it with a reason
	// is the honest answer; registering it would offer an output that cannot open.
	ad := parseEntry(ServiceRAOP, entryView{Instance: "0011320000AA@Bedroom", Host: "mm0011320000aa.local"})
	sp := speaker(&ad, nil)
	if sp.Reason != ReasonNoStream || sp.Playable() {
		t.Fatalf("speaker = %+v", sp)
	}
	if sp.ID != "airplay:00:11:32:00:00:aa" {
		t.Fatalf("id = %q, and an unreachable sighting is still the same device", sp.ID)
	}
}

func TestSpeakerIdentityFallsBackToHostLabel(t *testing.T) {
	// Third-party receivers often advertise no MAC at all. The host label is what survives a
	// DHCP lease, which is the change that must not read as a new speaker.
	ad := parseEntry(ServiceAirPlay, entryView{Instance: "Living Room", Host: "soundbar-1.local"})
	sp := speaker(nil, &ad)
	if sp.ID != "airplay:soundbar_1" {
		t.Fatalf("id = %q", sp.ID)
	}
	if sp.Name != "Living Room" {
		t.Fatalf("name = %q", sp.Name)
	}
}

func TestParseTXTRejoinsSplitValue(t *testing.T) {
	// A 512-byte public key cannot fit one 255-byte character string, and cliairplay needs the
	// whole thing: a continuation chunk has no '=' and must not become its own key.
	first := "pk=" + strings.Repeat("a", 200)
	ad := parseEntry(ServiceRAOP, entryView{
		Instance: "0011320A1B2C@X", Text: []string{first, strings.Repeat("b", 200), "md=0,1"},
	})
	if len(ad.text["pk"]) != 400 {
		t.Fatalf("pk length = %d, want both chunks", len(ad.text["pk"]))
	}
	if !strings.HasSuffix(ad.text["pk"], strings.Repeat("b", 200)) {
		t.Fatalf("pk = %q", ad.text["pk"])
	}
	if ad.text["md"] != "0,1" {
		t.Fatalf("md = %q", ad.text["md"])
	}
}

func TestPairRoundTrip(t *testing.T) {
	raop := RAOPFields{ET: "raw,rsa", MD: "0,1", AM: "HomePod", PK: "abcd", PW: "1", CN: "0,2,3"}
	pairs := raop.ToPairs()
	if len(pairs) != 6 {
		t.Fatalf("pairs = %v", pairs)
	}
	if got := RAOPFromPairs(DecodePairs(EncodePairs(pairs))); got != raop {
		t.Fatalf("round trip = %+v, want %+v", got, raop)
	}
	if empty := (RAOPFields{}); len(empty.ToPairs()) != 0 || EncodePairs(empty.ToPairs()) != "" {
		t.Fatal("an absent field must not store an empty pair")
	}
	if got := RAOPFromPairs([]string{" junk ", "novalue", "=x", "et=raw"}); got.ET != "raw" {
		t.Fatalf("junk pairs changed the result: %+v", got)
	}
}

func TestCleanTextBoundsAndStripsControl(t *testing.T) {
	// Values here reach a command line and a newline-framed control pipe, so a receiver that
	// advertises a newline must not be able to inject a second control command.
	if got := cleanText("a\nACTION=STOP\r", 64); strings.ContainsAny(got, "\n\r") {
		t.Fatalf("cleanText = %q", got)
	}
	if got := cleanText("0123456789", 4); len(got) > 5 {
		t.Fatalf("cleanText did not bound length: %q", got)
	}
	if got := cleanText("  padded  ", 64); got != "padded" {
		t.Fatalf("cleanText = %q", got)
	}
	// A multi-byte name must not be cut mid-rune: the tail bytes reach a receiver as mojibake.
	if got := cleanText(strings.Repeat("长", 40), 10); len(got) > 10 || !utf8.ValidString(got) {
		t.Fatalf("cleanText = %q (%d bytes, valid=%v)", got, len(got), utf8.ValidString(got))
	}
	if got := cleanText("abcd长", 5); got != "abcd" {
		t.Fatalf("cleanText = %q, want the whole rune dropped rather than split", got)
	}
}

func TestNormalizeMACAndHostForms(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0011320A1B2C", "00:11:32:0a:1b:2c"},
		{"00:11:32:0a:1b:2c", "00:11:32:0a:1b:2c"},
		{"0011320a1b2", ""},
		{"", ""},
	} {
		if got := macFromAny(tc.in); got != tc.want {
			t.Errorf("macFromAny(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := macFromHost("mm0011320a1b2c.local"); got != "00:11:32:0a:1b:2c" {
		t.Fatalf("macFromHost = %q", got)
	}
	if got := macFromHost("server01.local"); got != "" {
		t.Fatalf("a non-Apple host label produced a MAC: %q", got)
	}
}

func TestMergeKeyJoinsTwoServices(t *testing.T) {
	raop := parseEntry(ServiceRAOP, entryView{Instance: "0011320A1B2C@A"})
	ap := parseEntry(ServiceAirPlay, entryView{Instance: "A", Host: "mm0011320a1b2c.local"})
	if mergeKey(raop) != mergeKey(ap) {
		t.Fatalf("the same box merged into two rows: %q / %q", mergeKey(raop), mergeKey(ap))
	}
	if mergeKey(parseEntry(ServiceAirPlay, entryView{Instance: "B"})) != "" {
		t.Fatal("an entry with nothing identifying it should be dropped, not filed")
	}
}

func TestQualifyHost(t *testing.T) {
	if got := qualify("apple-tv"); got != "apple-tv.local" {
		t.Fatalf("qualify = %q", got)
	}
	if got := qualify("apple-tv.local"); got != "apple-tv.local" {
		t.Fatalf("qualify doubled the suffix: %q", got)
	}
}

func TestDeviceKeyIsHostNodeScoped(t *testing.T) {
	sp := Speaker{ID: "airplay:00:11:32:0a:1b:2c"}
	if got := sp.DeviceKey("local"); got != "local::airplay:00:11:32:0a:1b:2c" {
		t.Fatalf("device key = %q", got)
	}
}

// TestIsSpeakerID pins the exported namespace predicate that lets the console's device list
// tell a network speaker apart from one of the host's own sound cards: only the prefix is the
// boundary, so a name that merely starts with the same letters is not a speaker.
func TestIsSpeakerID(t *testing.T) {
	for _, id := range []string{"airplay:foo", "airplay:00:11:32:0a:1b:2c", idPrefix} {
		if !IsSpeakerID(id) {
			t.Fatalf("IsSpeakerID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{"hw:0,0", "upnp", "", "airplay-foo", "AirPlay:foo", " airplay:foo"} {
		if IsSpeakerID(id) {
			t.Fatalf("IsSpeakerID(%q) = true, want false", id)
		}
	}
}
