package zatserver

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/eversolo"
	"hifihub/server/internal/node"
)

var ErrInvalidDeviceKey = errors.New("播放设备标识无效")

type playbackTarget struct {
	NodeID    string
	DeviceKey string
	HW        string
}

func makeDeviceKey(nodeID, hw string) string { return nodeID + "::" + hw }

func parseDeviceKey(nodeID, key string) (playbackTarget, error) {
	id, hw, ok := strings.Cut(key, "::")
	if !ok || id != nodeID || hw == "" || strings.ContainsAny(hw, "\x00\r\n") {
		return playbackTarget{}, ErrInvalidDeviceKey
	}
	return playbackTarget{NodeID: id, DeviceKey: key, HW: hw}, nil
}

func (s *Server) activeTarget(nodeID string) playbackTarget {
	n, err := s.nodes.Get(nodeID)
	if err != nil {
		return playbackTarget{NodeID: nodeID, DeviceKey: makeDeviceKey(nodeID, "default"), HW: "default"}
	}
	hw := n.DacDevice
	if hw == "" {
		hw = "default"
	}
	return playbackTarget{NodeID: nodeID, DeviceKey: makeDeviceKey(nodeID, hw), HW: hw}
}

func (s *Server) resolveTarget(nodeID, deviceKey string) (playbackTarget, error) {
	return s.resolveTargetEndpoint(nodeID, deviceKey, s.endpoint(nodeID))
}

func (s *Server) resolveConnectedTarget(nodeID, deviceKey string) (*endpoint, playbackTarget, error) {
	if deviceKey != "" {
		if _, err := parseDeviceKey(nodeID, deviceKey); err != nil {
			return nil, playbackTarget{}, err
		}
	}
	e := s.endpoint(nodeID)
	if e == nil {
		// An output the operator switched off has no endpoint on purpose, so "not connected"
		// would be a lie that sends them looking for a cable. Ask the registry which of the two
		// it is before answering.
		if err := s.notConnectedReason(nodeID, deviceKey); err != nil {
			return nil, playbackTarget{}, err
		}
		return nil, playbackTarget{}, ErrNotConnected
	}
	target, err := s.resolveTargetEndpoint(nodeID, deviceKey, e)
	if err != nil {
		return nil, playbackTarget{}, err
	}
	return e, target, nil
}

// notConnectedReason turns "this node has no endpoint" into the message that fits the reason.
func (s *Server) notConnectedReason(nodeID, deviceKey string) error {
	if deviceKey != "" {
		t, err := parseDeviceKey(nodeID, deviceKey)
		if err != nil {
			return nil
		}
		return s.disabledDeviceReason(nodeID, t.HW)
	}
	return s.disabledDeviceReason(nodeID, s.activeTarget(nodeID).HW)
}

// disabledDeviceReason answers for one output the caller named: an existing row the operator left
// switched off is the device-gate error, because the only thing between them and sound is the
// switch in 播放设备管理. Anything else — no such row, a registry read that failed, an enabled
// output with no connection — returns nil and the caller keeps the ordinary not-connected answer,
// which is the truthful one there.
func (s *Server) disabledDeviceReason(nodeID, hw string) error {
	if hw == "" {
		return nil
	}
	// The distinction is by what an endpoint means for this node. On a terminal it is a live
	// socket: when it is gone the machine is offline, and "switch it on" would be an answer to a
	// question nobody asked until it dials back in. A network output has no socket to lose — a
	// renderer's endpoint and an AirPlay speaker's registered output are both taken away by the
	// operator's switch and by nothing else, so the gate is the honest answer.
	if n, err := s.nodes.Get(nodeID); err != nil || (n.Kind != domain.NodeKindDLNA && n.Kind != domain.NodeKindLocal) {
		return nil
	}
	rows, err := s.nodes.Devices(nodeID)
	if err != nil {
		return nil
	}
	for _, d := range rows {
		if d.HW == hw && !d.Enabled {
			return fmt.Errorf("%w：%s", ErrDeviceNotActivated, hw)
		}
	}
	return nil
}

