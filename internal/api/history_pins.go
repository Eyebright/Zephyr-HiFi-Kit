package api

import (
	"net/http"
	"strings"
)

// setHistoryPin shortlists (or releases) one track in the recent-listening
// drill. It rides the play tier exactly like GET /history and POST
// /history/hide: pinning is a listener tidying their own history surface, not
// a server mutation, so a paired phone with a play grant may do it while the
// adminScope tier stays reserved for the destructive whole-table clear
// (DELETE /history). The body shape mirrors hide: one small JSON object, no
// path ids, so the console sends the same credential the hide button uses.
//
// Both directions are idempotent (the store INSERT is ON CONFLICT DO NOTHING
// and the DELETE never reports "was not pinned"), so a double tap or a retried
// request is a plain 200.
func (a *API) setHistoryPin(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var body struct {
		TrackID string `json:"track_id"`
		On      *bool  `json:"on"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.On == nil || strings.TrimSpace(body.TrackID) == "" {
		// Same 400 family as the hide endpoint's ids_required, without
		// minting a dictionary entry a single validation message needs.
		writeErr(w, http.StatusBadRequest, "bad_json", "track_id 与 on 不能为空", "")
		return
	}
	if err := a.lib.SetTrackPin(body.TrackID, *body.On); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinned": *body.On})
}
