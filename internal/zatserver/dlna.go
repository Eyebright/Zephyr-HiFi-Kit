package zatserver

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/node"
	"hifihub/zat"
)

// ErrRendererNotPlayable says a renderer is registered and selectable but this build does not
// yet push audio to it. It is a real answer rather than a placeholder: the device list shows
// the output, choosing it is remembered, and playback refuses instead of pretending.
var ErrRendererNotPlayable = errors.New("DLNA 设备尚未支持推流播放，可选中但无法出声")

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

// SyncDLNAEndpoints registers an endpoint for every approved renderer. Called at startup and
// after an approval, because a renderer's node row outlives the process that discovered it.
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

// SyncDLNA makes one renderer selectable without disturbing what it is doing: a
// renderer that changed address while playing keeps its session and gets new control URLs.
func (s *Server) SyncDLNA(r node.DLNARenderer) {
	// Serialize discovery and approval without holding s.mu while taking e.mu.
	s.dlnaMu.Lock()
	changed := s.syncDLNA(r)
	s.dlnaMu.Unlock()
	if changed {
		s.nodes.NotifyChanges()
	}
}

func (s *Server) syncDLNA(r node.DLNARenderer) bool {
	e := s.endpoint(r.NodeID)
	if e != nil && e.dlna != nil {
		changed := e.dlna.updateRenderer(r)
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
		return changed
	}
	out := &dlnaOutput{nodeID: r.NodeID, udn: r.UDN, client: dlna.NewHTTPClient()}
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
	return true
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

func (o *dlnaOutput) targets() (avtURL, rcURL, cmURL string) {
	o.mu.Lock()
	avtURL, rcURL, cmURL = o.avtURL, o.rcURL, o.cmURL
	o.mu.Unlock()
	return
}

// writeFrame is the single place a ZAT frame would leave for this endpoint. Nothing goes:
// a renderer takes no PCM over a socket, and silently accepting a frame would let a play
// request report success while the device stayed quiet.
func (o *dlnaOutput) writeFrame(zat.Frame) error {
	return ErrRendererNotPlayable
}

// dlnaRegistry is the discovery loop's view of the device registry: approval is stored in the
// database, and "present" is a renderer that answered a search.
type dlnaRegistry struct {
	srv *Server
}

func (d dlnaRegistry) Approved(udn string) bool {
	_, ok := d.srv.nodes.FindDLNA(udn)
	return ok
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
