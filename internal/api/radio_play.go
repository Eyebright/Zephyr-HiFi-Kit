package api

import (
	"errors"
	"io"
	"net/http"

	"hifihub/server/internal/zatserver"
)

// 随意听 (radio) is a server-side queue filler, so the console only ever asks for
// three things: start it, ask whether it is running, stop it. Everything else the
// listener needs — the entries that appeared at the tail — already arrives through
// the existing queue polling, which is why no terminal protocol changed for this.

type radioStartBody struct {
	TrackID   string `json:"track_id"`
	DeviceKey string `json:"device_key"`
	SourceID  string `json:"source_id"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	Genre     string `json:"genre"`
	// Novelty is optional: absent means the middle of the dial, where known tracks
	// still come back but a long-unheard half of the library stops being invisible.
	Novelty *int `json:"novelty"`
}

func (a *API) startRadio(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body radioStartBody
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	novelty := 5
	if body.Novelty != nil {
		novelty = *body.Novelty
	}
	sess, q, err := a.zat.RadioStart(r.Context(), r.PathValue("id"), body.DeviceKey, body.TrackID, zatserver.RadioScope{
		SourceID: body.SourceID, Artist: body.Artist, Album: body.Album, Genre: body.Genre,
	}, novelty)
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"radio": sess, "queue": q})
}

// radioStatus is a poll target, so it stays read-only and cheap: one queue row and a
// copy of the session, no library read.
func (a *API) radioStatus(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	st, err := a.zat.RadioStatus(r.PathValue("id"), r.URL.Query().Get("device_key"))
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *API) stopRadio(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body radioStartBody
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	stopped, err := a.zat.RadioStop(r.PathValue("id"), body.DeviceKey)
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stopped": stopped})
}

// radioFail keeps the queue-control mapping shared with the other playback verbs and
// adds the one case only radio has: a pool with nothing left to serve.
func radioFail(w http.ResponseWriter, err error) {
	if errors.Is(err, zatserver.ErrRadioEmpty) {
		writeServiceError(w, http.StatusConflict, err, "radio_no_candidate")
		return
	}
	zatControlFail(w, err)
}
