package dlna

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const description = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <specVersion><major>1</major><minor>0</minor></specVersion>
 <device>
  <friendlyName>  Living Room
 Speaker	</friendlyName>
  <UDN>uuid:80:aa:eb:11:22:33:44:55-udav:1</UDN>
  <serviceList>
   <service><serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType><controlURL>/CM/control</controlURL></service>
   <service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><controlURL>AV/control</controlURL></service>
   <service><serviceType>urn:schemas-upnp-org:service:RenderingControl:1</serviceType><controlURL>/RC/control</controlURL></service>
   <service><serviceType>urn:schemas-avt-org:avtransport:extension:gapless:1</serviceType><controlURL>/GAP</controlURL></service>
  </serviceList>
 </device>
</root>`

// descriptionNoRC is a device that answers a MediaRenderer search but exposes no volume control.
// Some streamers and most TVs do this, and none of them can be driven as a speaker.
const descriptionNoRC = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <specVersion><major>1</major><minor>0</minor></specVersion>
 <device>
  <friendlyName>Kitchen TV</friendlyName>
  <UDN>uuid:tv-no-volume</UDN>
  <serviceList>
   <service><serviceType>urn:schemas-upnp-org:service:ConnectionManager:1</serviceType><controlURL>/CM/control</controlURL></service>
   <service><serviceType>urn:schemas-upnp-org:service:AVTransport:1</serviceType><controlURL>AV/control</controlURL></service>
  </serviceList>
 </device>
</root>`

// The parse gate is what keeps an undis drivable device out of both lists: a description without
// volume control is not a speaker, and discovery never files it as a candidate either.
func TestParseDescriptionRefusesUndrivableDevice(t *testing.T) {
	if _, err := parseDescription([]byte(descriptionNoRC), "http://192.168.1.40:5000/desc.xml"); err == nil {
		t.Fatal("a device with no RenderingControl parsed as a renderer")
	}
}

func TestParseDescription(t *testing.T) {
	r, err := parseDescription([]byte(description), "http://192.168.1.40:5000/desc.xml")
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "Living Room Speaker" {
		t.Fatalf("name %q", r.Name)
	}
	if r.Address != "192.168.1.40" || r.BaseURL != "http://192.168.1.40:5000" {
		t.Fatalf("base %+v", r)
	}
	// A relative controlURL is resolved against the description's own path, so a device
	// that omits the leading slash still gets a URL that can be posted to.
	if r.AVTransportURL != "http://192.168.1.40:5000/AV/control" ||
		r.RenderingControlURL != "http://192.168.1.40:5000/RC/control" ||
		r.ConnectionManagerURL != "http://192.168.1.40:5000/CM/control" {
		t.Fatalf("urls %+v", r)
	}
	if !r.Caps.Gapless || !r.Playable() {
		t.Fatalf("caps %+v", r.Caps)
	}
	if r.NodeID() != parseNodeID(r.NodeID()) {
		t.Fatalf("node id %q is not stable-shaped", r.NodeID())
	}
	other := r
	other.UDN = "uuid:other"
	if other.NodeID() == r.NodeID() {
		t.Fatal("two renderers share a node id")
	}

	for _, bad := range []string{
		`<root><device><friendlyName>TV</friendlyName><UDN>uuid:tv</UDN></device></root>`,
		`<root><device><friendlyName>TV</friendlyName><serviceList><service>` +
			`<serviceType>` + ServiceAVTransport + `</serviceType><controlURL>/a</controlURL>` +
			`</service></serviceList></device></root>`,
	} {
		if _, err := parseDescription([]byte(bad), "http://192.168.1.9/d"); err == nil {
			t.Fatal("unplayable device accepted")
		}
	}
}

func parseNodeID(v string) string {
	if !strings.HasPrefix(v, "dlna-") || len(v) != len("dlna-")+16 {
		return ""
	}
	return v
}

