package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/zatserver"
)

// --- SMB mounts ---

func (a *API) listMounts(w http.ResponseWriter, _ *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	ms, err := a.lib.ListMounts()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ms)
}

func (a *API) addMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	var req library.AddMountRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	m, err := a.lib.AddMount(req)
	if err != nil {
		code := "source_add_failed"
		if req.Kind == "local" {
			code = "local_source_invalid"
		}
		fail(w, err, code)
		return
	}
	status := http.StatusCreated
	if m.Reused {
		status = http.StatusOK
	}
	writeJSON(w, status, m)
}

func (a *API) getMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	m, err := a.lib.GetMount(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (a *API) deleteMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	if !a.settingsLibraryIdle(w) {
		return
	}
	if err := a.lib.DeleteMount(r.Context(), r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) mountShare(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	m, err := a.lib.Mount(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, "source_mount_failed")
		return
	}
	writeMountResult(w, m, "source_mount_failed")
}

func (a *API) unmountShare(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	m, err := a.lib.Unmount(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, "source_unmount_failed")
		return
	}
	writeMountResult(w, m, "source_unmount_failed")
}

// A mount operation may return HTTP 200 with status=error. Keep its persisted
// detail verbatim and add only an operation-level summary to this API response.
func writeMountResult(w http.ResponseWriter, m library.Mount, code string) {
	detailCode := ""
	if m.Status == library.StatusError {
		detailCode = "errors." + code
	}
	writeJSON(w, http.StatusOK, struct {
		library.Mount
		DetailCode string `json:"detail_code,omitempty"`
	}{m, detailCode})
}

func (a *API) scanMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode != "" && mode != "update" && mode != "full" {
		writeErrorCode(w, http.StatusBadRequest, "scan_mode_invalid", "扫描模式必须为 update 或 full")
		return
	}
	id := r.PathValue("id")
	if !a.lib.MarkScanStarted(id) {
		writeErrorCode(w, http.StatusConflict, "scan_busy", "已有扫描进行中，请等待完成")
		return
	}
	// The scan outlives the request: disconnects and client timeouts must not
	// abort a long NAS walk. Progress is polled via /scan/progress.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		defer a.lib.FinishScan(id)
		if _, err := a.lib.ScanChangesForAPI(ctx, id, mode == "full"); err != nil {
			slog.Warn("mount scan failed", "mount", id, "err", err)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}

func (a *API) scanProgress(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	id := r.PathValue("id")
	writeJSON(w, http.StatusOK, a.lib.ScanProgressFor(id))
}

