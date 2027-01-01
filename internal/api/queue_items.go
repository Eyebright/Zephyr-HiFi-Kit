package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/zatserver"
)

// Single-item queue edits for the console/remote panels. They sit on the same
// playScope tier as the whole-table PUT: a paired phone may tidy its own queue,
// but these are console verbs and are not public like next/prev/jump (terminals
// drive those from their local UI). Both return the stored queue so the caller
// can repaint without a poll round-trip — wrapped in the poll's radio view, since
// a reply without the radio block wipes it from the console cache the same way
// the bare PUT once did (「随意听没了」).

// queueItemFail maps the queue invariants onto the shared wire codes: an empty
// queue and an out-of-range index are the caller's mistake, a device that is not
// there is a conflict or a bad request, exactly like the step endpoints.
func queueItemFail(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, zatserver.ErrQueueEmpty), errors.Is(err, zatserver.ErrQueueIndex):
		writeServiceError(w, http.StatusBadRequest, err)
	case errors.Is(err, zatserver.ErrNotConnected):
		writeServiceError(w, http.StatusConflict, err)
	default:
		return false
	}
	return true
}

// removeQueueItem deletes one queue entry: {"index":N,"device_key":"..."}. When
// the removed row is the current one the server applies the end-of-track step
// semantics (advance to the successor, stop when none or when emptied).
func (a *API) removeQueueItem(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		Index     int    `json:"index"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	q, sessionID, err := a.zat.RemoveQueueItemDevice(r.Context(), r.PathValue("id"), body.Index, body.DeviceKey)
	if err != nil && queueItemFail(w, err) {
		return
	}
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": a.radioQueueView(q), "session_id": sessionID})
}

// moveQueueItem relocates one queue entry: {"from":N,"to":M,"device_key":"..."}.
// The destination is clamped into range; playback is not interrupted and the
// cursor keeps pointing at the same track.
func (a *API) moveQueueItem(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		From      int    `json:"from"`
		To        int    `json:"to"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	q, err := a.zat.MoveQueueItemDevice(r.PathValue("id"), body.From, body.To, body.DeviceKey)
	if err != nil && queueItemFail(w, err) {
		return
	}
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": a.radioQueueView(q)})
}
