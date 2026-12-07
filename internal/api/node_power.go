// Host and terminal power control. The verbs are capabilities, not configuration:
// they are read from the live ZAT endpoint, so a machine that is offline, or an
// agent that predates HOST_ACTION, simply reports none and the console shows no
// buttons. The server's own machine and a remote terminal take the same route
// because the endpoint behind the node id is the thing being asked either way.
package api

import (
	"errors"
	"log/slog"
	"net/http"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/zatserver"
)

// nodePowerActions answers GET /api/v1/nodes/{id}/power.
func (a *API) nodePowerActions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := a.nodes.Get(id); err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	actions := []string{}
	if a.zat != nil {
		if got := a.zat.PowerActions(id); got != nil {
			actions = got
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": actions})
}

// nodePower answers POST /api/v1/nodes/{id}/power with {"action":"reboot"}.
func (a *API) nodePower(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Action string `json:"action"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	if _, err := a.nodes.Get(id); err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "power_unavailable", "电源控制未启用")
		return
	}
	err := a.zat.Power(id, body.Action)
	a.logPower(r, id, body.Action, err)
	if err != nil {
		switch {
		case errors.Is(err, zatserver.ErrPowerUnknown):
			writeServiceError(w, http.StatusBadRequest, err)
		case errors.Is(err, zatserver.ErrNotConnected), errors.Is(err, zatserver.ErrPowerUnsupported):
			// Both mean "that machine cannot do this right now", so the console can
			// re-read the capabilities instead of treating it as a bad request.
			writeServiceError(w, http.StatusConflict, err)
		default:
			fail(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "node_id": id, "action": body.Action})
}

// logPower records which verb was asked of which machine. The route itself is
// audited by the middleware, but it never sees the request body, and reboot,
// shutdown and suspend differ enough that the row alone is not enough to
// reconstruct what happened afterwards.
func (a *API) logPower(r *http.Request, nodeID, action string, err error) {
	result := "ok"
	detail := "action=" + action
	if err != nil {
		result = "err"
		detail += " err=" + err.Error()
	}
	slog.Info("node power action", "node_id", nodeID, "action", action, "result", result)
	if a.aud == nil {
		return
	}
	if werr := a.aud.Write(domain.Audit{
		Actor: "admin", IP: clientIP(r), Action: "node_power", Target: nodeID,
		Result: result, Detail: detail,
	}); werr != nil {
		slog.Warn("node power audit failed", "err", werr)
	}
}
