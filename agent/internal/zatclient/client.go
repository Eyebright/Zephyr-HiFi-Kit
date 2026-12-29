// Package zatclient is the terminal Agent's ZAT sink: it dials out to the
// server's ZAT source (PROTOCOL.md §2), authenticates with the per-node secret,
// receives SETUP/PLAY/AUDIO and renders PCM through the player package (ALSA on
// Linux/CGO, a stub elsewhere). It reports STATUS every ~500ms, exposes a live
// Snapshot for the local console and heartbeat, and drives the FR-3.10 play gate
// via Playing(). Local pause/volume/seek act on the render pipeline; local stop
// releases the output device and sends TEARDOWN so the source stops streaming.
package zatclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/agent/internal/usbplayer"
	"hifihub/zat"
)

// Snapshot is the live playback state for the local console and heartbeat.
type Snapshot struct {
	Connected  bool   `json:"connected"`
	State      string `json:"state"`
	Playing    bool   `json:"playing"`
	SessionID  string `json:"session_id,omitempty"`
	TrackID    string `json:"track_id,omitempty"`
	Title      string `json:"title,omitempty"`
	Artist     string `json:"artist,omitempty"`
	Album      string `json:"album,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
	Codec      string `json:"codec,omitempty"`
	Rate       int    `json:"rate,omitempty"`
	OutputRate int    `json:"output_rate,omitempty"`
	SourceRate int    `json:"source_rate,omitempty"`
	SourceBits int    `json:"source_bits,omitempty"`
	BitRate    int    `json:"bit_rate,omitempty"`
	Channels   int    `json:"channels,omitempty"`
	PTS        uint64 `json:"pts"`
	BufferMS   int    `json:"buffer_ms"`
	Volume     int    `json:"volume"`
	ALSADevice string `json:"alsa_device,omitempty"`
	PrefDevice string `json:"pref_device,omitempty"`
	Detail     string `json:"detail,omitempty"`
	// Cover is the server-relative artwork path from TRACK_META; the shell
	// resolves it against the server URL it already knows.
	Cover    string `json:"cover,omitempty"`
	MQA      bool   `json:"mqa,omitempty"`
	DoP        bool   `json:"dop,omitempty"`
	DSDRate    int    `json:"dsd_rate,omitempty"`
	BitPerfect bool   `json:"bit_perfect,omitempty"`
	// HwVolume marks that the live strict session drives the DAC's own master
	// volume; Volume then carries that hardware position, not a soft gain.
	HwVolume bool `json:"hw_volume,omitempty"`
}

// Client maintains one outbound ZAT connection with automatic reconnect.
type Client struct {
	addr      string
	version   string
	creds     func() (nodeID, secret string)
	devices   func() []zat.ALSADevice
	newPlayer func() player.Player
	usb       usbplayer.Provider
	// powerActions lists the HOST_ACTION verbs this machine accepts and powerRun
	// performs one. Both stay nil where there is no power path, which is how the
	// agent says "no buttons" without inventing a flag for it.
	powerActions func() []string
	powerRun     func(action string) error
	// Address, transport and pin callback form one generation, guarded by mu.
	tlsPolicy          string
	tlsPin             string
	onPin              func(string)
	endpointGeneration uint64

	clockSync *agentClockSync

	// curCancel tears down the session on the wire so the reconnect loop dials
	// again immediately. Reconnect uses it to adopt a pushed server address without
	// restarting the whole agent (which would cut audio and lose the fresh endpoint
	// the client already holds). It is a pointer so connectAndServe's teardown can
	// tell its own cancel from a newer session's (funcs are not comparable).
	curCancel *context.CancelFunc
	// onStuck is notified after dialStuckThreshold consecutive connection-level
	// failures following a Reconnect: the new address is not reachable, so core falls
	// back to a full restart. stuckFails counts the current run of failures.
	onStuck    func()
	stuckFails int

	mu         sync.Mutex
	snap       Snapshot
	prefDevice string
	cur        *session
	// held is the session whose source connection dropped mid-playback. Its PCM
	// queue and output device stay parked (see session.enterHold) until the next
	// authenticated connection releases it or disconnectHoldWindow expires.
	held *session
}

// New builds a sink client. addr is the server ZAT TCP address (host:port).
// creds returns the current node id and secret (read fresh on each reconnect so
// registration is picked up without restarting). devices lists ALSA playback
// devices for HELLO caps.
func New(addr, version string, creds func() (string, string), devices func() []zat.ALSADevice) *Client {
	return &Client{
		addr: addr, version: version, creds: creds, devices: devices,
		newPlayer: player.New,
		snap:      Snapshot{State: string(zat.StateIdle), Volume: 100},
		clockSync: newAgentClockSync(),
	}
}

// WithPlayerFactory overrides the player constructor (tests inject a fake).
func (c *Client) WithPlayerFactory(f func() player.Player) *Client {
	c.newPlayer = f
	return c
}

// WithUSBProvider installs Android's USB host and makes the first DAC preferred.
func (c *Client) WithUSBProvider(p usbplayer.Provider) *Client {
	c.usb = p
	if devs := p.Devices(); c.PreferredDevice() == "" && len(devs) > 0 {
		c.SetDevice(devs[0].ID)
	}
	return c
}

// WithPower wires this machine's power verbs: actions is read at HELLO so a
// policy change lands on the next reconnect, run performs one verb.
func (c *Client) WithPower(actions func() []string, run func(action string) error) *Client {
	c.powerActions = actions
	c.powerRun = run
	return c
}

func (c *Client) playerFor(device string) (player.Player, string) {
	if strings.HasPrefix(device, "usb:") && c.usb != nil {
		for _, dev := range c.usb.Devices() {
			if dev.ID == device {
				return usbplayer.New(c.usb, device), device
			}
		}
		return c.newPlayer(), "default"
	}
	return c.newPlayer(), device
}

func (c *Client) capabilities() zat.Caps {
	caps := zat.Caps{
		Codecs: []string{"pcm"}, Formats: []zat.Format{zat.S16LE, zat.S24LE, zat.S32LE},
		Rates: []int{44100, 48000, 88200, 96000, 176400, 192000, 352800, 384000, 705600, 768000}, MaxChannels: 2,
		MQA: player.SupportsBitPerfect(), DoP: player.SupportsBitPerfect(),
		// Every build of this client can run the TLS transport, whatever policy the
		// operator set; the source pairs this bit with what the session actually
		// was to tell a disabled terminal apart from an agent that predates TLS.
		TLS: true,
	}
	if c.devices != nil {
		for _, d := range c.devices() {
			caps.ALSADevices = append(caps.ALSADevices, d.HW)
			caps.ALSADeviceInfo = append(caps.ALSADeviceInfo, d)
		}
	}
	if c.usb != nil {
		for _, d := range c.usb.Devices() {
			caps.ALSADevices = append(caps.ALSADevices, d.ID)
			caps.ALSADeviceInfo = append(caps.ALSADeviceInfo, zat.ALSADevice{HW: d.ID, Name: d.Name, HwVolume: d.HwVolume})
			caps.Formats = appendUniqueFormats(caps.Formats, d.Formats)
			caps.Rates = appendUniqueRates(caps.Rates, d.Rates)
			if d.MaxChannels > caps.MaxChannels {
				caps.MaxChannels = d.MaxChannels
			}
			caps.DoP = caps.DoP || d.DoP
			caps.MQA = caps.MQA || d.MQA
		}
	}
	if c.powerActions != nil {
		caps.Power = c.powerActions()
	}
	return caps
}

func appendUniqueFormats(dst, src []zat.Format) []zat.Format {
	for _, f := range src {
		found := false
		for _, old := range dst {
			found = found || old == f
		}
		if !found {
			dst = append(dst, f)
		}
	}
	return dst
}

func appendUniqueRates(dst, src []int) []int {
	for _, r := range src {
		found := false
		for _, old := range dst {
			found = found || old == r
		}
		if !found {
			dst = append(dst, r)
		}
	}
	return dst
}

// SetDevice sets a local preferred ALSA device that overrides the SETUP suggestion.
func (c *Client) SetDevice(dev string) {
	c.mu.Lock()
	c.prefDevice = dev
	c.mu.Unlock()
	c.setSnap(func(sn *Snapshot) { sn.PrefDevice = dev })
}

func (c *Client) clearPreferredDevice(device string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.prefDevice == device {
		c.prefDevice = ""
		c.snap.PrefDevice = ""
	}
}

// PreferredDevice returns the local device override ("" = use server suggestion).
func (c *Client) PreferredDevice() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefDevice
}

// Snapshot returns the current playback state.
func (c *Client) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}

// Playing reports whether ZAT audio is actively rendering (drives the play gate).
func (c *Client) Playing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap.Playing
}

func (c *Client) setSnap(fn func(*Snapshot)) {
	c.mu.Lock()
	fn(&c.snap)
	c.snap.Playing = c.snap.State == string(zat.StatePlaying)
	c.mu.Unlock()
}

// reconnectBackoff paces the reconnect loop. The first aggressiveWindow of an
// outage retries on short fixed steps (1s,1s,2s,2s,3s,3s… capped at
// aggressiveCap) so a momentary network blip reconnects within seconds; once the
// outage outlives the window the historical doubling resumes (1,2,4,8,16s cap) so
// a source that is really down is not hammered forever. A session that lived past
// the window is a healthy link, so its drop starts a fresh outage.
type reconnectBackoff struct {
	start   time.Time
	steps   int
	doubled time.Duration
}

const (
	reconnectAggressiveWindow = 30 * time.Second
	reconnectAggressiveCap    = 5 * time.Second
	reconnectDoublingCap      = 15 * time.Second
	// dialStuckThreshold bounds how many consecutive connection-level dials to a
	// freshly pushed address may fail before the agent gives up on the live switch
	// and restarts, so an unreachable new server is not hammered indefinitely.
	dialStuckThreshold = 5
)

// disconnectHoldWindow bounds how long a dropped session keeps its PCM queue and
// output device parked awaiting the reconnect that resumes (or replaces) it. It
// matches the aggressive reconnect window: past it the outage is not a blip and
// the DAC is handed back. A var so tests can shrink the wait.
var disconnectHoldWindow = 30 * time.Second

func newReconnectBackoff(now time.Time) *reconnectBackoff {
	return &reconnectBackoff{start: now, doubled: time.Second}
}

// next returns the delay before the following reconnect attempt and advances the
// schedule. now is a parameter so the sequence is unit-testable without sleeping.
func (b *reconnectBackoff) next(now time.Time) time.Duration {
	if now.Sub(b.start) < reconnectAggressiveWindow {
		b.steps++
		d := time.Duration((b.steps+1)/2) * time.Second
		if d > reconnectAggressiveCap {
			d = reconnectAggressiveCap
		}
		return d
	}
	d := b.doubled
	if b.doubled < reconnectDoublingCap {
		b.doubled *= 2
	}
	return d
}

// Run is the reconnect loop: it waits for credentials, dials, authenticates and
// serves one connection until it drops, then backs off and retries. It returns
// when ctx is cancelled.
func (c *Client) Run(ctx context.Context) {
	bo := newReconnectBackoff(time.Now())
	for {
		if ctx.Err() != nil {
			return
		}
		nodeID, secret := c.creds()
		if nodeID == "" || secret == "" {
			if !waitCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}
		attemptStart := time.Now()
		err := c.connectAndServe(ctx, nodeID, secret)
		if ctx.Err() != nil {
			return
		}
		// A session that connected then dropped is a healthy link that died; only
		// failures that never established a socket count toward the stuck threshold,
		// so an unreachable new address can trigger the restart fallback while a
		// flaky-but-reachable one keeps retrying.
		if fire, hook := c.recordDialOutcome(err); fire && hook != nil {
			hook()
		}
		// An outage keeps one schedule: fast attempts that never establish must not
		// each restart the window. Only a session that lived past the aggressive
		// window counts as a fresh outage when it drops.
		if time.Since(attemptStart) >= reconnectAggressiveWindow {
			bo = newReconnectBackoff(time.Now())
		}
		detail := ""
		if err != nil {
			log.Printf("zat client: %v", err)
			// Keep the reason on the snapshot so the local console can show why
			// the terminal is not connected (e.g. a refused plaintext downgrade).
			detail = err.Error()
		}
		c.setSnap(func(s *Snapshot) {
			s.Connected = false
			s.State = string(zat.StateIdle)
			s.Detail = detail
		})
		if !waitCtx(ctx, bo.next(time.Now())) {
			return
		}
	}
}

// SetStuckHandler installs the callback the loop fires after dialStuckThreshold
// consecutive connection-level dial failures. Core uses it to fall back to a full
// restart when a pushed server address turns out to be unreachable. A nil handler
// disables the fallback; it fires once per run of failures.
func (c *Client) SetStuckHandler(fn func()) {
	c.mu.Lock()
	c.onStuck = fn
	c.mu.Unlock()
}

// Reconnect adopts an endpoint already set via SetEndpoint by dropping the live
// session so the reconnect loop dials the new address at once. Without a session on
// the wire the loop is already about to dial, so the call is a no-op.
func (c *Client) Reconnect() {
	c.mu.Lock()
	cancel := c.curCancel
	c.stuckFails = 0
	c.mu.Unlock()
	if cancel == nil {
		return
	}
	c.setSnap(func(s *Snapshot) {
		s.Connected = false
		s.State = string(zat.StateIdle)
		s.Detail = ""
	})
	(*cancel)()
}

// recordDialOutcome folds one connectAndServe result into the stuck counter. Only
// failures that never established a socket (errDialFailed) accumulate: a session that
// connected then dropped, or an endpoint that changed mid-dial, means the address is
// reachable, so the run resets. It reports whether the threshold was crossed and the
// handler to fire, letting Run invoke it outside the lock.
func (c *Client) recordDialOutcome(err error) (bool, func()) {
	c.mu.Lock()
	if errors.Is(err, errDialFailed) {
		c.stuckFails++
	} else {
		c.stuckFails = 0
	}
	fire := c.stuckFails >= dialStuckThreshold
	if fire {
		c.stuckFails = 0
	}
	hook := c.onStuck
	c.mu.Unlock()
	return fire, hook
}

func waitCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func secretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// adoptHeld parks s as the session waiting for a reconnect, retiring any older
// hold first: one output device cannot be shared, so a stale hold must release
// ALSA before a newer one (or the next connection) takes over. The hold expires
// on its own if no reconnect lands inside disconnectHoldWindow.
func (c *Client) adoptHeld(s *session) {
	c.releaseHeld(nil)
	c.mu.Lock()
	c.held = s
	c.mu.Unlock()
	time.AfterFunc(disconnectHoldWindow, func() { c.releaseHeld(s) })
}

// releaseHeld retires the parked session: with a specific session it only fires
// while that one is still held (a late expiry timer must not close a newer
// hold); with nil it clears whatever is parked, which is what a fresh
// authenticated connection does before the source re-commands the terminal.
func (c *Client) releaseHeld(s *session) {
	c.mu.Lock()
	if c.held == nil || (s != nil && c.held != s) {
		c.mu.Unlock()
		return
	}
	held := c.held
	c.held = nil
	c.mu.Unlock()
	held.close()
}

// connectAndServe dials, authenticates and runs one connection to completion.
func (c *Client) connectAndServe(ctx context.Context, nodeID, secret string) error {
	// Start clock sync UDP listener before dialing so we can include the port in Hello.
	if err := c.clockSync.Listen(); err != nil {
		log.Printf("zat client: clock sync listen: %v", err)
	}
	defer c.clockSync.Stop()

	clockCtx, clockCancel := context.WithCancel(ctx)
	defer clockCancel()
	go c.clockSync.Serve(clockCtx)

	conn, secure, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	s := newSession(c, conn, nodeID)
	s.secure = secure
	c.mu.Lock()
	c.cur = s
	c.mu.Unlock()
	sctx, cancel := context.WithCancel(ctx)
	cancelRef := cancel
	c.mu.Lock()
	c.curCancel = &cancelRef
	c.mu.Unlock()
	var sessionErr error
	defer func() {
		cancel()
		c.mu.Lock()
		if c.curCancel == &cancelRef {
			c.curCancel = nil
		}
		if c.cur == s {
			c.cur = nil
		}
		c.mu.Unlock()
		if sessionErr != nil && !errors.Is(sessionErr, context.Canceled) && s.enterHold() {
			// A network outage while rendering: park the PCM queue and the output
			// device and wait for the reconnect that brings the source's next
			// instruction, instead of dropping the current track on the floor.
			c.adoptHeld(s)
			return
		}
		s.close()
	}()

	// HELLO -> HELLO_ACK (10s deadline, matching the source).
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hello := zat.Hello{
		NodeID: nodeID, SecretSHA256: secretHash(secret), AgentVersion: c.version,
		Caps:    c.capabilities(),
		UDPPort: c.clockSync.Port(),
	}
	if err := s.write(zat.TypeHello, hello); err != nil {
		return fmt.Errorf("hello: %w", err)
	}
	fr, err := zat.ReadFrame(conn)
	if err != nil {
		return fmt.Errorf("hello ack: %w", err)
	}
	if fr.Type == zat.TypeError {
		var ze zat.Error
		_ = json.Unmarshal(fr.Payload, &ze)
		return fmt.Errorf("auth rejected: %s (%s)", ze.Code, ze.Detail)
	}
	if fr.Type != zat.TypeHelloAck {
		return fmt.Errorf("expected HELLO_ACK, got %s", fr.Type)
	}
	var ack zat.HelloAck
	if err := json.Unmarshal(fr.Payload, &ack); err != nil {
		return fmt.Errorf("hello ack decode: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	c.setSnap(func(sn *Snapshot) {
		sn.Connected = true
		sn.State = string(zat.StateAuthenticated)
		sn.Volume = 100
		sn.Detail = ""
	})

	// The link is back: the source will re-command this terminal (a resume SETUP or
	// a fresh play), so the parked outage session must hand the device over first.
	c.releaseHeld(nil)
	s.start()
	sessionErr = s.readLoop(sctx, ack.PrebufferMS)
	return sessionErr
}

// --- local playback controls (act on the current session) ---

func (c *Client) session() *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

// TogglePause pauses or resumes local rendering. Returns the new paused state.
func (c *Client) TogglePause() (bool, error) {
	s := c.session()
	if s == nil {
		return false, errors.New("未连接到服务端 ZAT")
	}
	return s.togglePause()
}

// Stop releases the output device and tears the session down so the source stops streaming.
func (c *Client) Stop() error {
	s := c.session()
	if s == nil {
		return errors.New("未连接到服务端 ZAT")
	}
	s.localStop()
	return nil
}

// Seek skips forward to a sample position within the streamed track.
func (c *Client) Seek(pts uint64) error {
	s := c.session()
	if s == nil {
		return errors.New("未连接到服务端 ZAT")
	}
	s.seek(pts)
	return nil
}

// SetVolume sets soft volume 0..100.
func (c *Client) SetVolume(v int) error {
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	s := c.session()
	if s == nil {
		c.setSnap(func(sn *Snapshot) { sn.Volume = v })
		return nil
	}
	s.setVolume(v)
	return nil
}