func (s *Server) resolveTargetEndpoint(nodeID, deviceKey string, e *endpoint) (playbackTarget, error) {
	n, err := s.nodes.Get(nodeID)
	if err != nil {
		return playbackTarget{}, err
	}
	if n.BuildFlavor == "management" {
		return playbackTarget{}, ErrAudioBackendUnavailable
	}
	explicit := deviceKey != ""
	if deviceKey == "" {
		if e != nil {
			e.mu.Lock()
			if e.play != nil {
				deviceKey = e.play.deviceKey
			}
			e.mu.Unlock()
		}
		if deviceKey == "" {
			deviceKey = s.activeTarget(nodeID).DeviceKey
		}
	}
	t, err := parseDeviceKey(nodeID, deviceKey)
	if err != nil {
		return playbackTarget{}, err
	}
	rows, err := s.nodes.Devices(nodeID)
	if err != nil {
		return playbackTarget{}, err
	}
	activated := false
	for _, d := range rows {
		if d.HW == t.HW && d.Enabled {
			activated = true
			break
		}
	}
	// The server's own machine needs no registry row for an unset choice: with
	// nobody having picked an output, playback uses whatever the OS routes to.
	// An explicit default on that row is still a stale preference and stays
	// subject to the activation check, so it reads as "choose again" rather than
	// silently overriding a real device.
	implicitDefault := n.Local && !explicit && t.HW == node.LocalDeviceHW
	if !activated && !implicitDefault {
		return playbackTarget{}, fmt.Errorf("%w：%s", ErrDeviceNotActivated, t.HW)
	}
	if e == nil {
		if explicit {
			return playbackTarget{}, ErrNotConnected
		}
		return t, nil
	}
	e.mu.Lock()
	s.mu.Lock()
	current := s.conns[nodeID] == e
	s.mu.Unlock()
	if !current {
		e.mu.Unlock()
		return playbackTarget{}, ErrNotConnected
	}
	known := (t.HW == "default" && !n.Local) || implicitDefault
	for _, hw := range e.caps.ALSADevices {
		if hw == t.HW {
			known = true
			break
		}
	}
	e.mu.Unlock()
	if !known {
		return playbackTarget{}, fmt.Errorf("%w：%s", ErrUnknownDevice, t.HW)
	}
	return t, nil
}

func (s *Server) targetNodeID(key string) (string, error) {
	id, _, ok := strings.Cut(key, "::")
	if !ok || id == "" {
		return "", ErrInvalidDeviceKey
	}
	if _, err := s.nodes.Get(id); err != nil {
		return "", err
	}
	return id, nil
}

// DeviceEnabledChanged is the playback side of the 播放设备管理 switch. The flag itself is the
// node service's, and every push path already reads it through resolveTarget; what is left for
// the server to do is make the switch take effect on the thing it switches off:
//
//   - whatever is playing through that output stops, so a speaker does not keep singing after
//     its switch went down;
//   - an output that is no longer pushable loses the endpoint that made it selectable, which is
//     also what tears down a renderer's control polling and a remote output's sidecar;
//   - an output switched back on gets its endpoint and sidecar again.
//
// It runs on its own goroutine because stopping a session waits for the pump to finish, and an
// operator toggling a switch should not watch the request hang behind a device that has stopped
// answering. The registry row is already committed when this is called, so a play request that
// arrives in the meantime is rejected rather than served by the old state.
func (s *Server) DeviceEnabledChanged(nodeID, hw string, enabled bool) {
	key := makeDeviceKey(nodeID, hw)
	go func() {
		if !enabled {
			if err := s.StopDevice(nodeID, key); err != nil && !errors.Is(err, ErrNotConnected) && !errors.Is(err, ErrInvalidDeviceKey) {
				slog.Warn("zat device disable stop", "device", key, "err", err)
			}
		}
		s.refreshDeviceOutputs(nodeID)
		slog.Info("zat device gate", "device", key, "enabled", enabled)
	}()
}

// refreshDeviceOutputs re-derives the outputs a node offers from the registry, which is what
// applies a switch the operator just moved. Renderers are the case that needs a call of its own
// because nothing dials in from them: there is no HELLO that would notice the change.
//
// It reads the row rather than asking whether the discovery loop is running. A renderer registered
// last week is still registered when DLNA discovery is switched off today, and an output that is
// no longer allowed to play has to lose the endpoint that plays through it either way.
//
// An AirPlay speaker is the same shape of problem one level down: it is a device of the host node,
// so the toggle arrives here with the host's node id, and the output it switches is a row in the
// localaudio table rather than an endpoint. The whole list is re-derived because the speaker that
// just went off has to lose its registered spec, and one that came back on needs the credential and
// the live address read from the registry again.
func (s *Server) refreshDeviceOutputs(nodeID string) {
	if r, err := s.nodes.GetDLNA(nodeID); err == nil {
		s.SyncDLNA(r)
	}
	if nodeID == node.LocalNodeID {
		s.SyncAirPlaySpeakers()
	}
	s.nodes.NotifyChanges()
}

// ActiveDevices lists activated outputs that are online and currently present.
func (s *Server) ActiveDevices() []PlayDevice {
	return s.activeDevices()
}

