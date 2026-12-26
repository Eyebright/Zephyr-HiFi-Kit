package zatserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/dlna"
	"hifihub/server/internal/eversolo"
	"hifihub/server/internal/node"
	"hifihub/zat"
)

// ErrRendererNotPlayable says a renderer is registered and selectable but this process has no
// audio pull endpoint, so there is no URL it could be given. It is a real answer rather than a
// placeholder: the device list shows the output, choosing it is remembered, and playback refuses
// instead of pretending.
var ErrRendererNotPlayable = errors.New("DLNA 设备暂不可播放：服务端未开启音频拉流端口")

// ErrRendererPushUnsupported says the impossible thing: a renderer takes no PCM over a socket.
// Accepting a frame quietly is what would let a play report success from a silent speaker.
var ErrRendererPushUnsupported = errors.New("DLNA 设备不接受服务端推送的音频，播放由设备拉流")

// dlnaOutput is the in-process stand-in for one approved UPnP renderer. It exists so that a
// renderer is a device like any other: it has a node row, an output row, a device key the
// queue and DSP bind to, and an endpoint so the selection check finds it connected.
//
// It is deliberately not a localOutput. A renderer is not fed PCM — the device pulls the
// bytes itself from a URL it is given over SOAP, so the frame pipeline a DAC endpoint needs
// would be the wrong shape here.
type dlnaOutput struct {
	e      *endpoint
	nodeID string
	udn    string
	client *http.Client

	mu      sync.Mutex
	avtURL  string
	rcURL   string
	cmURL   string
	address string
	caps    node.DLNACaps
	// Eversolo overlay: when the renderer answers the local control API as a
	// DMP-* streamer, a play on this endpoint also reads the player's own
	// output stage, so the console can show what the DAC really receives.
	// Read-only by construction (eversolo.Client only calls the two endpoints
	// proven safe by the eversignal project).
	eos       *eversolo.Client
	eosModel  *eversolo.Model
	eosProbed bool
	// lastEnd is when this renderer's previous play session tore down. Its
	// demuxer keeps closing for a second or two after the transport reports
	// STOPPED, and a URI pushed inside that window gets probed and then
	// abandoned (measured on the DMP-A6), so the next play waits it out.
	lastEnd time.Time
	// armed is the preloaded next item (SetNextAVTransportURI): the stream is
	// minted and named to the device, and when the renderer crosses the track
	// boundary on its own the play path adopts this session instead of
	// interrupting the seamless transition with a fresh push.
	armed *armedNext
	// lastAdopt remembers the session adopted from a preload: the duplicate
	// play request that follows an adopt within milliseconds can arrive BEFORE
	// the adoption's install publishes e.play (install waits for the old
	// session's teardown), so the already-live check needs this second witness.
	lastAdoptID string
	lastAdoptAt time.Time
	lastAdoptSID string
}

// armedNext is one preloaded handoff under construction or already named.
type armedNext struct {
	trackID string
	ds      *dlnaSession
}

// EnableDLNA wires the SSDP discovery loop to this server's device registry and publishes the
// renderers the operator already approved, so they are selectable before the first search
// completes. The returned service is driven by its own Run.
func (s *Server) EnableDLNA(interval time.Duration, ignorePath string) (*dlna.Service, error) {
	svc, err := dlna.New(interval, ignorePath, dlnaRegistry{srv: s})
	if err != nil {
		return nil, err
	}
	svc.SetOnChange(s.nodes.NotifyChanges)
	s.dlnaMu.Lock()
	s.dlnaSvc = svc
	s.dlnaMu.Unlock()
	s.SyncDLNAEndpoints()
	return svc, nil
}

// DLNA returns the discovery service, or nil when DLNA support is switched off.
func (s *Server) DLNA() *dlna.Service {
	s.dlnaMu.Lock()
	defer s.dlnaMu.Unlock()
	return s.dlnaSvc
}

// EnableDLNAStream starts the HTTP listener renderers fetch audio from, and says which port the
// console's cover URLs live on.
//
// It is a separate call from EnableDLNA because it is the part that opens a port on the LAN: an
// operator who turned discovery on should not get an inbound audio listener they did not ask
// for, and one who bound a second address for their speakers should be able to name it. artPort
// is the management API's own port — the cover route is public because a terminal renders album
// art straight from the server, so a renderer can be pointed at the same URL a browser uses.
func (s *Server) EnableDLNAStream(addr, hostOverride string, artPort int) error {
	broker, err := dlna.NewPullBroker(addr)
	if err != nil {
		return err
	}
	s.dlnaMu.Lock()
	if s.dlnaPull != nil {
		// Startup order says this cannot happen, and a listener nobody can close is worse than
		// a dropped call, so the previous one is shut down rather than leaked.
		_ = s.dlnaPull.Close()
	}
	s.dlnaPull = broker
	s.dlnaStreamHost = hostOverride
	s.dlnaArtPort = artPort
	s.dlnaMu.Unlock()
	slog.Info("dlna audio pull endpoint", "addr", broker.Addr(), "art_port", artPort)
	return nil
}

