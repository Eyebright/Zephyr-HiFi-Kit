// Package eversolo reads the local control API of Eversolo (Zidoo) streamers:
// the same HTTP surface the official control app and the open-source Home
// Assistant integrations use. Everything here is deliberately read-only: the
// eversignal project measured that unknown library calls can lock the player's
// database for minutes, so this package only calls the two endpoints that
// project has proven safe on shipping firmware — getState and getModel.
//
// The value we extract is the one DLNA control cannot give: what the player's
// own output stage is actually emitting (everSoloPlayOutputInfo), which turns
// "we pushed a stream" into "the DAC is receiving this format, untouched".
package eversolo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const DefaultPort = 9529

// Client is one streamer's read API.
type Client struct {
	base string
	http *http.Client
}

// Dial points a client at a host on the default control port.
func Dial(host string) *Client {
	return &Client{
		base: fmt.Sprintf("http://%s:%d", host, DefaultPort),
		http: &http.Client{Timeout: 4 * time.Second},
	}
}

// Model identifies the device; only DMP-* units are streamers whose music
// state carries the output block Judge needs.
type Model struct {
	Model    string `json:"model"`
	Firmware string `json:"firmware"`
	Name     string `json:"deviceName"`
}

// IsStreamer reports whether this model is an Eversolo digital music player.
func (m *Model) IsStreamer() bool {
	return m != nil && strings.HasPrefix(strings.ToUpper(m.Model), "DMP-")
}

// GetModel asks the device what it is.
func (c *Client) GetModel(ctx context.Context) (*Model, error) {
	var out struct {
		Model    string `json:"model"`
		Firmware string `json:"firmware"`
		Device   string `json:"deviceName"`
	}
	if err := c.get(ctx, "/ZidooControlCenter/getModel", &out); err != nil {
		return nil, err
	}
	return &Model{Model: out.Model, Firmware: out.Firmware, Name: out.Device}, nil
}

// PauseIfPlaying yields the device: when the player's own engine is playing
// (state 4), one playOrPause toggle pauses it, so a DLNA stream can take the
// output instead of being dropped by the firmware seconds after START. The
// toggle is only ever sent while playing, never blind (measured by the HA
// integrations: playOrPause flips state, it does not name it).
func (c *Client) PauseIfPlaying(ctx context.Context) (bool, error) {
	st, err := c.GetState(ctx)
	if err != nil {
		return false, err
	}
	if st.StateNo != 4 {
		return false, nil
	}
	var res map[string]any
	if err := c.get(ctx, "/ZidooMusicControl/v2/playOrPause", &res); err != nil {
		return false, err
	}
	return true, nil
}

// State is the judged-relevant slice of getState, flattened at parse time.
// Every field is what the player reports, not what we asked it to play:
// InRate/InBits come from playingMusic, OutRate/OutCodec from the output
// stage, and the four flags are the processing the signal passes through.
type State struct {
	Playing  bool
	StateNo  int
	Title    string
	Artist   string
	Position int64 // ms
	Duration int64 // ms
	Container string
	InRate    int // Hz
	InBits    int
	OutRate   int // Hz at the DAC-facing output
	OutBits   int
	OutCodec  string // PCM, DSD, DOP64, …
	OutMQA    bool
	EQ        bool
	DSP       bool
	Voice     bool // sound-style processing
	Sub       bool // subwoofer crossover
	VolLocked bool // preamp locked = volume not touching the samples
	VolPct    int  // 100 = unity
}

func (c *Client) GetState(ctx context.Context) (*State, error) {
	var raw map[string]any
	if err := c.get(ctx, "/ZidooMusicControl/v2/getState", &raw); err != nil {
		return nil, err
	}
	st := &State{
		StateNo: int(num(raw["state"])),
		Playing: int(num(raw["state"])) == 4,
		Position: int64(num(raw["position"])),
		Duration: int64(num(raw["duration"])),
		EQ:       truthy(raw["eqActive"]),
		DSP:      truthy(raw["dspActive"]),
		Voice:    truthy(raw["voiceStyleActive"]),
		Sub:      truthy(raw["subActive"]),
	}
	if pm, ok := raw["playingMusic"].(map[string]any); ok {
		st.Title, _ = pm["title"].(string)
		st.Artist, _ = pm["artist"].(string)
		st.Container, _ = pm["extension"].(string)
		st.InRate = int(num(pm["sampleRateNumber"]))
		if st.InRate == 0 {
			st.InRate = parseRateText(pm["sampleRate"])
		}
		st.InBits = int(num(pm["bits"]))
	}
	if info, ok := raw["everSoloPlayInfo"].(map[string]any); ok {
		if out, ok := info["everSoloPlayOutputInfo"].(map[string]any); ok {
			st.OutCodec, _ = out["outPutDecodec"].(string)
			st.OutRate = int(num(out["outPutSampleRate"]))
			st.OutBits = int(num(out["outPutBits"]))
			st.OutMQA = num(out["outPutMqaType"]) != 0
		}
	}
	if vol, ok := raw["volumeData"].(map[string]any); ok {
		st.VolLocked = truthy(vol["isLock"])
		st.VolPct = int(num(vol["volume"]))
	}
	return st, nil
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("eversolo: %s: status %d", path, res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// num coerces the player's mixed number encodings: real JSON numbers, and
// strings like "96000" or "24" (both measured in getState on fw 1.6.40).
func num(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f
	default:
		return 0
	}
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		return s == "1" || s == "true" || s == "yes"
	case float64:
		return t != 0
	default:
		return false
	}
}

