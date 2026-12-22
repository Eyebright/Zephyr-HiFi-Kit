package api

import (
	"net/http"
	"sort"
	"time"

	"hifihub/server/internal/library"
)

// scanErrorLinger is how long a finished-but-failed scan stays visible in the
// play-tier list. The failure itself flips Running to false, so without this
// window the global banner would hide the error before anyone could read it.
const scanErrorLinger = 60 * time.Second

// libraryScan is one entry of the play-tier scan list: exactly the counters the
// global banner renders, plus a display name the play tier is allowed to see.
type libraryScan struct {
	SourceID      string `json:"source_id"`
	Name          string `json:"name"`
	Phase         string `json:"phase"`
	Walked        int    `json:"walked"`
	TotalEstimate int    `json:"total_estimate"`
	Added         int    `json:"added"`
	Updated       int    `json:"updated"`
	CoversFilled  int    `json:"covers_filled"`
	Deferred      int    `json:"deferred"`
	StartedAt     int64  `json:"started_at"`
	FileError     string `json:"file_error,omitempty"`
	Error         string `json:"error,omitempty"`
}

// scanSourceName picks the friendliest label a source row carries; the row id
// is the last resort so the banner always has something to show.
func scanSourceName(m library.Mount) string {
	switch {
	case m.Label != "":
		return m.Label
	case m.Share != "":
		return m.Share
	case m.Target != "":
		return m.Target
	default:
		return m.ID
	}
}

// libraryScans lists the live incremental scans for the playback console. The
// per-source admin progress route is adminScope, so play-tier users polling the
// banner need this read-only summary: every running scan plus failures that
// finished within scanErrorLinger, sorted by source id for a stable render.
// Live counters must stay fresh, so this bypasses the library page cache and
// answers no-store like the settings scan reads do.
func (a *API) libraryScans(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	all := a.lib.AllScanProgress()
	cutoff := time.Now().Add(-scanErrorLinger).Unix()
	ids := make([]string, 0, len(all))
	for id, p := range all {
		if p.Running || (p.Phase == "error" && p.FinishedAt >= cutoff) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	names := make(map[string]string, len(ids))
	if len(ids) > 0 {
		if mounts, err := a.lib.ListMounts(); err == nil {
			for _, m := range mounts {
				names[m.ID] = scanSourceName(m)
			}
		}
	}
	scans := make([]libraryScan, 0, len(ids))
	for _, id := range ids {
		p := all[id]
		name := names[id]
		if name == "" {
			name = id
		}
		scans = append(scans, libraryScan{
			SourceID: id, Name: name, Phase: p.Phase,
			Walked: p.Walked, TotalEstimate: p.TotalEstimate,
			Added: p.Added, Updated: p.Updated,
			CoversFilled: p.CoversFilled, Deferred: p.Deferred,
			StartedAt: p.StartedAt, FileError: p.FileError, Error: p.Error,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"scans": scans})
}