func TestParseResponse(t *testing.T) {
	raw := "HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=1800\r\n" +
		"ST: urn:schemas-upnp-org:device:MediaRenderer:1\r\n" +
		"USN: uuid:x::urn:schemas-upnp-org:device:MediaRenderer:1\r\n" +
		"LOCATION: http://192.168.1.40:5000/desc.xml\r\n\r\n"
	ad, ok := parseResponse([]byte(raw))
	if !ok || ad.Location == "" || ad.USN == "" {
		t.Fatalf("reply rejected: %+v", ad)
	}
	// A device that answers with the root-device target is still a renderer candidate; the
	// description decides.
	stRoot := strings.Replace(raw, "MediaRenderer:1", "rootdevice", 2)
	if _, ok := parseResponse([]byte(stRoot)); !ok {
		t.Fatal("rootdevice reply dropped")
	}
	for _, bad := range []string{
		"NOTIFY * HTTP/1.1\r\nSERVER: upnp/1.0\r\n",
		"HTTP/1.1 500 Oh\r\nLOCATION: http://192.168.1.40/d\r\n\r\n",
		strings.Replace(raw, "MediaRenderer:1", "MediaServer:1", 2),
		"HTTP/1.1 200 OK\r\nST: ssdp:all\r\n\r\n",
	} {
		if _, ok := parseResponse([]byte(bad)); ok {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestParseSinks(t *testing.T) {
	caps := parseSinks("http-get:*:audio/mpeg:*,http-get:*:audio/flac:*,http-get:*:audio/l16;rate=192000;channels=2:*,x-radio:*:audio/mpeg:*")
	if caps.Formats == nil {
		t.Fatal("no formats")
	}
	want := map[string]bool{"mp3": true, "flac": true, "lpcm": true}
	for _, f := range caps.Formats {
		if !want[f] {
			t.Fatalf("unexpected format %q in %v", f, caps.Formats)
		}
		delete(want, f)
	}
	if len(want) != 0 {
		t.Fatalf("missing formats %v", caps.Formats)
	}
	if caps.MaxRate != 192000 {
		t.Fatalf("max rate %d", caps.MaxRate)
	}
	if !strings.Contains(caps.Raw, "audio/l16") {
		t.Fatal("raw sink string dropped")
	}
	// A device that advertised only things this server cannot produce still gets LPCM: the
	// fallback the MVP streams, and what every renderer must accept.
	only := parseSinks("http-get:*:audio/vnd.dlna.adts:*")
	if len(only.Formats) != 1 || only.Formats[0] != formatLPCM {
		t.Fatalf("unknown-only sink list %+v", only.Formats)
	}
	if empty := parseSinks(""); len(empty.Formats) != 1 || empty.Formats[0] != formatLPCM {
		t.Fatalf("silent sink list %+v", empty.Formats)
	}
	if !supportsFormat(nil, "flac") || !supportsFormat(only.Formats, "lpcm") || supportsFormat(only.Formats, "dsf") {
		t.Fatal("format gate")
	}
}

func TestSOAPCallReadsChildrenAndFaults(t *testing.T) {
	var gotBody, gotAction, gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		gotAction = r.Header.Get("SOAPAction")
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		gotBody = string(body)
		if strings.Contains(r.URL.Path, "fault") {
			w.Header().Set("Content-Type", "text/xml")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
				`<s:Fault><faultcode>s:Client</faultcode><faultstring>Invalid Argument</faultstring>` +
				`<detail><UPnPError><errorCode>402</errorCode></UPnPError></detail></s:Fault></s:Body></s:Envelope>`))
			return
		}
		_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
			`<GetPositionInfoResponse xmlns="urn:schemas-upnp-org:service:AVTransport:1">` +
			`<RelTime>0:01:02</RelTime><TrackDuration>0:03:04</TrackDuration>` +
			`<Nest><RelTime>ignored</RelTime></Nest></GetPositionInfoResponse></s:Body></s:Envelope>`))
	}))
	defer srv.Close()

	out, err := Call(context.Background(), srv.Client(), srv.URL, ServiceAVTransport, "GetPositionInfo",
		[]Arg{{"InstanceID", "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if out["RelTime"] != "0:01:02" || out["TrackDuration"] != "0:03:04" {
		t.Fatalf("outputs %+v", out)
	}
	if len(out) != 2 {
		t.Fatalf("nested elements leaked into outputs: %+v", out)
	}
	if gotAction != `"`+ServiceAVTransport+`#GetPositionInfo"` {
		t.Fatalf("SOAPAction %q", gotAction)
	}
	if !strings.Contains(gotBody, "InstanceID") || !strings.Contains(gotCT, "text/xml") {
		t.Fatalf("envelope %q / %q", gotBody, gotCT)
	}
	// The argument has to land inside the action element, and the service type must be the
	// namespace it is declared against — that is how a device knows which service to run.
	var sent struct {
		Body struct {
			Get struct {
				InstanceID string `xml:"InstanceID"`
			} `xml:"GetPositionInfo"`
		}
	}
	if err := xml.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("envelope does not parse: %v (%s)", err, gotBody)
	}
	if sent.Body.Get.InstanceID != "0" {
		t.Fatalf("argument not inside the action: %s", gotBody)
	}
	if !strings.Contains(gotBody, ServiceAVTransport) {
		t.Fatal("service namespace missing")
	}

	if _, err := Call(context.Background(), srv.Client(), srv.URL+"/fault", ServiceAVTransport, "Play", nil); err == nil {
		t.Fatal("fault accepted")
	} else if !strings.Contains(err.Error(), "402") {
		t.Fatalf("fault code lost: %v", err)
	}

	// An action name comes from a device description, so it has to be a name before it is
	// put into an XML element.
	if _, err := Call(context.Background(), srv.Client(), srv.URL, ServiceAVTransport, "Evil<", nil); err == nil {
		t.Fatal("action injection accepted")
	}
}

func TestGetProtocolInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("SOAPAction"), "GetProtocolInfo") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
			`<GetProtocolInfoResponse xmlns="urn:schemas-upnp-org:service:ConnectionManager:1">` +
			`<Sink>http-get:*:audio/flac:*,http-get:*:audio/wav:*</Sink><Source/></GetProtocolInfoResponse>` +
			`</s:Body></s:Envelope>`))
	}))
	defer srv.Close()
	r := Renderer{UDN: "uuid:x", ConnectionManagerURL: srv.URL}
	caps, err := r.GetProtocolInfo(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.Formats) != 2 || caps.Formats[0] != "flac" || caps.Formats[1] != "wav" {
		t.Fatalf("formats %v", caps.Formats)
	}
}

// fakeStore is the registry side of the database: which UDNs have rows, which addresses they
// answered from, and what a pass wrote into the capability columns.
type fakeStore struct {
	registered  map[string]bool
	registerErr error
	removed     []string
	remembered  []string
	seen        map[string]string
	caps        map[string]Capabilities
}

func (f *fakeStore) Registered(udn string) bool { return f.registered[udn] }

func (f *fakeStore) Register(r Renderer) error {
	if f.registerErr != nil {
		return f.registerErr
	}
	if f.registered == nil {
		f.registered = map[string]bool{}
	}
	f.registered[r.UDN] = true
	return nil
}

func (f *fakeStore) Remove(udn string) error {
	if f.registerErr != nil {
		return f.registerErr
	}
	f.removed = append(f.removed, udn)
	delete(f.registered, udn)
	return nil
}

func (f *fakeStore) Presence(udn, address string, caps Capabilities) {
	if f.seen == nil {
		f.seen = map[string]string{}
	}
	if f.caps == nil {
		f.caps = map[string]Capabilities{}
	}
	f.seen[udn] = address
	f.caps[udn] = caps
}

// Remembered keeps the test store's answer empty unless a test fills it: a pass must not open a
// multicast socket just because a device row exists.
func (f *fakeStore) Remembered() []string { return f.remembered }

func newTestService(t *testing.T, store Store, ads ...advertisement) *Service {
	t.Helper()
	s, err := New(time.Minute, filepath.Join(t.TempDir(), "dlna-ignored.json"), store)
	if err != nil {
		t.Fatal(err)
	}
	s.search = func(context.Context) ([]advertisement, error) { return ads, nil }
	s.searchHosts = func(context.Context, []string) ([]advertisement, error) { return nil, nil }
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { return now }
	return s
}

func rendererServer(t *testing.T, sink string) (*httptest.Server, *int32) {
	t.Helper()
	var probes int32
	mux := http.NewServeMux()
	mux.HandleFunc("/desc.xml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(description))
	})
	mux.HandleFunc("/CM/control", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probes, 1)
		_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
			`<GetProtocolInfoResponse xmlns="urn:schemas-upnp-org:service:ConnectionManager:1"><Sink>` +
			sink + `</Sink></GetProtocolInfoResponse></s:Body></s:Envelope>`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &probes
}