// parseRateText reads the display form "96 kHz" when the numeric field is absent.
func parseRateText(v any) int {
	s, _ := v.(string)
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "khz", "")
	s = strings.TrimSpace(s)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int(f * 1000)
}

// Verdict is the bit-perfect answer for one observed playback, in the shape
// the console renders. Reason is a code, never prose: the UI translates.
type Verdict struct {
	Seen     bool   `json:"-"`
	Model    string `json:"model,omitempty"`
	Firmware string `json:"firmware,omitempty"`
	Playing  bool   `json:"playing"`
	Title    string `json:"title,omitempty"`
	Position int64  `json:"position_ms,omitempty"`
	Duration int64  `json:"duration_ms,omitempty"`
	InRate   int    `json:"in_rate,omitempty"`
	InBits   int    `json:"in_bits,omitempty"`
	OutRate  int    `json:"out_rate,omitempty"`
	OutBits  int    `json:"out_bits,omitempty"`
	OutCodec string `json:"out_codec,omitempty"`
	EQ       bool   `json:"eq,omitempty"`
	DSP      bool   `json:"dsp,omitempty"`
	Voice    bool   `json:"voice,omitempty"`
	Sub      bool   `json:"sub,omitempty"`
	BitPerfect bool   `json:"bit_perfect"`
	Reason   string   `json:"reason,omitempty"` // pending|resampled|eq|dsp|voice|volume|dsd_conv|"" (ok)
}

// Judge compares the server's source format with the player's reported output,
// following the eversignal decision order: processing flags and rate equality
// first, DSD-in/out as its own pass, silence otherwise. srcRate/srcBits are
// what THIS server pushed (the decoded format), which is more trustworthy than
// the player's idea of the source for streamed items.
func Judge(st *State, srcRate, srcBits int, model string) Verdict {
	v := Verdict{Seen: true, Model: model, Playing: st.Playing, Title: st.Title,
		Position: st.Position, Duration: st.Duration,
		InRate: st.InRate, InBits: st.InBits,
		OutRate: st.OutRate, OutBits: st.OutBits, OutCodec: st.OutCodec,
		EQ: st.EQ, DSP: st.DSP, Voice: st.Voice, Sub: st.Sub}
	if st.OutRate == 0 {
		v.Reason = "pending" // output stage has not reported yet
		return v
	}
	want := srcRate
	if want == 0 {
		want = st.InRate
	}
	if want == 0 {
		v.Reason = "pending"
		return v
	}
	dsdOut := strings.HasPrefix(strings.ToUpper(st.OutCodec), "DSD") ||
		strings.HasPrefix(strings.ToUpper(st.OutCodec), "DOP")
	switch {
	case st.EQ:
		v.Reason = "eq"
	case st.DSP:
		v.Reason = "dsp"
	case st.Voice:
		v.Reason = "voice"
	case !st.VolLocked && st.VolPct > 0 && st.VolPct < 100:
		v.Reason = "volume" // digital attenuation changes the samples
	case dsdOut:
		// DSD out of a DSD source is the native path; the rate scale differs
		// (DSD64 reports 2822400 or a codec name), so equality is not checked.
		if srcRate == 0 || st.InRate == 0 || sameRate(st.OutRate, st.InRate) || st.InRate >= 2822400 || strings.HasPrefix(strings.ToUpper(st.Container), "DSD") {
			v.BitPerfect = true
		} else {
			v.Reason = "dsd_conv"
		}
	case sameRate(st.OutRate, want):
		v.BitPerfect = true
	default:
		v.Reason = "resampled"
	}
	return v
}

// sameRate tolerates the player's rounding (192000 vs 192000.0) and the
// DoP-in-PCM case where the PCM carrier doubles the DSD rate.
func sameRate(a, b int) bool {
	if a == 0 || b == 0 {
		return false
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= 1
}
