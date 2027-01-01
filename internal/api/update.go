package api

import (
	"errors"
	"net/http"
	"strings"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
	"hifihub/server/internal/update"
)

// updateStatus reports the server self-update state and the fleet policy. The
// console polls this alongside /update/fleet to render the convergence panel.
// The follow block is the resolved upgrade policy — what the administrator chose,
// what the update loop is therefore allowed to do, and how long a new release is
// still inside its waiting room.
func (a *API) updateStatus(w http.ResponseWriter, _ *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server": a.upd.ServerStatus(),
		"policy": a.upd.Policy(),
		// The release source: which channel document the instance reads, whether it
		// verified against the built-in publication key, and when that last happened.
		"manifest": a.upd.ManifestStatus(),
		"follow": a.upd.Follow(),
	})
}

// updateFollowSet records the one-time policy choice: auto-follow the feed, be
// told and wait, or stay on this version. Soaking hours are optional so the
// console can change the mode without silently resetting the window.
func (a *API) updateFollowSet(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	var body struct {
		Mode      string `json:"mode"`
		SoakHours *int   `json:"soak_hours"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	v, err := a.upd.SetFollow(strings.TrimSpace(body.Mode), body.SoakHours)
	if err != nil {
		writeServiceError(w, http.StatusBadRequest, err, "update_follow_invalid")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// updateFollowFreeze parks or resumes the automatic half of the policy. The choice
// itself is kept, so resuming needs no reconfiguration.
func (a *API) updateFollowFreeze(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	var body struct {
		Frozen bool `json:"frozen"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.SetFollowFrozen(body.Frozen))
}

// updateFollowRetry is the overview's one click after a stalled upgrade: it clears
// the release the unattended apply gave up on, returns the terminals that hit their
// attempt ceiling to the queue, and runs the pass the policy would have run.
func (a *API) updateFollowRetry(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	v, retried, err := a.upd.RetryFollow(r.Context())
	// A failed attempt is still an answer: the card has to show what the policy now is
	// and how many terminals went back to the queue, so the outcome rides along as a
	// field rather than replacing the body.
	writeJSON(w, http.StatusOK, map[string]any{
		"follow":        v,
		"retried_nodes": retried,
		"error":         errorText(err),
	})
}

// errorText renders a nil error as the empty string so JSON callers get a stable field.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// updateCheck polls the release feed now. The returned state encodes the outcome
// (idle/offline/failed), so an unreachable feed is a 200 with state=offline.
func (a *API) updateCheck(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	st, _ := a.upd.Check(r.Context())
	writeJSON(w, http.StatusOK, st)
}

// updateApply starts the server self-upgrade as a background job. The gates
// (feed unreachable, up to date, play gate, one run in flight) answer on this
// request; the download, verification, swap and restart run detached, so a
// browser tab timing out or closing can no longer cancel a verified upgrade.
// 202 carries the "applying" state; the console polls /update/status for
// progress. A busy fleet still yields 409 and the poller retries when idle.
func (a *API) updateApply(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	st, err := a.upd.StartApply(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, update.ErrBusy):
			writeServiceError(w, http.StatusConflict, err)
		case errors.Is(err, update.ErrApplyInFlight):
			writeErrorCode(w, http.StatusConflict, "update_apply_in_flight", err.Error())
		default:
			writeServiceError(w, http.StatusBadRequest, err, "update_apply_failed")
		}
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