func TestPassListsCandidatesWithCapabilities(t *testing.T) {
	srv, probes := rendererServer(t, "http-get:*:audio/flac:*")
	s := newTestService(t, nil, advertisement{Location: srv.URL + "/desc.xml", From: "192.168.1.40"})
	// The strict client would refuse the loopback test server; a real deployment only ever
	// reaches a private address, which is the rule the production client enforces.
	s.client = srv.Client()
	s.pass(context.Background())
	list := s.List()
	if len(list) != 1 {
		t.Fatalf("candidates %d", len(list))
	}
	got := list[0]
	if got.UDN == "" || got.AVTransportURL == "" || got.ExpiresAt <= s.now().Unix() {
		t.Fatalf("candidate %+v", got)
	}
	if len(got.Caps.Formats) != 1 || got.Caps.Formats[0] != "flac" {
		t.Fatalf("capabilities %+v", got.Caps)
	}
	if !got.CapsFetched || atomic.LoadInt32(probes) != 1 {
		t.Fatalf("protocol info probed %d times", atomic.LoadInt32(probes))
	}
	s.pass(context.Background())
	if len(s.List()) != 1 || !s.List()[0].CapsFetched {
		t.Fatal("candidate lost across passes")
	}
	// Carrying the flag across is not enough: an advertisement says nothing about mime types,
	// so the answer from the earlier probe is the only reason the row still has formats.
	if got := s.List()[0].Caps.Formats; len(got) != 1 || got[0] != "flac" {
		t.Fatalf("capabilities dropped by the repeat advertisement: %+v", s.List()[0].Caps)
	}
	// The second pass must not turn discovery into a control request per device per minute.
	if n := atomic.LoadInt32(probes); n != 1 {
		t.Fatalf("protocol info re-probed on the next pass (%d)", n)
	}
	if _, ok := s.Resolve(got.UDN); !ok {
		t.Fatal("candidate not resolvable")
	}
}

func TestPassRecordsRegisteredPresence(t *testing.T) {
	srv, probes := rendererServer(t, "http-get:*:audio/mpeg:*")
	store := &fakeStore{registered: map[string]bool{"uuid:80:aa:eb:11:22:33:44:55-udav:1": true}}
	s := newTestService(t, store, advertisement{Location: srv.URL + "/desc.xml"})
	s.client = srv.Client()
	s.pass(context.Background())
	if len(s.List()) != 0 {
		t.Fatal("a registered renderer stayed on the candidate list")
	}
	if len(store.registered) != 1 {
		t.Fatalf("a pass registered the device again: %v", store.registered)
	}
	if len(store.seen) != 1 {
		t.Fatalf("presence not recorded: %v", store.seen)
	}
	// Presence carries what the device said it accepts. A renderer registered by an earlier run of
	// this server has no candidate row left, so the description alone would leave its capability
	// columns blank forever — one protocol-info call is what fills them in.
	udn := "uuid:80:aa:eb:11:22:33:44:55-udav:1"
	if got := store.caps[udn].Formats; len(got) != 1 || got[0] != "mp3" {
		t.Fatalf("registered device presence %+v", store.caps[udn])
	}
	s.pass(context.Background())
	if len(store.seen) != 1 {
		t.Fatalf("presence rows %d", len(store.seen))
	}
	// Asking once is the whole bargain: the second pass must not turn discovery into a control
	// request per device per minute.
	if n := atomic.LoadInt32(probes); n != 1 {
		t.Fatalf("registered device cost %d control requests", n)
	}
	if len(store.caps[udn].Formats) != 1 {
		t.Fatalf("second pass dropped the capabilities: %+v", store.caps[udn])
	}
}

func TestUnansweredProbeIsNotRepeated(t *testing.T) {
	// A renderer that will not say what it accepts still gets listed — the description proves it
	// is a device — but the refusal has to be remembered, or discovery asks a silent box for
	// protocol info once a minute forever.
	var probes int32
	mux := http.NewServeMux()
	mux.HandleFunc("/desc.xml", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(description))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&probes, 1)
		http.Error(w, "no", http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := newTestService(t, nil, advertisement{Location: srv.URL + "/desc.xml"})
	s.client = srv.Client()
	s.pass(context.Background())
	list := s.List()
	if len(list) != 1 {
		t.Fatalf("candidates %d", len(list))
	}
	if !list[0].CapsFetched {
		t.Fatal("a refused probe counted as never attempted")
	}
	if len(list[0].Caps.Formats) != 0 {
		t.Fatalf("capabilities invented for a silent device: %+v", list[0].Caps.Formats)
	}
	s.pass(context.Background())
	s.pass(context.Background())
	if n := atomic.LoadInt32(&probes); n != 1 {
		t.Fatalf("a device that never answered was asked %d times", n)
	}
}

