package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/node"
)

// AirPlay speakers are managed here for the same reason renderers are: nothing pairs with this
// server, so there is no agent handshake that would bring a device in. Discovery registers what it
// can drive, and what makes one usable is the switch on its device row — the same 播放设备管理 entry an
// ALSA card uses, because an AirPlay speaker is an output of the machine running the server rather
// than a node of its own. So this file holds no activation, rename or volume code: those endpoints
// already serve it. What is specific to a speaker is the browse list, the dismissal, the removal, and
// the pairing ceremony a receiver insists on.

// airPlayCandidate is one speaker that answered a browse and has no registry row yet: either it cannot
// be driven, or registering it failed. A drivable speaker is registered by the pass that found it and
// shows up in Devices, switched off.
type airPlayCandidate struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Address    string   `json:"address"`
	Port       int      `json:"port"`
	Model      string   `json:"model,omitempty"`
	AirPlay2   bool     `json:"airplay2"`
	Secured    bool     `json:"secured"`
	Formats    []string `json:"formats"`
	MaxRate    int      `json:"max_rate"`
	Playable   bool     `json:"playable"`
	Reason     string   `json:"reason,omitempty"`
	Discovered int64    `json:"discovered_at"`
	ExpiresAt  int64    `json:"expires_at"`
}

// airPlaySpeakersResponse is the device-management view. `supported` and `reason` together are what
// lets a Windows console explain itself instead of showing a switch that does nothing, and
// last_pass tells an empty list apart from a browse that has not run yet.
type airPlaySpeakersResponse struct {
	Enabled    bool                  `json:"enabled"`
	Supported  bool                  `json:"supported"`
	Reason     string                `json:"reason,omitempty"`
	Detail     string                `json:"detail,omitempty"`
	Version    string                `json:"version,omitempty"`
	LastPass   int64                 `json:"last_pass"`
	Candidates []airPlayCandidate    `json:"candidates"`
	Devices    []node.AirPlaySpeaker `json:"devices"`
}

func (a *API) airPlayService() *airplay.Service {
	if a.zat == nil {
		return nil
	}
	return a.zat.AirPlay()
}

func (a *API) airPlaySpeakers(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	probe := a.zatProbe()
	out := airPlaySpeakersResponse{
		Enabled: a.airPlayService() != nil, Supported: a.airPlaySupported(),
		Reason: probe.Reason, Detail: probe.Detail, Version: probe.Version,
		Candidates: []airPlayCandidate{}, Devices: []node.AirPlaySpeaker{},
	}
	if svc := a.airPlayService(); svc != nil {
		out.LastPass = svc.LastPass()
		for _, sp := range svc.List() {
			out.Candidates = append(out.Candidates, airPlayCandidateView(sp))
		}
	}
	if a.zat == nil || a.nodes == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	list, err := a.zat.AirPlaySpeakers()
	if err != nil {
		fail(w, err, "airplay_list_failed")
		return
	}
	if list != nil {
		out.Devices = list
	}
	writeJSON(w, http.StatusOK, out)
}

// zatProbe reads the sidecar verdict, answering "no AirPlay on this build" for a server that
// never got the feature wired up rather than an empty probe that would read as usable.
func (a *API) zatProbe() airplay.Probe {
	if a.zat == nil {
		return airplay.NewSidecar("", "").Resolve(context.Background())
	}
	return a.zat.AirPlayProbe()
}

// airPlayCandidateView is the browse answer as the console may see it. The raw TXT and RAOP records
// stay out: a pairing needs them, and the server holds them, but a listing has no reason to carry a
// receiver's public key to a browser.
func airPlayCandidateView(sp airplay.Speaker) airPlayCandidate {
	formats := sp.Formats
	if formats == nil {
		formats = []string{}
	}
	return airPlayCandidate{
		ID: sp.ID, Name: sp.Name, Address: sp.Address, Port: sp.Port, Model: sp.Model,
		AirPlay2: sp.AirPlay2, Secured: sp.Secured, Formats: formats, MaxRate: sp.MaxRate,
		Playable: sp.Playable(), Reason: sp.Reason,
		Discovered: sp.DiscoveredAt, ExpiresAt: sp.ExpiresAt,
	}
}

// searchAirPlay accepts a browse round and returns at once: the round runs in the background under
// its own budget, and the console learns the answer from the merged list once the round lands (the
// devices event fires on completion). This is the two-stage handshake — accept now, converge later —
// so the button never holds a request open for the whole browse window.
func (a *API) searchAirPlay(w http.ResponseWriter, r *http.Request) {
	svc := a.airPlayService()
	if svc == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "airplay_discovery_unavailable", "AirPlay 设备发现未启用")
		return
	}
	started := svc.SearchAsync()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"searching": svc.Searching(), "started": started, "last_pass": svc.LastPass(),
	})
}

