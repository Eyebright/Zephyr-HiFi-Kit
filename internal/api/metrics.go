package api

import (
	"net/http"
	"strconv"

	"hifihub/server/internal/metrics"
)

func (a *API) serverMetrics(w http.ResponseWriter, _ *http.Request) {
	if a.met == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "metrics_unavailable", "metrics unavailable")
		return
	}
	snap := a.met.Snapshot(a.cfg.SignatureMode, a.cfg.PlayGateEnabled)
	snap["disks"] = metrics.Disks(a.diskTargets())
	writeJSON(w, http.StatusOK, snap)
}

// nodeMetricsHistory serves a terminal's 7-day sampled temperature/memory/CPU series so
// the console can plot a trend instead of only the current heartbeat frame. It is
// read-only and sits under the same admin scope as the alerts and node views.
func (a *API) nodeMetricsHistory(w http.ResponseWriter, r *http.Request) {
	if a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "metrics_unavailable", "metrics unavailable")
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	samples, err := a.nodes.MetricsHistory(r.PathValue("id"), limit)
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, samples)
}

// diskTargets lists the filesystems the server fills: its own data directory first,
// then the mount point of every music source. A source read over the network without a
// local mount point has no local filesystem to measure, so it contributes nothing here.
func (a *API) diskTargets() []metrics.DiskTarget {
	out := []metrics.DiskTarget{{Path: a.cfg.DataDir, Kind: "data"}}
	if a.lib == nil {
		return out
	}
	mounts, err := a.lib.ListMounts()
	if err != nil {
		return out
	}
	for _, m := range mounts {
		out = append(out, metrics.DiskTarget{Path: m.Target, Kind: "music"})
	}
	return out
}
