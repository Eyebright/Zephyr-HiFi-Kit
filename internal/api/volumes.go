package api

import (
	"errors"
	"net/http"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/library"
)

// --- USB volume discovery confirmation ---
//
// A newly plugged volume never mounts or scans by itself: the watcher files a
// pending discovery and these routes are the only way an operator turns it into
// a music source. Ignoring remembers the volume by UUID so replugs stay silent;
// unignoring puts the card back.

// listDiscoveredVolumes answers with the pending and ignored discovery rows,
// each carrying the metadata the confirmation card shows.
func (a *API) listDiscoveredVolumes(w http.ResponseWriter, _ *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	ds, err := a.lib.ListDiscoveredVolumes()
	if err != nil {
		fail(w, err)
		return
	}
	pending := []library.DiscoveredVolume{}
	ignored := []library.DiscoveredVolume{}
	for _, d := range ds {
		if d.State == library.DiscoveryIgnored {
			ignored = append(ignored, d)
		} else {
			pending = append(pending, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pending": pending, "ignored": ignored})
}

// mountDiscoveredVolume registers the confirmed volume as a music source and
// starts its first scan. 200 returns the created (or reused) source row.
func (a *API) mountDiscoveredVolume(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	src, err := a.lib.ConfirmDiscoveredVolume(r.PathValue("uuid"))
	if err != nil {
		switch {
		case errors.Is(err, library.ErrVolumeIgnored):
			writeErrorCode(w, http.StatusConflict, "volume_ignored", err.Error())
		case errors.Is(err, catalog.ErrNotFound):
			writeErrorCode(w, http.StatusNotFound, "volume_discovery_not_found", "没有该 U 盘的待确认记录")
		default:
			fail(w, err, "volume_mount_failed")
		}
		return
	}
	writeJSON(w, http.StatusOK, src)
}

func (a *API) ignoreDiscoveredVolume(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	if err := a.lib.IgnoreDiscoveredVolume(r.PathValue("uuid")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) unignoreDiscoveredVolume(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	if err := a.lib.UnignoreDiscoveredVolume(r.PathValue("uuid")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
