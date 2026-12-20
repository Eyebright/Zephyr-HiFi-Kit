package ui

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hifihub/agent/internal/audio"
	"hifihub/agent/internal/model"
	"hifihub/agent/internal/remotecontrol"
	"hifihub/agent/internal/serverclient"
	"hifihub/agent/internal/sysinfo"
)

type fakeBackend struct {
	lastServerURL string
	lastZATAddr   string
	lastZATTLS    string
	lastZATSPKI   string
	installed     map[string]bool
	enabled       map[string]bool
	lastVersion   string
	lastConfig    map[string]string
	powerAction   string
	failInstall   bool
	gate          GateState
	osChecks      int
	upgPackages   []string
	netdiags      int

	deviceStatus      audio.DeviceReport
	compatibility     sysinfo.CompatibilityReport
	compatibilityRuns int

	playback       PlaybackState
	playbackErr    error
	playbackPaused bool
	pauseCalls     int
	playCalls      int
	stopCalls      int
	seekPTS        uint64
	volumeSet      int
	deviceSet      string
	queue          serverclient.QueueState
	queueErr       error
	history        []serverclient.HistoryEntry
	historyErr     error
	historyLimit   int
	nextCalls      int
	prevCalls      int
	jumpCalls      []int
	sleepMinutes   []int
	sleepCancelled int
	sleepState     SleepState
	sleepErr       error
}

func newFake() *fakeBackend {
	return &fakeBackend{
		installed:     map[string]bool{},
		enabled:       map[string]bool{},
		gate:          GateState{AllowLocal: true},
		deviceStatus:  audio.DeviceReport{Devices: []audio.ALSADevice{{Card: 1, Device: 0, Name: "DAC", HW: "hw:1,0"}}, Available: true},
		compatibility: sysinfo.CompatibilityReport{Status: sysinfo.CompatibilityPass, Flavor: "management", Checks: []sysinfo.CompatibilityCheck{}},
	}
}

func (f *fakeBackend) Identity(context.Context) Identity {
	return Identity{NodeID: "n-test", Alias: "living-pi", Arch: "arm64", Registered: true, ServerReachable: true, SystemAvailable: true, AllowPower: true, AllowLocal: true, AgentVersion: "0.1.0", BuildFlavor: "management"}
}
func (f *fakeBackend) Services(context.Context) []ServiceStatus {
	var out []ServiceStatus
	for _, d := range model.PrimaryServices() {
		out = append(out, ServiceStatus{
			AppID: d.AppID, Name: d.Name, Protocol: d.Protocol, Primary: true,
			Installed: f.installed[d.AppID], Enabled: f.enabled[d.AppID], Running: f.enabled[d.AppID],
			ConfigFields: d.ConfigFields, OccupiesDAC: d.OccupiesDAC,
		})
	}
	return out
}
func (f *fakeBackend) Metrics() sysinfo.Metrics {
	return sysinfo.Metrics{CPUPercent: 12, MemPercent: 40, TempC: 45}
}
func (f *fakeBackend) Compatibility(audio.DeviceReport) sysinfo.CompatibilityReport {
	return f.compatibility
}
func (f *fakeBackend) RefreshCompatibility(audio.DeviceReport) sysinfo.CompatibilityReport {
	f.compatibilityRuns++
	return f.compatibility
}
func (f *fakeBackend) DAC() []audio.Holder {
	return []audio.Holder{{PID: 9, Process: "shairport-sync", Device: "/dev/snd/pcmC1D0p"}}
}
func (f *fakeBackend) DeviceStatus() audio.DeviceReport { return f.deviceStatus }
func (f *fakeBackend) Devices() []audio.ALSADevice      { return f.deviceStatus.Devices }
func (f *fakeBackend) Catalog(context.Context) ([]CatalogEntry, error) {
	return []CatalogEntry{{AppID: "shairport-sync", Name: "AirPlay", Versions: []string{"4.3.2"}}}, nil
}
func (f *fakeBackend) Install(_ context.Context, app, ver string, cfg map[string]string) error {
	if f.failInstall {
		return errors.New("integrity check failed")
	}
	f.installed[app] = true
	f.enabled[app] = true
	f.lastVersion = ver
	f.lastConfig = cfg
	return nil
}
func (f *fakeBackend) Uninstall(_ context.Context, app string) error {
	delete(f.installed, app)
	delete(f.enabled, app)
	return nil
}
func (f *fakeBackend) Enable(app string) error  { f.enabled[app] = true; return nil }
func (f *fakeBackend) Disable(app string) error { f.enabled[app] = false; return nil }
func (f *fakeBackend) Configure(app string, cfg map[string]string) error {
	f.lastConfig = cfg
	return nil
}
func (f *fakeBackend) SetServerEndpoint(serverURL, zatAddr, tlsMode, spki string) (bool, error) {
	f.lastServerURL, f.lastZATAddr = serverURL, zatAddr
	f.lastZATTLS, f.lastZATSPKI = tlsMode, spki
	return true, nil
}

