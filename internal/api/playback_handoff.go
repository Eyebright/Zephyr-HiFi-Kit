package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/zatserver"
)

func (a *API) playbackHandoff(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		SourceDeviceKey string `json:"source_device_key"`
		TargetDeviceKey string `json:"target_device_key"`
		SessionID       string `json:"session_id"`
		AllowReplace    bool   `json:"allow_replace"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.SourceDeviceKey == "" || body.TargetDeviceKey == "" {
		writeErrorCode(w, http.StatusBadRequest, "playback_handoff_invalid", "源和目标播放设备不能为空")
		return
	}
	result, err := a.zat.HandoffPlayback(r.Context(), body.SourceDeviceKey, body.TargetDeviceKey, body.SessionID, body.AllowReplace)
	if err != nil {
		switch {
		case errors.Is(err, zatserver.ErrPlaybackHandoffSession), errors.Is(err, zatserver.ErrPlaybackHandoffTargetBusy), errors.Is(err, zatserver.ErrPlaybackHandoffTargetChanged):
			writeServiceError(w, http.StatusConflict, err)
		case errors.Is(err, zatserver.ErrPlaybackHandoffSameDevice), errors.Is(err, zatserver.ErrPlaybackHandoffEmpty):
			writeServiceError(w, http.StatusBadRequest, err)
		default:
			zatControlFail(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, result)
}
