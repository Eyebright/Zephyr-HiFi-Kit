package api

import (
	"net/http"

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
