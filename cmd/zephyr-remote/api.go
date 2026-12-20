package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hifihub/server/internal/dsp"
)

// apiError is the server's standard error envelope (internal/api/api.go). The
// code is the stable contract; message is operator-facing text that is already
// localized server-side, so it is shown verbatim rather than rephrased.
type apiError struct {
	Status  int
	Code    string
	Message string
	TraceID string `json:"trace_id"`
}

func (e *apiError) Error() string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = e.Code
	}
	if e.TraceID != "" {
		return fmt.Sprintf("%s (%d, trace %s)", msg, e.Status, e.TraceID)
	}
	return fmt.Sprintf("%s (%d)", msg, e.Status)
}

// playbackBlocked marks the family of errors where the server and the session
// are fine and the answer is about the output device. The interactive session
// uses it to offer a device pick instead of treating it as a hard failure.
func (e *apiError) playbackBlocked() bool {
	switch e.Code {
	case "zat_not_connected", "no_playback_session", "device_not_activated",
		"unknown_audio_device", "queue_empty", "queue_end", "audio_backend_unavailable":
		return true
	}
	return false
}

// client speaks the play tier of a Zephyr server. One instance is one server.
//
// The cookie jar carries zephyr_play_session when the server runs with pairing
// on; with pairing off the private-source rule alone grants playback and the jar
// stays empty, which is why no cookie is ever required to construct a client.
type client struct {
	base   string
	http   *http.Client
	jar    *cookieJar
	name   string // display_name, filled by probe
	health healthInfo

	// cfg and noSave let a resolved target (node, device) and a fresh grant
	// cookie be persisted by whoever discovered them, without threading the
	// config through every verb.
	cfg    *config
	noSave bool
}

// zephyrService is the identity string GET /api/v1/health reports, so a probe can
// tell a Zephyr server from any other host that answers JSON on port 80.
const zephyrService = "hifihub-server"

const (
	pairCookieName  = "zephyr_play_pair"
	playCookieName  = "zephyr_play_session"
	pairPollTimeout = 11 * time.Minute
)

// newClient normalizes a user-supplied address into a base URL. It accepts
// "192.168.0.6", "192.168.0.6:8080", "http://host" and "https://host".
//
// The exact string matters twice over: the Origin header must match the authority
// that ends up in the Host header, and the cookie jar is keyed by the same
// origin. So the base is canonicalized here and never rebuilt at call time.
func newClient(addr string) (*client, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, errors.New("空的服务器地址")
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u, err := url.Parse(strings.TrimRight(addr, "/"))
	if err != nil {
		return nil, fmt.Errorf("服务器地址无效 %q: %w", addr, err)
	}
	if u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("服务器地址须是 scheme://host[:port], 收到 %q", addr)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("不支持的协议 %q", u.Scheme)
	}
	// Drop the default port. The server normalizes an authority without a port to
	// :80/:443 before comparing it with Origin, so both spellings authorize; one
	// canonical form is what keeps "192.168.0.6" and "192.168.0.6:80" from becoming
	// two entries in the config file with two different cookies.
	if p := u.Port(); (u.Scheme == "http" && p == "80") || (u.Scheme == "https" && p == "443") {
		name := u.Hostname() // strips the brackets an IPv6 literal carries
		if strings.Contains(name, ":") {
			name = "[" + name + "]"
		}
		u.Host = name
	}
	jar := newCookieJar()
	c := &client{
		base: u.Scheme + "://" + u.Host,
		jar:  jar,
		http: &http.Client{
			Jar:           jar,
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	// Self-signed certificates are the norm on this LAN (the server generates the
	// pair when HTTPS is enabled without one), so an https remote accepts any
	// certificate but pins nothing. The play tier works over cleartext by design,
	// which is why http remains the default scheme.
	if u.Scheme == "https" {
		c.http.Transport = &http.Transport{
			Proxy:           http.ProxyFromEnvironment,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
	}
	return c, nil
}

// setPlayCookie installs a persisted grant cookie so a saved remote does not
// have to pair again after a restart.
func (c *client) setPlayCookie(token string) {
	if token == "" {
		return
	}
	u, _ := url.Parse(c.base)
	c.jar.add(&http.Cookie{Name: playCookieName, Value: token, Domain: u.Hostname(), Path: "/api/v1"})
}

func (c *client) playCookie() string {
	u, _ := url.Parse(c.base)
	if ck := c.jar.match(u, playCookieName); ck != nil {
		return ck.Value
	}
	return ""
}

// do issues one API call. The three headers are load-bearing, see the package
// comment: Origin for the same-origin gate, Sec-Fetch-Site for the cross-site
// gate, Content-Type for the JSON-body rule on every mutation.
func (c *client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Origin", c.base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Accept", "application/json")
	if body != nil || method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("无法访问 %s: %w", c.base, unwrapURLError(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	// Redirects are not followed (the client returns the last response), so a 3xx
	// here would otherwise look like an empty success: a router's captive-portal
	// bounce would be "discovered" as a music server.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return &apiError{Status: resp.StatusCode, Code: "http_redirect",
			Message: fmt.Sprintf("%s 重定向到 %s, 不是 Zephyr API", method, resp.Header.Get("Location"))}
	}
	if resp.StatusCode >= 400 {
		return decodeAPIError(resp.StatusCode, data)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析 %s %s 响应失败: %w", method, path, err)
		}
	}
	return nil
}

