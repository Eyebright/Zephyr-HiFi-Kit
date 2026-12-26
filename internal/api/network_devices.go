package api

import (
	"net/http"
	"sort"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/dlna"
	"hifihub/server/internal/node"
)

// This file exists because DLNA renderers and AirPlay speakers are the same product idea — an
// output the server drives over the network, found by itself, that the operator has to switch
// on — and they were on their way to becoming two screens. One list, one switch, one error when
// something is played to a device nobody enabled.

// networkDevice is one network playback output, in either of its two states: registered and
// waiting to be switched on, or found but not usable yet.
type networkDevice struct {
	// Kind is the transport: "dlna" or "airplay". It is what the console badges a row with, and
	// the reason two devices with the same name can still be told apart.
	Kind string `json:"kind"`
	// NodeID, HW and DeviceKey are what the playback and device APIs take. StableID is the
	// identifier that survives an address change: a DLNA UDN, an AirPlay device id.
	NodeID    string `json:"node_id"`
	HW        string `json:"hw"`
	DeviceKey string `json:"device_key"`
	StableID  string `json:"id"`
	Name      string `json:"name"`
	Address   string `json:"address,omitempty"`
	// Model names the device family when the protocol reports one, which is how an operator
	// telling "Living Room" from "Living Room (2)" does it without renaming anything.
	Model   string   `json:"model,omitempty"`
	Online  bool     `json:"online"`
	Enabled bool     `json:"enabled"`
	MaxRate int      `json:"max_rate,omitempty"`
	Formats []string `json:"formats,omitempty"`
	// Registered says the rows exist, so the switch has something to act on. A candidate that a
	// search saw but could not write is listed with this false and no switch offered.
	Registered bool `json:"registered"`
	// Reason explains a row that cannot be switched on. It is empty for a device that simply
	// awaits a decision, and carries a code for the cases that do not: a device that answered
	// without the services this server can drive, and one whose rows could not be written.
	Reason string `json:"reason,omitempty"`
	// AddedAt and LastSeen are the registration instant and the last answer, which is how the
	// console tells "found just now" from "known for a month, offline since".
	AddedAt  int64 `json:"added_at"`
	LastSeen int64 `json:"last_seen"`
	// The next four are AirPlay's pairing state, and only AirPlay needs it: a renderer is driven
	// with a URL, a speaker has to be paired with, and both facts belong on the one row the
	// operator uses. Secured is the receiver's own demand for a passcode, HasCredential and
	// HasPassword say what this server stored, and CredentialKind names which of the two routes a
	// pairing produced. Never the values.
	Secured        bool   `json:"secured,omitempty"`
	HasCredential  bool   `json:"has_credential,omitempty"`
	CredentialKind string `json:"credential_kind,omitempty"`
	HasPassword    bool   `json:"has_password,omitempty"`
	// Compat is the operator's RAOP compatibility-mode switch, shown on the row the toggle
	// acts on. It is a stored choice, not receiver-advertised, so only AirPlay rows carry it.
	Compat bool `json:"compat,omitempty"`
	// AirPlay2 says the speaker also advertises the native service. Compatibility mode is a
	// legacy-RAOP answer, so the console refuses to offer it as a fresh switch here; an
	// already-enabled row can still be turned back off.
	AirPlay2 bool `json:"airplay2,omitempty"`
}

type networkDevicesResponse struct {
	// DLNA and AirPlay say which discovery loops this server runs. A build started without one
	// shows nothing for that kind rather than an empty list that reads as "no devices here".
	DLNA    bool `json:"dlna"`
	AirPlay bool `json:"airplay"`
	// Searching is true while either loop is running a discovery round — scheduled, on-demand or
	// a refresh probe. The console keeps its search button in the "searching" state until it
	// clears, and re-reads the list when the devices event announces the round's completion.
	Searching bool `json:"searching"`
	// DLNALastPass and AirPlayLastPass are the unix times of the last completed rounds, 0 before
	// the first one. They let the console tell an empty room from a search that has not run yet,
	// so they are always present — a zero is the "not run yet" answer, not a missing field.
	DLNALastPass    int64 `json:"dlna_last_pass"`
	AirPlayLastPass int64 `json:"airplay_last_pass"`
	// Devices are the registered outputs, switched on or not. This is the list the 播放设备管理
	// switch acts on.
	Devices []networkDevice `json:"devices"`
	// Candidates are devices a search saw but could not register. They get no switch.
	Candidates []networkDevice `json:"candidates"`
	// StreamAddr is the address renderers pull audio from, so the console can name the port an
	// operator has to open instead of leaving them to find it in a firewall log.
	StreamAddr string `json:"stream_addr,omitempty"`
	// AirPlayReason is why this machine cannot drive a speaker even though the loop is running —
	// no sidecar, an old one, or a platform that has none. It travels with the merged list because
	// the card that offers the switch is the card that has to explain the missing speaker, and a
	// second request to learn "this build has no AirPlay" is a round trip for a banner.
	AirPlayReason  string `json:"airplay_reason,omitempty"`
	AirPlayDetail  string `json:"airplay_detail,omitempty"`
	AirPlayVersion string `json:"airplay_version,omitempty"`
}