func (f *fakeBackend) Power(action string) error { f.powerAction = action; return nil }
func (f *fakeBackend) GateState() GateState      { return f.gate }
func (f *fakeBackend) Secret() string            { return f.gate.Secret }
func (f *fakeBackend) OSCheck(context.Context) serverclient.CommandResult {
	f.osChecks++
	return serverclient.CommandResult{Status: "ok", Log: "check log", Data: map[string]any{
		"last_check": int64(1700000000), "reboot_required": false, "packages": []any{},
	}}
}
func (f *fakeBackend) OSUpgrade(_ context.Context, packages []string) serverclient.CommandResult {
	f.upgPackages = packages
	return serverclient.CommandResult{Status: "ok", Log: "upgrade log"}
}
func (f *fakeBackend) Netdiag(context.Context) serverclient.CommandResult {
	f.netdiags++
	return serverclient.CommandResult{Status: "ok", Log: "netdiag log", Data: map[string]any{
		"at": int64(1700000000), "results": []any{},
	}}
}

func (f *fakeBackend) Playback() PlaybackState            { return f.playback }
func (f *fakeBackend) PlaybackPlay(context.Context) error { f.playCalls++; return f.playbackErr }
func (f *fakeBackend) PlaybackPause() (bool, error) {
	f.pauseCalls++
	f.playbackPaused = !f.playbackPaused
	return f.playbackPaused, f.playbackErr
}
func (f *fakeBackend) PlaybackStop() error { f.stopCalls++; return f.playbackErr }
func (f *fakeBackend) PlaybackSeek(pts uint64) error {
	f.seekPTS = pts
	return f.playbackErr
}
func (f *fakeBackend) PlaybackVolume(v int) error {
	f.volumeSet = v
	return f.playbackErr
}
func (f *fakeBackend) PlaybackDevice(dev string) error {
	f.deviceSet = dev
	return f.playbackErr
}
func (f *fakeBackend) PlaybackQueue(context.Context) (serverclient.QueueState, error) {
	return f.queue, f.queueErr
}
func (f *fakeBackend) PlaybackHistory(_ context.Context, limit int) ([]serverclient.HistoryEntry, error) {
	f.historyLimit = limit
	return f.history, f.historyErr
}
func (f *fakeBackend) PlaybackNext(context.Context) error { f.nextCalls++; return f.queueErr }
func (f *fakeBackend) PlaybackPrev(context.Context) error { f.prevCalls++; return f.queueErr }
func (f *fakeBackend) PlaybackJump(_ context.Context, index int) error {
	f.jumpCalls = append(f.jumpCalls, index)
	return f.queueErr
}
func (f *fakeBackend) SleepState(context.Context) SleepState { return f.sleepState }
func (f *fakeBackend) SetSleepTimer(_ context.Context, minutes int) (int64, error) {
	f.sleepMinutes = append(f.sleepMinutes, minutes)
	if f.sleepErr != nil {
		return 0, f.sleepErr
	}
	return 1700000000 + int64(minutes)*60, nil
}
func (f *fakeBackend) CancelSleep(context.Context) error {
	f.sleepCancelled++
	return f.sleepErr
}

func do(t *testing.T, h http.Handler, method, path, body string) (int, string) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestServesIndex(t *testing.T) {
	h := New(newFake()).Handler()
	code, body := do(t, h, "GET", "/", "")
	if code != 200 || !strings.Contains(body, "Zephyr HiFi Kit") || !strings.Contains(body, "和风HiFi音乐播放套件") {
		t.Fatalf("index: %d %s", code, body[:min(80, len(body))])
	}
	if code, _ := do(t, h, "GET", "/app.js", ""); code != 200 {
		t.Fatal("app.js not served")
	}
	if code, _ := do(t, h, "GET", "/style.css", ""); code != 200 {
		t.Fatal("style.css not served")
	}
	for _, id := range []string{
		"np-cover", "np-pause-icon", "np-queue-list", "component-list", "component-summary",
		"compat-status", "compat-checks", "btn-compat-refresh", "audio-current", "dev-list", "dac-list",
	} {
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Fatalf("index missing %s", id)
		}
	}
	for _, old := range []string{`id="cards"`, `id="dac-panel"`, `id="dev-panel"`} {
		if strings.Contains(body, old) {
			t.Fatalf("index still contains obsolete element %s", old)
		}
	}
}

