package api

import (
	"net/http"

	"hifihub/server/internal/library"
)

// settingsAutoScanResponse mirrors the legacy global scan values. The console card
// that edited them is gone — every source now carries its own switch and interval on
// the music folder row — so this endpoint is a compatibility read only: it reports
// what the stored server_state row said when it was still the schedule, plus the
// process configuration underneath it. Nothing here changes how the scheduler runs.
type settingsAutoScanResponse struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	Source          string `json:"source"`
}

func (a *API) registerSettingsAutoScanRoutes() {
	// The library service is what remembers the legacy values at all, so an API
	// built without one has nothing to report. The read stays administrative: the
	// values describe the server's scan policy, not the visitor's own settings.
	a.adminScope("GET /api/v1/settings/autoscan", a.getSettingsAutoScan)
}

func autoScanResponse(s library.AutoScanState) settingsAutoScanResponse {
	return settingsAutoScanResponse{Enabled: s.Enabled, IntervalMinutes: s.IntervalMinutes, Source: s.Source}
}

func (a *API) getSettingsAutoScan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_autoscan_unavailable", "自动增量扫描设置不可用")
		return
	}
	state, err := a.lib.GetAutoScan()
	if err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_autoscan_read_failed", "无法读取自动增量扫描设置")
		return
	}
	writeJSON(w, http.StatusOK, autoScanResponse(state))
}
