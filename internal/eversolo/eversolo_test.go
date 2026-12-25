package eversolo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// realState is the getState body captured from a DMP-A6 (fw v1.6.40) playing a
// 24/96 FLAC from its library, 2026-12-25, with the output block adjusted per
// case. Strings for numeric fields are exactly how the device sends them.
const realState = `{
  "state":4,"position":12345,"duration":218853,"playType":5,
  "eqActive":false,"dspActive":false,"voiceStyleActive":false,"subActive":false,
  "playingMusic":{"id":1638,"type":1,"title":"難得孤寂","artist":"A-Lin","album":"罪恶感",
    "extension":"flac","channels":2,"sampleRate":"96 kHz","sampleRateNumber":"96000",
    "bitrate":"2.96 Mbps","bits":"24","fileSize":"90.32 MB"},
  "everSoloPlayInfo":{
    "everSoloPlayAudioInfo":{"audioDecodec":"PCM","audioSampleRate":192000,"audioUrl":""},
    "everSoloPlayOutputInfo":{"outPutDecodec":"PCM","outPutSampleRate":96000,"outPutBits":24,"outPutMqaType":0},
    "dlnaPlayFrom":-1},
  "volumeData":{"isLock":true,"volume":100,"display":"-20.0dB"}
}`

func decode(t *testing.T, body string) *State {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	st := &State{
		Playing:  int(num(raw["state"])) == 4,
		Position: int64(num(raw["position"])),
		EQ:       truthy(raw["eqActive"]),
	}
	if pm, ok := raw["playingMusic"].(map[string]any); ok {
		st.Title, _ = pm["title"].(string)
		st.InRate = int(num(pm["sampleRateNumber"]))
		st.InBits = int(num(pm["bits"]))
	}
	if info, ok := raw["everSoloPlayInfo"].(map[string]any); ok {
		if out, ok := info["everSoloPlayOutputInfo"].(map[string]any); ok {
			st.OutCodec, _ = out["outPutDecodec"].(string)
			st.OutRate = int(num(out["outPutSampleRate"]))
		}
	}
	if vol, ok := raw["volumeData"].(map[string]any); ok {
		st.VolLocked = truthy(vol["isLock"])
		st.VolPct = int(num(vol["volume"]))
	}
	return st
}

func TestJudgeBitPerfectOnRateMatch(t *testing.T) {
	st := decode(t, realState)
	if st.InRate != 96000 || st.InBits != 24 || st.OutRate != 96000 || !st.Playing {
		t.Fatalf("parse wrong: %+v", st)
	}
	v := Judge(st, 96000, 24, "DMP-A6")
	if !v.BitPerfect || v.Reason != "" {
		t.Fatalf("verdict = %+v, want bit-perfect", v)
	}
}

func TestJudgeResampled(t *testing.T) {
	st := decode(t, realState)
	st.OutRate = 192000 // the mixer path: everything upsampled to 192k
	v := Judge(st, 96000, 24, "DMP-A6")
	if v.BitPerfect || v.Reason != "resampled" {
		t.Fatalf("verdict = %+v, want resampled", v)
	}
}

func TestJudgeProcessingFlagsWin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*State)
		reason string
	}{
		{"eq", func(s *State) { s.EQ = true }, "eq"},
		{"dsp", func(s *State) { s.DSP = true }, "dsp"},
		{"voice", func(s *State) { s.Voice = true }, "voice"},
		{"volume", func(s *State) { s.VolLocked = false; s.VolPct = 60 }, "volume"},
	} {
		st := decode(t, realState)
		tc.mutate(st)
		v := Judge(st, 96000, 24, "DMP-A6")
		if v.BitPerfect || v.Reason != tc.reason {
			t.Errorf("%s: verdict = %+v, want reason %q", tc.name, v, tc.reason)
		}
	}
}

func TestJudgePendingWithoutOutput(t *testing.T) {
	st := decode(t, realState)
	st.OutRate = 0
	if v := Judge(st, 96000, 24, "DMP-A6"); v.BitPerfect || v.Reason != "pending" {
		t.Fatalf("verdict = %+v, want pending", v)
	}
}

func TestJudgeDSDDirect(t *testing.T) {
	st := decode(t, realState)
	st.OutCodec = "DSD"
	st.OutRate = 2822400
	st.Container = "dff"
	v := Judge(st, 0, 0, "DMP-A6")
	if !v.BitPerfect {
		t.Fatalf("verdict = %+v, want bit-perfect DSD out", v)
	}
}

func TestParseRateTextFallback(t *testing.T) {
	if got := parseRateText("96 kHz"); got != 96000 {
		t.Fatalf("parseRateText = %d", got)
	}
	if got := parseRateText("192kHz"); got != 192000 {
		t.Fatalf("parseRateText = %d", got)
	}
}

func TestModelGate(t *testing.T) {
	if !(&Model{Model: "DMP-A6"}).IsStreamer() || (&Model{Model: "Z20 Pro"}).IsStreamer() {
		t.Fatal("IsStreamer misclassified")
	}
}

func TestPauseIfPlaying(t *testing.T) {
	var toggles int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ZidooMusicControl/v2/getState":
			if strings.Contains(r.URL.RawQuery, "idle") {
				w.Write([]byte(`{"state":0}`))
				return
			}
			w.Write([]byte(`{"state":4}`))
		case "/ZidooMusicControl/v2/playOrPause":
			toggles++
			w.Write([]byte(`{"status":200}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	paused, err := (&Client{base: srv.URL, http: srv.Client()}).PauseIfPlaying(context.Background())
	if err != nil || !paused || toggles != 1 {
		t.Fatalf("playing case: paused=%v err=%v toggles=%d", paused, err, toggles)
	}
	// idle device must not be toggled
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ZidooMusicControl/v2/getState" {
			w.Write([]byte(`{"state":0}`))
			return
		}
		t.Errorf("toggle sent while idle")
	}))
	defer srv2.Close()
	c3 := &Client{base: srv2.URL, http: srv2.Client()}
	paused, err = c3.PauseIfPlaying(context.Background())
	if err != nil || paused {
		t.Fatalf("idle case: paused=%v err=%v", paused, err)
	}
}