// A renderer behind a segment that does not forward multicast answers nothing until it is asked
// directly, and the addresses to ask are the ones the registered rows were last seen at. One that
// just announced itself must not be probed a second time in the same pass.
func TestPassProbesRememberedAddressesThatStayedQuiet(t *testing.T) {
	srv, _ := rendererServer(t, "http-get:*:audio/flac:*")
	store := &fakeStore{remembered: []string{"192.168.1.40:49152", "192.0.2.10:49152", ""}}
	s := newTestService(t, store, advertisement{Location: srv.URL + "/desc.xml", From: "192.168.1.40"})
	s.client = srv.Client()
	var probed []string
	s.searchHosts = func(_ context.Context, hosts []string) ([]advertisement, error) {
		probed = append(probed, hosts...)
		if len(hosts) == 0 {
			return nil, nil
		}
		return []advertisement{{Location: srv.URL + "/desc.xml", From: hosts[0]}}, nil
	}
	s.pass(context.Background())
	if len(probed) != 1 || probed[0] != "192.0.2.10" {
		t.Fatalf("direct probe went to %v, want the one silent address without its port", probed)
	}
	if len(s.List()) != 0 {
		t.Fatalf("candidates %d, want the answered and the probed device filed as one registry row", len(s.List()))
	}
	if len(store.registered) != 1 {
		t.Fatalf("registered %v, want the two sightings of one UDN filed as one device", store.registered)
	}
}

// Discovery registers what it can drive, switched off. This is the whole reason the 播放设备管理
// switch is the only gate: a pass over the LAN must be able to run on its own without this
// server having decided that a neighbour's speaker is a playback target.
func TestPassRegistersPlayableRenderer(t *testing.T) {
	srv, probes := rendererServer(t, "http-get:*:audio/flac:*")
	store := &fakeStore{}
	s := newTestService(t, store, advertisement{Location: srv.URL + "/desc.xml", From: "192.168.1.40"})
	s.client = srv.Client()
	s.pass(context.Background())
	udn := "uuid:80:aa:eb:11:22:33:44:55-udav:1"
	if !store.registered[udn] {
		t.Fatalf("registry %v", store.registered)
	}
	if store.seen[udn] == "" {
		t.Fatalf("presence never recorded: %v", store.seen)
	}
	if got := store.caps[udn].Formats; len(got) != 1 || got[0] != "flac" {
		t.Fatalf("capabilities never reached the row: %+v", store.caps[udn])
	}
	if len(s.List()) != 0 {
		t.Fatal("a registered device stayed on the candidate list")
	}
	s.pass(context.Background())
	if n := atomic.LoadInt32(probes); n != 1 {
		t.Fatalf("registration turned discovery into %d control requests", n)
	}
}

// When the registry cannot take the row, the device still has to be listed: a pass that found a
// speaker and could not write it down would otherwise look like a pass that found nothing, and
// the operator would search again instead of reading the error.
func TestPassKeepsCandidateWhenRegistrationFails(t *testing.T) {
	srv, _ := rendererServer(t, "http-get:*:audio/flac:*")
	store := &fakeStore{registerErr: errors.New("disk full")}
	s := newTestService(t, store, advertisement{Location: srv.URL + "/desc.xml", From: "192.168.1.40"})
	s.client = srv.Client()
	s.pass(context.Background())
	if len(store.registered) != 0 {
		t.Fatalf("a failed registration was recorded: %v", store.registered)
	}
	if len(s.List()) != 1 {
		t.Fatalf("candidates %d, want the device left listed with an explanation", len(s.List()))
	}
}