func decodeAPIError(status int, data []byte) error {
	var e apiError
	if err := json.Unmarshal(data, &e); err != nil || e.Code == "" {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return &apiError{Status: status, Code: fmt.Sprintf("http_%d", status), Message: msg}
	}
	e.Status = status
	return &e
}

// unwrapURLError turns Go's transport error into something a user can act on:
// a refused port and an unreachable host read very differently on a LAN.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		return fmt.Errorf("%s %s: %v", oe.Op, oe.Addr, oe.Err)
	}
	return err
}

// --- typed views of the API ---

type healthInfo struct {
	Status        string `json:"status"`
	Service       string `json:"service"`
	Version       string `json:"version"`
	SignatureMode string `json:"signature_mode"`
	PlayGate      bool   `json:"play_gate"`
	Platform      string `json:"platform"`
}

type profileInfo struct {
	DisplayName        string `json:"display_name"`
	OnboardingStep     int    `json:"onboarding_step"`
	OnboardingComplete bool   `json:"onboarding_complete"`
	Legacy             bool   `json:"legacy"`
}

type sessionInfo struct {
	Configured    bool `json:"configured"`
	Authenticated bool `json:"authenticated"`
	CanSetup      bool `json:"can_setup"`
	SecureContext bool `json:"secure_context"`
	Local         bool `json:"local"`
	Play          bool `json:"play"`
}

// nodeView mirrors playNodeView: a play session deliberately does not see
// addresses, certificates or BOM bindings.
type nodeView struct {
	NodeID      string `json:"node_id"`
	Alias       string `json:"alias"`
	Arch        string `json:"arch"`
	Status      string `json:"status"`
	Playing     bool   `json:"playing"`
	ActiveProto string `json:"active_proto"`
	Local       bool   `json:"local,omitempty"`
}

type playDevice struct {
	NodeID     string `json:"node_id"`
	DeviceKey  string `json:"device_key"`
	HW         string `json:"hw"`
	Name       string `json:"name"`
	Present    bool   `json:"present"`
	Online     bool   `json:"online"`
	Volume     int    `json:"volume"`
	DSPEnabled bool   `json:"dsp_enabled"`
}

// playStatus mirrors zatserver.PlayStatus. Only the fields this remote renders
// are declared; unknown keys are ignored by the decoder.
type playStatus struct {
	NodeID           string       `json:"node_id"`
	DeviceKey        string       `json:"device_key"`
	Connected        bool         `json:"connected"`
	SessionID        string       `json:"session_id"`
	TrackID          string       `json:"track_id"`
	Title            string       `json:"title"`
	Artist           string       `json:"artist"`
	Album            string       `json:"album"`
	DurationMS       int          `json:"duration_ms"`
	Codec            string       `json:"codec"`
	Rate             int          `json:"rate"`
	OutputRate       int          `json:"output_rate"`
	SourceRate       int          `json:"source_rate"`
	SourceBits       int          `json:"source_bits"`
	Channels         int          `json:"channels"`
	State            string       `json:"state"`
	PTS              uint64       `json:"pts"`
	BufferMS         int          `json:"buffer_ms"`
	Underruns        int          `json:"underruns"`
	Playing          bool         `json:"playing"`
	Volume           int          `json:"volume"`
	ALSADevice       string       `json:"alsa_device"`
	SleepStopAt      int64        `json:"sleep_stop_at"`
	Devices          []string     `json:"devices"`
	PlayDevices      []playDevice `json:"play_devices"`
	ConfiguredDevice string       `json:"configured_device"`
	MQA              bool         `json:"mqa"`
	BitPerfect       bool         `json:"bit_perfect"`
	DoP              bool         `json:"dop"`
	Converted        bool         `json:"converted"`
	Local            bool         `json:"local"`

	seen time.Time
}