// DLNAStreamAddr is the address the audio pull listener ended up on, empty when there is none.
// The console shows it because an operator opening a firewall needs the number, not a guess.
func (s *Server) DLNAStreamAddr() string {
	b := s.pullBroker()
	if b == nil {
		return ""
	}
	return b.Addr()
}

// pullBroker returns the audio listener. It is read under dlnaMu because EnableDLNAStream can
// run after the first play request has already been served by another goroutine.
func (s *Server) pullBroker() *dlna.Broker {
	b, _, _ := s.dlnaStreamSettings()
	return b
}

// dlnaStreamSettings reads the three things a play needs from the listener: the broker itself,
// an operator's override of the address a renderer dials, and the port the covers are served
// on. One acquisition for all three so a play cannot combine a new broker with an old override.
func (s *Server) dlnaStreamSettings() (pull *dlna.Broker, hostOverride string, artPort int) {
	s.dlnaMu.Lock()
	defer s.dlnaMu.Unlock()
	return s.dlnaPull, s.dlnaStreamHost, s.dlnaArtPort
}

// dlnaHTTPClient is the seam for the transport every renderer control call rides on. Production
// uses the client that dials private addresses only; a test with a fake device on loopback
// replaces it, because nothing in a unit test can advertise a LAN address.
var dlnaHTTPClient = dlna.NewHTTPClient

// SyncDLNAEndpoints registers an endpoint for every renderer the operator has switched on.
// Called at startup and after a discovery pass, because a renderer's node row outlives the
// process that discovered it.
func (s *Server) SyncDLNAEndpoints() {
	list, err := s.nodes.ListDLNA()
	if err != nil {
		slog.Warn("dlna load renderers", "err", err)
		return
	}
	for _, r := range list {
		s.SyncDLNA(r)
	}
}

// SyncDLNA makes one renderer selectable while it is switched on, without disturbing what it is
// doing: a renderer that changed address while playing keeps its session and gets new control
// URLs. A renderer the operator switched off loses its endpoint instead — see syncDLNA.
func (s *Server) SyncDLNA(r node.DLNARenderer) {
	// Serialize discovery and device changes without holding s.mu while taking e.mu.
	s.dlnaMu.Lock()
	changed := s.syncDLNA(r)
	s.dlnaMu.Unlock()
	if changed {
		s.nodes.NotifyChanges()
	}
}

func (s *Server) syncDLNA(r node.DLNARenderer) bool {
	if !r.Enabled {
		// The 播放设备管理 switch is the only thing that makes an output pushable, and an
		// endpoint is what makes a device selectable, polled, and repushed when its address
		// moves. Discovery registers renderers nobody has asked about, so an unswitched device
		// keeps its rows and gets no endpoint; a device switched off mid-play loses both, because
		// a speaker that keeps playing after its switch went down is the bug this whole gate
		// exists to prevent.
		e := s.endpoint(r.NodeID)
		if e == nil || e.dlna == nil {
			return false
		}
		s.unregister(e)
		return true
	}
	e := s.endpoint(r.NodeID)
	if e != nil && e.dlna != nil {
		// Where the device is controlled from is the one part of a sighting a live session has
		// to act on: a renderer that changed address mid-play is otherwise a speaker that went
		// quiet while the console still shows a track. A capability change is not — the play
		// already chose its format, and re-pushing on every discovery pass is what a poll looks
		// like from the device's side.
		moved := e.dlna.movedTo(r)
		changed := e.dlna.updateRenderer(r)
		if moved {
			// A moved device gets one fresh identity probe: it may have been
			// replaced by another model behind the same UDN.
			e.dlna.mu.Lock()
			e.dlna.eosProbed = false
			e.dlna.mu.Unlock()
		}
		e.mu.Lock()
		previous := e.caps
		// The rate ceiling is the one part of a sighting that can arrive after the endpoint:
		// protocol info is a separate round trip, so the first pass may have registered the
		// renderer before this server learned how fast it will go. Zero means it never said,
		// and the ordinary ladder stays.
		if r.Caps.MaxRate > 0 {
			e.caps.Rates = dlnaRates(r.Caps.MaxRate)
		}
		e.caps.ALSADeviceInfo = []zat.ALSADevice{{HW: node.DLNADeviceHW, Name: r.Name}}
		changed = !sameCaps(previous, e.caps) || changed
		e.mu.Unlock()
		if moved {
			go s.dlnaRepush(r.NodeID)
		}
		s.probeEversolo(e.dlna)
		return changed
	}
	out := &dlnaOutput{nodeID: r.NodeID, udn: r.UDN, client: dlnaHTTPClient()}
	out.updateRenderer(r)
	e = &endpoint{
		nodeID: r.NodeID,
		srv:    s,
		dlna:   out,
		state:  zat.StateIdle,
		volume: s.deviceVolume(r.NodeID, node.DLNADeviceHW),
		caps: zat.Caps{
			Codecs:      []string{"pcm_s16le"},
			Formats:     []zat.Format{zat.S16LE},
			Rates:       dlnaRates(r.Caps.MaxRate),
			MaxChannels: 2,
			// One output, named after the transport rather than the sound card the
			// renderer happens to contain. The device key has to survive a reboot.
			ALSADevices:    []string{node.DLNADeviceHW},
			ALSADeviceInfo: []zat.ALSADevice{{HW: node.DLNADeviceHW, Name: r.Name}},
		},
		alsaDevice: node.DLNADeviceHW,
		prefDevice: node.DLNADeviceHW,
	}
	out.e = e
	s.mu.Lock()
	s.conns[r.NodeID] = e
	s.mu.Unlock()
	s.probeEversolo(out)
	return true
}