func TestServesBrandIcons(t *testing.T) {
	h := New(newFake()).Handler()
	_, body := do(t, h, "GET", "/", "")
	for _, want := range []string{
		`<link rel="icon" href="favicon.svg" type="image/svg+xml">`,
		`<link rel="icon" href="favicon.ico" sizes="any">`,
		`<link rel="apple-touch-icon" href="apple-touch-icon.png">`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("index head missing %s", want)
		}
	}
	for _, p := range []string{"/favicon.svg", "/favicon.ico", "/apple-touch-icon.png"} {
		if code, asset := do(t, h, "GET", p, ""); code != 200 || asset == "" {
			t.Fatalf("%s: %d", p, code)
		}
	}
	code, svg := do(t, h, "GET", "/favicon.svg", "")
	if code != 200 || !strings.Contains(svg, "url(#brandg)") {
		t.Fatal("the terminal console must serve the gradient gold mark")
	}
	if !strings.Contains(body, `class="logo"`) || !strings.Contains(body, "url(#brandg)") {
		t.Fatal("the terminal console header must show the gradient gold brand mark")
	}
	if strings.Contains(body, "◉") {
		t.Fatal("the header still uses the placeholder logo glyph")
	}
	shared, err := os.ReadFile("../../../docs/favicon.svg")
	if err != nil {
		t.Skip("website brand icon not available")
	}
	if string(shared) != svg {
		t.Fatal("the terminal console icon has drifted from the website favicon")
	}
}

func TestStatusEndpoint(t *testing.T) {
	h := New(newFake()).Handler()
	code, body := do(t, h, "GET", "/local/api/status", "")
	if code != 200 {
		t.Fatalf("status: %d", code)
	}
	var m map[string]any
	json.Unmarshal([]byte(body), &m)
	for _, k := range []string{"identity", "metrics", "compatibility", "services", "dac", "devices", "device_status"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("status missing %s", k)
		}
	}
}

func TestCompatibilityRefreshEndpoint(t *testing.T) {
	f := newFake()
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/compatibility/refresh", "")
	if code != 200 || f.compatibilityRuns != 1 || !strings.Contains(body, `"status":"pass"`) {
		t.Fatalf("refresh: code=%d runs=%d body=%s", code, f.compatibilityRuns, body)
	}
}

func TestInstallEnableDisableUninstall(t *testing.T) {
	f := newFake()
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/services/shairport-sync/install", `{"version":"4.3.2","config":{"airplay_name":"客厅"}}`)
	if code != 200 {
		t.Fatalf("install: %d %s", code, body)
	}
	if f.lastVersion != "4.3.2" || f.lastConfig["airplay_name"] != "客厅" {
		t.Fatalf("install args: %s %v", f.lastVersion, f.lastConfig)
	}
	if !f.installed["shairport-sync"] {
		t.Fatal("not installed")
	}
	if code, _ := do(t, h, "POST", "/local/api/services/shairport-sync/disable", ""); code != 200 || f.enabled["shairport-sync"] {
		t.Fatal("disable failed")
	}
	if code, _ := do(t, h, "POST", "/local/api/services/shairport-sync/enable", ""); code != 200 || !f.enabled["shairport-sync"] {
		t.Fatal("enable failed")
	}
	if code, _ := do(t, h, "POST", "/local/api/services/shairport-sync/config", `{"config":{"dac_device":"hw:2,0"}}`); code != 200 || f.lastConfig["dac_device"] != "hw:2,0" {
		t.Fatal("config failed")
	}
	if code, _ := do(t, h, "POST", "/local/api/services/shairport-sync/uninstall", ""); code != 200 || f.installed["shairport-sync"] {
		t.Fatal("uninstall failed")
	}
}

func TestInstallErrorPropagates(t *testing.T) {
	f := newFake()
	f.failInstall = true
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/services/shairport-sync/install", `{}`)
	if code != 400 || !strings.Contains(body, "integrity") {
		t.Fatalf("expected 400 integrity error, got %d %s", code, body)
	}
}

func TestPowerValidation(t *testing.T) {
	f := newFake()
	h := New(f).Handler()
	if code, _ := do(t, h, "POST", "/local/api/power", `{"action":"halt"}`); code != 400 {
		t.Fatal("invalid power action must be rejected")
	}
	if code, _ := do(t, h, "POST", "/local/api/power", `{"action":"reboot"}`); code != 200 || f.powerAction != "reboot" {
		t.Fatal("reboot failed")
	}
	if code, _ := do(t, h, "POST", "/local/api/power", `{"action":"shutdown"}`); code != 200 || f.powerAction != "shutdown" {
		t.Fatal("shutdown failed")
	}
}