func (s *Server) activeDevices() []PlayDevice {
	nodes, err := s.nodes.List()
	if err != nil {
		return []PlayDevice{}
	}
	out := []PlayDevice{}
	for _, n := range nodes {
		if n.Status != "online" || n.BuildFlavor == "management" {
			continue
		}
		st, err := s.Status(n.NodeID)
		if err != nil || !st.Connected {
			continue
		}
		for _, d := range st.PlayDevices {
			if d.Present && s.networkOutputOnline(d) {
				out = append(out, d)
			}
		}
	}
	// The host row is part of List now, so its outputs come through the same
	// status read as a terminal's.
	//
	// A registered UPnP renderer is not in that list: every background job that reads it
	// (updates, fleet rollouts, the console proxies) drives an agent, and a renderer runs
	// none. Its outputs come from the registry instead.
	renderers, err := s.nodes.ListDLNA()
	if err == nil {
		for _, r := range renderers {
			if !r.Online {
				continue
			}
			st, err := s.Status(r.NodeID)
			if err != nil || !st.Connected {
				continue
			}
			for _, d := range st.PlayDevices {
				if d.Present && s.networkOutputOnline(d) {
					if v := s.eosVerdict(d.NodeID); v != nil {
						d.Eos = v
					}
					out = append(out, d)
				}
			}
		}
	}
	return out
}

// eosVerdict returns the live bit-perfect verdict of an Eversolo play on this
// node, or nil when the node is not streaming through an Eversolo output stage
// right now. Read-only: the console renders what the last follow tick saw.
func (s *Server) eosVerdict(nodeID string) *eversolo.Verdict {
	e := s.endpoint(nodeID)
	if e == nil {
		return nil
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if !ps.eos.Seen {
		return nil
	}
	v := ps.eos
	return &v
}

// networkOutputOnline answers for the outputs this server reaches over the LAN — an AirPlay
// speaker, a DLNA renderer — whether the device is answering right now. A sound card or a
// terminal DAC has nothing to answer: its row is present when the enumeration reports it, and a
// vanished one already drops out through Present. A network output keeps its registered row
// while the device sleeps, so without this check a speaker that left the room stays in the
// picker, grey for nobody, and every click on it is a session that cannot open.
//
// Going offline changes nothing else: the row, its activation switch and its queue survive,
// because the device-management list is supposed to keep showing the speaker with the reason it
// is grey (see AirPlayOnlineWindow), and one that wakes up is offered again by the next browse
// pass without the operator touching anything.
func (s *Server) networkOutputOnline(d PlayDevice) bool {
	switch {
	case airplay.IsSpeakerID(d.HW):
		sp, ok := s.nodes.FindAirPlay(d.HW)
		return ok && sp.Online
	case d.HW == node.DLNADeviceHW:
		// The renderer loop above already gates on the registry's own verdict; this is the
		// same answer for a renderer row surfacing anywhere else, asked of the same source.
		r, err := s.nodes.GetDLNA(d.NodeID)
		return err == nil && r.Online
	default:
		return true
	}
}

// deviceDSDMode reports how DSD should be delivered to one output ("pcm" or
// "dop"); unknown devices default to the safe PCM conversion.
func (s *Server) deviceDSDMode(nodeID, hw string) string {
	rows, err := s.nodes.Devices(nodeID)
	if err == nil {
		for _, d := range rows {
			if d.HW == hw {
				return d.DSDMode
			}
		}
	}
	return "pcm"
}

// deviceMQASoftware reports whether MQA may be played software-processed
// (degraded) on one output: core PCM with volume/EQ usable instead of the
// locked bit-perfect passthrough. Unknown devices keep the strict default.
func (s *Server) deviceMQASoftware(nodeID, hw string) bool {
	rows, err := s.nodes.Devices(nodeID)
	if err == nil {
		for _, d := range rows {
			if d.HW == hw {
				return d.MQASoftware
			}
		}
	}
	return false
}

// deviceVolumeMode reports one output's stored gain policy: "auto", "software",
// "fixed" or "strict". Unknown devices and unrecognised values fall back to
// auto, the smart-decide status quo.
func (s *Server) deviceVolumeMode(nodeID, hw string) string {
	rows, err := s.nodes.Devices(nodeID)
	if err == nil {
		for _, d := range rows {
			if d.HW == hw {
				switch d.VolumeMode {
				case "software", "fixed", "strict":
					return d.VolumeMode
				}
				return "auto"
			}
		}
	}
	return "auto"
}

func (s *Server) deviceVolume(nodeID, hw string) int {
	rows, err := s.nodes.Devices(nodeID)
	if err == nil {
		for _, d := range rows {
			if d.HW == hw {
				return d.Volume
			}
		}
	}
	return 100
}

func (s *Server) deviceName(nodeID, hw string) string {
	rows, err := s.nodes.Devices(nodeID)
	if err == nil {
		for _, d := range rows {
			if d.HW == hw && d.Name != "" {
				return d.Name
			}
		}
	}
	st, _ := s.Status(nodeID)
	for _, d := range st.DeviceInfo {
		if d.HW == hw && d.Name != "" {
			return d.Name
		}
	}
	return hw
}