func (a *API) archiveMount(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	m, err := a.lib.ArchiveMount(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// --- tracks ---

func (a *API) listTracks(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	ts, err := a.lib.ListTracks(r.URL.Query().Get("mount_id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (a *API) getTrack(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	t, err := a.lib.GetTrack(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (a *API) getTrackLyrics(w http.ResponseWriter, r *http.Request) {
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return
	}
	l, err := a.lib.GetLyrics(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// getCover serves content-addressed album art straight from the artwork
// directory, so a picture never occupies the single pooled database connection.
// The hash is the sha256 of the bytes, which doubles as an ETag: a repeat visit
// costs a 304 instead of several hundred kilobytes.
func (a *API) getCover(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !a.coverGuard(w, hash) {
		return
	}
	c, err := a.lib.OpenCover(hash)
	if err != nil {
		fail(w, err)
		return
	}
	defer c.Body.Close()
	writeCover(w, r, hash, c.MIME, c.ModTime, c.Body)
}

// getCoverSized serves a lazily rendered thumbnail (96/256/384/640 px long edge).
func (a *API) getCoverSized(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !a.coverGuard(w, hash) {
		return
	}
	size, err := strconv.Atoi(r.PathValue("size"))
	if err != nil || !library.CoverSizes[size] {
		writeErrorCode(w, http.StatusBadRequest, "cover_size_invalid", "封面尺寸仅支持 96、256、384、640")
		return
	}
	mime, data, err := a.lib.GetCoverVariant(hash, size)
	if err != nil {
		fail(w, err)
		return
	}
	writeCover(w, r, hash+"@"+strconv.Itoa(size), mime, time.Time{}, bytes.NewReader(data))
}

// coverGuard applies what both cover routes share: raster responses must not be
// sniffed as scripts, and the hash names a file on disk, so it must be a bare
// sha256 hex digest before any path is built from it.
func (a *API) coverGuard(w http.ResponseWriter, hash string) bool {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if a.lib == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "library_unavailable", "媒体库未启用")
		return false
	}
	if !library.IsCoverHash(hash) {
		writeErrorCode(w, http.StatusBadRequest, "cover_hash_invalid", "封面哈希格式无效")
		return false
	}
	return true
}

func writeCover(w http.ResponseWriter, r *http.Request, key, mime string, modTime time.Time, body io.ReadSeeker) {
	etag := `"` + key + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if covers(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	http.ServeContent(w, r, "", modTime, body)
}

// covers reports whether a conditional request already holds this exact picture.
func covers(header, etag string) bool {
	if header == "*" {
		return true
	}
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if weak := strings.HasPrefix(candidate, "W/"); weak {
			candidate = candidate[2:]
		}
		if candidate == etag {
			return true
		}
	}
	return false
}

// --- ZAT push playback ---

func (a *API) listPlaybackDevices(w http.ResponseWriter, _ *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	writeJSON(w, http.StatusOK, a.zat.ActiveDevices())
}

func (a *API) playTrack(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		TrackID   string `json:"track_id"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.TrackID == "" {
		writeErrorCode(w, http.StatusBadRequest, "track_id_required", "track_id 不能为空")
		return
	}
	sessionID, err := a.zat.StartPlayDevice(r.Context(), r.PathValue("id"), body.TrackID, body.DeviceKey)
	if err != nil {
		zatControlFail(w, err)
		return
	}
	// A direct push replaces the queue with the single track; enqueue keeps it.
	if err := a.zat.SetQueueDevice(r.PathValue("id"), body.DeviceKey, []string{body.TrackID}, 0); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sessionID})
}

func (a *API) stopPlay(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	if err := a.zat.StopDevice(r.PathValue("id"), r.URL.Query().Get("device_key")); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *API) playStatus(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	st, err := a.zat.StatusDevice(r.PathValue("id"), r.URL.Query().Get("device_key"))
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *API) nodeSpectrum(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	st, err := a.zat.SpectrumDevice(r.PathValue("id"), r.URL.Query().Get("device_key"))
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *API) setNodeDevice(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		Device    string `json:"device"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if err := a.zat.SetDeviceKey(r.PathValue("id"), body.DeviceKey, body.Device); err != nil {
		switch {
		case errors.Is(err, zatserver.ErrNotConnected):
			writeServiceError(w, http.StatusConflict, err)
		case errors.Is(err, zatserver.ErrInvalidDeviceKey), errors.Is(err, zatserver.ErrUnknownDevice):
			writeServiceError(w, http.StatusBadRequest, err)
		case errors.Is(err, zatserver.ErrDeviceNotActivated):
			writeServiceError(w, http.StatusConflict, err)
		default:
			fail(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device": body.Device})
}

// zatControlFail maps transport-control errors to HTTP status codes.
func zatControlFail(w http.ResponseWriter, err error) {
	// A WebDAV refusal first: it is the one family where the server is fine and the answer is
	// about the source, and falling through would report it as a transport or internal error.
	if remoteControlFail(w, err) {
		return
	}
	switch {
	case errors.Is(err, zatserver.ErrNotConnected), errors.Is(err, zatserver.ErrNoSession),
		errors.Is(err, zatserver.ErrDeviceNotActivated), errors.Is(err, zatserver.ErrAudioBackendUnavailable):
		writeServiceError(w, http.StatusConflict, err)
	case errors.Is(err, zatserver.ErrInvalidDeviceKey), errors.Is(err, zatserver.ErrUnknownDevice):
		writeServiceError(w, http.StatusBadRequest, err)
	default:
		fail(w, err)
	}
}

func (a *API) pausePlay(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	if err := a.zat.PauseDevice(r.PathValue("id"), r.URL.Query().Get("device_key")); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "paused"})
}

func (a *API) resumePlay(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	if err := a.zat.ResumeDevice(r.PathValue("id"), r.URL.Query().Get("device_key")); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "playing"})
}

func (a *API) seekPlay(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		PositionMS int    `json:"position_ms"`
		DeviceKey  string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.PositionMS < 0 {
		writeErrorCode(w, http.StatusBadRequest, "seek_position_invalid", "position_ms 不能为负")
		return
	}
	id := r.PathValue("id")
	st, err := a.zat.StatusDevice(id, body.DeviceKey)
	if err != nil {
		zatControlFail(w, err)
		return
	}
	if st.Rate <= 0 {
		writeErrorCode(w, http.StatusConflict, "no_seekable_session", "当前没有可定位的播放会话")
		return
	}
	samples := uint64(body.PositionMS) * uint64(st.Rate) / 1000
	if err := a.zat.SeekDevice(id, body.DeviceKey, samples); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pts": samples})
}

func (a *API) setNodeVolume(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		Volume    int    `json:"volume"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.Volume < 0 || body.Volume > 100 {
		writeErrorCode(w, http.StatusBadRequest, "volume_invalid", "volume 须在 0..100")
		return
	}
	if err := a.zat.SetVolumeDevice(r.PathValue("id"), body.DeviceKey, body.Volume); err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "volume": body.Volume})
}

// --- per-device playback queue ---

func (a *API) nodeQueue(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	q, err := a.zat.QueueDevice(r.PathValue("id"), r.URL.Query().Get("device_key"))
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (a *API) setNodeQueue(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		TrackIDs   []string `json:"track_ids"`
		Position   int      `json:"position"`
		PlayIfIdle bool     `json:"play_if_idle"`
		DeviceKey  string   `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	id := r.PathValue("id")
	var err error
	if body.PlayIfIdle {
		_, err = a.zat.ReplaceQueueDevice(r.Context(), id, body.TrackIDs, body.Position, body.DeviceKey)
	} else {
		err = a.zat.SetQueueDevice(id, body.DeviceKey, body.TrackIDs, body.Position)
	}
	if err != nil {
		zatControlFail(w, err)
		return
	}
	q, err := a.zat.QueueDevice(id, body.DeviceKey)
	if err != nil {
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (a *API) enqueueTrack(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		TrackID   string `json:"track_id"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if body.TrackID == "" {
		writeErrorCode(w, http.StatusBadRequest, "track_id_required", "track_id 不能为空")
		return
	}
	q, sessionID, err := a.zat.EnqueueDevice(r.Context(), r.PathValue("id"), body.TrackID, body.DeviceKey)
	if err != nil {
		if errors.Is(err, zatserver.ErrNotConnected) {
			writeServiceError(w, http.StatusConflict, err)
			return
		}
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": q, "session_id": sessionID})
}

func (a *API) enqueueTracks(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		TrackIDs  []string `json:"track_ids"`
		Next      bool     `json:"next"`
		DeviceKey string   `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	q, sessionID, err := a.zat.EnqueueManyDevice(r.Context(), r.PathValue("id"), body.TrackIDs, body.Next, body.DeviceKey)
	if err != nil {
		if errors.Is(err, zatserver.ErrNotConnected) {
			writeServiceError(w, http.StatusConflict, err)
			return
		}
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": q, "session_id": sessionID})
}

func (a *API) queueMove(w http.ResponseWriter, r *http.Request, move func(context.Context, string, string) (string, error)) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	sessionID, err := move(r.Context(), r.PathValue("id"), r.URL.Query().Get("device_key"))
	if err != nil {
		switch {
		case errors.Is(err, zatserver.ErrNotConnected):
			writeServiceError(w, http.StatusConflict, err)
		case errors.Is(err, zatserver.ErrQueueEmpty), errors.Is(err, zatserver.ErrQueueEnd), errors.Is(err, zatserver.ErrQueueIndex):
			writeServiceError(w, http.StatusBadRequest, err)
		default:
			zatControlFail(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sessionID})
}

func (a *API) queueNext(w http.ResponseWriter, r *http.Request) {
	a.queueMove(w, r, a.zat.QueueNextDevice)
}

func (a *API) queuePrev(w http.ResponseWriter, r *http.Request) {
	a.queueMove(w, r, a.zat.QueuePrevDevice)
}

func (a *API) queueJump(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		Index int `json:"index"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	a.queueMove(w, r, func(ctx context.Context, nodeID, deviceKey string) (string, error) {
		return a.zat.QueueJumpDevice(ctx, nodeID, body.Index, deviceKey)
	})
}

// setQueueMode persists the device's queue playback mode ("sequence",
// "loop_all", "loop_one" or "shuffle") and returns the updated queue.
func (a *API) setQueueMode(w http.ResponseWriter, r *http.Request) {
	if a.zat == nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "zat_unavailable", "ZAT 服务未启用")
		return
	}
	var body struct {
		Mode      string `json:"mode"`
		Reshuffle bool   `json:"reshuffle"`
		DeviceKey string `json:"device_key"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_json", err.Error(), "")
		return
	}
	if !zatserver.ValidQueueMode(body.Mode) {
		writeErrorCode(w, http.StatusBadRequest, "queue_mode_invalid", "队列播放模式无效："+body.Mode, map[string]any{"mode": body.Mode})
		return
	}
	if body.Reshuffle && body.Mode != zatserver.QueueModeShuffle {
		writeErrorCode(w, http.StatusBadRequest, "reshuffle_not_supported", "仅随机播放模式支持重新随机")
		return
	}
	var (
		q   zatserver.QueueState
		err error
	)
	if body.Reshuffle {
		q, err = a.zat.ReshuffleQueueDevice(r.PathValue("id"), body.DeviceKey)
	} else {
		q, err = a.zat.SetQueueModeDevice(r.PathValue("id"), body.DeviceKey, body.Mode)
	}
	if err != nil {
		if errors.Is(err, zatserver.ErrQueueMode) {
			writeServiceError(w, http.StatusBadRequest, err)
			return
		}
		zatControlFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}