// ignoreAirPlay dismisses a candidate for a day, and removes its rows if it was registered: a
// speaker an operator does not want has to leave both lists, or the next browse puts it back.
func (a *API) ignoreAirPlay(w http.ResponseWriter, r *http.Request) {
	svc := a.airPlayService()
	if svc == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "airplay_discovery_unavailable", "AirPlay 设备发现未启用")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErrorCode(w, http.StatusBadRequest, "device_id_required", "缺少设备标识")
		return
	}
	if err := svc.Ignore(id); err != nil {
		fail(w, err, "airplay_ignore_failed")
		return
	}
	if a.zat != nil {
		a.zat.ForgetAirPlay(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ignored": true})
}

// forgetAirPlay removes a registered speaker: its rows, its output and what was playing through it.
// Unlike 忽略 it suppresses nothing, so a speaker still on the network is found again by the next
// pass — which is how an operator who removed one by accident gets it back without a search.
func (a *API) forgetAirPlay(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErrorCode(w, http.StatusBadRequest, "device_id_required", "缺少设备标识")
		return
	}
	if a.zat == nil || a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_device_management_unavailable", "播放设备管理未启用")
		return
	}
	// A row has to exist for there to be anything to forget. Deleting without one would answer 200 to a
	// stale console page, and the operator's next look at the list is the same either way.
	if _, err := a.nodes.GetAirPlay(id); err != nil {
		writeAirPlaySpeakerError(w, err)
		return
	}
	// Stop first: unregistering the output leaves a running session alone on purpose, and a
	// sidecar that outlives the row it belongs to holds the receiver's session for nobody.
	a.zat.StopAirPlaySessions(id)
	if err := a.nodes.RemoveAirPlay(id); err != nil {
		// Removing a speaker that is already gone is what a second console tab looks like, and the
		// operator needs "it is not in the list" rather than a server fault with a trace id.
		writeAirPlaySpeakerError(w, err)
		return
	}
	a.zat.ForgetAirPlay(id)
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}

// startAirPlayPairing runs the sidecar's pairing mode against one speaker. The job keeps running
// after the response: a PIN has to be read at the speaker and typed in, which is minutes rather
// than milliseconds, so the console polls the status endpoint and posts the digits when it has them.
func (a *API) startAirPlayPairing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	pairer := a.airPlayPairer()
	if pairer == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "airplay_output_unavailable", "AirPlay 输出未启用")
		return
	}
	if !a.zatProbe().Usable() {
		writeErrorCode(w, http.StatusServiceUnavailable, "airplay_sidecar_unavailable", a.airPlayPairBlockedReason())
		return
	}
	sp, err := a.zat.AirPlayCandidate(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeAirPlaySpeakerError(w, err)
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if mode == "" {
		mode = airplay.PairHomeKit
		if !sp.AirPlay2 {
			// A legacy receiver has no HomeKit endpoint to pair with; its RAOP pairing is the
			// one that produces the --secret material cliairplay then uses on every session.
			mode = airplay.PairLegacy
		}
	}
	job, err := pairer.Start(r.Context(), sp, mode)
	if err != nil {
		fail(w, err, "airplay_pair_failed")
		return
	}
	writeJSON(w, http.StatusAccepted, job.View())
}

