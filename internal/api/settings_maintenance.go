package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"hifihub/server/internal/library"
)

// The router holds libraryGate while checking playback and performing maintenance.
func (a *API) settingsLibraryIdle(w http.ResponseWriter) bool {
	if a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_status_unknown", "无法确认节点播放状态")
		return false
	}
	nodes, err := a.nodes.List()
	if err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_status_unknown", "无法确认节点播放状态")
		return false
	}
	for _, n := range nodes {
		if n.Playing {
			writeErrorCode(w, http.StatusConflict, "maintenance_playback_active", "请先停止所有节点播放（包括暂停的会话）")
			return false
		}
		if a.zat != nil {
			state, err := a.zat.Status(n.NodeID)
			if err != nil {
				writeErrorCode(w, http.StatusServiceUnavailable, "playback_status_unknown", "无法确认节点播放状态")
				return false
			}
			if state.Playing || state.State == "playing" || state.State == "paused" || state.SessionID != "" {
				writeErrorCode(w, http.StatusConflict, "maintenance_playback_active", "请先停止所有节点播放（包括暂停的会话）")
				return false
			}
		}
	}
	return true
}

func (a *API) settingsMaintenance(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		stats, err := a.lib.LibraryMaintenanceStatus()
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_status_failed", "读取维护状态失败")
			return
		}
		// The maintenance page is where a cover rollback gets decided, so it carries the queue's
		// own numbers too rather than making the console ask a second time. A counts read that
		// fails is reported as absent, never as an empty queue.
		// lyrics_online_enabled is the switch the lyric card reads to explain a pending queue: it lives
		// in the process configuration, not the database, so no count can imply it. The name keeps
		// "lyrics_online" free for the per-source count in the stats.
		payload := struct {
			library.LibraryMaintenanceStats
			CoverFill           *library.CoverFillCounts `json:"cover_fill,omitempty"`
			LyricsOnlineEnabled bool                     `json:"lyrics_online_enabled"`
		}{LibraryMaintenanceStats: stats, LyricsOnlineEnabled: a.lib.LyricsOnlineEnabled()}
		if counts, countsErr := a.lib.CoverFillCounts(r.Context()); countsErr == nil {
			payload.CoverFill = &counts
		}
		writeJSON(w, http.StatusOK, payload)
	})(w, r)
}

func (a *API) exportSettingsBackup(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		data, err := a.lib.ExportLibrary(r.Context())
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "backup_failed", "曲库备份失败，数据可能超过备份限制或关联不完整")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="zephyr-library-`+time.Now().UTC().Format("20060102-150405")+`.json"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})(w, r)
}

func (a *API) restoreSettingsBackup(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm string          `json:"confirm"`
			Backup  json.RawMessage `json:"backup"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, library.MaxLibraryBackupBytes+1024), &req); err != nil || req.Confirm != "RESTORE" || len(req.Backup) == 0 {
			writeErrorCode(w, http.StatusBadRequest, "restore_confirmation_required", "需要 RESTORE 确认和有效曲库备份（最大64MiB）")
			return
		}
		if !a.settingsLibraryIdle(w) {
			return
		}
		if err := a.lib.RestoreLibrary(r.Context(), req.Backup); err != nil {
			if errors.Is(err, library.ErrLibraryBusy) {
				writeErrorCode(w, http.StatusConflict, "restore_library_busy", "请先卸载所有 SMB 共享，并等待扫描或来源更新结束后再恢复")
				return
			}
			if errors.Is(err, library.ErrInvalidLibraryBackup) {
				writeErrorCode(w, http.StatusBadRequest, "backup_invalid", "备份格式、版本或关联数据无效")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "restore_failed", "恢复失败，曲库未更改")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"restored": true})
	})(w, r)
}

func (a *API) cleanupSettingsLibrary(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Kind    string `json:"kind"`
			Before  int64  `json:"before"`
			Confirm string `json:"confirm"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "CLEAN" {
			writeErrorCode(w, http.StatusBadRequest, "cleanup_confirmation_required", "需要 CLEAN 确认和有效清理参数")
			return
		}
		// Both library-wide cleanups rewrite what playback and the cover worker read, so neither runs
		// while a node is playing: "catalog" drops every track row, and "orphan-covers" unlinks artwork
		// that a concurrent scan may be about to reference again.
		if (req.Kind == "catalog" || req.Kind == "orphan-covers") && !a.settingsLibraryIdle(w) {
			return
		}
		n, err := a.lib.CleanLibrary(r.Context(), req.Kind, req.Before)
		if err != nil {
			if errors.Is(err, library.ErrLibraryBusy) {
				writeErrorCode(w, http.StatusConflict, "library_busy", "曲库正在扫描或更新来源，请稍后再试")
				return
			}
			if errors.Is(err, library.ErrInvalidLibraryCleanup) {
				writeErrorCode(w, http.StatusBadRequest, "cleanup_invalid", "清理类型无效，或截止时间必须大于0且严格早于今天")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "cleanup_failed", "清理失败，数据未更改")
			return
		}
		// "audit" and "alerts" delete database records only, never filesystem logs.
		writeJSON(w, http.StatusOK, map[string]any{"kind": req.Kind, "deleted": n})
	})(w, r)
}

