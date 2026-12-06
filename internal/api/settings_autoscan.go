package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/library"
)

// settingsAutoScanResponse mirrors the effective scheduler configuration. source
// says whether the values still follow the process configuration or a console save
// has taken over, which is what the settings card shows beside the fields.
type settingsAutoScanResponse struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	Source          string `json:"source"`
}

func (a *API) registerSettingsAutoScanRoutes() {
	// The library service owns the running scheduler, so an API built without one
	// has nothing to read or hot-apply. Both directions stay administrative.
	a.adminScope("GET /api/v1/settings/autoscan", a.getSettingsAutoScan)
	a.adminScope("PATCH /api/v1/settings/autoscan", a.updateSettingsAutoScan)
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

// updateSettingsAutoScan stores the console's choice and applies it to the
// scheduler that is already running: the loop wakes up and re-times, and turning
// the scan off aborts the pass that is walking right now.
func (a *API) updateSettingsAutoScan(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled         *bool `json:"enabled"`
			IntervalMinutes *int  `json:"interval_minutes"`
			Reset           *bool `json:"reset"`
		}
		if err := decodeSettingsProfileRequest(w, r, &req, "enabled", "interval_minutes", "reset"); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_invalid", "自动增量扫描设置 JSON 无效")
			return
		}
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "settings_autoscan_unavailable", "自动增量扫描设置不可用")
			return
		}
		// reset is its own verb: it hands every field back to the process
		// configuration, so mixing it with an edit would make the result ambiguous.
		if req.Reset != nil {
			if !*req.Reset || req.Enabled != nil || req.IntervalMinutes != nil {
				writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_invalid", "reset 须为 true 且不能与其他字段同时提交")
				return
			}
			state, err := a.lib.ResetAutoScan()
			a.writeAutoScan(w, state, err)
			return
		}
		if req.Enabled == nil && req.IntervalMinutes == nil {
			writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_required", "需要 enabled、interval_minutes 或 reset")
			return
		}
		if req.IntervalMinutes != nil {
			if err := library.ValidateAutoScanMinutes(*req.IntervalMinutes); err != nil {
				writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_invalid", err.Error())
				return
			}
		}
		state, err := a.lib.UpdateAutoScan(req.Enabled, req.IntervalMinutes)
		a.writeAutoScan(w, state, err)
	})(w, r)
}

// writeAutoScan answers a save, mapping a library rejection to its console error
// code. A storage failure is reported as 503 instead of replying with a value the
// server never managed to write.
func (a *API) writeAutoScan(w http.ResponseWriter, state library.AutoScanState, err error) {
	switch {
	case errors.Is(err, library.ErrAutoScanInterval):
		writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_invalid", err.Error())
	case errors.Is(err, library.ErrAutoScanRequired):
		writeErrorCode(w, http.StatusBadRequest, "settings_autoscan_required", err.Error())
	case err != nil:
		writeErrorCode(w, http.StatusServiceUnavailable, "settings_autoscan_save_failed", "无法保存自动增量扫描设置")
	default:
		writeJSON(w, http.StatusOK, autoScanResponse(state))
	}
}