type queueTrack struct {
	TrackID    string `json:"track_id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMS int    `json:"duration_ms"`
	Codec      string `json:"codec"`
	Rate       int    `json:"rate,omitempty"`
	Bits       int    `json:"bits,omitempty"`
	CoverHash  string `json:"cover_hash,omitempty"`
	Decodable  bool   `json:"decodable"`
}

type queueState struct {
	NodeID    string       `json:"node_id"`
	DeviceKey string       `json:"device_key"`
	HW        string       `json:"hw"`
	Tracks    []queueTrack `json:"tracks"`
	Position  int          `json:"position"`
	Mode      string       `json:"mode"`
	UpdatedAt int64        `json:"updated_at"`
}

// elapsedMS reproduces the console's own derivation: pts is a sample offset, so
// position is pts/rate in seconds, extrapolated forward while playing. A paused
// or idle session shows the polled value untouched.
func (s *playStatus) elapsedMS() int {
	if s.Rate <= 0 {
		return 0
	}
	ms := float64(s.PTS) / float64(s.Rate) * 1000
	if s.Playing && !s.seen.IsZero() {
		ms += float64(time.Since(s.seen).Milliseconds())
	}
	if s.DurationMS > 0 && ms > float64(s.DurationMS) {
		ms = float64(s.DurationMS)
	}
	if ms < 0 {
		ms = 0
	}
	return int(ms)
}

// --- endpoint wrappers ---

func (c *client) probe(ctx context.Context) error {
	if err := c.do(ctx, http.MethodGet, "/api/v1/health", nil, nil, &c.health); err != nil {
		return err
	}
	// The service string is the server's own identity literal (internal/api
	// health handler). Requiring it is what keeps a sweep from reporting any host
	// that answers JSON on port 80 as a Zephyr server.
	if c.health.Service != zephyrService {
		return fmt.Errorf("%s 不是 Zephyr 服务器 (service=%q)", c.base, c.health.Service)
	}
	if c.health.Status != "" && c.health.Status != "ok" {
		return fmt.Errorf("%s 健康状态为 %q", c.base, c.health.Status)
	}
	var p profileInfo
	if err := c.do(ctx, http.MethodGet, "/api/v1/settings/profile", nil, nil, &p); err == nil {
		c.name = strings.TrimSpace(p.DisplayName)
	}
	if c.name == "" {
		c.name = c.health.Platform + " server"
	}
	return nil
}

func (c *client) session(ctx context.Context) (sessionInfo, error) {
	var s sessionInfo
	err := c.do(ctx, http.MethodGet, "/api/v1/settings/session", nil, nil, &s)
	return s, err
}

func (c *client) nodes(ctx context.Context) ([]nodeView, error) {
	var ns []nodeView
	err := c.do(ctx, http.MethodGet, "/api/v1/nodes", nil, nil, &ns)
	return ns, err
}

// trackMeta is the only way a remote gets cover_hash for the playing track: the
// play payload names the track but not its artwork, while the queue payload
// carries artwork only for queued items.
type trackMeta struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	CoverHash string `json:"cover_hash"`
}

func (c *client) trackMeta(ctx context.Context, id string) (trackMeta, error) {
	var t trackMeta
	err := c.do(ctx, http.MethodGet, "/api/v1/tracks/"+url.PathEscape(id), nil, nil, &t)
	return t, err
}

// getRaw fetches bytes rather than JSON, used for cover images. The same three
// headers go out; covers are public, so no grant is needed.
func (c *client) getRaw(ctx context.Context, path string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Origin", c.base)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("无法访问 %s: %w", c.base, unwrapURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return nil, "", decodeAPIError(resp.StatusCode, data)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return data, resp.Header.Get("Content-Type"), err
}

func coverPath(hash string, size int) string {
	if hash == "" {
		return ""
	}
	return "/api/v1/covers/" + url.PathEscape(hash) + "/" + fmt.Sprint(size)
}

// deviceKeyQuery carries the selected output. The server resolves an empty key
// to the node's configured device, which is the right default for a remote.
func deviceKeyQuery(key string) url.Values {
	if key == "" {
		return nil
	}
	return url.Values{"device_key": []string{key}}
}

// deviceBody merges device_key into a request body. Which side the server reads
// the key from is per-handler, not uniform: pause/resume/stop and the queue
// movement verbs take r.URL.Query(), while volume, seek, queue mode, play and
// enqueue decode it from the JSON body. Sending both is what makes one target
// work on every endpoint; these handlers use a plain json.Decode, so a field they
// do not read is ignored rather than rejected.
func deviceBody(key string, fields map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	if key != "" {
		fields["device_key"] = key
	}
	return fields
}

func nodePath(id, suffix string) string {
	return "/api/v1/nodes/" + url.PathEscape(id) + suffix
}

func (c *client) playStatus(ctx context.Context, st target) (playStatus, error) {
	var s playStatus
	err := c.do(ctx, http.MethodGet, nodePath(st.nodeID, "/play"), deviceKeyQuery(st.deviceKey), nil, &s)
	if err == nil {
		s.seen = time.Now()
	}
	return s, err
}

func (c *client) queue(ctx context.Context, st target) (queueState, error) {
	var q queueState
	err := c.do(ctx, http.MethodGet, nodePath(st.nodeID, "/queue"), deviceKeyQuery(st.deviceKey), nil, &q)
	return q, err
}

// control issues one of the bodyless state verbs. They still need a JSON
// Content-Type because the play tier checks the header, not the body.
func (c *client) control(ctx context.Context, verb string, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/"+verb), deviceKeyQuery(st.deviceKey), nil, nil)
}

// skip uses the queue movement endpoints, which the server registers as public
// because the terminal's own buttons drive them.
func (c *client) skip(ctx context.Context, verb string, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/queue/"+verb), deviceKeyQuery(st.deviceKey), map[string]any{}, nil)
}

func (c *client) jump(ctx context.Context, index int, st target) error {
	q := deviceKeyQuery(st.deviceKey)
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/queue/jump"), q,
		deviceBody(st.deviceKey, map[string]any{"index": index}), nil)
}

func (c *client) setVolume(ctx context.Context, v int, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/volume"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"volume": v}), nil)
}

func (c *client) setQueueMode(ctx context.Context, mode string, st target) (queueState, error) {
	var q queueState
	err := c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/queue/mode"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"mode": mode}), &q)
	return q, err
}

func (c *client) playTrack(ctx context.Context, trackID string, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/play"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"track_id": trackID}), nil)
}

// seekNode takes an absolute position in milliseconds, the same unit the status
// payload reports, so a value read from the panel can be typed back in.
func (c *client) seekNode(ctx context.Context, positionMS int, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/seek"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"position_ms": positionMS}), nil)
}

// setSleep is PUT, not POST: the server treats the timer as a resource whose
// value is replaced, and cancel deletes it with the device only in the query.
func (c *client) setSleep(ctx context.Context, minutes int, st target) (int64, error) {
	var resp struct {
		StopAt int64 `json:"stop_at"`
	}
	err := c.do(ctx, http.MethodPut, nodePath(st.nodeID, "/sleep"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"minutes": minutes}), &resp)
	return resp.StopAt, err
}

func (c *client) cancelSleep(ctx context.Context, st target) error {
	return c.do(ctx, http.MethodDelete, nodePath(st.nodeID, "/sleep"), deviceKeyQuery(st.deviceKey), nil, nil)
}

func (c *client) enqueue(ctx context.Context, trackID string, st target) error {
	return c.do(ctx, http.MethodPost, nodePath(st.nodeID, "/queue/enqueue"), deviceKeyQuery(st.deviceKey),
		deviceBody(st.deviceKey, map[string]any{"track_id": trackID}), nil)
}

// searchHits is one library track as the browse endpoint reports it. The remote
// needs the id only to make `play`/`add` usable, so this stays a narrow view of
// browseItem rather than a copy of library.Track.
type searchHits struct {
	Total int         `json:"total"`
	Items []searchHit `json:"items"`
}

type searchHit struct {
	Track *struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		Artist     string `json:"artist"`
		Album      string `json:"album"`
		DurationMS int64  `json:"duration_ms"`
	} `json:"track,omitempty"`
	Name   string `json:"name"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
}

