package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/store"
)

func TestMountCRUDAndRedaction(t *testing.T) {
	base := setup(t, "dev")
	s, b := doJSON(t, "POST", base+"/mounts", map[string]any{
		"host": "nas.local", "share": "music", "username": "zephyr", "password": "s3cr3t",
	})
	if s != 201 {
		t.Fatalf("add mount: %d %s", s, b)
	}
	m := mustJSON(t, b)
	id := m["id"].(string)
	if m["status"] != "unmounted" {
		t.Fatalf("status: %v", m["status"])
	}
	if strings.Contains(string(b), "s3cr3t") || strings.Contains(string(b), "password") {
		t.Fatalf("password leaked: %s", b)
	}
	if runtime.GOOS == "windows" {
		if m["target"].(string) != "//nas.local/music" {
			t.Fatalf("target: %v", m["target"])
		}
	} else if !strings.HasPrefix(m["target"].(string), "/mnt/zephyr/") {
		t.Fatalf("target: %v", m["target"])
	}

	s, b = doJSON(t, "GET", base+"/mounts", nil)
	if s != 200 {
		t.Fatalf("list mounts: %d %s", s, b)
	}
	s, b = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if s != 200 {
		t.Fatalf("get mount: %d %s", s, b)
	}
	if strings.Contains(string(b), "s3cr3t") {
		t.Fatalf("password leaked on get: %s", b)
	}

	s, b = doJSON(t, "POST", base+"/mounts", map[string]any{"host": "NAS.LOCAL", "share": "music"})
	if s != http.StatusOK || mustJSON(t, b)["id"] != id || mustJSON(t, b)["reused"] != true {
		t.Fatalf("duplicate add must return 200 and the original ID: %d %s", s, b)
	}
	if strings.Contains(string(b), "s3cr3t") || strings.Contains(string(b), "password") {
		t.Fatalf("password leaked on reused add: %s", b)
	}
	s, b = doJSON(t, "POST", base+"/mounts/"+id+"/archive", nil)
	if s != http.StatusOK || mustJSON(t, b)["status"] != library.StatusArchived || mustJSON(t, b)["username"] != "" || mustJSON(t, b)["domain"] != "" {
		t.Fatalf("archive SMB source: %d %s", s, b)
	}
	if strings.Contains(string(b), "s3cr3t") || strings.Contains(string(b), "password") {
		t.Fatalf("password leaked on archive: %s", b)
	}
	s, b = doJSON(t, "POST", base+"/mounts", map[string]any{"host": "nas.local", "share": "music", "username": "replacement", "password": "synthetic-replacement"})
	if s != http.StatusOK || mustJSON(t, b)["id"] != id || mustJSON(t, b)["reused"] != true || mustJSON(t, b)["status"] != library.StatusUnmounted {
		t.Fatalf("re-add archived SMB source: %d %s", s, b)
	}
	if strings.Contains(string(b), "synthetic-replacement") || strings.Contains(string(b), "password") {
		t.Fatalf("password leaked on archive re-add: %s", b)
	}

	s, b = doJSON(t, "DELETE", base+"/mounts/"+id, nil)
	if s != 200 {
		t.Fatalf("delete mount: %d %s", s, b)
	}
	s, _ = doJSON(t, "GET", base+"/mounts/"+id, nil)
	if s != 404 {
		t.Fatalf("expected 404 after delete, got %d", s)
	}
}

