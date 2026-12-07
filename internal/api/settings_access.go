package api

import (
	"log/slog"
	"net/http"
	"sync/atomic"

	"hifihub/server/internal/config"
	"hifihub/server/internal/library"
)

// accessLive is the running state of the gates the console calls 服务端访问方式.
// Each one used to be a boot-time environment switch, which made the card a report
// rather than a control; the guards now read these atomics on every request, so a
// change lands without a restart and without a lock the request path already holds.
type accessLive struct {
	// playPairing: playback from another machine needs an approved grant.
	playPairing atomic.Bool
	// adminHTTP: the management tier answers cleartext requests from private
	// addresses. Off means HTTPS or a connection to the host itself, nothing else.
	adminHTTP atomic.Bool
	// redirect: browser navigations on the cleartext port hop to the TLS listener.
	redirect atomic.Bool
}

func (v *accessLive) seed(cfg config.Config) {
	v.playPairing.Store(cfg.PlayPairing)
	v.adminHTTP.Store(cfg.AdminAllowHTTP)
	v.redirect.Store(cfg.RedirectHTTPS)
}

func (v *accessLive) snapshot() library.AccessFlags {
	return library.AccessFlags{
		PlayPairing: v.playPairing.Load(),
		AdminHTTP:   v.adminHTTP.Load(),
		Redirect:    v.redirect.Load(),
	}
}

func (v *accessLive) apply(f library.AccessFlags) {
	v.playPairing.Store(f.PlayPairing)
	v.adminHTTP.Store(f.AdminHTTP)
	v.redirect.Store(f.Redirect)
}

// initializeAccessFlags restores the stored triple over the environment defaults.
// A database without the row, or with a row this build cannot parse, leaves the
// boot values in place: the environment stays the documented last word.
func (a *API) initializeAccessFlags() {
	if a.lib == nil || a.admin == nil {
		return
	}
	flags, stored, err := a.lib.GetAccessFlags()
	if err != nil {
		slog.Warn("stored access settings unreadable, using the process environment", "err", err)
		return
	}
	if stored {
		a.admin.access.apply(flags)
	}
}

func (a *API) accessSnapshot() library.AccessFlags {
	if a == nil || a.admin == nil {
		return library.AccessFlags{}
	}
	return a.admin.access.snapshot()
}

// pairingRequired is the playback gate: with it on, only an approved grant or an
// administrator session reaches the play tier from another machine.
func (a *API) pairingRequired() bool { return a.accessSnapshot().PlayPairing }

// HTTPSRedirectEnabled tells the cleartext listener whether browser navigations
// should hop to TLS right now. The middleware keeps its own checks on top of this,
// so switching it on with no usable TLS listener cannot strand a browser.
func (a *API) HTTPSRedirectEnabled() bool { return a.accessSnapshot().Redirect }

// httpsRedirectAvailable is the precondition the switch needs: an HTTPS listener
// this process actually serves. Without it a redirect is a hop to a closed port,
// which is worse than staying in the clear, so the console gets a refusal instead.
func (a *API) httpsRedirectAvailable() bool {
	return a.cfg.HTTPSEnabled && a.consoleCertificate() != nil
}

type settingsAccessResponse struct {
	PlayPairing bool `json:"play_pairing"`
	AdminHTTP   bool `json:"admin_http"`
	Redirect    bool `json:"redirect_https"`
	// HTTPSEnabled reports whether a redirect could work at all, so the card can
	// explain a refused change instead of failing silently.
	HTTPSEnabled bool `json:"https_enabled"`
	// Stored says the running values came from the database rather than the
	// environment; an operator who set them with environment variables needs to
	// know a stored row now wins across restarts.
	Stored bool `json:"stored"`
}

func (a *API) registerSettingsAccessRoutes() {
	a.adminScope("GET /api/v1/settings/access", a.getSettingsAccess)
	a.adminScope("PATCH /api/v1/settings/access", a.updateSettingsAccess)
}

func (a *API) getSettingsAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, a.settingsAccessResponse())
}

func (a *API) settingsAccessResponse() settingsAccessResponse {
	f := a.accessSnapshot()
	stored := false
	if a.lib != nil {
		_, present, err := a.lib.GetAccessFlags()
		if err != nil {
			slog.Warn("stored access settings unreadable", "err", err)
		}
		stored = present
	}
	return settingsAccessResponse{
		PlayPairing:  f.PlayPairing,
		AdminHTTP:    f.AdminHTTP,
		Redirect:     f.Redirect,
		HTTPSEnabled: a.httpsRedirectAvailable(),
		Stored:       stored,
	}
}

func (a *API) updateSettingsAccess(w http.ResponseWriter, r *http.Request) {
	a.requireSettingsAdmin(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			PlayPairing *bool `json:"play_pairing"`
			AdminHTTP   *bool `json:"admin_http"`
			Redirect    *bool `json:"redirect_https"`
		}
		if err := decode(r, &req); err != nil {
			writeErrorCode(w, http.StatusBadRequest, "settings_access_invalid", "请求体不是合法的 JSON 对象")
			return
		}
		if req.PlayPairing == nil && req.AdminHTTP == nil && req.Redirect == nil {
			writeErrorCode(w, http.StatusBadRequest, "settings_access_required", "需要 play_pairing、admin_http 或 redirect_https 中的一项")
			return
		}
		next := a.accessSnapshot()
		if req.PlayPairing != nil {
			next.PlayPairing = *req.PlayPairing
		}
		if req.AdminHTTP != nil {
			next.AdminHTTP = *req.AdminHTTP
		}
		if req.Redirect != nil {
			// Sending a browser to a port that refuses connections is worse than
			// staying in the clear, so the redirect only opens over a live listener.
			if *req.Redirect && !a.httpsRedirectAvailable() {
				writeErrorCode(w, http.StatusConflict, "settings_access_redirect_unavailable", "本机未监听 HTTPS，无法开启强制跳转")
				return
			}
			next.Redirect = *req.Redirect
		}
		if a.lib != nil {
			if _, err := a.lib.UpdateAccessFlags(next); err != nil {
				writeErrorCode(w, http.StatusServiceUnavailable, "settings_access_save_failed", "无法保存访问方式设置")
				return
			}
		}
		a.admin.access.apply(next)
		writeJSON(w, http.StatusOK, a.settingsAccessResponse())
	})(w, r)
}