// airPlayPairStatus reports one speaker's pairing job, including the finished ones: the console
// that started a pairing needs to learn that it worked, and "已配对" is a fact about the stored
// credential rather than about a job that is still running.
func (a *API) airPlayPairStatus(w http.ResponseWriter, r *http.Request) {
	pairer := a.airPlayPairer()
	id := strings.TrimSpace(r.PathValue("id"))
	var view any
	if pairer != nil {
		if job, ok := pairer.Get(id); ok {
			view = job.View()
		}
	}
	out := map[string]any{"job": view}
	if a.nodes != nil {
		if sp, err := a.nodes.GetAirPlay(id); err == nil {
			out["has_credential"] = sp.HasCredential
			out["credential_kind"] = sp.CredentialKind
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// sendAirPlayPairingPIN writes the digits the operator read off the receiver to the sidecar's
// control input, which is the only way a PIN gets from a console tab to a pairing process.
func (a *API) sendAirPlayPairingPIN(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PIN string `json:"pin"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	pin := strings.TrimSpace(body.PIN)
	if pin == "" {
		writeErrorCode(w, http.StatusBadRequest, "airplay_pin_required", "请输入音箱显示的配对码")
		return
	}
	job, ok := a.airPlayJob(strings.TrimSpace(r.PathValue("id")))
	if !ok || !job.Running() {
		// A finished job is kept so the console can still read its output, but writing to it is not
		// a pairing the operator can rescue by typing the digits again — starting over is.
		writeErrorCode(w, http.StatusNotFound, "airplay_pair_not_running", "没有正在进行的配对任务，请重新开始配对")
		return
	}
	if err := job.Send(pin); err != nil {
		fail(w, err, "airplay_pair_send_failed")
		return
	}
	writeJSON(w, http.StatusOK, job.View())
}

// cancelAirPlayPairing stops a pairing the operator walked away from. The speaker keeps whatever
// credential it already had; a cancelled attempt stores nothing.
func (a *API) cancelAirPlayPairing(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	job, ok := a.airPlayJob(id)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": false})
		return
	}
	job.Cancel()
	if pairer := a.airPlayPairer(); pairer != nil {
		pairer.Forget(id)
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

// setAirPlayPassword stores the passcode a secured receiver asks for. An empty value clears it,
// which is what a receiver whose password was removed needs: the next session must not keep
// offering credentials the device no longer accepts.
func (a *API) setAirPlayPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_device_management_unavailable", "播放设备管理未启用")
		return
	}
	if err := a.nodes.SetAirPlayPassword(id, body.Password); err != nil {
		if strings.Contains(err.Error(), "too long") || strings.Contains(err.Error(), "control") {
			writeErrorCode(w, http.StatusBadRequest, "airplay_password_invalid", err.Error())
			return
		}
		writeAirPlaySpeakerError(w, err)
		return
	}
	a.resyncAirPlay(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "has_password": body.Password != ""})
}

// setAirPlayCompat flips one speaker's RAOP compatibility mode — the command-line shape that
// makes the sidecar send the Apple-Challenge header some third-party receivers gate their
// ANNOUNCE acceptance on. It is an operator choice like the passcode, deliberately off by
// default, and the resync that follows is what puts the new shape on the next session; a
// stream already running keeps the process it was dialled with, so this never interrupts it.
func (a *API) setAirPlayCompat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_device_management_unavailable", "播放设备管理未启用")
		return
	}
	if err := a.nodes.SetAirPlayCompat(id, body.Enabled); err != nil {
		writeAirPlaySpeakerError(w, err)
		return
	}
	a.resyncAirPlay(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "compat": body.Enabled})
}

// clearAirPlayCredential drops a stored pairing result, which is what "pair again" means from the
// console: the speaker stays registered with its switch and its label, and the next ceremony starts
// from nothing.
func (a *API) clearAirPlayCredential(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if a.nodes == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "playback_device_management_unavailable", "播放设备管理未启用")
		return
	}
	if err := a.nodes.ClearAirPlayCredential(id); err != nil {
		writeAirPlaySpeakerError(w, err)
		return
	}
	a.resyncAirPlay(id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// resyncAirPlay rebuilds one speaker's output after its secrets changed. A session already running
// holds the command line it was started with, so this affects the next play rather than interrupting
// the current one.
func (a *API) resyncAirPlay(id string) {
	if a.zat == nil || a.nodes == nil {
		return
	}
	if sp, err := a.nodes.GetAirPlay(id); err == nil {
		a.zat.SyncAirPlay(sp)
	}
}

func (a *API) airPlayPairer() *airplay.Pairer {
	if a.zat == nil {
		return nil
	}
	return a.zat.AirPlayPairer()
}

// airPlaySupported is the platform answer, separate from the feature answer: a Windows server can
// say "本系统不支持" once and stop showing controls, while a Linux server with the feature off says
// the same thing a DLNA or AirPlay switch-off looks like.
func (a *API) airPlaySupported() bool {
	if a.zat == nil {
		return a.zatProbe().Reason != airplay.ReasonPlatform
	}
	return a.zat.AirPlaySupported()
}

func (a *API) airPlayJob(id string) (*airplay.PairJob, bool) {
	pairer := a.airPlayPairer()
	if pairer == nil || id == "" {
		return nil, false
	}
	return pairer.Get(id)
}

// airPlayPairBlockedReason is the sentence a pairing request gets refused with. The console has the
// code for its own wording; this is the detail that names the fix.
func (a *API) airPlayPairBlockedReason() string {
	probe := a.zatProbe()
	if probe.Detail != "" {
		return probe.Detail
	}
	return "未找到可用的 cliairplay，请先安装 AirPlay 输出组件"
}

// writeAirPlaySpeakerError answers for a speaker id that is not usable here. A speaker this server
// has no row for is a 404 in the operator's words, because that is what they need to know: the
// device was removed, or was never found. Anything else goes through the normal error path so the
// trace id and the diagnostic still arrive.
func writeAirPlaySpeakerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, node.ErrNotAirPlay), errors.Is(err, airplay.ErrNotFound):
		writeErrorCode(w, http.StatusNotFound, "airplay_speaker_not_found", "该音箱不在设备列表中，请重新搜索")
	default:
		fail(w, err, "airplay_speaker_unavailable")
	}
}
