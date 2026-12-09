package api

import (
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
)

// registerSettingsAllowedRootsRoutes adds the GET/PATCH endpoints for the local
// music source whitelist. The list controls which server-side directories the
// directory browser will offer when adding a local source.
func (a *API) registerSettingsAllowedRootsRoutes() {
	a.adminScope("GET /api/v1/settings/allowed-roots", a.getAllowedRoots)
	a.adminScope("PATCH /api/v1/settings/allowed-roots", a.updateAllowedRoots)
}

// initializeAllowedRoots restores the stored whitelist over the environment defaults.
// A database without the row, or with a row this build cannot parse, leaves the
// boot values in place: the environment stays the documented last word.
func (a *API) initializeAllowedRoots() {
	if a.lib == nil {
		return
	}
	roots, stored, err := a.lib.GetStoredAllowedRoots()
	if err != nil {
		slog.Warn("stored allowed roots unreadable, using the process environment", "err", err)
		return
	}
	if stored {
		a.lib.SetAllowedRoots(roots)
	}
}

type allowedRootsResponse struct {
	Roots   []string `json:"roots"`
	Stored  bool     `json:"stored"`
	EnvOnly bool     `json:"env_only"`
}

func (a *API) getAllowedRoots(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	roots, stored, err := a.lib.GetStoredAllowedRoots()
	if err != nil {
		slog.Warn("stored allowed roots unreadable", "err", err)
		roots = a.lib.AllowedRoots()
	}
	writeJSON(w, http.StatusOK, allowedRootsResponse{
		Roots:   roots,
		Stored:  stored,
		EnvOnly: !stored && len(roots) > 0,
	})
}

func (a *API) updateAllowedRoots(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		if a.lib == nil {
			writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
			return
		}
		var req struct {
			Roots []string `json:"roots"`
		}
		if err := decode(r, &req); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "allowed_roots_invalid", "请求体不是合法的 JSON 对象")
			return
		}
		// Normalise and validate: every entry must be an absolute path.
		cleaned := make([]string, 0, len(req.Roots))
		for _, r := range req.Roots {
			r = strings.TrimSpace(r)
			if r == "" {
				continue
			}
			if !filepath.IsAbs(r) {
				writeErrorCode(w, http.StatusBadRequest, "allowed_roots_not_absolute", "每个路径必须是绝对路径："+r)
				return
			}
			cleaned = append(cleaned, filepath.Clean(r))
		}
		if err := a.lib.UpdateStoredAllowedRoots(cleaned); err != nil {
			slog.Warn("failed to save allowed roots", "err", err)
			writeErrorCode(w, http.StatusServiceUnavailable, "allowed_roots_save_failed", "无法保存白名单设置")
			return
		}
		stored := len(cleaned) > 0
		writeJSON(w, http.StatusOK, allowedRootsResponse{
			Roots:   cleaned,
			Stored:  stored,
			EnvOnly: false,
		})
	})(w, r)
}