// settingsOrphanCoverPreview counts the artwork an orphan cleanup would remove; read-only.
// The console shows these two numbers in the confirmation because the cleanup itself is the
// only place the doomed hashes were ever listed.
func (a *API) settingsOrphanCoverPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		preview, err := a.lib.PreviewOrphanCovers(r.Context())
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_status_failed", "读取孤立封面预览失败")
			return
		}
		writeJSON(w, http.StatusOK, preview)
	})(w, r)
}

// settingsTextRepairPreview counts tags damaged by lossy writers; read-only.
func (a *API) settingsTextRepairPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		preview, err := a.lib.PreviewTextRepair(20)
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_status_failed", "读取标签修复预览失败")
			return
		}
		writeJSON(w, http.StatusOK, preview)
	})(w, r)
}

func (a *API) settingsMetadataOrganizationPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		preview, err := a.lib.PreviewMetadataOrganization(r.Context(), 20)
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_status_failed", "读取音乐分类预览失败")
			return
		}
		writeJSON(w, http.StatusOK, preview)
	})(w, r)
}

func (a *API) settingsMetadataOrganizationApply(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm         string `json:"confirm"`
			PreviewToken    string `json:"preview_token"`
			SkipUnavailable bool   `json:"skip_unavailable"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "ORGANIZE" || req.PreviewToken == "" {
			writeErrorCode(w, http.StatusBadRequest, "metadata_confirmation_required", "需要有效预览和 ORGANIZE 确认才能整理音乐分类")
			return
		}
		if !a.settingsLibraryIdle(w) {
			return
		}
		result, err := a.lib.ApplyMetadataOrganization(r.Context(), req.PreviewToken, req.SkipUnavailable)
		if err != nil {
			if errors.Is(err, library.ErrMetadataPreviewMismatch) {
				writeErrorCode(w, http.StatusConflict, "metadata_preview_mismatch", "预览后曲库或收藏已变化，未修改曲库；请重新预览")
				return
			}
			if errors.Is(err, library.ErrMetadataSourceUnavailable) {
				writeErrorCode(w, http.StatusConflict, "metadata_source_unavailable", "部分音乐源不可用，未修改曲库；请恢复连接后重新预览")
				return
			}
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_failed", "整理音乐分类失败，请刷新状态核实")
			return
		}
		writeJSON(w, http.StatusOK, result)
	})(w, r)
}

// settingsTextRepairApply rewrites damaged tags from stored paths.
// It now demands the same confirmation contract as the other maintenance writes: a REPAIR
// token and an idle library. This is intentionally a breaking change for a cached console —
// an old settings.js posts without confirm and gets 400 text_repair_confirmation_required
// instead of silently rewriting rows. The sw CACHE_VERSION bump is what carries the new page.
func (a *API) settingsTextRepairApply(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm string `json:"confirm"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "REPAIR" {
			writeErrorCode(w, http.StatusBadRequest, "text_repair_confirmation_required", "需要 REPAIR 确认才能修复乱码标签")
			return
		}
		if !a.settingsLibraryIdle(w) {
			return
		}
		n, err := a.lib.ApplyTextRepair(r.Context())
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_failed", "修复乱码标签失败")
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"updated": n})
	})(w, r)
}

