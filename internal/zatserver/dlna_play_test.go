package zatserver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/node"
	"hifihub/zat"
)

// A renderer is a device, so the playback path is only proven against one. These tests run a
// live SOAP endpoint in the process: the play has to hand it a URL that really serves the
// track's bytes, the control frames have to arrive as the actions they name, and the session has
// to end when the device says it reached the end. Nothing here asserts on internals alone,
// because an internals-only test would pass with a speaker that never made a sound.

// fakeRenderer is one UPnP MediaRenderer: AVTransport and RenderingControl answers in the shapes
// the protocol layer parses, plus a clock that advances only while it claims to be playing.
type fakeRenderer struct {
	mu sync.Mutex
	// state is what GetTransportInfo answers, verbatim.
	state string
	// uri and metadata are what the device was last told to play.
	uri      string
	metadata string
	// base is the wall time pos was measured at; while PLAYING the clock runs from it.
	base time.Time
	pos  time.Duration
	// seekTarget is the ABS_TIME the last Seek named, kept as the device saw it, and duration
	// is the track length the device claims to know.
	seekTarget string
	duration   time.Duration
	volume     int
	calls      map[string]int
	// failOn makes one action answer a UPnP fault, for the refusal paths.
	failOn string
	// delayOn makes one action hang for delay before answering, standing in for a
	// renderer that went slow or deaf after playback started.
	delayOn string
	delay   time.Duration
}

func newFakeRenderer(t *testing.T) (*fakeRenderer, *httptest.Server) {
	t.Helper()
	d := &fakeRenderer{state: "STOPPED", calls: map[string]int{}, base: time.Now()}
	mux := http.NewServeMux()
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := ""
		if _, action = splitSOAPAction(r.Header.Get("SOAPAction")); action == "" {
			action = bodyAction(body)
		}
		d.call(action)
		d.mu.Lock()
		hang := time.Duration(0)
		if d.delayOn == action {
			hang = d.delay
		}
		if d.failOn == action {
			d.mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, faultEnvelope(action, "701", "Action Failed"))
			return
		}
		d.mu.Unlock()
		if hang > 0 {
			select {
			case <-time.After(hang):
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
		out := d.apply(action, bodyArguments(body))
		_, _ = io.WriteString(w, soapReply(action, serviceOf(r.URL.Path), out))
	}
	mux.HandleFunc("/AVT", handler)
	mux.HandleFunc("/RC", handler)
	mux.HandleFunc("/CM", handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return d, srv
}

func (d *fakeRenderer) call(action string) {
	d.mu.Lock()
	d.calls[action]++
	d.mu.Unlock()
}

func (d *fakeRenderer) count(action string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[action]
}

// advance moves the device clock on, the way a speaker does while it plays, and returns where it
// has got to. Only PLAYING runs the clock: a paused or stopped device answers the same position
// twice, which is what the console's freeze depends on.
func (d *fakeRenderer) advance() time.Duration {
	if d.state == "PLAYING" {
		d.pos += time.Since(d.base)
		d.base = time.Now()
	}
	return d.pos
}

// apply is the device's side of one action: it changes what the renderer believes and returns the
// output arguments the reply carries.
func (d *fakeRenderer) apply(action string, in map[string]string) []arg {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch action {
	case "SetAVTransportURI":
		d.uri, d.metadata = in["CurrentURI"], in["CurrentURIMetaData"]
		d.advance()
		d.state = "STOPPED"
		return nil
	case "Play":
		d.advance()
		d.state, d.base = "PLAYING", time.Now()
		return nil
	case "Pause":
		d.advance()
		d.state = "PAUSED_PLAYING"
		return nil
	case "Stop":
		d.advance()
		d.state = "STOPPED"
		return nil
	case "Seek":
		d.seekTarget = in["Target"]
		if in["Unit"] == "ABS_TIME" {
			d.pos = readClock(in["Target"])
			d.base = time.Now()
		}
		return nil
	case "GetPositionInfo":
		pos := d.advance()
		return []arg{
			{"InstanceID", "0"},
			{"RelTime", upnpClock(pos)},
			{"TrackDuration", upnpClock(d.duration)},
			{"TrackURI", d.uri},
		}
	case "GetTransportInfo":
		return []arg{{"InstanceID", "0"}, {"CurrentTransportState", d.state}, {"CurrentTransportStatus", "OK"}}
	case "GetVolume":
		return []arg{{"InstanceID", "0"}, {"Channel", "Master"}, {"CurrentVolume", strconv.Itoa(d.volume)}}
	case "SetVolume":
		v, _ := strconv.Atoi(in["DesiredVolume"])
		d.volume = v
		return nil
	case "GetProtocolInfo":
		return []arg{
			{"Source", ""},
			{"Sink", "http-get:*:audio/L16;rate=44100;channels=2:DLNA.ORG_PN=LPCM,http-get:*:audio/flac:*"},
		}
	}
	return nil
}

// bodyArguments reads the argument elements of one SOAP request body. The names are the only
// thing a fake device needs; the envelope's namespaces are ignored on purpose.
func bodyArguments(raw []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var name string
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch v := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 4 {
				name = v.Name.Local
			}
		case xml.EndElement:
			if depth == 4 {
				name = ""
			}
			depth--
		case xml.CharData:
			if name != "" {
				if t := strings.TrimSpace(string(v)); t != "" {
					out[name] += t
				}
			}
		}
	}
}