// updateAuto toggles unattended self-upgrade.
func (a *API) updateAuto(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	var body struct {
		AutoApply bool `json:"auto_apply"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.SetAutoApply(body.AutoApply))
}

// updateFleet returns the terminal convergence snapshot without issuing commands.
func (a *API) updateFleet(w http.ResponseWriter, _ *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.FleetStatus())
}

// settingsMaintenanceVersions is the maintenance card's one read: it aggregates
// the self-update state, the release source's verification line, the dry fleet
// snapshot and the Android APK gap. Nothing here reaches the network — the card's
// "check now" button posts /update/check, so exactly one route may poll the feed.
func (a *API) settingsMaintenanceVersions(w http.ResponseWriter, _ *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.VersionCheck())
}

// settingsScrubPreview answers the staged-cleanup card: per-item counts and bytes
// plus the token that binds the deletion to what the operator was shown. It only
// walks the three whitelisted directories, so it is safe to poll like any other
// maintenance preview.
func (a *API) settingsScrubPreview(w http.ResponseWriter, _ *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.ScrubPreview())
}

// settingsScrub executes the checked items. The playback gate keeps the pass away
// from a server mid-stream, the SCRUB word and the preview token together form
// the confirmation contract, and a tree that moved since the preview is rejected
// outright rather than deleting under a stale report.
func (a *API) settingsScrub(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	var req struct {
		Confirm      string   `json:"confirm"`
		PreviewToken string   `json:"preview_token"`
		Items        []string `json:"items"`
	}
	if err := decodeSettingsJSON(http.MaxBytesReader(w, r.Body, 4096), &req); err != nil || req.Confirm != "SCRUB" || req.PreviewToken == "" || len(req.Items) == 0 {
		writeErrorCode(w, http.StatusBadRequest, "scrub_confirmation_required", "需要 SCRUB 确认、有效预览和至少一个清理项")
		return
	}
	if !a.settingsLibraryIdle(w) {
		return
	}
	report, err := a.upd.Scrub(req.Items, req.PreviewToken)
	if err != nil {
		switch {
		case errors.Is(err, update.ErrScrubItems):
			writeErrorCode(w, http.StatusBadRequest, "scrub_item_invalid", "清理项不在允许范围内")
		case errors.Is(err, update.ErrScrubActive):
			writeErrorCode(w, http.StatusConflict, "scrub_upgrade_active", "服务端自升级正在进行中，请稍后重新预览")
		case errors.Is(err, update.ErrScrubPreviewMismatch):
			writeErrorCode(w, http.StatusConflict, "scrub_preview_mismatch", "清理前目录内容有变，未删除任何文件；请重新预览")
		default:
			writeErrorCode(w, http.StatusInternalServerError, "scrub_failed", "暂存清理失败，请刷新状态核实")
		}
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// updateFleetPolicy validates and persists the convergence policy.
func (a *API) updateFleetPolicy(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	var body domain.FleetUpdatePolicy
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	p, err := a.upd.SetPolicy(body)
	if err != nil {
		writeServiceError(w, http.StatusBadRequest, err, "update_policy_invalid")
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// updateFleetConverge forces one immediate convergence pass.
func (a *API) updateFleetConverge(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, a.upd.Converge(r.Context()))
}

// nodeUpgrade issues one direct agent upgrade for a terminal, independent of
// the ring policy. Play protection and package availability are enforced by the
// update service.
func (a *API) nodeUpgrade(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	st, err := a.upd.UpgradeNode(r.Context(), r.PathValue("id"))
	if err != nil {
		status := http.StatusConflict
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, update.ErrUpgradeUnavailable):
			status = http.StatusServiceUnavailable
		case errors.Is(err, update.ErrNodeOffline), errors.Is(err, update.ErrNodeUnauthorized),
			errors.Is(err, update.ErrNodeArchUnsupported), errors.Is(err, update.ErrNodePackageMissing),
			errors.Is(err, update.ErrNodePlaying), errors.Is(err, update.ErrUpgradeInFlight),
			errors.Is(err, update.ErrNodeAlreadyConverged):
			status = http.StatusConflict
		default:
			status = http.StatusBadRequest
		}
		writeErrorCode(w, status, "node_upgrade_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// updateFleetRetry clears a suspended terminal's failure counter.
func (a *API) updateFleetRetry(w http.ResponseWriter, r *http.Request) {
	if a.upd == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "update_unavailable", "更新服务未启用")
		return
	}
	if err := a.upd.RetryNode(r.PathValue("id")); err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
