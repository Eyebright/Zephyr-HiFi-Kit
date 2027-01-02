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
	// Unit is the draft's granularity, "track" (default) or "album". An album draft
	// previews whole records and a confirm queues each one in full.
	Unit string `json:"unit"`
	// Batch is how many rows one draft shows and one fill tops up to; absent means the
	// engine default. It rides the same body because start, draft and retune all speak it.
	Batch *int `json:"batch"`
}

func radioBatchArg(v *int) int {
	if v == nil {
		return 0
	}
	return *v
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
	}, novelty, radioBatchArg(body.Batch))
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
	}, novelty, radioBatchArg(body.Batch))
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"radio": sess})
}

// draftRadio previews one batch without touching the queue, which is what the home card's
// 随意听 tab asks for before the listener agrees to hear it. It answers with the rows alone;
// the panel also picks them up from the queue poll it already runs, so a reload or a second
// tab shows the same batch.
func (a *API) draftRadio(w http.ResponseWriter, r *http.Request) {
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
	unit, rows, albums, err := a.zat.RadioDraft(r.Context(), r.PathValue("id"), body.DeviceKey, body.TrackID, zatserver.RadioScope{
		SourceID: body.SourceID, Artist: body.Artist, Album: body.Album, Genre: body.Genre, Narrow: body.Narrow,
	}, novelty, body.Unit, radioBatchArg(body.Batch))
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draftReply{Draft: rows, DraftUnit: unit, DraftAlbums: albums})
}

// draftReply mirrors the radio block the queue poll carries for a drafted batch, so the
// console stores one shape no matter which way it learned about the batch.
type draftReply struct {
	Draft     []zatserver.QueueTrack `json:"draft"`
	DraftUnit string                 `json:"draft_unit,omitempty"`
	// DraftAlbums names the batch when it was cut album-granular; Draft stays empty then.
	DraftAlbums []zatserver.DraftAlbum `json:"draft_albums,omitempty"`
}

// commitRadio queues the drafted batch and opens the session behind it, so the tail keeps
// filling after the confirmed rows. It answers exactly like radio/start, because from here the
// two are the same thing: a live session and a queue the console re-reads.
func (a *API) commitRadio(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body radioStartBody
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	sess, q, err := a.zat.RadioCommit(r.Context(), r.PathValue("id"), body.DeviceKey)
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"radio": sess, "queue": a.radioQueueView(q)})
}

// radioBlockBody is the preview's row-level veto: the refused ids — an album card sends its whole
// id list, which the console already holds — and the undo flag for taking a veto back.
type radioBlockBody struct {
	DeviceKey string   `json:"device_key"`
	TrackIDs  []string `json:"track_ids"`
	Undo      bool     `json:"undo"`
}

// blockRadio lands the row-level 「不再推荐」 on the candidate pool: the veto stands across batches,
// and with a preview live the refused rows leave it and the same face backfills the batch. It
// answers exactly like radio/draft, so the panel stores one shape whichever way the batch moved.
func (a *API) blockRadio(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body radioBlockBody
	if err := decode(r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	// The cap is the veto list's own ceiling; one press is a batch at most, and anything beyond
	// that reads as a caller that lost track of what it was sending.
	if len(body.TrackIDs) == 0 || len(body.TrackIDs) > zatserver.RadioBlockMax() {
		writeErr(w, http.StatusBadRequest, "bad_tracks", "一次处理的曲目数须在 1 到整张否决名单的容量之间", "")
		return
	}
	unit, rows, albums, err := a.zat.RadioBlock(r.PathValue("id"), body.DeviceKey, body.TrackIDs, body.Undo)
	if err != nil {
		radioFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draftReply{Draft: rows, DraftUnit: unit, DraftAlbums: albums})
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
	draft, unit, albums := a.zat.RadioDraftRows(q.DeviceKey)
	if sess == nil && len(draft) == 0 && len(albums) == 0 {
		return q
	}
	view := radioQueueView{QueueState: q}
	view.Radio = &zatserver.RadioStatus{
		Active:      sess != nil,
		QueueLen:    len(q.Tracks),
		Tail:        max(len(q.Tracks)-q.Position-1, 0),
		Draft:       draft,
		DraftUnit:   unit,
		DraftAlbums: albums,
	}
	if sess == nil {
		return view
	}
	view.Radio.Session = sess
	if reasons := a.zat.RadioReasons(q.DeviceKey); len(reasons) > 0 {
		// A copy: the queue state belongs to the service layer and the handler has no
		// business writing presentation fields onto it.
		tracks := append([]zatserver.QueueTrack(nil), q.Tracks...)
		for i := range tracks {
			tracks[i].Reason = reasons[tracks[i].TrackID]
		}
		view.QueueState.Tracks = tracks
	}
	return view
}

// radioFail keeps the queue-control mapping shared with the other playback verbs and
// adds the cases only radio has: a pool with nothing left to serve, and a preview that is
// either gone or pointless because the device is already being served.
func radioFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, zatserver.ErrRadioEmpty):
		writeServiceError(w, http.StatusConflict, err, "radio_no_candidate")
	case errors.Is(err, zatserver.ErrRadioNoDraft):
		writeServiceError(w, http.StatusConflict, err, "radio_no_draft")
	default:
		zatControlFail(w, err)
	}
}
