package api

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"hifihub/server/internal/domain"
)

func (a *API) listApps(w http.ResponseWriter, _ *http.Request) {
	apps, err := a.cat.ListApps()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apps)
}

// listInstallables is the install wizard's single read: every catalog version a
// terminal could still receive, with its app attached so the console can group
// public components and self-supplied ones without a second round trip.
func (a *API) listInstallables(w http.ResponseWriter, _ *http.Request) {
	items, err := a.cat.ListInstallables()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *API) createApp(w http.ResponseWriter, r *http.Request) {
	var app domain.App
	if err := decode(r, &app); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	app, err := a.cat.CreateApp(app)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

func (a *API) getApp(w http.ResponseWriter, r *http.Request) {
	app, err := a.cat.GetApp(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, app)
}

// updateApp reclassifies how an app is obtained (public vs self-supplied).
func (a *API) updateApp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Origin domain.AppOrigin `json:"origin"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	app, err := a.cat.SetAppOrigin(r.PathValue("id"), body.Origin)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, app)
}

func (a *API) listVersions(w http.ResponseWriter, r *http.Request) {
	vs, err := a.cat.ListVersions(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vs)
}

// addVersion accepts either JSON metadata alone, or multipart/form-data with a
// "meta" JSON field plus an "artifact" file and optional "signature" (.asc).
func (a *API) addVersion(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("id")
	var v domain.AppVersion
	artifactPath, sigPath := "", ""

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_multipart", err.Error(), "")
			return
		}
		if err := jsonUnmarshalString(r.FormValue("meta"), &v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_meta", err.Error(), "")
			return
		}
		file, header, err := r.FormFile("artifact")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "missing_artifact", "multipart field 'artifact' required", "")
			return
		}
		defer file.Close()

		var sig []byte
		if sf, _, err := r.FormFile("signature"); err == nil {
			sig, _ = io.ReadAll(sf)
			sf.Close()
		}
		res, err := a.repo.Put(appID, v.Version, v.Arch, header.Filename, file, sig)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "artifact_rejected", err.Error(), "")
			return
		}
		v.SHA256, v.Size, v.ArtifactPath, v.Signed = res.SHA256, res.Size, res.RelPath, res.Signed
		artifactPath = res.RelPath
		if res.SigPath != "" {
			v.Signature = res.SigPath
			sigPath = res.SigPath
		}
	} else {
		if err := decode(r, &v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
			return
		}
	}

	v.AppID = appID
	v, err := a.cat.AddVersion(v)
	if err != nil {
		a.discardArtifact(artifactPath, sigPath)
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (a *API) discardArtifact(artifactPath, sigPath string) {
	if artifactPath != "" {
		_ = a.repo.Delete(artifactPath)
	}
	if sigPath != "" {
		_ = a.repo.Delete(sigPath)
	}
}

func (a *API) banVersion(w http.ResponseWriter, r *http.Request) {
	v, err := a.cat.GetVersion(r.PathValue("id"), r.PathValue("ver"), r.PathValue("arch"))
	if err != nil {
		fail(w, err)
		return
	}
	var body struct {
		Banned bool `json:"banned"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := a.cat.SetBanned(v.ID, body.Banned); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": v.ID, "banned": body.Banned})
}

func (a *API) lifecycleVersion(w http.ResponseWriter, r *http.Request) {
	v, err := a.cat.GetVersion(r.PathValue("id"), r.PathValue("ver"), r.PathValue("arch"))
	if err != nil {
		fail(w, err)
		return
	}
	var body struct {
		Lifecycle string `json:"lifecycle"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := a.cat.SetLifecycle(v.ID, body.Lifecycle); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": v.ID, "lifecycle": body.Lifecycle})
}

// deleteVersion retires an artifact registration for good: the row goes and so do
// the stored package and its signature. A version that a published BOM still pins,
// or that some terminal reports as installed, is refused with 409 so the
// administrator detaches it first instead of breaking a running node.
func (a *API) deleteVersion(w http.ResponseWriter, r *http.Request) {
	appID, version, arch := r.PathValue("id"), r.PathValue("ver"), r.PathValue("arch")
	v, err := a.cat.GetVersion(appID, version, arch)
	if err != nil {
		fail(w, err)
		return
	}
	blockers, err := a.cat.VersionBlockers(appID, version)
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err, "catalog_unavailable")
		return
	}
	if len(blockers) > 0 {
		names := make([]string, 0, len(blockers))
		for _, b := range blockers {
			if b.Kind == "bom" {
				names = append(names, "BOM "+b.ID)
			} else {
				names = append(names, "终端 "+b.ID)
			}
		}
		writeErr(w, http.StatusConflict, "apps_version_in_use",
			fmt.Sprintf("该版本仍被 %s 引用，请先解除引用再删除。", strings.Join(names, "、")), strings.Join(names, ", "))
		return
	}
	if err := a.cat.DeleteVersion(v.ID); err != nil {
		fail(w, err)
		return
	}
	a.discardArtifact(v.ArtifactPath, v.Signature)
	writeJSON(w, http.StatusOK, map[string]any{"id": v.ID, "deleted": true})
}