func TestLocalMountScanModesAndArchiveAdminBoundary(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	root := t.TempDir()
	file := filepath.Join(root, "song.wav")
	// A real, tiny stereo PCM WAV avoids any decoder or network dependency.
	wav := make([]byte, 60)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	copy(wav[8:16], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 2)
	binary.LittleEndian.PutUint32(wav[24:28], 44100)
	binary.LittleEndian.PutUint32(wav[28:32], 44100*4)
	binary.LittleEndian.PutUint16(wav[32:34], 4)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], 16)
	if err := os.WriteFile(file, wav, 0o600); err != nil {
		t.Fatal(err)
	}
	req := map[string]any{"kind": "local", "path": root}
	status, body := doJSON(t, "POST", base+"/mounts", req)
	if status != http.StatusCreated {
		t.Fatalf("add local source: %d %s", status, body)
	}
	id := mustJSON(t, body)["id"].(string)
	mountURL := base + "/mounts/" + id
	status, body = doJSON(t, "POST", mountURL+"/mount", nil)
	if status != http.StatusOK || mustJSON(t, body)["status"] != library.StatusMounted {
		t.Fatalf("mount local source: %d %s", status, body)
	}
	readMount := func() library.Mount {
		t.Helper()
		status, body := doJSON(t, "GET", mountURL, nil)
		var m library.Mount
		if status != http.StatusOK {
			t.Fatalf("get mount: %d %s", status, body)
		}
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	readTracks := func() []library.Track {
		t.Helper()
		status, body := doJSON(t, "GET", base+"/tracks?source_id="+id, nil)
		var tracks []library.Track
		if status != http.StatusOK {
			t.Fatalf("get tracks: %d %s", status, body)
		}
		if err := json.Unmarshal(body, &tracks); err != nil {
			t.Fatal(err)
		}
		return tracks
	}
	for _, test := range []struct {
		query string
		want  library.ScanResult
	}{
		{"", library.ScanResult{Count: 1, Added: 1}},
		{"?mode=update", library.ScanResult{Count: 1, Unchanged: 1}},
		{"?mode=full", library.ScanResult{Count: 1, Updated: 1}},
	} {
		status, body := doJSON(t, "POST", mountURL+"/scan"+test.query, nil)
		if status != http.StatusAccepted {
			t.Fatalf("scan %q: %d %s", test.query, status, body)
		}
		var prog library.ScanProgress
		deadline := time.Now().Add(15 * time.Second)
		for {
			st, pb := doJSON(t, "GET", mountURL+"/scan/progress", nil)
			if st != http.StatusOK {
				t.Fatalf("scan progress: %d %s", st, pb)
			}
			if err := json.Unmarshal(pb, &prog); err != nil {
				t.Fatal(err)
			}
			if !prog.Running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("scan %q did not finish: %+v", test.query, prog)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if prog.Phase != "done" || prog.Walked != 1 {
			t.Fatalf("scan %q progress: %+v", test.query, prog)
		}
		m := readMount()
		if m.LastScan == 0 || m.ScanResult != test.want {
			t.Fatalf("mount did not expose last successful result: %+v want %+v", m.ScanResult, test.want)
		}
	}
	beforeMount, beforeTracks := readMount(), readTracks()
	if len(beforeTracks) != 1 || beforeTracks[0].Codec != "pcm_s16le" {
		t.Fatalf("WAV fixture was not indexed: %+v", beforeTracks)
	}
	for _, mode := range []string{"incremental", "FULL", "unknown"} {
		status, body := doJSON(t, "POST", mountURL+"/scan?mode="+mode, nil)
		if status != http.StatusBadRequest {
			t.Fatalf("invalid mode %q: %d %s", mode, status, body)
		}
	}
	// Exercise actual route registration as a remote (non-loopback) client so the
	// admin gate still applies; loopback is trusted and would bypass it.
	rel := strings.TrimPrefix(mountURL, base)
	for _, action := range []string{"/archive", "/scan?mode=full", "/scan?mode=update"} {
		if code := remoteGateCall(t, a, "POST", rel+action, "{}"); code != http.StatusUnauthorized {
			t.Fatalf("unguarded %s: %d", action, code)
		}
	}
	if readMount() != beforeMount || !reflect.DeepEqual(readTracks(), beforeTracks) {
		t.Fatal("invalid or unauthorized request changed catalog/statistics")
	}
	status, body = doJSON(t, "POST", mountURL+"/archive", nil)
	if status != http.StatusOK || mustJSON(t, body)["status"] != library.StatusArchived {
		t.Fatalf("authorized archive: %d %s", status, body)
	}
	archived := readMount()
	if archived.LastScan != beforeMount.LastScan || archived.ScanResult != beforeMount.ScanResult || !reflect.DeepEqual(readTracks(), beforeTracks) {
		t.Fatal("archive removed tracks or previous successful scan statistics")
	}
	status, body = doJSON(t, "POST", base+"/mounts", req)
	if status != http.StatusOK || mustJSON(t, body)["id"] != id || mustJSON(t, body)["reused"] != true || mustJSON(t, body)["status"] != library.StatusUnmounted {
		t.Fatalf("re-add archived local source: %d %s", status, body)
	}
	if !reflect.DeepEqual(readTracks(), beforeTracks) {
		t.Fatal("re-add replaced indexed tracks")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("archive removed source WAV: %v", err)
	}
}

func TestAddMountValidation(t *testing.T) {
	base := setup(t, "dev")
	s, b := doJSON(t, "POST", base+"/mounts", map[string]any{"host": "a/b", "share": "music"})
	if s != 400 {
		t.Fatalf("expected 400 for invalid host, got %d %s", s, b)
	}
}

func TestTracksEmpty(t *testing.T) {
	base := setup(t, "dev")
	s, b := doJSON(t, "GET", base+"/tracks", nil)
	if s != 200 {
		t.Fatalf("list tracks: %d %s", s, b)
	}
	if strings.TrimSpace(string(b)) != "[]" {
		t.Fatalf("expected empty array, got %s", b)
	}
}

func TestPlayNotConnected(t *testing.T) {
	base := setup(t, "dev")
	nodeID := registerNode(t, base, "play-ep")
	s, b := doJSON(t, "POST", base+"/nodes/"+nodeID+"/play", map[string]any{"track_id": "trk-x"})
	if s != 409 {
		t.Fatalf("expected 409 not-connected, got %d %s", s, b)
	}
	s, b = doJSON(t, "POST", base+"/nodes/"+nodeID+"/stop", nil)
	if s != 409 {
		t.Fatalf("expected 409 stop not-connected, got %d %s", s, b)
	}
}

func TestPlayStatusDisconnected(t *testing.T) {
	base := setup(t, "dev")
	nodeID := registerNode(t, base, "status-ep")
	s, b := doJSON(t, "GET", base+"/nodes/"+nodeID+"/play", nil)
	if s != 200 {
		t.Fatalf("play status: %d %s", s, b)
	}
	st := mustJSON(t, b)
	if st["connected"] != false {
		t.Fatalf("expected connected=false, got %v", st["connected"])
	}
}

func TestPlayRequiresTrackID(t *testing.T) {
	base := setup(t, "dev")
	nodeID := registerNode(t, base, "notrack-ep")
	s, _ := doJSON(t, "POST", base+"/nodes/"+nodeID+"/play", map[string]any{})
	if s != 400 {
		t.Fatalf("expected 400 for missing track_id, got %d", s)
	}
}

func TestPlaybackHandoffAPIValidationAndAccess(t *testing.T) {
	base, _, _, a := setupFullAPI(t, "dev")
	status, body := doJSON(t, "POST", base+"/playback/handoff", map[string]any{})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "playback_handoff_invalid") {
		t.Fatalf("empty handoff: %d %s", status, body)
	}
	key := "missing::hw:0,0"
	status, body = doJSON(t, "POST", base+"/playback/handoff", map[string]any{
		"source_device_key": key, "target_device_key": key,
	})
	if status != http.StatusBadRequest {
		t.Fatalf("same-device handoff: %d %s", status, body)
	}
	nodeID := registerNode(t, base, "handoff-offline")
	targetNodeID := registerNode(t, base, "handoff-offline-target")
	key = nodeID + "::hw:0,0"
	status, body = doJSON(t, "POST", base+"/playback/handoff", map[string]any{
		"source_device_key": key, "target_device_key": targetNodeID + "::hw:0,0",
	})
	if status != http.StatusConflict {
		t.Fatalf("offline handoff: %d %s", status, body)
	}
	if code := remoteGateCall(t, a, "POST", "/playback/handoff", `{"source_device_key":"missing::hw:0,0","target_device_key":"missing::hw:0,0"}`); code != http.StatusUnauthorized {
		t.Fatalf("handoff is playback control, so a remote client needs a play grant: %d", code)
	}
}

