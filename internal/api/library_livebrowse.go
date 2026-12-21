package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/library"
)

// browseLibraryLive lists one directory level straight from a cloud music
// source (Baidu Netdisk, WebDAV) without waiting for the scan pipeline: the
// folders view asks for exactly the level the operator opened, so an unscanned
// or half-scanned source is still walkable. Local and SMB sources keep the
// index-backed /library/browse path and get a 400 here.
//
// The endpoint rides the same playScope as /library/browse (a logged-in player
// may read the tree it can already play from), listings are capped to one page
// of at most 1000 raw entries, and a remote failure surfaces through the
// established remote error codes instead of a bare 500.
func (a *API) browseLibraryLive(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	q := r.URL.Query()
	sourceID := strings.TrimSpace(q.Get("source_id"))
	if sourceID == "" {
		fail(w, errors.New("实时目录浏览需要 source_id"))
		return
	}
	offset := 0
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail(w, errors.New("offset 须为不小于 0 的整数"))
			return
		}
		offset = n
	}
	limit := 0
	if v := q.Get("page_size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			fail(w, errors.New("page_size 须为 1–1000 的整数"))
			return
		}
		limit = n
	}
	// One human-triggered remote walk, same budget as the mount browser: a hung
	// gateway must not park the handler.
	ctx, cancel := context.WithTimeout(r.Context(), remoteRequestTimeout)
	defer cancel()
	page, err := a.lib.LiveBrowse(ctx, sourceID, q.Get("directory"), offset, limit, q.Get("refresh") == "1")
	if err != nil {
		switch {
		case errors.Is(err, library.ErrLiveBrowseUnsupported):
			writeErrorCode(w, http.StatusBadRequest, "live_browse_unsupported", err.Error())
		case errors.Is(err, catalog.ErrNotFound):
			fail(w, err)
		default:
			writeRemoteError(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, page)
}
