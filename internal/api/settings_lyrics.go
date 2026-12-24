package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/library"
)

// The lyric card needs the same two-step as the cover rollback: read what would be taken back, then
// write it away under a RESET confirmation. Both sit in the administrator scope because a cleared
// cache means the next listen reaches out to a third-party provider.
//
// Unlike a catalog cleanup, clearing lyrics needs no idle playback: deleting a cached text cannot
// move a stream, and a terminal that loses its cache simply falls back to the local sources again.
// It still runs inside the library maintenance window so a scan never sees the table change under it.
func (a *API) registerSettingsLyricsRoutes() {
	a.adminScope("GET /api/v1/settings/maintenance/lyrics-preview", a.settingsLyricsPreview)
	a.adminScope("POST /api/v1/settings/maintenance/lyrics/clear", a.withLibraryMaintenance(a.settingsLyricsClear))
}

// settingsLyricsPreview counts the rows and bytes one scope would remove. ?scope=online or ?scope=all.
func (a *API) settingsLyricsPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		preview, err := a.lib.PreviewLyricsClear(r.Context(), r.URL.Query().Get("scope"))
		if err != nil {
			if errors.Is(err, library.ErrInvalidLyricsScope) {
				writeErrorCode(w, http.StatusBadRequest, "lyrics_scope_invalid", "歌词清理范围无效，只能是 online 或 all")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "lyrics_preview_failed", "读取歌词清理预览失败，曲库未被修改")
			return
		}
		writeJSON(w, http.StatusOK, preview)
	})(w, r)
}

// settingsLyricsClear takes the cache back for one scope. The confirmation is the preview's own token
// shape: RESET, spelled in the body, so a stray request cannot empty the table.
func (a *API) settingsLyricsClear(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Scope   string `json:"scope"`
			Confirm string `json:"confirm"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "RESET" {
			writeErrorCode(w, http.StatusBadRequest, "lyrics_clear_confirmation_required", "需要 RESET 确认才能清理歌词缓存")
			return
		}
		report, err := a.lib.ClearLyrics(r.Context(), req.Scope)
		if err != nil {
			if errors.Is(err, library.ErrInvalidLyricsScope) {
				writeErrorCode(w, http.StatusBadRequest, "lyrics_scope_invalid", "歌词清理范围无效，只能是 online 或 all")
				return
			}
			if errors.Is(err, library.ErrLibraryBusy) {
				writeErrorCode(w, http.StatusConflict, "library_busy", "曲库正在扫描或更新来源，请稍后再试")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "lyrics_clear_failed", "歌词缓存清理失败，请刷新状态核实")
			return
		}
		writeJSON(w, http.StatusOK, report)
	})(w, r)
}