// Dismissing a device that discovery had already registered has to delete the rows too, or the
// console keeps offering a speaker the operator just said they do not want.
func TestIgnoreRemovesRegisteredRows(t *testing.T) {
	srv, _ := rendererServer(t, "http-get:*:audio/mpeg:*")
	store := &fakeStore{}
	s := newTestService(t, store, advertisement{Location: srv.URL + "/desc.xml"})
	s.client = srv.Client()
	s.pass(context.Background())
	udn := "uuid:80:aa:eb:11:22:33:44:55-udav:1"
	if !store.registered[udn] {
		t.Fatal("device never registered")
	}
	if err := s.Ignore(udn); err != nil {
		t.Fatal(err)
	}
	if len(store.removed) != 1 || store.removed[0] != udn {
		t.Fatalf("dismissal did not reach the registry: %v", store.removed)
	}
	s.pass(context.Background())
	if store.registered[udn] {
		t.Fatal("a dismissed device was registered again on the same pass")
	}
}

func TestIgnoreSurvivesAndExpires(t *testing.T) {
	srv, _ := rendererServer(t, "http-get:*:audio/mpeg:*")
	ad := advertisement{Location: srv.URL + "/desc.xml"}
	s := newTestService(t, nil, ad)
	s.client = srv.Client()
	s.pass(context.Background())
	if len(s.List()) != 1 {
		t.Fatal("candidate missing before dismissal")
	}
	if err := s.Ignore(s.List()[0].UDN); err != nil {
		t.Fatal(err)
	}
	s.pass(context.Background())
	if len(s.List()) != 0 {
		t.Fatal("dismissed renderer returned on the next pass")
	}

	restarted, err := New(time.Minute, s.ignorePath, nil)
	if err != nil {
		t.Fatal(err)
	}
	restarted.search = s.search
	restarted.client = srv.Client()
	restarted.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	restarted.pass(context.Background())
	if len(restarted.List()) != 0 {
		t.Fatal("dismissal was not persisted")
	}

	// After a day the device is worth asking about again.
	restarted.now = func() time.Time { return time.Unix(1_700_000_000, 0).Add(25 * time.Hour) }
	restarted.pass(context.Background())
	if len(restarted.List()) != 1 {
		t.Fatal("ignore TTL never expires")
	}
}

func TestPendingExpiry(t *testing.T) {
	srv, _ := rendererServer(t, "")
	now := time.Unix(1_700_000_000, 0)
	s := newTestService(t, nil, advertisement{Location: srv.URL + "/desc.xml"})
	s.client = srv.Client()
	s.now = func() time.Time { return now }
	s.pass(context.Background())
	if len(s.List()) != 1 {
		t.Fatal("no candidate")
	}
	now = now.Add(PendingTTL + time.Second)
	if len(s.List()) != 0 {
		t.Fatal("candidate outlived its TTL")
	}
	if _, ok := s.Resolve("uuid:80:aa:eb:11:22:33:44:55-udav:1"); ok {
		t.Fatal("stale candidate resolvable")
	}
	// Rediscovery after expiry restarts the clock rather than keeping the old sighting.
	now = now.Add(-time.Minute)
	s.pass(context.Background())
	if got := s.List(); len(got) != 1 || got[0].DiscoveredAt != now.Unix() {
		t.Fatalf("rediscovery %+v", got)
	}
}