// probeEversolo asks a renderer's LAN address once whether it is an Eversolo
// streamer. The probe is one GET with a short timeout, never retried while the
// endpoint lives (a device that answers later is picked up when its address
// moves); on success the endpoint's plays start reading the output stage.
func (s *Server) probeEversolo(o *dlnaOutput) {
	o.mu.Lock()
	if o.eosProbed || o.address == "" {
		o.mu.Unlock()
		return
	}
	o.eosProbed = true
	address := o.address
	o.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		client := eversolo.Dial(address)
		model, err := client.GetModel(ctx)
		if err != nil || !model.IsStreamer() {
			return // not an Eversolo, or offline: the plain renderer path stands
		}
		o.mu.Lock()
		o.eos, o.eosModel = client, model
		o.mu.Unlock()
		slog.Info("dlna renderer is an eversolo streamer", "node", o.nodeID,
			"model", model.Model, "firmware", model.Firmware)
		s.nodes.NotifyChanges()
	}()
}

// ForgetDLNA drops a renderer's endpoint, used when its approval is revoked. The node
// row is deleted by the caller; leaving the endpoint behind would keep the device selectable.
func (s *Server) ForgetDLNA(nodeID string) {
	s.dlnaMu.Lock()
	defer s.dlnaMu.Unlock()
	e := s.endpoint(nodeID)
	if e == nil || e.dlna == nil {
		return
	}
	s.unregister(e)
}

// dlnaRates bounds what the server will offer a renderer. A device that reported no rate
// ceiling still gets the ordinary PCM ladder; the ceiling only ever trims the top of it.
func dlnaRates(maxRate int) []int {
	if maxRate <= 0 {
		return serverPCMRates
	}
	out := []int{}
	for _, r := range serverPCMRates {
		if r <= maxRate {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return []int{44100, 48000}
	}
	return out
}

func (o *dlnaOutput) updateRenderer(r node.DLNARenderer) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	changed := o.avtURL != r.AVTURL || o.rcURL != r.RCURL || o.cmURL != r.CMURL || o.address != r.Address ||
		o.caps.MaxRate != r.Caps.MaxRate || o.caps.Gapless != r.Caps.Gapless || !slices.Equal(o.caps.Formats, r.Caps.Formats)
	o.avtURL, o.rcURL, o.cmURL, o.address = r.AVTURL, r.RCURL, r.CMURL, r.Address
	o.caps = r.Caps
	o.caps.Formats = slices.Clone(r.Caps.Formats)
	return changed
}

// movedTo reports whether a sighting came in from a different address than the one this output
// was controlled at before. Both ends have to be known: an empty address is a row that has not
// been refreshed rather than a device that roamed, and re-pushing on the first pass after a
// restart would interrupt a play that never moved.
func (o *dlnaOutput) movedTo(r node.DLNARenderer) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.address != "" && r.Address != "" && o.address != r.Address
}

func (o *dlnaOutput) targets() (avtURL, rcURL, cmURL string) {
	o.mu.Lock()
	avtURL, rcURL, cmURL = o.avtURL, o.rcURL, o.cmURL
	o.mu.Unlock()
	return
}

// hostAddress is the address the renderer was last seen at, which is what decides the local
// interface its pull URL has to name.
func (o *dlnaOutput) hostAddress() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.address
}

// capabilities reports the format tokens and the rate ceiling from the device's own
// GetProtocolInfo answer. An empty list means it never said, which the format choice reads as
// "unrestricted, fall back to PCM" rather than "refuses everything".
func (o *dlnaOutput) capabilities() (formats []string, maxRate int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.caps.Formats), o.caps.MaxRate
}

