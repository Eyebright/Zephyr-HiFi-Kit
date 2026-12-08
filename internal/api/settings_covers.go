package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/library"
)

// Two maintenance actions over the album covers the server borrowed, plus the read-only preview the
// rollback demands first. They sit beside the other maintenance routes and answer the same question
// the page asks: what will happen to the library if this button is pressed.
//
// Only the rollback takes the library gate. Retrying is an idempotent queue write whose real work
// happens later, on the cover worker's own pacing, so making an operator wait behind a scan for it
// would buy nothing.
func (a *API) registerSettingsCoverRoutes() {
	a.adminScope("POST /api/v1/settings/maintenance/cover-fill", a.settingsCoverFillRun)
	a.adminScope("GET /api/v1/settings/maintenance/cover-fill-preview", a.settingsCoverFillPreview)
	a.adminScope("POST /api/v1/settings/maintenance/cover-fill/reset", a.withLibraryMaintenance(a.settingsCoverFillReset))
}

// settingsCoverFillRun queues every album the library has no picture for, whatever the automatic
// setting says, and wakes the worker. The answer is the queue state after the hand-off, so the page
// can show what was accepted without a second request.
func (a *API) settingsCoverFillRun(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		report, err := a.lib.TriggerCoverFill(r.Context())
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "cover_fill_failed", "封面补全未能入队，曲库未被修改")
			return
		}
		writeJSON(w, http.StatusOK, report)
	})(w, r)
}

// settingsCoverFillPreview counts what a rollback would take back and what it would keep. Nothing is
// written: an operator reads these numbers before deciding.
func (a *API) settingsCoverFillPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		preview, err := a.lib.PreviewCoverFillReset(r.Context())
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "cover_reset_preview_failed", "读取封面回滚预览失败")
			return
		}
		writeJSON(w, http.StatusOK, preview)
	})(w, r)
}

// settingsCoverFillReset returns only the pictures whose provenance says the server fetched them.
// A cover the listener owns — read from the album's own files — is never taken back, and an album
// someone marked as reviewed keeps its picture too.
func (a *API) settingsCoverFillReset(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm string `json:"confirm"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "RESET" {
			writeErrorCode(w, http.StatusBadRequest, "cover_reset_confirmation_required", "需要 RESET 确认才能回滚在线补来的封面")
			return
		}
		if !a.settingsLibraryIdle(w) {
			return
		}
		report, err := a.lib.ResetCoverFill(r.Context())
		if err != nil {
			if errors.Is(err, library.ErrLibraryBusy) {
				writeErrorCode(w, http.StatusConflict, "library_busy", "曲库正在扫描或更新来源，请稍后再试")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "cover_reset_failed", "封面回滚失败，请刷新状态核实")
			return
		}
		writeJSON(w, http.StatusOK, report)
	})(w, r)
}