// title falls back to the item label: a track row without a parsed title still
// has the filename-derived name the console shows.
func (h searchHit) title() string {
	if h.Track != nil && strings.TrimSpace(h.Track.Title) != "" {
		return h.Track.Title
	}
	return fallback(h.Name, "(未知曲目)")
}

func (h searchHit) id() string {
	if h.Track != nil {
		return h.Track.ID
	}
	return ""
}

// searchTracks asks the library for tracks matching a keyword. /api/v1/tracks
// lists a whole mount and has no filter, so the browse endpoint's
// category=tracks view is the one that searches.
func (c *client) searchTracks(ctx context.Context, q string, limit int) (searchHits, error) {
	var page searchHits
	v := url.Values{
		"category":  []string{"tracks"},
		"q":         []string{q},
		"page_size": []string{fmt.Sprintf("%d", limit)},
	}
	err := c.do(ctx, http.MethodGet, "/api/v1/library/browse", v, nil, &page)
	return page, err
}

// cancelPair withdraws a pending request. Ctrl-C in the middle of `pair` would
// otherwise leave the code live on the server for its whole TTL, where someone
// else could type it in.
func (c *client) cancelPair(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/api/v1/play/pair/cancel", nil, map[string]any{}, nil)
}

// requestPair starts the pairing handshake and returns the 6-digit code the
// operator types into the console once.
func (c *client) requestPair(ctx context.Context) (string, error) {
	var resp struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
		Approved  bool   `json:"approved"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/v1/play/pair", nil, map[string]any{}, &resp); err != nil {
		return "", err
	}
	return resp.Code, nil
}

func (c *client) pollPair(ctx context.Context) (string, error) {
	var resp struct {
		State string `json:"state"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/play/pair", nil, nil, &resp); err != nil {
		return "", err
	}
	return resp.State, nil
}

