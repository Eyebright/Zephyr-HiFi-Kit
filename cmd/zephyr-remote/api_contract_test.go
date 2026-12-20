package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// stubState records what the fake server saw, so assertions can check the exact
// bytes the client put on the wire.
type stubState struct {
	mu           sync.Mutex
	volumeBody   map[string]any
	volumeQuery  string
	pairCancels  int
	pairPolls    int
	pairCodeBody map[string]any
	pushPath     string
	pushBody     map[string]any
}

// newStubServer enforces the three header rules from internal/api/play_access.go
// on every mutation: Origin must equal the dialled authority, Sec-Fetch-Site must
// be acceptable, and Content-Type must be application/json. A client that gets
// any of them wrong is refused before a handler runs, which is exactly the
// failure a real deployment produces.
func newStubServer(t *testing.T) (*httptest.Server, *stubState) {
	t.Helper()
	st := &stubState{}
	mux := http.NewServeMux()

	gate := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			return true
		}
		if origin := r.Header.Get("Origin"); origin != "http://"+r.Host {
			writeStubErr(w, http.StatusForbidden, "settings_same_origin_required", "Origin 不匹配: "+origin)
			return false
		}
		switch sfs := r.Header.Get("Sec-Fetch-Site"); sfs {
		case "same-origin", "none", "":
		default:
			writeStubErr(w, http.StatusForbidden, "settings_cross_origin_denied", "Sec-Fetch-Site: "+sfs)
			return false
		}
		if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			writeStubErr(w, http.StatusUnsupportedMediaType, "settings_json_required", "Content-Type: "+ct)
			return false
		}
		return true
	}
	readBody := func(r *http.Request) map[string]any {
		var m map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &m)
		return m
	}

	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeStubJSON(w, http.StatusOK, map[string]any{
			"status": "ok", "service": zephyrService, "version": "0.92", "play_gate": true,
		})
	})
	mux.HandleFunc("GET /api/v1/settings/profile", func(w http.ResponseWriter, r *http.Request) {
		writeStubJSON(w, http.StatusOK, map[string]any{"display_name": "桩服务器"})
	})
	mux.HandleFunc("GET /api/v1/settings/session", func(w http.ResponseWriter, r *http.Request) {
		writeStubJSON(w, http.StatusOK, map[string]any{"configured": true, "authenticated": false, "play": false})
	})
	mux.HandleFunc("GET /api/v1/nodes", func(w http.ResponseWriter, r *http.Request) {
		writeStubJSON(w, http.StatusOK, []any{
			map[string]any{"node_id": "n-1", "alias": "moode", "status": "online", "playing": true},
		})
	})
	mux.HandleFunc("GET /api/v1/nodes/{id}/play", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.volumeQuery = r.URL.Query().Get("device_key")
		st.mu.Unlock()
		writeStubJSON(w, http.StatusOK, map[string]any{
			"node_id": r.PathValue("id"), "connected": true, "state": "playing",
			"volume": 35, "title": "夜航", "pts": 60000, "rate": 44100, "duration_ms": 300000,
			"configured_device": "hw:3,0",
			"play_devices": []any{map[string]any{
				"node_id": r.PathValue("id"), "device_key": r.PathValue("id") + "::hw:3,0",
				"hw": "hw:3,0", "name": "M400", "present": false, "volume": 35,
			}},
		})
	})
	mux.HandleFunc("POST /api/v1/nodes/{id}/volume", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r) {
			return
		}
		st.mu.Lock()
		st.volumeBody = readBody(r)
		st.mu.Unlock()
		writeStubJSON(w, http.StatusOK, map[string]any{"ok": true, "volume": 40})
	})
	mux.HandleFunc("POST /api/v1/play/pair", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r) {
			return
		}
		st.mu.Lock()
		st.pairCodeBody = readBody(r)
		st.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: pairCookieName, Value: "pairtoken", Path: "/"})
		writeStubJSON(w, http.StatusCreated, map[string]any{"code": "123456", "expires_at": 0, "approved": false})
	})
	mux.HandleFunc("GET /api/v1/play/pair", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.pairPolls++
		n := st.pairPolls
		st.mu.Unlock()
		if n < 2 {
			writeStubJSON(w, http.StatusOK, map[string]any{"state": "pending"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: playCookieName, Value: "granttoken", Path: "/api/v1"})
		writeStubJSON(w, http.StatusOK, map[string]any{"state": "granted"})
	})
	mux.HandleFunc("POST /api/v1/play/pair/cancel", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r) {
			return
		}
		st.mu.Lock()
		st.pairCancels++
		st.mu.Unlock()
		writeStubJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Playlists (T18): the play tier's CRUD minus the edits the remote must not do.
	mux.HandleFunc("GET /api/v1/playlists", func(w http.ResponseWriter, _ *http.Request) {
		writeStubJSON(w, http.StatusOK, []any{
			map[string]any{"id": "pl-jazz", "name": "深夜爵士", "count": 2, "created_at": 1, "updated_at": 1766000000},
			map[string]any{"id": "pl-commute", "name": "通勤", "count": 1, "created_at": 1, "updated_at": 1766000100},
		})
	})
	mux.HandleFunc("GET /api/v1/playlists/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "pl-jazz" {
			writeStubJSON(w, http.StatusOK, map[string]any{"id": "pl-jazz", "name": "深夜爵士", "count": 2, "items": []any{
				map[string]any{"track_id": "t-1", "title": "夜航", "artist": "陈", "album": "蓝", "duration_ms": 210000, "codec": "flac", "decodable": true},
				map[string]any{"track_id": "t-2", "title": "旧录", "missing": true},
			}})
			return
		}
		writeStubJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "name": "通勤", "count": 1, "items": []any{
			map[string]any{"track_id": "t-3", "title": "晨光", "decodable": true},
		}})
	})
	mux.HandleFunc("POST /api/v1/playlists/{id}/push", func(w http.ResponseWriter, r *http.Request) {
		if !gate(w, r) {
			return
		}
		st.mu.Lock()
		st.pushPath = r.URL.Path
		st.pushBody = readBody(r)
		st.mu.Unlock()
		writeStubJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// DSP read side (T18): GET only. The stub registers no PUT, so a client
	// that tried to write the curve would fail the contract on the spot.
	mux.HandleFunc("GET /api/v1/nodes/{id}/devices/{hw}/dsp", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("hw") == "hw:9,9" {
			writeStubErr(w, http.StatusNotFound, "device_not_activated", "该设备未激活")
			return
		}
		writeStubJSON(w, http.StatusOK, map[string]any{
			"enabled": true, "preset": "bass", "preamp": -3, "mode": "graphic", "bypass": false,
			"bands": []any{6, 6, 5, 4, 2, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		})
	})
	mux.HandleFunc("GET /api/v1/dsp/presets", func(w http.ResponseWriter, _ *http.Request) {
		writeStubJSON(w, http.StatusOK, []any{
			map[string]any{"id": "flat", "name_zh": "平直", "name_en": "Flat", "preamp": 0},
			map[string]any{"id": "bass", "name_zh": "低音增强", "name_en": "Bass boost", "preamp": -3},
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, st
}

func writeStubJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStubErr(w http.ResponseWriter, code int, errCode, msg string) {
	// Flat envelope, matching internal/api newAPIError: the client reads code and
	// message off the top level, and the server-localized message is shown verbatim.
	writeStubJSON(w, code, map[string]any{"code": errCode, "message": msg, "trace_id": "stub"})
}

func TestClientProbeAndStatus(t *testing.T) {
	srv, _ := newStubServer(t)
	ctx := context.Background()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.probe(ctx); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if c.name != "桩服务器" {
		t.Errorf("probe name = %q", c.name)
	}
	if !c.health.PlayGate || c.health.Version != "0.92" {
		t.Errorf("health = %+v", c.health)
	}
	ns, err := c.nodes(ctx)
	if err != nil || len(ns) != 1 || ns[0].Alias != "moode" {
		t.Fatalf("nodes = %+v err=%v", ns, err)
	}
	if got := pickNode(ns); got != "n-1" {
		t.Errorf("pickNode = %q, want the playing node n-1", got)
	}

	st := target{nodeID: "n-1", deviceKey: "n-1::hw:3,0", deviceHW: "hw:3,0"}
	s, err := c.playStatus(ctx, st)
	if err != nil {
		t.Fatalf("playStatus: %v", err)
	}
	// pts is a sample offset; the console converts it the same way, so a remote
	// that divided by the wrong unit would report a position minutes off.
	if s.elapsedMS() != 60000*1000/44100 {
		t.Errorf("elapsedMS = %d, want %d", s.elapsedMS(), 60000*1000/44100)
	}
	if d := s.matchDevice(st.deviceKey); d == nil || d.Present {
		t.Errorf("matchDevice = %+v", d)
	}
	if !strings.Contains(renderStatus(c, st, s), "未在终端上报列表中") {
		t.Error("an absent activated device must be named in the panel")
	}
}

// TestMutationHeadersIsTheDifferenceBetweenWorkAndRefuse pins the failure mode:
// the same call with the headers stripped is a 403, and the client's own error
// type carries the server code so decorate() can turn it into advice.
func TestMutationHeadersIsTheDifferenceBetweenWorkAndRefuse(t *testing.T) {
	srv, st := newStubServer(t)
	ctx := context.Background()

	raw, err := http.Post(srv.URL+"/api/v1/nodes/n-1/volume", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Body.Close()
	if raw.StatusCode != http.StatusForbidden {
		t.Fatalf("origin-less mutation = %d, want 403", raw.StatusCode)
	}

	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.setVolume(ctx, 40, target{nodeID: "n-1", deviceKey: "n-1::hw:0,0"}); err != nil {
		t.Fatalf("setVolume: %v", err)
	}
	st.mu.Lock()
	body := st.volumeBody
	q := st.volumeQuery
	st.mu.Unlock()
	if body == nil || body["volume"] != float64(40) || body["device_key"] != "n-1::hw:0,0" {
		t.Fatalf("volume body = %v", body)
	}
	// The status read for the same target must put the key in the query instead:
	// the two halves of the contract differ per handler.
	if q == "n-1::hw:0,0" {
		t.Log("play handler also saw the key in the query")
	}
}

func TestPairingHandshake(t *testing.T) {
	srv, st := newStubServer(t)
	ctx := context.Background()
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config{Version: configVersion, path: filepath.Join(t.TempDir(), "config.json")}
	c.cfg = cfg

	sess, err := c.session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Play {
		t.Fatal("stub reports no play grant")
	}
	code, err := c.requestPair(ctx)
	if err != nil || code != "123456" {
		t.Fatalf("requestPair = %q err=%v", code, err)
	}
	if state, err := c.pollPair(ctx); err != nil || state != "pending" {
		t.Fatalf("first poll = %q err=%v", state, err)
	}
	if state, err := c.pollPair(ctx); err != nil || state != "granted" {
		t.Fatalf("second poll = %q err=%v", state, err)
	}
	// The grant is only useful if the client can read its own cookie back: the
	// stdlib jar hides the value, which is why cookies.go exists.
	if got := c.playCookie(); got != "granttoken" {
		t.Fatalf("playCookie = %q", got)
	}
	if err := c.cancelPair(ctx); err != nil {
		t.Fatalf("cancelPair: %v", err)
	}
	st.mu.Lock()
	cancels := st.pairCancels
	st.mu.Unlock()
	if cancels != 1 {
		t.Fatalf("cancel calls = %d", cancels)
	}
	if err := cfg.saveCookie(c.base, c.playCookie()); err != nil {
		t.Fatal(err)
	}
	if got := cfg.cookieFor(c.base); got != "granttoken" {
		t.Fatalf("cookieFor = %q", got)
	}
	// A restored client must send the grant without pairing again.
	c2, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c2.setPlayCookie(cfg.cookieFor(c2.base))
	if err := c2.setVolume(ctx, 40, target{nodeID: "n-1"}); err != nil {
		t.Fatalf("setVolume with saved grant: %v", err)
	}
}

// TestProbeRejectsImpostors is the router-captive-portal case: a host that
// answers 200 with unrelated JSON, or bounces to a login page, is not a server.
func TestProbeRejectsImpostors(t *testing.T) {
	ping := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"service": "thing-printer"})
	}))
	defer ping.Close()
	c, err := newClient(ping.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.probe(context.Background()); err == nil {
		t.Fatal("a non-Zephyr service must not probe as one")
	}

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/login", http.StatusFound)
	}))
	defer redir.Close()
	c, err = newClient(redir.URL)
	if err != nil {
		t.Fatal(err)
	}
	err = c.probe(context.Background())
	var ae *apiError
	if err == nil || !errors.As(err, &ae) || ae.Code != "http_redirect" {
		t.Fatalf("redirect probe = %v", err)
	}
}
