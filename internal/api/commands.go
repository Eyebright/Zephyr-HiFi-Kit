package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/commands"
	"hifihub/server/internal/domain"
)

func (a *API) createCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Type   string               `json:"type"`
		Params domain.CommandParams `json:"params"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	// The host's read-only checks are measured here rather than queued, because there is
	// no agent on this machine to fetch the row. Everything else keeps the agent meaning,
	// including the refusal of a command that would change the system.
	if a.hostCommand(w, r, r.PathValue("id"), body.Type) {
		return
	}
	c, err := a.cmds.Create(r.PathValue("id"), body.Type, body.Params)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeErrorCode(w, http.StatusNotFound, "node_not_found", "终端不存在")
			return
		}
		if commands.IsPlaying(err) {
			writeServiceError(w, http.StatusConflict, err)
			return
		}
		writeServiceError(w, http.StatusBadRequest, err, "command_invalid")
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (a *API) listCommands(w http.ResponseWriter, r *http.Request) {
	if _, present := r.Header["X-Node-Secret"]; !present && a.administrator(r) {
		if !a.settingsRequestAllowed(w, r, false) {
			return
		}
	} else if !a.authenticateNode(w, r, r.PathValue("id")) {
		return
	}
	cs, err := a.cmds.List(r.PathValue("id"), r.URL.Query().Get("status"))
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

func (a *API) commandResult(w http.ResponseWriter, r *http.Request) {
	command, err := a.cmds.Get(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeErrorCode(w, http.StatusNotFound, "command_not_found", "命令不存在")
		} else {
			fail(w, err)
		}
		return
	}
	if !a.authenticateNode(w, r, command.NodeID) {
		return
	}
	var body struct {
		Status string          `json:"status"`
		Log    string          `json:"log"`
		Data   json.RawMessage `json:"data"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	c, err := a.cmds.Result(r.PathValue("id"), body.Status, body.Log, body.Data)
	if err != nil {
		switch {
		case errors.Is(err, catalog.ErrNotFound):
			writeErrorCode(w, http.StatusNotFound, "command_not_found", "命令不存在")
		case c.Status == "done":
			writeServiceError(w, http.StatusConflict, err, "command_result_conflict")
		default:
			writeServiceError(w, http.StatusBadRequest, err, "command_invalid")
		}
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *API) nodeOSUpdates(w http.ResponseWriter, r *http.Request) {
	st, err := a.cmds.OSUpdates(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *API) nodeNetDiag(w http.ResponseWriter, r *http.Request) {
	st, err := a.cmds.NetDiag(r.PathValue("id"))
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}