func doWithSecret(t *testing.T, h http.Handler, method, path, body, secret string) (int, string) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if secret != "" {
		r.Header.Set("X-Node-Secret", secret)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestGateSecret(t *testing.T) {
	f := newFake()
	f.gate.Secret = "s3cret"
	h := New(f).Handler()
	if code, _ := do(t, h, "GET", "/local/api/status", ""); code != 200 {
		t.Fatal("GET status must stay open without a secret")
	}
	if code, body := do(t, h, "POST", "/local/api/services/shairport-sync/install", `{}`); code != 403 || !strings.Contains(body, "X-Node-Secret") {
		t.Fatalf("missing secret: %d %s", code, body)
	}
	if code, _ := doWithSecret(t, h, "POST", "/local/api/services/shairport-sync/install", `{}`, "wrong"); code != 403 {
		t.Fatal("wrong secret must be rejected")
	}
	if code, body := doWithSecret(t, h, "POST", "/local/api/services/shairport-sync/install", `{"version":"4.3.2"}`, "s3cret"); code != 200 || !f.installed["shairport-sync"] {
		t.Fatalf("correct secret: %d %s", code, body)
	}
	// The standalone local console authenticates with the X-Local-UI marker.
	req := httptest.NewRequest("POST", "/local/api/services/shairport-sync/install", strings.NewReader(`{"version":"4.3.2"}`))
	req.Header.Set("X-Local-UI", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("local UI marker: %d %s", w.Code, w.Body.String())
	}
}

func TestGateAllowLocalFalse(t *testing.T) {
	f := newFake()
	f.gate.AllowLocal = false
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/services/shairport-sync/install", `{}`)
	if code != 403 || !strings.Contains(body, "ALLOW_LOCAL=false") {
		t.Fatalf("allow_local gate: %d %s", code, body)
	}
	req := httptest.NewRequest("POST", "/local/api/services/shairport-sync/install", strings.NewReader(`{}`))
	req.Header.Set("X-Local-UI", "1")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "ALLOW_LOCAL=false") {
		t.Fatalf("marker must not bypass ALLOW_LOCAL=false: %d %s", w.Code, w.Body.String())
	}
	if code, _ := do(t, h, "GET", "/local/api/status", ""); code != 200 {
		t.Fatal("GET must stay open when ALLOW_LOCAL=false")
	}
	if f.installed["shairport-sync"] {
		t.Fatal("install must not run when ALLOW_LOCAL=false")
	}
}

func TestGatePlayProtect(t *testing.T) {
	f := newFake()
	f.gate.Playing = true
	f.gate.PlayProtect = true
	h := New(f).Handler()
	for _, path := range []string{"/local/api/services/shairport-sync/install", "/local/api/power", "/local/api/os/upgrade", "/local/api/netdiag"} {
		code, body := do(t, h, "POST", path, `{"action":"reboot"}`)
		if code != 403 || !strings.Contains(body, "FR-3.10") {
			t.Fatalf("play-protect gate %s: %d %s", path, code, body)
		}
	}
	if f.powerAction != "" || f.osChecks != 0 || f.netdiags != 0 {
		t.Fatal("no mutation may run while play-protected")
	}
	f.gate.PlayProtect = false
	if code, _ := do(t, h, "POST", "/local/api/power", `{"action":"reboot"}`); code != 200 || f.powerAction != "reboot" {
		t.Fatal("playing without play_protect must be allowed")
	}
}

func TestSecretEndpoint(t *testing.T) {
	f := newFake()
	f.gate.Secret = "s3cret"
	h := New(f).Handler()
	// httptest.NewRequest uses a non-loopback RemoteAddr (192.0.2.1).
	if code, _ := do(t, h, "GET", "/local/api/secret", ""); code != 403 {
		t.Fatal("secret endpoint must reject non-loopback callers")
	}
	for _, addr := range []string{"127.0.0.1:54321", "[::1]:54321"} {
		r := httptest.NewRequest("GET", "/local/api/secret", nil)
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("loopback secret (%s): %d", addr, w.Code)
		}
		var m map[string]string
		json.Unmarshal([]byte(w.Body.String()), &m)
		if m["secret"] != "s3cret" {
			t.Fatalf("secret payload: %v", m)
		}
	}
}

func TestOSAndNetdiagRoutes(t *testing.T) {
	f := newFake()
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/os/check", "")
	if code != 200 || !strings.Contains(body, "check log") || f.osChecks != 1 {
		t.Fatalf("os check: %d %s", code, body)
	}
	code, body = do(t, h, "POST", "/local/api/os/upgrade", `{"packages":["alsa-utils","curl"]}`)
	if code != 200 || !strings.Contains(body, "upgrade log") {
		t.Fatalf("os upgrade: %d %s", code, body)
	}
	if len(f.upgPackages) != 2 || f.upgPackages[0] != "alsa-utils" || f.upgPackages[1] != "curl" {
		t.Fatalf("upgrade packages: %v", f.upgPackages)
	}
	code, body = do(t, h, "POST", "/local/api/netdiag", "")
	if code != 200 || !strings.Contains(body, "netdiag log") || f.netdiags != 1 {
		t.Fatalf("netdiag: %d %s", code, body)
	}
}