func TestSearchSocketsFallback(t *testing.T) {
	// A search must open at least one socket or it silently finds nothing, so the wildcard
	// fallback is the contract worth pinning.
	conns, err := searchSockets()
	if err != nil {
		t.Skipf("no usable socket on this host: %v", err)
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	if len(conns) == 0 {
		t.Fatal("no sockets")
	}
}

func TestCanonicalFormatAndNames(t *testing.T) {
	for mime, want := range map[string]string{
		"Audio/X-WAV":          "wav",
		"audio/l16;rate=96000": formatLPCM,
		"video/mp4":            "m4a",
		"application/ogg":      "ogg",
		"audio/unknown":        "",
	} {
		if got := canonicalFormat(mime); got != want {
			t.Fatalf("%s -> %q, want %q", mime, got, want)
		}
	}
	if cleanName("  a\x00b\tc\n d  ") != "ab c d" {
		t.Fatalf("name cleaning %q", cleanName("  a\x00b\tc\n d  "))
	}
	// A long non-ASCII name is cut on a rune boundary, never mid-character.
	long := strings.Repeat("音", 40)
	if got := cleanName(long); len(got)%3 != 0 || len(got) > 64 {
		t.Fatalf("truncation %d bytes", len(got))
	}
}

func expectRendererChanges(t *testing.T, s *Service, want int32, action func()) {
	t.Helper()
	var calls atomic.Int32
	s.SetOnChange(func() {
		s.List()
		calls.Add(1)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		action()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("candidate callback deadlocked")
	}
	if got := calls.Load(); got != want {
		t.Fatalf("notifications = %d, want %d", got, want)
	}
}

func TestRendererChangeNotifications(t *testing.T) {
	s := newTestService(t, nil)
	r := Renderer{UDN: "uuid:candidate", Name: "Speaker", Address: "192.168.1.40", BaseURL: "http://192.168.1.40"}
	// A cached refusal keeps observation local and leaves the supplied description caps intact.
	s.caps[r.UDN] = capsEntry{}
	expectRendererChanges(t, s, 1, func() { s.observe(context.Background(), r) })
	first := s.List()[0]
	now := s.now().Add(time.Minute)
	s.now = func() time.Time { return now }
	expectRendererChanges(t, s, 0, func() { s.observe(context.Background(), r) })
	got := s.List()[0]
	if got.ExpiresAt <= first.ExpiresAt || got.DiscoveredAt != first.DiscoveredAt {
		t.Fatal("renewal did not preserve discovery time and extend expiry")
	}
	for _, tc := range []struct {
		name   string
		change func(*Renderer)
	}{
		{"name", func(r *Renderer) { r.Name = "Bedroom" }},
		{"address", func(r *Renderer) { r.Address = "192.168.1.41" }},
		{"base URL", func(r *Renderer) { r.BaseURL = "http://192.168.1.41:5000" }},
		{"transport", func(r *Renderer) { r.AVTransportURL = r.BaseURL + "/av" }},
		{"control", func(r *Renderer) { r.RenderingControlURL = r.BaseURL + "/rc" }},
		{"connection manager", func(r *Renderer) { r.ConnectionManagerURL = r.BaseURL + "/cm" }},
		{"formats", func(r *Renderer) { r.Caps.Formats = []string{"flac"} }},
		{"max rate", func(r *Renderer) { r.Caps.MaxRate = 192000 }},
		{"gapless", func(r *Renderer) { r.Caps.Gapless = true }},
		{"raw capabilities", func(r *Renderer) { r.Caps.Raw = "http-get:*:audio/flac:*" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.change(&r)
			expectRendererChanges(t, s, 1, func() { s.observe(context.Background(), r) })
			expectRendererChanges(t, s, 0, func() { s.observe(context.Background(), r) })
		})
	}
	r.Caps.Formats = append([]string(nil), r.Caps.Formats...)
	expectRendererChanges(t, s, 0, func() { s.observe(context.Background(), r) })
	a := s.List()[0]
	b := a
	b.DiscoveredAt++
	b.ExpiresAt++
	b.CapsFetched = !b.CapsFetched
	if !sameCandidate(a, b) {
		t.Fatal("renewal or probe bookkeeping counts as an inventory change")
	}
	a.Caps.Formats, b.Caps.Formats = nil, []string{}
	if !sameCandidate(a, b) {
		t.Fatal("empty format slices count as an inventory change")
	}
}

func TestRendererCachedCapsPreserveGaplessChanges(t *testing.T) {
	s := newTestService(t, nil)
	r := Renderer{UDN: "uuid:candidate"}
	s.caps[r.UDN] = capsEntry{answered: true, caps: Capabilities{Formats: []string{"flac"}}}
	expectRendererChanges(t, s, 1, func() { s.observe(context.Background(), r) })
	r.Caps.Gapless = true
	expectRendererChanges(t, s, 1, func() { s.observe(context.Background(), r) })
	if got := s.List()[0].Caps; !got.Gapless || len(got.Formats) != 1 {
		t.Fatalf("description capabilities lost to cache: %+v", got)
	}
	expectRendererChanges(t, s, 0, func() { s.observe(context.Background(), r) })
	r.Caps.Gapless = false
	expectRendererChanges(t, s, 1, func() { s.observe(context.Background(), r) })
}

func TestRendererRemovalNotifications(t *testing.T) {
	for _, method := range []string{"forget", "ignore", "ignore write error", "registered"} {
		t.Run(method, func(t *testing.T) {
			store := &fakeStore{registered: map[string]bool{}}
			s := newTestService(t, store)
			r := Renderer{UDN: "uuid:candidate"}
			s.caps[r.UDN] = capsEntry{}
			s.observe(context.Background(), r)
			if method == "ignore write error" {
				s.ignorePath = filepath.Join(t.TempDir(), "missing", "ignored.json")
			}
			remove := func() {
				switch method {
				case "forget":
					s.Forget(r.UDN)
				case "ignore", "ignore write error":
					err := s.Ignore(r.UDN)
					if (err != nil) != (method == "ignore write error") {
						t.Errorf("ignore: %v", err)
					}
				case "registered":
					store.registered[r.UDN] = true
					s.observe(context.Background(), r)
				}
			}
			expectRendererChanges(t, s, 1, remove)
			if len(s.List()) != 0 {
				t.Fatal("candidate was not removed")
			}
			expectRendererChanges(t, s, 0, remove)
			if method != "forget" {
				expectRendererChanges(t, s, 0, func() { s.observe(context.Background(), r) })
			}
		})
	}
}

func TestRendererExpiryNotificationsCoalesce(t *testing.T) {
	for _, method := range []string{"list", "resolve expired", "resolve missing", "resolve live", "prune", "search empty", "search error", "run"} {
		t.Run(method, func(t *testing.T) {
			s := newTestService(t, nil)
			now := s.now()
			s.now = func() time.Time { return now }
			for _, udn := range []string{"uuid:expired-a", "uuid:expired-b", "uuid:live"} {
				s.caps[udn] = capsEntry{}
				s.observe(context.Background(), Renderer{UDN: udn})
			}
			now = now.Add(time.Minute)
			s.observe(context.Background(), Renderer{UDN: "uuid:live"})
			now = now.Add(PendingTTL - time.Minute)
			expectRendererChanges(t, s, 1, func() {
				switch method {
				case "list":
					s.List()
				case "resolve expired":
					if _, ok := s.Resolve("uuid:expired-a"); ok {
						t.Error("expired candidate resolved")
					}
				case "resolve missing":
					s.Resolve("missing")
				case "resolve live":
					if _, ok := s.Resolve("uuid:live"); !ok {
						t.Error("live candidate missing")
					}
				case "prune":
					s.prune()
				case "search empty":
					s.Search(context.Background())
				case "search error":
					s.search = func(context.Context) ([]advertisement, error) { return nil, errors.New("unavailable") }
					s.Search(context.Background())
				case "run":
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					s.Run(ctx)
				}
			})
			if got := s.List(); len(got) != 1 || got[0].UDN != "uuid:live" {
				t.Fatalf("remaining candidates: %+v", got)
			}
			expectRendererChanges(t, s, 0, func() {
				s.List()
				s.Resolve("missing")
				s.prune()
			})
		})
	}
}

func TestRendererSearchHeartbeatDoesNotNotify(t *testing.T) {
	srv, probes := rendererServer(t, "http-get:*:audio/flac:*")
	s := newTestService(t, nil, advertisement{Location: srv.URL + "/desc.xml"})
	s.client = srv.Client()
	expectRendererChanges(t, s, 1, func() { s.Search(context.Background()) })
	now := s.now().Add(time.Minute)
	s.now = func() time.Time { return now }
	expectRendererChanges(t, s, 0, func() { s.Search(context.Background()) })
	if atomic.LoadInt32(probes) != 1 {
		t.Fatal("search repeated capability probe")
	}
	s.search = func(context.Context) ([]advertisement, error) { return nil, errors.New("unavailable") }
	expectRendererChanges(t, s, 0, func() {
		s.Search(context.Background())
		s.Search(context.Background()) // warning bookkeeping is silent too
	})
	s.Forget(s.List()[0].UDN)
	s.ignored["uuid:ignored"] = now.Unix()
	expectRendererChanges(t, s, 0, func() { s.prune() })
}

func TestRendererOnChangeRegistration(t *testing.T) {
	s := newTestService(t, nil)
	r := Renderer{UDN: "uuid:candidate"}
	s.caps[r.UDN] = capsEntry{}
	var calls atomic.Int32
	fn := func() {
		s.List()
		s.SetOnChange(nil)
		calls.Add(1)
	}
	s.SetOnChange(fn)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.observe(context.Background(), r)
		s.Forget(r.UDN)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("callback cannot replace its registration")
	}
	if calls.Load() != 1 {
		t.Fatal("nil callback did not disable notifications")
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.SetOnChange(fn)
			s.SetOnChange(nil)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			s.observe(context.Background(), r)
			s.Forget(r.UDN)
		}
	}()
	wg.Wait()
}