// readClock parses the UPnP clock string a seek target arrives in.
func readClock(v string) time.Duration {
	parts := strings.Split(v, ":")
	if len(parts) != 3 {
		return 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	s, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s*float64(time.Second))
}

type arg struct{ name, value string }

// soapReply builds one output envelope. The parser in internal/dlna reads the direct children
// of <ActionResponse>, so the shape has to be exactly that depth.
func soapReply(action, service string, args []arg) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>`)
	b.WriteString(`<u:` + action + `Response xmlns:u="` + service + `">`)
	for _, a := range args {
		b.WriteString(`<` + a.name + `>` + xmlEscape(a.value) + `</` + a.name + `>`)
	}
	b.WriteString(`</u:` + action + `Response></s:Body></s:Envelope>`)
	return b.String()
}

func faultEnvelope(action, code, reason string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>` +
		`<s:Fault><faultcode>s:Client</faultcode><faultstring>` + reason + `</faultstring>` +
		`<detail><UPnPError><errorCode>` + code + `</errorCode><errorDescription>` + reason +
		`</errorDescription></UPnPError></detail></s:Fault></s:Body></s:Envelope>`
}

func xmlEscape(v string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(v))
	return b.String()
}

func serviceOf(path string) string {
	switch path {
	case "/RC":
		return "urn:schemas-upnp-org:service:RenderingControl:1"
	case "/CM":
		return "urn:schemas-upnp-org:service:ConnectionManager:1"
	default:
		return "urn:schemas-upnp-org:service:AVTransport:1"
	}
}

func splitSOAPAction(v string) (service, action string) {
	v = strings.Trim(strings.TrimSpace(v), `"`)
	i := strings.LastIndex(v, "#")
	if i < 0 {
		return "", ""
	}
	return v[:i], v[i+1:]
}

// bodyAction is the fallback for a request that named no SOAPAction header.
func bodyAction(raw []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			depth++
			if depth == 3 {
				return se.Name.Local
			}
		}
	}
}

// upnpClock formats a duration the way a device reports one.
func upnpClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	h := int64(d) / int64(time.Hour)
	m := (int64(d) / int64(time.Minute)) % 60
	s := (int64(d) / int64(time.Second)) % 60
	return fmt.Sprintf("%d:%02d:%02d", h, m, s)
}

