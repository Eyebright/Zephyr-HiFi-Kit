package api

import (
	"net/http"
	"strings"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/node"
)

// UPnP renderers are managed here rather than through the agent-pairing endpoints because
// there is nothing to pair: a renderer runs no agent, holds no secret and is never dialled
// back. Discovery registers what it finds, and what makes one usable is the switch on its
// device row — the same 播放设备管理 entry an ALSA card or an AirPlay speaker uses, so this
// file holds no state of its own. The audit trail of a removal is the adminScope wrapper
// around the POST below.

// dlnaCandidate is one renderer that answered a search and has no registry row: either it
// cannot be driven as a player, or registering it failed. A device that can be driven is
// registered by the pass that found it and shows up in Devices, switched off.
type dlnaCandidate struct {
	UDN        string   `json:"udn"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Formats    []string `json:"formats"`
	MaxRate    int      `json:"max_rate"`
	Gapless    bool     `json:"gapless"`
	Playable   bool     `json:"playable"`
	Discovered int64    `json:"discovered_at"`
	ExpiresAt  int64    `json:"expires_at"`
}

type dlnaDevicesResponse struct {
	Enabled    bool                `json:"enabled"`
	Candidates []dlnaCandidate     `json:"candidates"`
	Devices    []node.DLNARenderer `json:"devices"`
}

func (a *API) dlnaService() *dlna.Service {
	if a.zat == nil {
		return nil
	}
	return a.zat.DLNA()
}

func (a *API) dlnaDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	svc := a.dlnaService()
	out := dlnaDevicesResponse{Enabled: svc != nil, Candidates: []dlnaCandidate{}, Devices: []node.DLNARenderer{}}
	if svc != nil {
		for _, rd := range svc.List() {
			out.Candidates = append(out.Candidates, candidateView(rd))
		}
	}
	if a.nodes == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	list, err := a.nodes.ListDLNA()
	if err != nil {
		fail(w, err, "dlna_list_failed")
		return
	}
	if list != nil {
		out.Devices = list
	}
	writeJSON(w, http.StatusOK, out)
}

func candidateView(rd dlna.Renderer) dlnaCandidate {
	formats := rd.Caps.Formats
	if formats == nil {
		formats = []string{}
	}
	return dlnaCandidate{
		UDN: rd.UDN, Name: rd.Name, Address: rd.Address, Formats: formats,
		MaxRate: rd.Caps.MaxRate, Gapless: rd.Caps.Gapless, Playable: rd.Playable(),
		Discovered: rd.DiscoveredAt, ExpiresAt: rd.ExpiresAt,
	}
}

// approveDLNA is the pre-0.94 entry point, kept so a script or an open console tab aimed at the
// old button still gets an answer instead of a 404. It no longer makes a device playable:
// discovery registers a renderer it can drive, and the only thing that switches an output on is
// 播放设备管理, so this reads the row back. A device that has never been seen is still refused —
// an approval has to be for something this host found recently enough to reach.
func (a *API) approveDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "dlna_discovery_unavailable", "DLNA 设备发现未启用")
		return
	}
	udn := strings.TrimSpace(r.PathValue("udn"))
	if reg, ok := a.nodes.FindDLNA(udn); ok {
		a.zat.SyncDLNA(reg)
		writeJSON(w, http.StatusOK, reg)
		return
	}
	rd, ok := svc.Resolve(udn)
	if !ok {
		writeErrorCode(w, http.StatusNotFound, "dlna_device_not_found", "设备已不在发现列表中，请重新搜索")
		return
	}
	if !rd.Playable() {
		writeErrorCode(w, http.StatusConflict, "dlna_device_not_playable", "该设备未同时提供播放与音量控制服务，无法作为播放终端")
		return
	}
	reg, err := a.nodes.RegisterDLNA(node.DLNARenderer{
		NodeID:  rd.NodeID(),
		UDN:     rd.UDN,
		Name:    rd.Name,
		Address: rd.Address,
		AVTURL:  rd.AVTransportURL,
		RCURL:   rd.RenderingControlURL,
		CMURL:   rd.ConnectionManagerURL,
		Caps:    node.DLNACaps{Formats: rd.Caps.Formats, MaxRate: rd.Caps.MaxRate, Gapless: rd.Caps.Gapless},
	})
	if err != nil {
		fail(w, err, "dlna_approve_failed")
		return
	}
	// The pending entry goes: from here the registry is the source of truth, and leaving
	// the same device in both lists would offer it twice.
	svc.Forget(udn)
	a.zat.SyncDLNA(reg)
	writeJSON(w, http.StatusOK, reg)
}

// ignoreDLNA dismisses a renderer for a day: its registry rows go, and the discovery loop
// leaves it alone until the dismissal ages out. A device that keeps
// advertising itself would otherwise reappear in the list the moment the console refreshed.
func (a *API) ignoreDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "dlna_discovery_unavailable", "DLNA 设备发现未启用")
		return
	}
	udn := strings.TrimSpace(r.PathValue("udn"))
	if err := svc.Ignore(udn); err != nil {
		fail(w, err, "dlna_ignore_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
}

// searchDLNA accepts a discovery round and returns at once: the round runs in the background
// under its own budget, and the console learns the answer from the merged list once the round
// lands (the devices event fires on completion). This is the two-stage handshake — accept now,
// converge later — so the button never holds a request open for the whole multicast window.
func (a *API) searchDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "dlna_discovery_unavailable", "DLNA 设备发现未启用")
		return
	}
	started := svc.SearchAsync()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"searching": svc.Searching(), "started": started, "last_pass": svc.LastPass(),
	})
}

// forgetDLNA removes a registered renderer: its node, output and queue rows go, and so does the
// endpoint that made it selectable. Unlike 忽略 this does not suppress anything, so a device
// that is still on the network comes back on the next pass — which is how an operator undoing a
// removal by accident gets the row without a search.
func (a *API) forgetDLNA(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	if nodeID == "" {
		writeErrorCode(w, http.StatusBadRequest, "device_id_required", "缺少设备标识")
		return
	}
	if err := a.nodes.RemoveDLNA(nodeID); err != nil {
		fail(w, err, "dlna_remove_failed")
		return
	}
	if a.zat != nil {
		a.zat.ForgetDLNA(nodeID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}