func TestPlaybackRouteOpen(t *testing.T) {
	f := newFake()
	f.playback = PlaybackState{Connected: true, State: "playing", Playing: true, Title: "夜曲", PTS: 1000, Volume: 80, BufferMS: 250}
	h := New(f).Handler()
	code, body := do(t, h, "GET", "/local/api/playback", "")
	if code != 200 || !strings.Contains(body, "夜曲") || !strings.Contains(body, "playing") {
		t.Fatalf("playback GET: %d %s", code, body)
	}
	// Read stays open even when local mutation is disabled.
	f.gate.AllowLocal = false
	if code, _ := do(t, h, "GET", "/local/api/playback", ""); code != 200 {
		t.Fatal("playback GET must stay open when ALLOW_LOCAL=false")
	}
}

func TestPlaybackQueueRoutes(t *testing.T) {
	f := newFake()
	f.queue = serverclient.QueueState{NodeID: "n-1", Position: 1,
		Tracks: []serverclient.QueueTrack{{TrackID: "t1"}, {TrackID: "t2"}}}
	f.gate.Playing = true
	f.gate.PlayProtect = true
	h := New(f).Handler()
	if code, body := do(t, h, "GET", "/local/api/playback/queue", ""); code != 200 || !strings.Contains(body, `"position":1`) {
		t.Fatalf("queue get: %d %s", code, body)
	}
	// prev/next are playback controls: allowed while play-protection blocks others.
	if code, _ := do(t, h, "POST", "/local/api/playback/next", ""); code != 200 || f.nextCalls != 1 {
		t.Fatalf("next during playback: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/prev", ""); code != 200 || f.prevCalls != 1 {
		t.Fatalf("prev during playback: %d", code)
	}
	f.gate.AllowLocal = false
	if code, _ := do(t, h, "POST", "/local/api/playback/next", ""); code != 403 {
		t.Fatal("next must honor ALLOW_LOCAL")
	}
	f.gate.AllowLocal = true
	f.queueErr = errors.New("server offline")
	if code, _ := do(t, h, "GET", "/local/api/playback/queue", ""); code != 502 {
		t.Fatalf("queue read error: %d", code)
	}
	if code, body := do(t, h, "POST", "/local/api/playback/next", ""); code != 400 || !strings.Contains(body, "server offline") {
		t.Fatalf("next error: %d %s", code, body)
	}
}

func TestPlaybackHistoryRoutes(t *testing.T) {
	f := newFake()
	f.history = []serverclient.HistoryEntry{{TrackID: "t1", Title: "月光", Artist: "Beethoven"}}
	f.gate.AllowLocal = false
	h := New(f).Handler()
	// The read stays open like the queue read, even with mutations disabled.
	if code, body := do(t, h, "GET", "/local/api/playback/history", ""); code != 200 || !strings.Contains(body, "月光") {
		t.Fatalf("history get: %d %s", code, body)
	}
	if f.historyLimit != 5 {
		t.Fatalf("default history limit = %d, want 5", f.historyLimit)
	}
	if code, _ := do(t, h, "GET", "/local/api/playback/history?limit=3", ""); code != 200 || f.historyLimit != 3 {
		t.Fatalf("limit=3: code %d limit %d", code, f.historyLimit)
	}
	if code, _ := do(t, h, "GET", "/local/api/playback/history?limit=999", ""); code != 200 || f.historyLimit != 10 {
		t.Fatalf("limit clamp: code %d limit %d", code, f.historyLimit)
	}
	// An empty history serializes as [], never null, so the panel can trust it.
	f.history = nil
	if code, body := do(t, h, "GET", "/local/api/playback/history", ""); code != 200 || !strings.Contains(body, "[]") {
		t.Fatalf("empty history: %d %s", code, body)
	}
	// A server failure surfaces as 502 instead of a silent empty list.
	f.historyErr = errors.New("server unreachable")
	if code, body := do(t, h, "GET", "/local/api/playback/history", ""); code != 502 || !strings.Contains(body, "server unreachable") {
		t.Fatalf("history error: %d %s", code, body)
	}
}

func TestPlaybackControlsBypassPlayProtect(t *testing.T) {
	f := newFake()
	f.gate.Playing = true
	f.gate.PlayProtect = true
	h := New(f).Handler()

	// Playback controls are playback itself (PROTOCOL.md §11): they must work
	// while playing, unlike install/power which the play gate blocks.
	if code, body := do(t, h, "POST", "/local/api/playback/pause", ""); code != 200 || !strings.Contains(body, "paused") || f.pauseCalls != 1 {
		t.Fatalf("pause during playback: %d %s", code, body)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/play", ""); code != 200 || f.playCalls != 1 {
		t.Fatalf("play during playback: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/stop", ""); code != 200 || f.stopCalls != 1 {
		t.Fatalf("stop during playback: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/volume", `{"volume":50}`); code != 200 || f.volumeSet != 50 {
		t.Fatalf("volume during playback: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/seek", `{"pts":12345}`); code != 200 || f.seekPTS != 12345 {
		t.Fatalf("seek during playback: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/device", `{"device":"hw:1,0"}`); code != 200 || f.deviceSet != "hw:1,0" {
		t.Fatalf("device during playback: %d", code)
	}

	// Non-playback mutations remain blocked by FR-3.10.
	if code, body := do(t, h, "POST", "/local/api/services/shairport-sync/install", `{}`); code != 403 || !strings.Contains(body, "FR-3.10") {
		t.Fatalf("install must be play-protected: %d %s", code, body)
	}
	if code, _ := do(t, h, "POST", "/local/api/power", `{"action":"reboot"}`); code != 403 {
		t.Fatal("power must be play-protected")
	}
	if f.installed["shairport-sync"] || f.powerAction != "" {
		t.Fatal("no non-playback mutation may run while play-protected")
	}
}

func TestPlaybackControlsGated(t *testing.T) {
	f := newFake()
	h := New(f).Handler()

	// ALLOW_LOCAL=false blocks playback controls too.
	f.gate.AllowLocal = false
	if code, body := do(t, h, "POST", "/local/api/playback/stop", ""); code != 403 || !strings.Contains(body, "ALLOW_LOCAL=false") {
		t.Fatalf("allow_local gate on playback: %d %s", code, body)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/play", ""); code != 403 || f.playCalls != 0 {
		t.Fatalf("allow_local gate on play: %d", code)
	}
	if f.stopCalls != 0 {
		t.Fatal("stop must not run when ALLOW_LOCAL=false")
	}

	// Node secret required when set.
	f.gate.AllowLocal = true
	f.gate.Secret = "s3cret"
	if code, _ := do(t, h, "POST", "/local/api/playback/play", ""); code != 403 {
		t.Fatal("missing secret must block playback start")
	}
	if code, _ := doWithSecret(t, h, "POST", "/local/api/playback/play", "", "wrong"); code != 403 {
		t.Fatal("wrong secret must block playback start")
	}
	if code, _ := doWithSecret(t, h, "POST", "/local/api/playback/play", "", "s3cret"); code != 200 || f.playCalls != 1 {
		t.Fatalf("correct secret for play: %d", code)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/stop", ""); code != 403 {
		t.Fatal("missing secret must block playback control")
	}
	if code, _ := doWithSecret(t, h, "POST", "/local/api/playback/stop", "", "wrong"); code != 403 {
		t.Fatal("wrong secret must block playback control")
	}
	if code, _ := doWithSecret(t, h, "POST", "/local/api/playback/stop", "", "s3cret"); code != 200 || f.stopCalls != 1 {
		t.Fatalf("correct secret: %d", code)
	}
}

func TestPlaybackErrorPropagates(t *testing.T) {
	f := newFake()
	f.playbackErr = errors.New("未连接到服务端 ZAT")
	h := New(f).Handler()
	code, body := do(t, h, "POST", "/local/api/playback/stop", "")
	if code != 400 || !strings.Contains(body, "ZAT") {
		t.Fatalf("expected 400 playback error, got %d %s", code, body)
	}
	code, body = do(t, h, "POST", "/local/api/playback/play", "")
	if code != 400 || !strings.Contains(body, "ZAT") {
		t.Fatalf("expected 400 play error, got %d %s", code, body)
	}
}

// T15: queue jump is a playback control — gated by ALLOW_LOCAL/secret, allowed
// during play-protection, negative indexes rejected before the backend sees them.
func TestPlaybackJumpRoute(t *testing.T) {
	f := newFake()
	f.gate.Playing = true
	f.gate.PlayProtect = true
	h := New(f).Handler()
	if code, body := do(t, h, "POST", "/local/api/playback/jump", `{"index":2}`); code != 200 || len(f.jumpCalls) != 1 || f.jumpCalls[0] != 2 {
		t.Fatalf("jump during playback: %d %s %+v", code, body, f.jumpCalls)
	}
	if code, body := do(t, h, "POST", "/local/api/playback/jump", `{"index":-1}`); code != 400 || len(f.jumpCalls) != 1 {
		t.Fatalf("negative jump: %d %s", code, body)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/jump", `not json`); code != 400 {
		t.Fatal("bad JSON jump must be 400")
	}
	f.gate.AllowLocal = false
	if code, _ := do(t, h, "POST", "/local/api/playback/jump", `{"index":0}`); code != 403 {
		t.Fatal("jump must honor ALLOW_LOCAL")
	}
	f.gate.AllowLocal = true
	f.queueErr = errors.New("server offline")
	if code, body := do(t, h, "POST", "/local/api/playback/jump", `{"index":1}`); code != 400 || !strings.Contains(body, "server offline") {
		t.Fatalf("jump error passthrough: %d %s", code, body)
	}
}

// T15: the local sleep timer reads through the open GET, arms via POST
// (including the minutes=0 cancel verb) and cancels via DELETE.
func TestPlaybackSleepRoutes(t *testing.T) {
	f := newFake()
	f.sleepState = SleepState{LocalStopAt: 1700003600, StopAt: 1700003600, Source: "local"}
	h := New(f).Handler()
	if code, body := do(t, h, "GET", "/local/api/playback/sleep", ""); code != 200 ||
		!strings.Contains(body, `"local_stop_at":1700003600`) || !strings.Contains(body, `"source":"local"`) {
		t.Fatalf("sleep get: %d %s", code, body)
	}
	// GET stays open even when local mutation is disabled.
	f.gate.AllowLocal = false
	if code, _ := do(t, h, "GET", "/local/api/playback/sleep", ""); code != 200 {
		t.Fatal("sleep GET must stay open when ALLOW_LOCAL=false")
	}
	f.gate.AllowLocal = true
	if code, body := do(t, h, "POST", "/local/api/playback/sleep", `{"minutes":30}`); code != 200 ||
		!strings.Contains(body, `"source":"local"`) || len(f.sleepMinutes) != 1 || f.sleepMinutes[0] != 30 {
		t.Fatalf("sleep set: %d %s %+v", code, body, f.sleepMinutes)
	}
	if code, _ := do(t, h, "POST", "/local/api/playback/sleep", `{"minutes":0}`); code != 200 || f.sleepCancelled != 1 {
		t.Fatal("minutes=0 must cancel")
	}
	if code, _ := do(t, h, "DELETE", "/local/api/playback/sleep", ""); code != 200 || f.sleepCancelled != 2 {
		t.Fatal("DELETE must cancel")
	}
	f.gate.AllowLocal = false
	if code, _ := do(t, h, "POST", "/local/api/playback/sleep", `{"minutes":15}`); code != 403 {
		t.Fatal("sleep set must honor ALLOW_LOCAL")
	}
	f.sleepErr = errors.New("保存定时失败")
	f.gate.AllowLocal = true
	if code, body := do(t, h, "POST", "/local/api/playback/sleep", `{"minutes":15}`); code != 400 || !strings.Contains(body, "保存定时失败") {
		t.Fatalf("sleep set error: %d %s", code, body)
	}
}

func TestStatusIncludesRemoteControl(t *testing.T) {
	f := newFake()
	f.gate.Secret = "node-secret"
	s := New(f)
	s.SetRemoteStatus(func() remotecontrol.Status {
		return remotecontrol.Status{Enabled: true, Supported: true, Running: true, ActionCount: 2}
	})
	code, body := do(t, s.Handler(), "GET", "/local/api/status", "")
	if code != 200 || !strings.Contains(body, `"remote_control"`) || !strings.Contains(body, `"action_count":2`) {
		t.Fatalf("status: %d %s", code, body)
	}
	if strings.Contains(body, f.gate.Secret) {
		t.Fatal("status exposed the node secret")
	}
}

func TestIdentityEndpointSignsNonce(t *testing.T) {
	f := newFake()
	f.gate.Secret = "node-secret"
	srv := httptest.NewServer(New(f).Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/local/api/identity?nonce=abc")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		NodeID string `json:"node_id"`
		HMAC   string `json:"hmac"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("node-secret"))
	fmt.Fprintf(mac, "%s|abc|server-endpoint", out.NodeID)
	if out.NodeID == "" || out.HMAC != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("identity = %+v", out)
	}
}

func TestServerEndpointRequiresSecret(t *testing.T) {
	f := newFake()
	f.gate.Secret = "node-secret"
	srv := httptest.NewServer(New(f).Handler())
	defer srv.Close()
	body := `{"server_url":"http://192.168.0.41:8080","zat_addr":"192.168.0.41:7800"}`
	resp, err := http.Post(srv.URL+"/local/api/server-endpoint", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("without secret status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/local/api/server-endpoint", strings.NewReader(body))
	req.Header.Set("X-Node-Secret", "node-secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("with secret status = %d", resp.StatusCode)
	}
	if f.lastServerURL != "http://192.168.0.41:8080" || f.lastZATAddr != "192.168.0.41:7800" {
		t.Fatalf("endpoint not applied: %+v", f)
	}
	if f.lastZATTLS != "" || f.lastZATSPKI != "" {
		t.Fatalf("a push without transport fields must not invent them: %+v", f)
	}
}

// TestServerEndpointCarriesTransportFields covers the 3b payload: the server pushes
// the policy it accepts on the ZAT port together with the key to pin, and the UI
// hands both to the backend unchanged.
func TestServerEndpointCarriesTransportFields(t *testing.T) {
	f := newFake()
	srv := httptest.NewServer(New(f).Handler())
	defer srv.Close()
	body := `{"server_url":"http://192.168.0.41:8080","zat_addr":"192.168.0.41:7800",` +
		`"zat_tls":"require","zat_spki":"sha256/AAAA"}`
	resp, err := http.Post(srv.URL+"/local/api/server-endpoint", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if f.lastZATTLS != "require" || f.lastZATSPKI != "sha256/AAAA" {
		t.Fatalf("transport not applied: tls=%q spki=%q", f.lastZATTLS, f.lastZATSPKI)
	}
}

// doFrom issues a GET with an explicit RemoteAddr, optional node secret and an
// optional extra header — the inputs the T19 read gate keys on.
func doFrom(t *testing.T, h http.Handler, addr, secret, path string, header ...string) (int, string) {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = addr
	if secret != "" {
		r.Header.Set("X-Node-Secret", secret)
	}
	if len(header) == 2 {
		r.Header.Set(header[0], header[1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// readonlyPaths lists every open GET the flag tightens. /local/api/secret and
// the static asset tree stay outside the read gate (loopback-only and public).
func readonlyPaths() []string {
	return []string{
		"/local/api/status",
		"/local/api/services",
		"/local/api/metrics",
		"/local/api/catalog",
		"/local/api/playback",
		"/local/api/playback/queue",
		"/local/api/playback/history",
		"/local/api/playback/sleep",
		"/local/api/identity?nonce=abc",
	}
}

// TestReadGateDefaultOff pins the switch-off contract: a non-loopback GET with
// no secret still gets 200 on every read route, byte-identical to pre-T19.
func TestReadGateDefaultOff(t *testing.T) {
	f := newFake()
	f.gate.Secret = "s3cret"
	h := New(f).Handler()
	for _, p := range readonlyPaths() {
		if code, body := do(t, h, "GET", p, ""); code != 200 {
			t.Fatalf("flag off %s: %d %s", p, code, body)
		}
	}
}

func TestReadGateOnRequiresSecret(t *testing.T) {
	f := newFake()
	f.gate.Secret = "s3cret"
	s := New(f)
	s.SetReadonlyAuth(true)
	h := s.Handler()
	for _, p := range readonlyPaths() {
		// Non-loopback without the secret: same 403 + X-Node-Secret error shape
		// the mutation gate uses.
		if code, body := doFrom(t, h, "192.0.2.1:54321", "", p); code != 403 || !strings.Contains(body, "X-Node-Secret") {
			t.Fatalf("no secret %s: %d %s", p, code, body)
		}
		// Wrong secret is rejected too.
		if code, _ := doFrom(t, h, "192.0.2.1:54321", "wrong", p); code != 403 {
			t.Fatalf("wrong secret %s: %d", p, code)
		}
		// The node secret the server proxy injects unlocks the read.
		if code, body := doFrom(t, h, "192.0.2.1:54321", "s3cret", p); code != 200 {
			t.Fatalf("with secret %s: %d %s", p, code, body)
		}
		// X-Local-UI must not substitute for the secret on reads: any LAN
		// browser loading the console page can set it.
		if code, _ := doFrom(t, h, "192.0.2.1:54321", "", p, "X-Local-UI", "1"); code != 403 {
			t.Fatalf("X-Local-UI bypass on %s: %d", p, code)
		}
		// Loopback stays exempt either way (Pi-with-a-screen browsing).
		for _, addr := range []string{"127.0.0.1:54321", "[::1]:54321"} {
			if code, body := doFrom(t, h, addr, "", p); code != 200 {
				t.Fatalf("loopback %s via %s: %d %s", p, addr, code, body)
			}
		}
	}
	// Static assets and the already loopback-gated secret route are unchanged.
	if code, _ := doFrom(t, h, "192.0.2.1:54321", "", "/"); code != 200 {
		t.Fatalf("index must stay open: %d", code)
	}
	if code, _ := doFrom(t, h, "192.0.2.1:54321", "s3cret", "/local/api/secret"); code != 403 {
		t.Fatalf("secret route must stay loopback-only: %d", code)
	}
	// Mutations keep their own gate (no regression into read semantics): the
	// read-gate loopback exemption must not leak into gateBase.
	mr := httptest.NewRequest("POST", "/local/api/playback/play", nil)
	mr.RemoteAddr = "127.0.0.1:54321"
	mw := httptest.NewRecorder()
	h.ServeHTTP(mw, mr)
	if mw.Code != 403 {
		t.Fatalf("loopback mutation must still require the secret: %d", mw.Code)
	}
}

// TestReadGateSkippedPreRegistration mirrors gateBase's empty-secret skip: an
// unregistered terminal has no secret to check, so reads stay reachable.
func TestReadGateSkippedPreRegistration(t *testing.T) {
	f := newFake()
	s := New(f)
	s.SetReadonlyAuth(true)
	h := s.Handler()
	for _, p := range readonlyPaths() {
		if code, body := doFrom(t, h, "192.0.2.1:54321", "", p); code != 200 {
			t.Fatalf("pre-registration %s: %d %s", p, code, body)
		}
	}
}
