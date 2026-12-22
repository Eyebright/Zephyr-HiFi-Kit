package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/library"
)

// liveIndexRequestTimeout bounds one human-triggered on-demand indexing batch:
// a folder selection walks the cloud listing and probes each unindexed audio
// file, so it needs far more room than a single directory window while still
// keeping a hung gateway from parking the handler forever.
const liveIndexRequestTimeout = 5 * time.Minute

type liveIndexRequest struct {
	SourceID    string   `json:"source_id"`
	Paths       []string `json:"paths"`
	Directories []string `json:"directories"`
}

// indexLibraryLive indexes the selected live-folder audio files and/or folders
// of a Baidu Netdisk source on demand, returning real track IDs for the
// existing queue and playlist pipelines. WebDAV and indexed source kinds keep
// their inert / indexed behaviour and answer 400 live_index_unsupported.
func (a *API) indexLibraryLive(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req liveIndexRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	sourceID := strings.TrimSpace(req.SourceID)
	if sourceID == "" {
		fail(w, errors.New("按需入库需要 source_id"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), liveIndexRequestTimeout)
	defer cancel()
	reply, err := a.lib.IndexLiveTracks(ctx, sourceID, req.Paths, req.Directories)
	if err != nil {
		switch {
		case errors.Is(err, library.ErrLiveIndexUnsupported):
			writeErrorCode(w, http.StatusBadRequest, "live_index_unsupported", err.Error())
		case errors.Is(err, catalog.ErrNotFound):
			fail(w, err)
		case errors.Is(err, library.ErrLibraryBusy):
			fail(w, err)
		default:
			writeRemoteError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, reply)
}