func TestCoverNotFound(t *testing.T) {
	base := setup(t, "dev")
	s, _ := doJSON(t, "GET", base+"/covers/0000000000000000000000000000000000000000000000000000000000000000", nil)
	if s != 404 {
		t.Fatalf("expected 404 for unknown cover, got %d", s)
	}
}

// TestCoverServesFromDisk pins the storage contract the console's cache depends on:
// the artwork file is addressed by its own sha256, so the response is immutable and
// a repeat visit costs a 304 instead of another picture.
func TestCoverServesFromDisk(t *testing.T) {
	base, _, dir, _ := setupFullAPI(t, "dev")
	img := testCoverPNG(t)
	sum := sha256.Sum256(img)
	hash := hex.EncodeToString(sum[:])
	full := filepath.Join(dir, "artwork", hash[:2], hash)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, img, 0o644); err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get(base + "/covers/" + hash)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !bytes.Equal(body, img) {
		t.Fatalf("serve cover: %d %d bytes", resp.StatusCode, len(body))
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("content type: %q", got)
	}
	etag := resp.Header.Get("ETag")
	if etag != `"`+hash+`"` {
		t.Fatalf("etag must be the content hash: %q", etag)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("cache control: %q", cc)
	}

	cond, err := http.NewRequest(http.MethodGet, base+"/covers/"+hash, nil)
	if err != nil {
		t.Fatal(err)
	}
	cond.Header.Set("If-None-Match", etag)
	revalidated, err := http.DefaultClient.Do(cond)
	if err != nil {
		t.Fatal(err)
	}
	revalidated.Body.Close()
	if revalidated.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional request: %d", revalidated.StatusCode)
	}

	// A URL segment becomes a path, so only a bare lowercase digest is allowed through.
	for _, bad := range []string{"short", strings.ToUpper(hash), hash[:63] + "g", hash + "0"} {
		s, _ := doJSON(t, "GET", base+"/covers/"+bad, nil)
		if s != http.StatusBadRequest {
			t.Fatalf("hash %q: expected 400, got %d", bad, s)
		}
	}
}