// --- playlists (T18) ---
//
// The playlist CRUD lives on the play tier (internal/api/api.go playScope), so
// the remote rides the same grant as the console player. Only ls/show/play are
// wired: creation and item editing stay in the console.

type playlistRow struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// playlistTrack mirrors library.PlaylistTrack, which in turn mirrors the
// queue shape, so the remote can reuse queueTrack apart from the missing flag.
type playlistTrack struct {
	TrackID    string `json:"track_id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMS int    `json:"duration_ms"`
	Codec      string `json:"codec"`
	Decodable  bool   `json:"decodable"`
	Missing    bool   `json:"missing"`
}

type playlistDetail struct {
	playlistRow
	Items []playlistTrack `json:"items"`
}

func (c *client) listPlaylists(ctx context.Context) ([]playlistRow, error) {
	var ps []playlistRow
	err := c.do(ctx, http.MethodGet, "/api/v1/playlists", nil, nil, &ps)
	return ps, err
}

func (c *client) getPlaylist(ctx context.Context, id string) (playlistDetail, error) {
	var d playlistDetail
	err := c.do(ctx, http.MethodGet, "/api/v1/playlists/"+url.PathEscape(id), nil, nil, &d)
	return d, err
}

// pushPlaylist replaces the target queue with the playlist and starts it. The
// server reads node_id/device_key from the JSON body, like play and seek.
func (c *client) pushPlaylist(ctx context.Context, id string, st target) error {
	return c.do(ctx, http.MethodPost, "/api/v1/playlists/"+url.PathEscape(id)+"/push", nil,
		deviceBody(st.deviceKey, map[string]any{"node_id": st.nodeID}), nil)
}

// --- DSP read view (T18) ---
//
// GET only. The write endpoint is adminScope on purpose (server EQ stays an
// operator action), so the remote reports what is active and never changes it.

type dspStatus struct {
	dsp.Config
	Bypass bool `json:"bypass"`
}

func (c *client) deviceDSP(ctx context.Context, st target) (dspStatus, error) {
	var d dspStatus
	err := c.do(ctx, http.MethodGet, nodePath(st.nodeID, "/devices/"+url.PathEscape(st.deviceHW)+"/dsp"), nil, nil, &d)
	return d, err
}

func (c *client) dspPresets(ctx context.Context) ([]dsp.PresetView, error) {
	var vs []dsp.PresetView
	err := c.do(ctx, http.MethodGet, "/api/v1/dsp/presets", nil, nil, &vs)
	return vs, err
}