// networkProbeStaleAfter is how old the last completed discovery round may be before a read of the
// merged list kicks a fresh probe in the background. Refreshing the device card is therefore also a
// probe: an output that went dark since the last scheduled pass is noticed now rather than at the
// next pass, and the read itself never waits on the multicast window. The single-flight guard in each
// service plus this freshness window bound the traffic to at most one extra round per window.
const networkProbeStaleAfter = 30 * time.Second

// probeNetworkIfStale kicks a background discovery round for either loop whose last answer is older
// than the freshness window and which is not already searching. It is the "refresh is a probe" half
// of the device handshake: the list converges to the room as it is now, asynchronously.
func (a *API) probeNetworkIfStale() {
	now := time.Now().Unix()
	stale := int64(networkProbeStaleAfter / time.Second)
	if svc := a.dlnaService(); svc != nil && !svc.Searching() && now-svc.LastPass() > stale {
		svc.SearchAsync()
	}
	if svc := a.airPlayService(); svc != nil && !svc.Searching() && now-svc.LastPass() > stale {
		svc.SearchAsync()
	}
}

// networkDevices answers with every network output this server knows about, both kinds merged
// and ordered by name. Nothing here decides what may be played: the enabled column is read out
// of the same device rows the playback gate reads. Reading the list also probes: a stale answer
// triggers a background round whose completion reaches the console through the devices event.
func (a *API) networkDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a.probeNetworkIfStale()
	out := networkDevicesResponse{Devices: []networkDevice{}, Candidates: []networkDevice{}}
	svc := a.dlnaService()
	out.DLNA = svc != nil
	if svc != nil {
		out.DLNALastPass = svc.LastPass()
		out.Searching = out.Searching || svc.Searching()
		if a.zat != nil {
			out.StreamAddr = a.zat.DLNAStreamAddr()
		}
	}
	if a.nodes != nil {
		list, err := a.nodes.ListDLNA()
		if err != nil {
			fail(w, err, "dlna_list_failed")
			return
		}
		for _, rd := range list {
			out.Devices = append(out.Devices, dlnaDeviceView(rd))
		}
	}
	if svc != nil {
		for _, rd := range svc.List() {
			out.Candidates = append(out.Candidates, dlnaCandidateView(rd))
		}
	}
	if err := a.appendAirPlayDevices(&out); err != nil {
		fail(w, err, "airplay_list_failed")
		return
	}
	if ap := a.airPlayService(); ap != nil {
		out.AirPlayLastPass = ap.LastPass()
		out.Searching = out.Searching || ap.Searching()
	}
	sortNetworkDevices(out)
	writeJSON(w, http.StatusOK, out)
}

// dlnaDeviceView maps one registered renderer onto the shared row shape. The name shown is the
// one the console has been using all along: the operator's label, or what the device advertised.
func dlnaDeviceView(rd node.DLNARenderer) networkDevice {
	formats := rd.Caps.Formats
	if formats == nil {
		formats = []string{}
	}
	return networkDevice{
		Kind: "dlna", NodeID: rd.NodeID, HW: node.DLNADeviceHW, DeviceKey: rd.DeviceKey, StableID: rd.UDN,
		Name: rd.Name, Address: rd.Address, Online: rd.Online, Enabled: rd.Enabled,
		MaxRate: rd.Caps.MaxRate, Formats: formats, Registered: true,
		AddedAt: rd.ApprovedAt, LastSeen: rd.LastSeen,
	}
}