func testCoverPNG(t *testing.T) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, 4, 4))
	im.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestTrackLyricsNotFound(t *testing.T) {
	base := setup(t, "dev")
	s, _ := doJSON(t, "GET", base+"/tracks/trk-missing/lyrics", nil)
	if s != 404 {
		t.Fatalf("expected 404 for unknown track lyrics, got %d", s)
	}
}

func TestSetQueueModeAPI(t *testing.T) {
	base, _, dir, a := setupFullAPI(t, "dev")
	nodeID := registerNode(t, base, "mode-ep")
	url := base + "/nodes/" + nodeID + "/queue/mode"

	// Unknown modes are rejected without touching the stored queue.
	if s, b := doJSON(t, "POST", url, map[string]any{"mode": "bogus"}); s != http.StatusBadRequest {
		t.Fatalf("invalid mode: %d %s", s, b)
	}

	// Seed a real queue so the shuffle response can be checked end to end.
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB.Exec(`INSERT INTO mounts(id,host,share,target,created_at,kind) VALUES('modesrc','localhost','Mode','/mode',1,'local')`); err != nil {
		t.Fatal(err)
	}
	seed := []string{"ma", "mb", "mc", "md"}
	for _, id := range seed {
		if _, err := st.DB.Exec(`INSERT INTO tracks(id,source_id,path,rel_path,title,artist,album,year,scanned_at,decodable)
			VALUES(?,'modesrc',?,?,?,?,?,2000,1,1)`, id, "/mode/"+id+".wav", id+".wav", id, "Band", "Album"); err != nil {
			t.Fatal(err)
		}
	}
	if s, b := doJSON(t, "PUT", base+"/nodes/"+nodeID+"/queue", map[string]any{"track_ids": seed, "position": 0}); s != http.StatusOK {
		t.Fatalf("seed queue: %d %s", s, b)
	}

	s, b := doJSON(t, "POST", url, map[string]any{"mode": "shuffle"})
	if s != http.StatusOK {
		t.Fatalf("set shuffle: %d %s", s, b)
	}
	m := mustJSON(t, b)
	if m["mode"] != "shuffle" {
		t.Fatalf("shuffle mode not echoed: %s", b)
	}
	// The permutation is materialised into tracks itself: no separate
	// shuffle_order in the response, the current track is anchored first.
	if _, ok := m["shuffle_order"]; ok {
		t.Fatalf("shuffle response still carries shuffle_order: %s", b)
	}
	tracks, _ := m["tracks"].([]any)
	if len(tracks) != len(seed) {
		t.Fatalf("shuffle response tracks: %s", b)
	}
	got := make([]string, 0, len(tracks))
	for _, tr := range tracks {
		got = append(got, tr.(map[string]any)["track_id"].(string))
	}
	seen := map[string]bool{}
	for _, id := range got {
		seen[id] = true
	}
	if len(seen) != len(seed) || !seen[seed[0]] || got[0] != seed[0] || m["position"].(float64) != 0 {
		t.Fatalf("materialised shuffle order %v does not anchor the current track over %v", got, seed)
	}

	// Explicit reshuffle re-rolls the rest while anchoring the current track at
	// the front and resetting the cursor; it is only valid with mode=shuffle.
	if s, b = doJSON(t, "POST", url, map[string]any{"mode": "loop_all", "reshuffle": true}); s != http.StatusBadRequest {
		t.Fatalf("reshuffle with non-shuffle mode: %d %s", s, b)
	}
	s, b = doJSON(t, "POST", url, map[string]any{"mode": "shuffle", "reshuffle": true})
	if s != http.StatusOK {
		t.Fatalf("reshuffle: %d %s", s, b)
	}
	m = mustJSON(t, b)
	if m["mode"] != "shuffle" || m["position"].(float64) != 0 {
		t.Fatalf("reshuffle did not keep shuffle at position 0: %s", b)
	}
	if _, ok := m["shuffle_order"]; ok {
		t.Fatalf("reshuffle response still carries shuffle_order: %s", b)
	}
	again, _ := m["tracks"].([]any)
	if len(again) != len(seed) {
		t.Fatalf("reshuffle response tracks: %s", b)
	}
	got = got[:0]
	seen = map[string]bool{}
	for _, tr := range again {
		id := tr.(map[string]any)["track_id"].(string)
		got = append(got, id)
		seen[id] = true
	}
	if len(seen) != len(seed) || got[0] != seed[0] {
		t.Fatalf("reshuffle order %v does not anchor the current track over %v", got, seed)
	}

	// Switching back to sequence returns the original linear order with the
	// current track anchored at its original index.
	if s, b = doJSON(t, "POST", url, map[string]any{"mode": "sequence"}); s != http.StatusOK {
		t.Fatalf("set sequence: %d %s", s, b)
	}
	m = mustJSON(t, b)
	tracks, _ = m["tracks"].([]any)
	got = got[:0]
	for _, tr := range tracks {
		got = append(got, tr.(map[string]any)["track_id"].(string))
	}
	if m["mode"] != "sequence" || m["position"].(float64) != 0 || !reflect.DeepEqual(got, seed) {
		t.Fatalf("sequence restore = %v pos=%v mode=%v, want %v at 0", got, m["position"], m["mode"], seed)
	}

	s, b = doJSON(t, "POST", url, map[string]any{"mode": "loop_all"})
	if s != http.StatusOK || mustJSON(t, b)["mode"] != "loop_all" {
		t.Fatalf("set loop_all: %d %s", s, b)
	}
	// GET /nodes/{id}/queue exposes the persisted mode and the materialised
	// order without a shuffle_order field.
	s, b = doJSON(t, "GET", base+"/nodes/"+nodeID+"/queue", nil)
	gotQueue := mustJSON(t, b)
	if s != http.StatusOK || gotQueue["mode"] != "loop_all" {
		t.Fatalf("queue mode not exposed: %d %s", s, b)
	}
	if _, ok := gotQueue["shuffle_order"]; ok {
		t.Fatalf("queue after shuffle still exposes shuffle_order: %s", b)
	}

	// Playback mode is a per-terminal playback control: a paired phone changes it
	// over cleartext LAN HTTP without ever holding an administrator session. The
	// gate has to be switched on first, because the shipped default lets this
	// request through without any pairing at all.
	c := newLANClient(t, a)
	pairingGate(a)
	if w := c.call("POST", "/nodes/"+nodeID+"/queue/mode", `{"mode":"sequence"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unpaired mode change: %d %s", w.Code, w.Body.String())
	}
	pairAndApprove(t, base, c)
	if w := c.call("POST", "/nodes/"+nodeID+"/queue/mode", `{"mode":"sequence"}`); w.Code != http.StatusOK {
		t.Fatalf("paired mode change: %d %s", w.Code, w.Body.String())
	}
}
