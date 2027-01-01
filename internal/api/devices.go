package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/catalog"
	"hifihub/server/internal/node"
	"hifihub/server/internal/zatserver"
)

func (a *API) deviceEvents(w http.ResponseWriter, r *http.Request) {
	if a.nodes == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	scope := a.requestScope(r)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	control := http.NewResponseController(w)
	defer control.SetWriteDeadline(time.Time{})
	last := r.Header.Get("Last-Event-ID")
	lastPB := ""
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		if r.Context().Err() != nil {
			return
		}
		_ = control.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if a.requestScope(r) != scope {
			_, _ = fmt.Fprint(w, "event: access\ndata: {}\n\n")
			_ = control.Flush()
			return
		}
		a.play.mu.Lock()
		a.play.sweep(a.play.now())
		a.play.mu.Unlock()
		revision, changed := a.nodes.Changes()
		// The playback watch is snapshotted before any write below, so a transport
		// change that lands while this pass is on the wire is still caught next round.
		var pbChanged <-chan struct{}
		var pbRev uint64
		pb := ""
		if a.zat != nil {
			pbRev, pbChanged = a.zat.PlayChanges()
			pb = strconv.FormatUint(pbRev, 10)
		}
		id := a.deviceEpoch + ":" + strconv.FormatUint(revision, 10)
		// A pass may carry both frames: a transport write can move the inventory revision
		// too, and swallowing the hint behind the devices event would strand it until the
		// next wake — the client only re-reads /play on the playback name.
		wrote := false
		var err error
		if id != last {
			_, err = fmt.Fprintf(w, "id: %s\nevent: devices\ndata: {}\n\n", id)
			last = id
			wrote = true
		}
		if err == nil && pb != "" && pb != "0" && pb != lastPB {
			// A transport hint carries no id: it is a nudge to re-read /play, not a
			// resumable revision, and Last-Event-ID belongs to the device epoch alone.
			// Rev 0 (nothing has moved since boot) stays silent so a plain reconnect
			// keeps the unchanged-stream keepalive contract; after the first real
			// change every new connection opens with one catch-up hint.
			_, err = fmt.Fprint(w, "event: playback\ndata: {}\n\n")
			lastPB = pb
			wrote = true
		}
		if err == nil && !wrote {
			_, err = fmt.Fprint(w, ": keepalive\n\n")
		}
		if err != nil || control.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-pbChanged:
		case <-tick.C:
		}
	}
}

// nodeDevices lists the registered playback outputs merged with the live
// report, so the console can render activation and naming controls.
func (a *API) nodeDevices(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	out, err := a.deviceRows(id)
	if err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out, "local": a.nodes.IsLocal(id)})
}

// deviceRows merges one node's stored outputs with its live agent report. The per-node
// endpoint and the topology aggregate share it so the two can never disagree about what
// "present" or "online" meant on a given refresh.
func (a *API) deviceRows(id string) ([]map[string]any, error) {
	rows, err := a.nodes.Devices(id)
	if err != nil {
		return nil, err
	}
	var st zatserver.PlayStatus
	if a.zat != nil {
		st, _ = a.zat.Status(id)
	}
	names := map[string]string{}
	for _, d := range st.DeviceInfo {
		names[d.HW] = d.Name
	}
	present := map[string]bool{}
	for _, hw := range st.Devices {
		present[hw] = true
	}
	out := make([]map[string]any, 0, len(rows))
	host := a.nodes.IsLocal(id)
	for _, d := range rows {
		if networkOutputHW(d.HW) {
			continue
		}
		reported := d.ReportedName
		if reported == "" {
			reported = names[d.HW]
		}
		out = append(out, map[string]any{
			"hw": d.HW, "name": d.Name, "reported_name": reported,
			"enabled": d.Enabled, "sort": d.Sort, "volume": d.Volume, "device_key": id + "::" + d.HW,
			"present": (d.HW == "default" && !host) || present[d.HW], "online": st.Connected,
			"dsp_enabled": d.DSPEnabled, "dsd_mode": d.DSDMode, "local": host,
			"volume_mode": d.VolumeMode,
		})
	}
	return out, nil
}

// networkOutputHW reports whether a stored device row is a network output rather
// than one of the node's own sound cards. AirPlay speakers and registered DLNA
// renderers live in node_devices so the console's enable switch and the playback
// router share one row, but a node's 输出设备 list is its local sound cards: the
// network outputs are listed by GET /api/v1/devices/network, which reads the same
// rows' enable state. Filtering here is presentation-only — routing and the
// per-hw activate/rename/dsp/dsd routes read node_devices directly.
func networkOutputHW(hw string) bool {
	return hw == node.DLNADeviceHW || airplay.IsSpeakerID(hw)
}

func (a *API) setNodeDeviceDSDMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	if err := a.nodes.SetDeviceDSDMode(r.PathValue("id"), r.PathValue("hw"), body.Mode); err != nil {
		fail(w, err)
		return
	}
	devices, err := a.nodes.Devices(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	mode := body.Mode
	for _, d := range devices {
		if d.HW == r.PathValue("hw") {
			mode = d.DSDMode
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dsd_mode": mode})
}

func (a *API) setNodeDeviceVolumeMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	switch body.Mode {
	case "auto", "software", "fixed", "strict":
	default:
		writeErrorCode(w, http.StatusBadRequest, "volume_mode_invalid", "音量模式须为 auto、software、fixed 或 strict")
		return
	}
	if err := a.nodes.SetDeviceVolumeMode(r.PathValue("id"), r.PathValue("hw"), body.Mode); err != nil {
		fail(w, err)
		return
	}
	devices, err := a.nodes.Devices(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	mode := body.Mode
	for _, d := range devices {
		if d.HW == r.PathValue("hw") {
			mode = d.VolumeMode
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "volume_mode": mode})
}

func (a *API) nodeDeviceActivate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	if err := a.nodes.SetDeviceEnabled(r.PathValue("id"), r.PathValue("hw"), body.Enabled); err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	// The flag is what every push path reads, and this is the only place it is written, which
	// makes this switch the one gate for ALSA cards, terminals, renderers and AirPlay speakers
	// alike. What the server still has to do is make the change take effect on the device: stop
	// what is playing through an output that was just switched off, and give a switched-on one
	// back its endpoint.
	if a.zat != nil {
		a.zat.DeviceEnabledChanged(r.PathValue("id"), r.PathValue("hw"), body.Enabled)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_key": r.PathValue("id") + "::" + r.PathValue("hw")})
}

func (a *API) nodeDeviceRename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		writeErrorCode(w, http.StatusBadRequest, "bad_json", "请求体不是合法 JSON")
		return
	}
	if err := a.nodes.RenameDevice(r.PathValue("id"), r.PathValue("hw"), body.Name); err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			writeServiceError(w, http.StatusNotFound, err)
			return
		}
		writeErrorCode(w, http.StatusBadRequest, "device_name_invalid", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_key": r.PathValue("id") + "::" + r.PathValue("hw")})
}
