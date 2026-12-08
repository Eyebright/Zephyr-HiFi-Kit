package api

import (
	"errors"
	"log/slog"
	"net/http"

	"hifihub/server/internal/dsp"
	"hifihub/server/internal/zatserver"
)

// --- per-device DSP / EQ ---

// dspPresets answers the console's dropdown: the reference curves, then whatever the listener
// saved. A preset read never costs the panel its list — if the stored rows cannot be read, the
// built-in curves still answer and the failure is logged.
func (a *API) dspPresets(w http.ResponseWriter, _ *http.Request) {
	if a.zat == nil {
		writeJSON(w, http.StatusOK, dsp.BuiltInViews())
		return
	}
	views, err := a.zat.DSPPresets()
	if err != nil {
		slog.Warn("dsp preset read", "err", err)
		writeJSON(w, http.StatusOK, dsp.BuiltInViews())
		return
	}
	writeJSON(w, http.StatusOK, views)
}

// dspPresetSave keeps the current slider curve under a name. Repeating a name replaces that
// preset, which is what "save" means after another tweak.
func (a *API) dspPresetSave(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var req struct {
		Name   string     `json:"name"`
		Config dsp.Config `json:"config"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	view, err := a.zat.SaveDSPPreset(req.Name, req.Config)
	if err != nil {
		switch {
		case errors.Is(err, dsp.ErrPresetName):
			writeErrorCode(w, http.StatusBadRequest, "dsp_preset_invalid", "预设名称需为 1-40 个字符，且不含控制字符")
		case errors.Is(err, dsp.ErrPresetLimit):
			writeErrorCode(w, http.StatusConflict, "dsp_preset_limit", "保存的预设已达上限，请先删除不再使用的曲线")
		default:
			writeErrorCode(w, http.StatusInternalServerError, "dsp_preset_save_failed", "保存 EQ 预设失败")
		}
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// dspPresetDelete forgets one saved curve. The reference curves stay, and a device that still names
// the deleted preset keeps the gains it was built from.
func (a *API) dspPresetDelete(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	if err := a.zat.DeleteDSPPreset(r.PathValue("id")); err != nil {
		switch {
		case errors.Is(err, dsp.ErrPresetBuiltIn):
			writeErrorCode(w, http.StatusBadRequest, "dsp_preset_readonly", "内置参考曲线不可删除")
		case errors.Is(err, dsp.ErrPresetMissing):
			writeErrorCode(w, http.StatusNotFound, "dsp_preset_not_found", "该预设不存在，可能已被其他会话删除")
		default:
			writeErrorCode(w, http.StatusInternalServerError, "dsp_preset_delete_failed", "删除 EQ 预设失败")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *API) nodeDeviceDSP(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	id := r.PathValue("id")
	cfg, bypass, err := a.zat.DeviceDSP(id, id+"::"+r.PathValue("hw"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		dsp.Config
		Bypass bool `json:"bypass"`
	}{cfg, bypass})
}

func (a *API) setNodeDeviceDSP(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var cfg dsp.Config
	if err := decode(r, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	id := r.PathValue("id")
	if err := a.zat.SetDeviceDSP(id, id+"::"+r.PathValue("hw"), cfg); err != nil {
		if errors.Is(err, zatserver.ErrInvalidDeviceKey) {
			writeServiceError(w, http.StatusBadRequest, err)
			return
		}
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