// renderer is the device this endpoint controls: the control URLs plus the HTTP client that
// every SOAP call rides on.
func (o *dlnaOutput) renderer() dlna.Renderer {
	o.mu.Lock()
	defer o.mu.Unlock()
	return dlna.Renderer{
		UDN: o.udn, Address: o.address,
		AVTransportURL: o.avtURL, RenderingControlURL: o.rcURL, ConnectionManagerURL: o.cmURL,
	}
}

// rendererAt is the SOAP target for one endpoint, or nil when it is not a renderer.
func (e *endpoint) dlnaRenderer() *dlnaOutput {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dlna
}

// writeFrame is the single place a ZAT frame would leave for this endpoint. Nothing goes:
// a renderer takes no PCM over a socket, and silently accepting a frame would let a play
// request report success while the device stayed quiet.
func (o *dlnaOutput) writeFrame(zat.Frame) error {
	return ErrRendererPushUnsupported
}

// dlnaRegistry is the discovery loop's view of the device registry: approval is stored in the
// database, and "present" is a renderer that answered a search.
type dlnaRegistry struct {
	srv *Server
}

func (d dlnaRegistry) Registered(udn string) bool {
	_, ok := d.srv.nodes.FindDLNA(udn)
	return ok
}

// Register puts one renderer the discovery loop just found into the registry as a switched-off
// output. It does not make the device playable: that is the operator's switch in 播放设备管理,
// and every push path checks it. Discovery may therefore run on its own without this server
// having decided anything about a neighbour's speaker.
func (d dlnaRegistry) Register(r dlna.Renderer) error {
	_, err := d.srv.nodes.RegisterDLNA(dlnaRendererRow(r))
	return err
}

// Remove deletes a dismissed renderer's rows and its endpoint. A UDN this server never
// registered is not an error: the console dismisses candidates from the discovery list too.
func (d dlnaRegistry) Remove(udn string) error {
	r, ok := d.srv.nodes.FindDLNA(udn)
	if !ok {
		return nil
	}
	err := d.srv.nodes.RemoveDLNA(r.NodeID)
	if err != nil && !errors.Is(err, catalog.ErrNotFound) {
		return err
	}
	d.srv.ForgetDLNA(r.NodeID)
	return nil
}

// dlnaRendererRow is the addressing a discovery sighting carries, in the shape the registry
// stores. Control URLs are kept out of the console's JSON because a renderer is driven by
// whatever URL it answered on, not by one an operator can type.
func dlnaRendererRow(rd dlna.Renderer) node.DLNARenderer {
	return node.DLNARenderer{
		NodeID:  rd.NodeID(),
		UDN:     rd.UDN,
		Name:    rd.Name,
		Address: rd.Address,
		AVTURL:  rd.AVTransportURL,
		RCURL:   rd.RenderingControlURL,
		CMURL:   rd.ConnectionManagerURL,
		Caps:    node.DLNACaps{Formats: rd.Caps.Formats, MaxRate: rd.Caps.MaxRate, Gapless: rd.Caps.Gapless},
	}
}

// Remembered lists where the approved renderers were last seen, which is what a pass sends its
// direct probe to. The address comes from the row rather than from memory because a restart
// should not make an approved speaker unfindable until the multicast round happens to work.
func (d dlnaRegistry) Remembered() []string {
	list, err := d.srv.nodes.ListDLNA()
	if err != nil {
		slog.Debug("dlna remembered addresses", "err", err)
		return nil
	}
	out := make([]string, 0, len(list))
	for _, r := range list {
		if r.Address != "" {
			out = append(out, r.Address)
		}
	}
	return out
}

// Presence records that an approved renderer answered. Presence is the only heartbeat these
// rows can have — nothing dials in from a renderer — so the ordinary stale-node sweep takes a
// device offline once the search loop stops seeing it.
func (d dlnaRegistry) Presence(udn, address string, caps dlna.Capabilities) {
	r, ok := d.srv.nodes.FindDLNA(udn)
	if !ok {
		return
	}
	online, err := d.srv.nodes.DLNAPresence(r.NodeID, address, node.DLNACaps{
		Formats: caps.Formats, MaxRate: caps.MaxRate, Gapless: caps.Gapless,
	})
	if err != nil {
		slog.Warn("dlna presence", "udn", udn, "err", err)
		return
	}
	if !online {
		slog.Info("dlna renderer back", "node", r.NodeID, "name", r.Name)
	}
	// The row is read back rather than reused: this call may have just filled in the capability
	// columns, and an endpoint built from the pre-update row would offer whatever the device was
	// thought to do before it answered.
	fresh, ok := d.srv.nodes.FindDLNA(udn)
	if !ok {
		return
	}
	d.srv.SyncDLNA(fresh)
}
