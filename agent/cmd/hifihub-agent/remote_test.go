package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hifihub/agent/internal/remotecontrol"
	"hifihub/agent/internal/ui"
)

type fakeLocalPlaybackSource struct {
	playback ui.PlaybackState
	secret   string
}

func (f *fakeLocalPlaybackSource) Playback() ui.PlaybackState { return f.playback }
func (f *fakeLocalPlaybackSource) Secret() string             { return f.secret }

func TestLocalPlaybackControlRoutesActions(t *testing.T) {
	type seen struct {
		r    *http.Request
		body string
	}
	requests := make(chan seen, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests <- seen{r, string(b)}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	source := &fakeLocalPlaybackSource{secret: "node-secret"}
	control := localPlaybackControl(srv.Listener.Addr().String(), source)
	cases := []struct {
		action remotecontrol.Action
		state  ui.PlaybackState
		path   string
		body   string
	}{
		{remotecontrol.ActionPlay, ui.PlaybackState{}, "/local/api/playback/play", ""},
		{remotecontrol.ActionTogglePause, ui.PlaybackState{}, "/local/api/playback/play", ""},
		{remotecontrol.ActionTogglePause, ui.PlaybackState{State: "playing"}, "/local/api/playback/pause", ""},
		{remotecontrol.ActionTogglePause, ui.PlaybackState{State: "paused"}, "/local/api/playback/pause", ""},
		{remotecontrol.ActionStop, ui.PlaybackState{Playing: true}, "/local/api/playback/stop", ""},
		{remotecontrol.ActionNext, ui.PlaybackState{}, "/local/api/playback/next", ""},
		{remotecontrol.ActionPrev, ui.PlaybackState{}, "/local/api/playback/prev", ""},
		{remotecontrol.ActionVolumeUp, ui.PlaybackState{Volume: 40}, "/local/api/playback/volume", `{"volume":45}`},
		{remotecontrol.ActionVolumeUp, ui.PlaybackState{Volume: 98}, "/local/api/playback/volume", `{"volume":100}`},
		{remotecontrol.ActionVolumeDown, ui.PlaybackState{Volume: 40}, "/local/api/playback/volume", `{"volume":35}`},
		{remotecontrol.ActionVolumeDown, ui.PlaybackState{Volume: 2}, "/local/api/playback/volume", `{"volume":0}`},
		{remotecontrol.ActionMuteToggle, ui.PlaybackState{Volume: 30}, "/local/api/playback/volume", `{"volume":0}`},
		{remotecontrol.ActionMuteToggle, ui.PlaybackState{Volume: 0}, "/local/api/playback/volume", `{"volume":50}`},
	}
	for _, tc := range cases {
		source.playback = tc.state
		if err := control(context.Background(), tc.action); err != nil {
			t.Fatalf("%s: %v", tc.action, err)
		}
		got := <-requests
		if got.r.Method != http.MethodPost || got.r.URL.Path != tc.path {
			t.Fatalf("%s: %s %s, want POST %s", tc.action, got.r.Method, got.r.URL.Path, tc.path)
		}
		if got.body != tc.body {
			t.Fatalf("%s: body = %q, want %q", tc.action, got.body, tc.body)
		}
		if got.r.Header.Get("X-Node-Secret") != source.secret || got.r.Header.Get("X-Local-UI") != "" {
			t.Fatalf("%s: unexpected authorization headers", tc.action)
		}
	}
	source.playback = ui.PlaybackState{State: "stopped"}
	if err := control(context.Background(), remotecontrol.ActionStop); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-requests:
		t.Fatalf("stop while already stopped sent %s", got.r.URL.Path)
	default:
	}
	source.secret = "rotated-secret"
	if err := control(context.Background(), remotecontrol.ActionPlay); err != nil {
		t.Fatal(err)
	}
	if got := (<-requests).r.Header.Get("X-Node-Secret"); got != source.secret {
		t.Fatalf("secret header = %q, want current secret", got)
	}
	if err := control(context.Background(), remotecontrol.Action("unknown")); err == nil {
		t.Fatal("unknown action must fail")
	}
}

func TestLocalPlaybackControlSurfacesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"local control disabled"}`))
	}))
	defer srv.Close()
	control := localPlaybackControl(srv.Listener.Addr().String(), &fakeLocalPlaybackSource{playback: ui.PlaybackState{Playing: true}})
	err := control(context.Background(), remotecontrol.ActionStop)
	if err == nil || !strings.Contains(err.Error(), "local control disabled") {
		t.Fatalf("error = %v", err)
	}
}

func TestLocalPlaybackControlDoesNotFollowRedirects(t *testing.T) {
	followed := make(chan struct{}, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed <- struct{}{}
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()
	control := localPlaybackControl(srv.Listener.Addr().String(), &fakeLocalPlaybackSource{secret: "node-secret"})
	if err := control(context.Background(), remotecontrol.ActionPlay); err == nil {
		t.Fatal("redirect must not be treated as success")
	}
	select {
	case <-followed:
		t.Fatal("playback request followed a redirect")
	default:
	}
}

func TestLoopbackConsoleURL(t *testing.T) {
	cases := map[string]string{
		"0.0.0.0:8080":      "http://127.0.0.1:8080",
		"[::]:8080":         "http://[::1]:8080",
		"127.0.0.1:8090":    "http://127.0.0.1:8090",
		"192.168.0.55:8080": "http://192.168.0.55:8080",
	}
	for listen, want := range cases {
		got, err := loopbackConsoleURL(listen)
		if err != nil || got != want {
			t.Fatalf("%s: got %q, %v; want %q", listen, got, err, want)
		}
	}
	if _, err := loopbackConsoleURL("invalid"); err == nil {
		t.Fatal("invalid listen address must fail")
	}
}

func TestPlaybackActionRequestRejectsUnknown(t *testing.T) {
	if _, _, err := playbackActionRequest(remotecontrol.Action("restart"), ui.PlaybackState{}); err == nil {
		t.Fatal("unknown action must fail")
	}
}
