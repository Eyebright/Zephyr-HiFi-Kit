package api

import (
	"net/http"
	"slices"
	"strings"

	"hifihub/server/internal/bom"
	"hifihub/server/internal/domain"
)

// artifactFormats are the formats a component job can deliver. format=apt has no
// artifact to push and stays on the distro APT channel; ingest accepts the same
// pair (see importlocal.go).
var artifactFormats = []string{"deb", "tar.bz2"}

// createJob queues work for one terminal. Two target shapes are accepted: a
// deployment template (bom_id, optionally pinned to bom_version) or a single
// catalog component (app_id + version), which the server serves as a
// synthesized one-app manifest so the terminal protocol stays identical.
func (a *API) createJob(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeID     string `json:"node_id"`
		BomID      string `json:"bom_id"`
		BomVersion int    `json:"bom_version"`
		AppID      string `json:"app_id"`
		Version    string `json:"version"`
		Kind       string `json:"kind"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.AppID != "" || body.Version != "" {
		bomID, err := a.componentBomID(body.NodeID, body.AppID, body.Version)
		if err != nil {
			fail(w, err, "job_target_invalid")
			return
		}
		body.BomID, body.BomVersion = bomID, 0
	}
	j, err := a.tasks.CreateJob(body.NodeID, body.BomID, body.BomVersion, body.Kind)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, j)
}

// componentBomID turns one catalog pin into the synthesized manifest id,
// refusing the pin early rather than letting the terminal fail at precheck. An
// APT-format version has no artifact to deliver and stays on the apt channel.
func (a *API) componentBomID(nodeID, appID, version string) (string, error) {
	if appID == "" || version == "" {
		return "", invalidInput("job_target_invalid", "app_id and version are both required")
	}
	// The synthesized manifest id holds exactly one separator, so a pin carrying
	// "@" could never be read back by the terminal.
	if strings.Contains(appID, "@") || strings.Contains(version, "@") {
		return "", invalidInput("job_target_invalid", "app_id and version must not contain @")
	}
	n, err := a.nodes.Get(nodeID)
	if err != nil {
		return "", err
	}
	v, err := a.cat.ResolveVersion(appID, version, n.Arch)
	if err != nil {
		return "", err
	}
	if v.Banned || v.Lifecycle == domain.LifecycleRevoked {
		return "", invalidInput("component_version_retired", appID+" "+version+" is banned or revoked")
	}
	if v.Format == "apt" {
		return "", invalidInput("component_artifact_required", appID+" "+version+" installs from the distro APT channel, not from a component job")
	}
	if !slices.Contains(artifactFormats, v.Format) {
		return "", invalidInput("component_artifact_required", appID+" "+version+" has unsupported format "+v.Format)
	}
	return bom.ComponentBomID(appID, version), nil
}

func (a *API) listJobs(w http.ResponseWriter, r *http.Request) {
	js, err := a.tasks.List(r.URL.Query().Get("node_id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, js)
}

func (a *API) getJob(w http.ResponseWriter, r *http.Request) {
	j, err := a.tasks.Get(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *API) advanceJob(w http.ResponseWriter, r *http.Request) {
	j, err := a.tasks.Advance(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *API) reportPhase(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phase  string `json:"phase"`
		State  string `json:"state"`
		Detail string `json:"detail"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	j, err := a.tasks.ReportPhase(r.PathValue("id"), body.Phase, body.State, body.Detail)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (a *API) rollbackComplete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Recovered bool `json:"recovered"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	j, err := a.tasks.CompleteRollback(r.PathValue("id"), body.Recovered)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}