// rendererHarness wires a live fake device into a server: a pull listener on loopback, the
// test's own HTTP client in place of the private-address dialer, and one approved renderer whose
// control URLs point at the fake.
func rendererHarness(t *testing.T, frames int) (*harness, *fakeRenderer, node.DLNARenderer, string, []byte) {
	t.Helper()
	h := setup(t)
	dev, srv := newFakeRenderer(t)
	dev.duration = time.Duration(frames) * time.Second / 44100
	original := dlnaHTTPClient
	dlnaHTTPClient = func() *http.Client { return srv.Client() }
	t.Cleanup(func() { dlnaHTTPClient = original })
	trackID, pcm := h.addWAVTrack(t, frames)
	reg, err := h.nodes.RegisterDLNA(node.DLNARenderer{
		NodeID:  "dlna-play-1",
		UDN:     "uuid:play-1",
		Name:    "书房音箱",
		Address: strings.TrimPrefix(srv.URL, "http://"),
		AVTURL:  srv.URL + "/AVT",
		RCURL:   srv.URL + "/RC",
		CMURL:   srv.URL + "/CM",
		Caps:    node.DLNACaps{Formats: []string{"lpcm", "flac"}, MaxRate: 96000},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Registered by discovery, then switched on: a renderer nobody enabled has no endpoint, and
	// this helper exists to test what happens once one is playing.
	reg = enableRenderer(t, h, reg)
	h.srv.SyncDLNA(reg)
	// The override is what makes a loopback device reachable from a test: the production answer
	// is a route lookup, and a test's "renderer" is a goroutine in this process.
	if err := h.srv.EnableDLNAStream("127.0.0.1:0", "127.0.0.1", 8080); err != nil {
		t.Fatal(err)
	}
	return h, dev, reg, trackID, pcm
}

func playRenderer(t *testing.T, h *harness, reg node.DLNARenderer, trackID string) string {
	t.Helper()
	sessionID, err := h.srv.StartPlayDevice(context.Background(), reg.NodeID, trackID, reg.DeviceKey)
	if err != nil {
		t.Fatalf("play: %v", err)
	}
	return sessionID
}

// The whole point of the pull design: the device is handed an address, and what it fetches from
// it is the track. If this URL is wrong in any way — container, byte order, length, range
// handling — the play still "succeeds" while the speaker makes noise or nothing.
func TestDLNAPlayHandsTheRendererAPullableURL(t *testing.T) {
	const frames = 44100 * 3
	h, dev, reg, trackID, pcm := rendererHarness(t, frames)
	sessionID := playRenderer(t, h, reg, trackID)
	defer func() { _ = h.srv.StopDevice(reg.NodeID, reg.DeviceKey) }()

	if !strings.HasPrefix(sessionID, "dlna-") {
		t.Fatalf("session %q", sessionID)
	}
	if dev.count("SetAVTransportURI") != 1 || dev.count("Play") != 1 {
		t.Fatalf("device saw %v", dev.calls)
	}
	dev.mu.Lock()
	uri, metadata := dev.uri, dev.metadata
	dev.mu.Unlock()
	if uri == "" || !strings.HasPrefix(uri, "http://127.0.0.1:") {
		t.Fatalf("uri %q", uri)
	}
	if !strings.Contains(metadata, "<dc:title>") || !strings.Contains(metadata, uri) {
		t.Fatalf("didl %q", metadata)
	}

	resp, err := http.Get(uri)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pull status %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("accept-ranges %q", got)
	}
	want := bigEndian(pcm)
	if got := resp.ContentLength; got != int64(len(want)) {
		t.Fatalf("content-length %d want %d", got, len(want))
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, want) {
		t.Fatalf("served %d bytes that are not the track (%d wanted)", len(body), len(want))
	}

	// A seek is a new range request, so the middle of the track has to line up with the same
	// sample the file holds: an offset error here is heard as a permanent phase shift.
	ranged, err := http.NewRequest(http.MethodGet, uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	ranged.Header.Set("Range", "bytes=1000-1063")
	rresp, err := http.DefaultClient.Do(ranged)
	if err != nil {
		t.Fatal(err)
	}
	defer rresp.Body.Close()
	if rresp.StatusCode != http.StatusPartialContent {
		t.Fatalf("range status %d", rresp.StatusCode)
	}
	if cr := rresp.Header.Get("Content-Range"); cr != fmt.Sprintf("bytes 1000-1063/%d", len(want)) {
		t.Fatalf("content-range %q", cr)
	}
	part, _ := io.ReadAll(rresp.Body)
	if !bytes.Equal(part, want[1000:1064]) {
		t.Fatal("ranged bytes are not the same track")
	}

	n, err := h.nodes.Get(reg.NodeID)
	if err != nil || !n.Playing || n.ActiveProto != "upnp" {
		t.Fatalf("node row = %+v %v", n, err)
	}
}

// The shared pause, resume, seek and volume paths drive a renderer through the same funnel a
// terminal goes through, so the frames have to arrive as the actions they name.
func TestDLNAControlFramesBecomeSOAPActions(t *testing.T) {
	h, dev, reg, trackID, _ := rendererHarness(t, 44100*30)
	playRenderer(t, h, reg, trackID)
	defer func() { _ = h.srv.StopDevice(reg.NodeID, reg.DeviceKey) }()

	if err := h.srv.PauseDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if dev.count("Pause") != 1 {
		t.Fatalf("device saw %v", dev.calls)
	}
	st, err := h.srv.StatusDevice(reg.NodeID, reg.DeviceKey)
	if err != nil || zat.State(st.State) != zat.StatePaused {
		t.Fatalf("paused status = %+v %v", st, err)
	}
	if err := h.srv.ResumeDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if dev.count("Play") < 2 {
		t.Fatalf("resume did not reach the device: %v", dev.calls)
	}

	// Ten seconds into a half-minute track: a target past the end would be clamped, and the
	// point here is the seek itself, not the end-of-track handling.
	const target = 44100 * 10
	if err := h.srv.SeekDevice(reg.NodeID, reg.DeviceKey, target); err != nil {
		t.Fatalf("seek: %v", err)
	}
	dev.mu.Lock()
	asked := readClock(dev.seekTarget)
	dev.mu.Unlock()
	if asked != time.Duration(target)*time.Second/44100 {
		t.Fatalf("device was seeked to %v, want %v", asked, time.Duration(target)*time.Second/44100)
	}
	e := h.srv.endpoint(reg.NodeID)
	// The console clock follows the seek immediately; a poll that lands in between only ever
	// moves it forward from there, because the device answers from the position it was seeked to.
	waitFor(t, 6*time.Second, func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.pts >= target && e.pts < target+44100
	})

	if err := h.srv.SetVolumeDevice(reg.NodeID, reg.DeviceKey, 60); err != nil {
		t.Fatalf("volume: %v", err)
	}
	if dev.count("SetVolume") == 0 {
		t.Fatalf("volume never reached the device: %v", dev.calls)
	}

	if err := h.srv.StopDevice(reg.NodeID, reg.DeviceKey); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if dev.count("Stop") == 0 {
		t.Fatal("stop never reached the device")
	}
	waitFor(t, 5*time.Second, func() bool {
		e := h.srv.endpoint(reg.NodeID)
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.play == nil
	})
}

// A track that ends has to end the session, or the queue never moves: this is the difference
// between a renderer that plays one song and one that plays an album.
func TestDLNASessionEndsAtTheEndOfTheTrack(t *testing.T) {
	h, dev, reg, trackID, _ := rendererHarness(t, 4410) // 0.1s of audio
	playRenderer(t, h, reg, trackID)
	e := h.srv.endpoint(reg.NodeID)
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil {
		t.Fatal("no session after play")
	}
	select {
	case <-ps.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the session outlived its own audio")
	}
	if dev.count("GetPositionInfo") == 0 {
		t.Fatal("the renderer was never polled")
	}
	waitFor(t, 5*time.Second, func() bool {
		n, err := h.nodes.Get(reg.NodeID)
		return err == nil && !n.Playing
	})
}

// An address change mid-play is a DHCP renewal, not a stopped track: the same stream has to go
// back to the device at the position it had reached, or the console shows a song that quit.
func TestDLNARepushesAfterTheRendererMoves(t *testing.T) {
	h, dev, reg, trackID, _ := rendererHarness(t, 44100*30)
	playRenderer(t, h, reg, trackID)
	defer func() { _ = h.srv.StopDevice(reg.NodeID, reg.DeviceKey) }()

	dev.mu.Lock()
	firstURI := dev.uri
	dev.mu.Unlock()

	moved := reg
	moved.Address = "192.0.2.77"
	if _, err := h.nodes.RegisterDLNA(moved); err != nil {
		t.Fatal(err)
	}
	// Identity is the UDN, so the move lands on the same node and keeps the switch the operator
	// had already thrown — otherwise a DHCP renewal would read as a new speaker.
	fresh, ok := h.nodes.FindDLNA(moved.UDN)
	if !ok || fresh.NodeID != reg.NodeID || fresh.DeviceKey != reg.DeviceKey || !fresh.Enabled {
		t.Fatalf("the address move lost the device: %+v %v", fresh, ok)
	}
	moved = fresh
	h.srv.SyncDLNA(moved)
	waitFor(t, 8*time.Second, func() bool { return dev.count("SetAVTransportURI") >= 2 })
	if dev.count("Play") < 2 {
		t.Fatalf("re-push never resumed the device: %v", dev.calls)
	}
	dev.mu.Lock()
	secondURI := dev.uri
	dev.mu.Unlock()
	if secondURI == "" {
		t.Fatal("the re-push named no uri")
	}
	// The token is what authorises the stream: a re-push that minted a second one would leave
	// the first fetchable after the session no longer owns it.
	first := firstURI[strings.LastIndex(firstURI, "/")+1:]
	second := secondURI[strings.LastIndex(secondURI, "/")+1:]
	if first != second {
		t.Fatalf("re-push minted a new token: %q -> %q", first, second)
	}
	// The address the device is now controlled at is the one that was just seen, not the one
	// the play started from.
	list, err := h.nodes.ListDLNA()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range list {
		if r.NodeID == reg.NodeID {
			found = true
			if r.Address != "192.0.2.77" {
				t.Fatalf("renderer row address = %q", r.Address)
			}
		}
	}
	if !found {
		t.Fatal("renderer row absent")
	}
	// The moved device is told to keep playing the same stream, so that stream still answers.
	resp, err := http.Get(secondURI)
	if err != nil {
		t.Fatalf("re-pushed uri not fetchable: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-pushed uri status %d", resp.StatusCode)
	}
}

// A WebDAV track has no file for the device to be given: the loopback URL that stands in for it
// is reachable only from this machine, so the honest answer is a refusal that says why.
func TestDLNARefusesARemoteTrack(t *testing.T) {
	h, _, reg, trackID, _ := rendererHarness(t, 4410)
	track, err := h.lib.GetTrack(trackID)
	if err != nil {
		t.Fatal(err)
	}
	e := h.srv.endpoint(reg.NodeID)
	if e == nil || e.dlna == nil {
		t.Fatal("renderer endpoint missing")
	}
	if _, _, err := h.srv.dlnaStreamFor(e.dlna, track, "http://127.0.0.1:1/stream", true); !errors.Is(err, ErrRendererRemoteSource) {
		t.Fatalf("remote source = %v", err)
	}
}

// The clock between two polls is this side's, not the device's: an answer that disagrees by
// more than the rounding window wins outright, and one inside it is blended so a device that
// reports whole seconds does not step the progress bar backwards.
func TestDLNAClockBlendsSmallDisagreements(t *testing.T) {
	const rate = 44100
	ds := &dlnaSession{rate: rate, total: rate * 300, playing: true, baseAt: time.Now(), baseSample: rate * 100}
	now := ds.baseAt.Add(2 * time.Second)

	// The device rounds down to the whole second it is in: 101.0s against a 102s estimate is
	// smoothing territory, and the published position must stay where the clock says.
	got := ds.report(rate*101, true, now, 20*time.Millisecond)
	if diff := int64(got) - int64(rate*102); diff > rate/2 || diff < -rate/2 {
		t.Fatalf("blended position %d, estimate was %d", got, rate*102)
	}
	// A two-second disagreement is a seek, not jitter.
	got = ds.report(rate*200, true, now.Add(2*time.Second), 20*time.Millisecond)
	if got < rate*199 || got > rate*201 {
		t.Fatalf("large disagreement was smoothed: %d", got)
	}
	// The round trip shifts the base back, so a slow answer is not read as a lagging speaker.
	slow := &dlnaSession{rate: rate, total: rate * 300, playing: true, baseAt: now, baseSample: rate * 50}
	slow.report(rate*50, true, now, 2*time.Second)
	if slow.baseAt.After(now) {
		t.Fatal("a slow reply based the clock in the future")
	}
}

func bigEndian(pcm []byte) []byte {
	out := make([]byte, len(pcm))
	for i := 0; i+1 < len(pcm); i += 2 {
		binary.BigEndian.PutUint16(out[i:], binary.LittleEndian.Uint16(pcm[i:]))
	}
	return out
}

func waitFor(t *testing.T, limit time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

// A renderer that goes deaf after playback started must not park the transport POST on the
// client's full 5s ceiling: dlnaControl wraps the whole turn in its budget, and the budget is
// what the POST answers on.
func TestDLNAControlBudgetCapsSlowRenderer(t *testing.T) {
	h, dev, reg, trackID, _ := rendererHarness(t, 44100*30)
	playRenderer(t, h, reg, trackID)
	defer func() { _ = h.srv.StopDevice(reg.NodeID, reg.DeviceKey) }()
	original := dlnaControlBudget
	dlnaControlBudget = 150 * time.Millisecond
	t.Cleanup(func() { dlnaControlBudget = original })
	dev.mu.Lock()
	dev.delayOn, dev.delay = "Pause", 10*time.Second
	dev.mu.Unlock()
	start := time.Now()
	if err := h.srv.PauseDevice(reg.NodeID, reg.DeviceKey); err == nil {
		t.Fatal("slow renderer answered without error")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("pause waited %v; the budget did not cap the dead renderer", d)
	}
}