// settingsDupDirsPreview lists the folders the last rebuild found holding the same recordings
// again — an album that lives on the NAS and inside a netdisk archive, or one 分卷 mirrored into
// another volume of the same netdisk. Read-only: nothing is decided here.
func (a *API) settingsDupDirsPreview(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		review, err := a.lib.ListDupDirs(r.Context(), 0)
		if err != nil {
			writeErrorCode(w, http.StatusInternalServerError, "maintenance_status_failed", "读取重复目录清单失败")
			return
		}
		writeJSON(w, http.StatusOK, review)
	})(w, r)
}

// settingsDupDirsExclude appends the chosen folders to each source's 忽略目录 list. It writes no
// other setting, touches no file on the netdisk or the NAS, and is undone by editing that field
// back; the folders' index rows leave on the next incremental scan of that source, which is why
// the console starts one after this answer.
//
// Unlike the tag repair and the album regrouping, this write does not demand an idle library: it
// changes nothing about the rows already indexed, so it cannot interrupt a playing queue or
// collide with a walk reading the old list — a scan that is already running simply applies the
// exclusion at its next directory.
func (a *API) settingsDupDirsExclude(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm      string                    `json:"confirm"`
			PreviewToken string                    `json:"preview_token"`
			Items        []library.DupDirSelection `json:"items"`
		}
		// An item is a source id plus a folder path out of a deep archive tree, so the body cap
		// is far above the 4 KB the other maintenance calls use — and still bounded, because the
		// service refuses a batch larger than the exclusion list's own entry cap.
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 1048576), &req); err != nil || req.Confirm != "EXCLUDE" {
			writeErrorCode(w, http.StatusBadRequest, "dup_dirs_confirmation_required", "需要 EXCLUDE 确认和所选目录清单才能排除重复目录")
			return
		}
		result, err := a.lib.ExcludeDupDirs(r.Context(), req.PreviewToken, req.Items)
		if err != nil {
			writeDupDirsFailure(w, err, "maintenance_failed")
			return
		}
		writeJSON(w, http.StatusOK, result)
	})(w, r)
}

// settingsDupDirsDismiss marks the chosen folders as deliberately kept, or undoes that mark. It
// changes the review list only: no index row and no exclusion entry moves.
func (a *API) settingsDupDirsDismiss(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "曲库不可用")
			return
		}
		var req struct {
			Confirm      string                    `json:"confirm"`
			PreviewToken string                    `json:"preview_token"`
			Undo         bool                      `json:"undo"`
			Items        []library.DupDirSelection `json:"items"`
		}
		if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 1048576), &req); err != nil || req.Confirm != "DISMISS" {
			writeErrorCode(w, http.StatusBadRequest, "dup_dirs_confirmation_required", "需要 DISMISS 确认和所选目录清单才能标记重复目录")
			return
		}
		changed, err := a.lib.DismissDupDirs(r.Context(), req.PreviewToken, req.Items, req.Undo)
		if err != nil {
			writeDupDirsFailure(w, err, "maintenance_failed")
			return
		}
		// The count means folders restored when the call undid a mark, and folders set aside
		// otherwise; the console knows which button was pressed and labels it accordingly.
		writeJSON(w, http.StatusOK, struct {
			Changed int  `json:"changed"`
			Undo    bool `json:"undo"`
		}{Changed: changed, Undo: req.Undo})
	})(w, r)
}

// dupDirsFailureStatus picks the status the console already knows how to say: a list that moved
// under the operator is a conflict to re-read, a refused selection or an exclusion list that
// cannot carry one of the folders is a client mistake, and anything else is a server failure.
func dupDirsFailureStatus(err error) int {
	switch {
	case errors.Is(err, library.ErrDupDirsPreviewMismatch):
		return http.StatusConflict
	case errors.Is(err, library.ErrDupDirsSelection), errors.Is(err, library.ErrIgnoreDirs):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// writeDupDirsFailure answers a refused review write. The dictionary line for the code says what
// kind of mistake this is, but the operator needs the sentence the library produced — which
// source, which folder, and which limit it hit — so the error text goes out as the diagnostic
// detail as well as the message. Without it an oversized exclusion list reads back as
// "not an absolute path, no ..", which is not what was refused.
func writeDupDirsFailure(w http.ResponseWriter, err error, fallback string) {
	writeServiceErrorDetail(w, dupDirsFailureStatus(err), err, err.Error(), fallback)
}
