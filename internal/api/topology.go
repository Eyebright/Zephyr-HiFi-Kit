package api

import (
	"net/http"
	"time"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/zatserver"
)

// topologyLink is the endpoint half of a terminal's audio path. The transport it arrived
// over already lives on the node row (zat_tls_mode); this is what the live session says.
type topologyLink struct {
	Connected bool     `json:"connected"`
	Playing   bool     `json:"playing"`
	DeviceKey string   `json:"device_key,omitempty"`
	State     string   `json:"state,omitempty"`
	Power     []string `json:"power,omitempty"`
}

// topologyNode is one fleet member with its outputs and endpoint state attached, so the
// console map needs a single read instead of a request per node.
type topologyNode struct {
	domain.Node
	Devices []map[string]any `json:"devices"`
	Link    topologyLink     `json:"link"`
}

// topology is the console map's aggregate read. It is registered as an administrator
// route, so it serializes the full node rows it is allowed to show and never reaches for
// the trimmed play view; a paired controller has to use the endpoints its tier allows.
// Stored reads plus one lock on the live endpoint: no transaction and no agent dialing,
// so a terminal that is merely offline still appears with its last known outputs and an
// empty capability list — which is why the power verbs come from the endpoint and not
// from a column.
func (a *API) topology(w http.ResponseWriter, r *http.Request) {
	ns, err := a.nodes.List()
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]topologyNode, 0, len(ns))
	for _, n := range ns {
		devs, derr := a.deviceRows(n.NodeID)
		if derr != nil {
			// A node whose registry read failed still belongs on the map; nil keeps it
			// distinguishable from a node that simply has no outputs.
			devs = nil
		}
		var st zatserver.PlayStatus
		var power []string
		if a.zat != nil {
			st, _ = a.zat.Status(n.NodeID)
			power = a.zat.PowerActions(n.NodeID)
		}
		out = append(out, topologyNode{Node: n, Devices: devs, Link: topologyLink{
			Connected: st.Connected, Playing: st.Playing, DeviceKey: st.DeviceKey, State: st.State,
			Power: power,
		}})
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out, "generated_at": time.Now().Unix()})
}
