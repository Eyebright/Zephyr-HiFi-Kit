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
	// Narrow names the axis to read off the seed track ("source" / "artist" / "album" /
	// "genre" / "library"), which is how the console sends a stored preference: it holds the
	// track id only. Set fields above lose to it when both arrive.
	Narrow string `json:"narrow"`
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
		SourceID: body.SourceID, Artist: body.Artist, Album: body.Album, Genre: body.Genre, Narrow: body.Narrow,
	}, novelty)
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"radio": sess, "queue": a.radioQueueView(q)})
}

// setRadioPrefs retunes the running session's narrowing and novelty dial without dropping
// it, so the entries already served keep their disclosure. The scope fields replace the
// narrowing wholesale, the way the queue write does: a caller that only moves the novelty dial
// resends the scope it wants kept. It answers with the session alone; the console picks the
// updated state up from the queue poll it is already running.
func (a *API) setRadioPrefs(w http.ResponseWriter, r *http.Request) {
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
	sess, err := a.zat.RadioSetPrefs(r.Context(), r.PathValue("id"), body.DeviceKey, zatserver.RadioScope{
		SourceID: body.SourceID, Artist: body.Artist, Album: body.Album, Genre: body.Genre, Narrow: body.Narrow,
	}, novelty)
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"radio": sess})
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

// radioQueueView is the queue response with the radio's two additions: the reason tokens on
// the entries the radio served, and the live session. Both ride the poll the console already
// runs, so the 随意听 state costs no extra request per second, and the fields stay absent for
// every other reader because only this handler fills them.
type radioQueueView struct {
	zatserver.QueueState
	Radio *zatserver.RadioStatus `json:"radio,omitempty"`
}

func (a *API) radioQueueView(q zatserver.QueueState) any {
	sess := a.zat.RadioSnapshot(q.DeviceKey)
	if sess == nil {
		return q
	}
	view := radioQueueView{QueueState: q}
	if reasons := a.zat.RadioReasons(q.DeviceKey); len(reasons) > 0 {
		// A copy: the queue state belongs to the service layer and the handler has no
		// business writing presentation fields onto it.
		tracks := append([]zatserver.QueueTrack(nil), q.Tracks...)
		for i := range tracks {
			tracks[i].Reason = reasons[tracks[i].TrackID]
		}
		view.QueueState.Tracks = tracks
	}
	view.Radio = &zatserver.RadioStatus{
		Active:   true,
		Session:  sess,
		QueueLen: len(q.Tracks),
		Tail:     max(len(q.Tracks)-q.Position-1, 0),
	}
	return view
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
