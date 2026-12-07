package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"hifihub/server/internal/dlna"
	"hifihub/server/internal/node"
)

// UPnP renderers are managed here rather than through the agent-pairing endpoints because
// there is nothing to pair: a renderer runs no agent, holds no secret and is never dialled
// back. What makes one trusted is this operator's approval, and the audit trail of that
// decision is the adminScope wrapper around the POST below.

// dlnaCandidate is one renderer that answered a search but has not been approved.
type dlnaCandidate struct {
	UDN        string   `json:"udn"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Formats    []string `json:"formats"`
	MaxRate    int      `json:"max_rate"`
	Gapless    bool     `json:"gapless"`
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
		MaxRate: rd.Caps.MaxRate, Gapless: rd.Caps.Gapless,
		Discovered: rd.DiscoveredAt, ExpiresAt: rd.ExpiresAt,
	}
}

// approveDLNA turns a discovered renderer into a node with one output. The device must still
// be in the pending list: approving from a stale console page would register a device whose
// control URLs are no longer the ones it answered with.
func (a *API) approveDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "DLNA 设备发现未启用")
		return
	}
	udn := strings.TrimSpace(r.PathValue("udn"))
	rd, ok := svc.Resolve(udn)
	if !ok {
		writeError(w, http.StatusNotFound, "设备已不在发现列表中，请重新搜索后再批准")
		return
	}
	if !rd.Playable() {
		writeError(w, http.StatusConflict, "该设备未同时提供播放与音量控制服务，无法作为播放终端")
		return
	}
	reg, err := a.nodes.ApproveDLNA(node.DLNARenderer{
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
	// the same device in both lists would offer a second approval for it.
	svc.Forget(udn)
	a.zat.SyncDLNA(reg)
	writeJSON(w, http.StatusOK, reg)
}

// ignoreDLNA dismisses a renderer for a while without deleting anything. A device that keeps
// advertising itself would otherwise reappear in the list the moment the console refreshed.
func (a *API) ignoreDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "DLNA 设备发现未启用")
		return
	}
	udn := strings.TrimSpace(r.PathValue("udn"))
	if err := svc.Ignore(udn); err != nil {
		fail(w, err, "dlna_ignore_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
}

// searchDLNA runs one discovery round now and answers with what it found, so the console does
// not have to wait for the next scheduled pass to show a device that was just switched on.
func (a *API) searchDLNA(w http.ResponseWriter, r *http.Request) {
	svc := a.dlnaService()
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "DLNA 设备发现未启用")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	svc.Search(ctx)
	a.dlnaDevices(w, r)
}

// forgetDLNA revokes an approved renderer: its node, output and queue rows go, and so does the
// endpoint that made it selectable.
func (a *API) forgetDLNA(w http.ResponseWriter, r *http.Request) {
	nodeID := strings.TrimSpace(r.PathValue("id"))
	if nodeID == "" {
		writeError(w, http.StatusBadRequest, "缺少设备标识")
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