// dlnaCandidateView is a sighting with no rows behind it. The case the operator needs words for
// is a device that advertises no playback control: it is not a speaker this server can drive,
// and a switch that leads nowhere would be worse than saying so.
func dlnaCandidateView(rd dlna.Renderer) networkDevice {
	formats := rd.Caps.Formats
	if formats == nil {
		formats = []string{}
	}
	reason := ""
	if !rd.Playable() {
		reason = "no_playback_control"
	}
	nodeID := rd.NodeID()
	hw := node.DLNADeviceHW
	return networkDevice{
		Kind: "dlna", NodeID: nodeID, HW: hw, DeviceKey: nodeID + "::" + hw, StableID: rd.UDN,
		Name: rd.Name, Address: rd.Address, Online: true, MaxRate: rd.Caps.MaxRate, Formats: formats,
		Reason: reason, AddedAt: rd.DiscoveredAt, LastSeen: rd.DiscoveredAt,
	}
}

// appendAirPlayDevices folds AirPlay speakers into the merged list. A speaker is a device of the host
// node, so its row carries the host's node id and the speaker's own device id as hw — which is what
// makes the switch on this row the same switch 播放设备管理 already reads for a sound card.
//
// AirPlay support is Linux-only, and that is said here rather than by omitting the section: on a
// Windows server `airplay` stays false and the reason comes from the sidecar probe, so the console can
// explain itself instead of showing an empty table.
func (a *API) appendAirPlayDevices(out *networkDevicesResponse) error {
	if a.zat == nil || a.nodes == nil {
		return nil
	}
	out.AirPlay = a.airPlayService() != nil
	probe := a.zatProbe()
	if probe.Reason != "" {
		out.AirPlayReason, out.AirPlayDetail = probe.Reason, probe.Detail
	}
	if probe.Version != "" {
		out.AirPlayVersion = probe.Version
	}
	list, err := a.zat.AirPlaySpeakers()
	if err != nil {
		// Same contract as the renderer list above: a registry that cannot be read is not a
		// device list with a gap in it, and half a table is what an operator cannot act on.
		return err
	}
	for _, sp := range list {
		out.Devices = append(out.Devices, airPlayDeviceView(sp))
	}
	if svc := a.airPlayService(); svc != nil {
		for _, sp := range svc.List() {
			out.Candidates = append(out.Candidates, airPlayCandidateRow(sp))
		}
	}
	return nil
}

// airPlayDeviceView maps one registered speaker onto the shared row shape.
func airPlayDeviceView(sp node.AirPlaySpeaker) networkDevice {
	return networkDevice{
		Kind: "airplay", NodeID: node.LocalNodeID, HW: sp.HW, DeviceKey: sp.DeviceKey, StableID: sp.HW,
		Name: sp.Name, Address: sp.Address, Model: sp.Model, Online: sp.Online, Enabled: sp.Enabled,
		MaxRate: sp.MaxRate, Formats: sp.Formats, Registered: true,
		AddedAt: sp.AddedAt, LastSeen: sp.LastSeen,
		Secured: sp.Secured, HasCredential: sp.HasCredential,
		CredentialKind: sp.CredentialKind, HasPassword: sp.HasPassword,
		Compat: sp.Compat, AirPlay2: sp.AirPlay2,
	}
}

// airPlayCandidateRow is a sighting with no rows behind it. The reason an operator needs is the one
// discovery can state: the advertisement never resolved to a port this server could feed.
func airPlayCandidateRow(sp airplay.Speaker) networkDevice {
	formats := sp.Formats
	if formats == nil {
		formats = []string{}
	}
	return networkDevice{
		Kind: "airplay", NodeID: node.LocalNodeID, HW: sp.ID, DeviceKey: node.LocalNodeID + "::" + sp.ID,
		StableID: sp.ID, Name: sp.Name, Address: sp.Address, Model: sp.Model,
		Online: true, MaxRate: sp.MaxRate, Formats: formats, Reason: sp.Reason,
		AirPlay2: sp.AirPlay2,
		AddedAt:  sp.DiscoveredAt, LastSeen: sp.DiscoveredAt,
	}
}

// sortNetworkDevices orders by name, then kind, so a row keeps its place on the refresh that
// follows the operator switching it on.
func sortNetworkDevices(out networkDevicesResponse) {
	byName := func(list []networkDevice) {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Name != list[j].Name {
				return list[i].Name < list[j].Name
			}
			return list[i].Kind < list[j].Kind
		})
	}
	byName(out.Devices)
	byName(out.Candidates)
}
