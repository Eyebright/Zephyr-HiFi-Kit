// Package zatserver is the server half of the Zephyr Audio Transport (ZAT): it
// accepts outbound TCP connections from terminal agents, authenticates them by
// node secret, and pushes decoded PCM from the media library to a chosen
// terminal. It is the Roon-like "core → endpoint" engine (PROTOCOL.md).
//
// Transport is pure Go (stdlib + hifihub/zat); decoding delegates to
// internal/decode (pure-Go WAV, CGO libFLAC on Linux). One connection per node;
// frame writes are serialized so control and audio frames never interleave.
package zatserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/airplay"
	"hifihub/server/internal/decode"
	"hifihub/server/internal/dlna"
	"hifihub/server/internal/dsp"
	"hifihub/server/internal/eversolo"
	"hifihub/server/internal/library"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/metrics"
	"hifihub/server/internal/mqa"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
	"hifihub/zat"
)

// ErrNotConnected is returned when a play/stop targets an offline terminal.
var ErrNotConnected = errors.New("终端未连接 ZAT 服务")

// ErrAudioBackendUnavailable rejects terminals installed without the audio backend.
var ErrAudioBackendUnavailable = errors.New("终端安装的是管理包，未包含 ZAT 音频播放后端")

// ErrUnknownDevice is returned when a device is not in the terminal's reported list.
var ErrUnknownDevice = errors.New("终端未上报该 ALSA 输出设备")

// ErrDeviceNotActivated rejects outputs the operator has not switched on in 播放设备管理. It is
// the one gate every push path shares — sound card, terminal DAC, DLNA renderer, AirPlay
// speaker — so an output that was merely discovered cannot be played to from any entry point.
var ErrDeviceNotActivated = errors.New("播放设备未激活，请先在「播放设备」中激活该设备")

// ErrStrictRefused is strict bit-perfect policy's answer to a play that could
// only run processed: the listener asked for no silent changes, so the server
// says so instead of degrading the stream.
var ErrStrictRefused = errors.New("严格位完美模式拒绝播放")

// PlayStatus is the live playback state of one terminal, for the console.
// PlayDevice is one activated playback output offered to the player picker.
type PlayDevice struct {
	NodeID     string `json:"node_id"`
	DeviceKey  string `json:"device_key"`
	HW         string `json:"hw"`
	Name       string `json:"name"`
	Present    bool   `json:"present"`
	Online     bool   `json:"online"`
	Volume     int    `json:"volume"`
	DSPEnabled bool   `json:"dsp_enabled"`
	Local      bool   `json:"local,omitempty"`
	// Transport names how the server reaches this output. Empty means an ALSA card
	// driven by an agent; "dlna" is a renderer the server tells to pull a stream, and
	// the console labels it as one.
	Transport string `json:"transport,omitempty"`
	// PlayState marks the output holding this terminal's live session: "playing"
	// or "paused", empty when nothing runs through it. One session per terminal,
	// so at most one row carries it — enough for the picker to badge the busy
	// output and to prefer it when the console has no remembered focus.
	PlayState string `json:"play_state,omitempty"`
	// Eos is set when the output is an Eversolo streamer's native engine and a
	// play is live: what the DAC-facing output actually reports, and whether
	// that counts as bit-perfect. It is read-only telemetry riding the play.
	Eos *eversolo.Verdict `json:"eos,omitempty"`
}

type PlayStatus struct {
	NodeID     string `json:"node_id"`
	DeviceKey  string `json:"device_key,omitempty"`
	Connected  bool   `json:"connected"`
	SessionID  string `json:"session_id"`
	TrackID    string `json:"track_id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMS int    `json:"duration_ms"`
	Codec      string `json:"codec"`
	Rate       int    `json:"rate"`
	OutputRate int    `json:"output_rate,omitempty"`
	SourceRate int    `json:"source_rate,omitempty"`
	SourceBits int    `json:"source_bits,omitempty"`
	BitRate    int    `json:"bit_rate,omitempty"`
	Channels   int    `json:"channels"`
	State      string `json:"state"`
	PTS        uint64 `json:"pts"`
	BufferMS   int    `json:"buffer_ms"`
	// BufferKnown says whether BufferMS is a measurement at all. A ZAT terminal
	// reports its own level and the server-side sink measures it; a UPnP renderer
	// never tells us anything, so its zero means "unknown" rather than "empty
	// pipe". The console hides the meter on false, because a red 0 ms reads as an
	// underrun on a device that simply cannot report.
	BufferKnown bool `json:"buffer_known"`
	// QueueMS and HwMS are the terminal's own stages: PCM received and not yet
	// handed to the device, and PCM the device holds before it becomes sound.
	// BufferedMS is the server's end-to-end water level — those stages plus what
	// left this process since the last report — and is the single number the
	// pacing loop gates on, so a console that wants one figure uses this one.
	QueueMS    int  `json:"queue_ms,omitempty"`
	HwMS       int  `json:"hw_ms,omitempty"`
	BufferedMS int  `json:"buffered_ms"`
	Underruns  int  `json:"underruns"`
	Playing    bool `json:"playing"`
	// Seeking is the T4 transient: a seek was requested and no audio has been
	// pushed past it yet. Reopening a transcoded (DTS/ffmpeg) chain takes
	// seconds; the badge stops the stale position reading as normal playback.
	Seeking    bool   `json:"seeking,omitempty"`
	Volume     int    `json:"volume"`
	ALSADevice string `json:"alsa_device"`
	PrefDevice string `json:"pref_device"`
	// Notice is the console-visible line from the last device event: a T13
	// output removal and its demotion outcome (or its failure). Empty when the
	// node has reported no such event.
	Notice string `json:"notice,omitempty"`
	// PlayError is why the last play attempt failed before audio could start
	// (SETUP refused, fallback ladder exhausted, control write lost). The play
	// POST returns as soon as the session is installed, so a tail failure
	// reaches the console through this field on the status poll instead of the
	// HTTP response. Empty once a new play installs or one starts streaming.
	PlayError string `json:"play_error,omitempty"`
	// SleepStopAt is the unix deadline of the selected device's timer, 0 when off.
	SleepStopAt int64            `json:"sleep_stop_at"`
	Devices     []string         `json:"devices"`
	DeviceInfo  []zat.ALSADevice `json:"device_info,omitempty"`
	// PlayDevices is the curated activated output list for the player picker.
	PlayDevices []PlayDevice `json:"play_devices,omitempty"`
	// ConfiguredDevice is the server-side DAC suggestion (node.dac_device).
	ConfiguredDevice string `json:"configured_device"`
	MQA              bool   `json:"mqa"`
	// MQADegraded marks an MQA track played as core PCM by the device's
	// software-processing opt-in: volume and EQ work, DAC unfold does not.
	MQADegraded    bool   `json:"mqa_degraded,omitempty"`
	BitPerfect     bool   `json:"bit_perfect"`
	// The bit-perfect badge is a verdict; these are the honest steps behind it
	// that the console lists when the operator clicks it: the server rewrote
	// frames (EQ/sample-rate), the DAC's own master volume carries the gain,
	// or the output policy pins bit-perfect play at unity. VolumeMode is the
	// output's stored policy ("auto"/"software"/"fixed"/"strict").
	DSPApplied   bool   `json:"dsp_applied,omitempty"`
	HwVolume     bool   `json:"hw_volume,omitempty"`
	VolumeFixed  bool   `json:"volume_fixed,omitempty"`
	VolumeMode   string `json:"volume_mode,omitempty"`
	MQACapable     bool   `json:"mqa_capable"`
	DoP            bool   `json:"dop"`
	DSDRate        int    `json:"dsd_rate"`
	DoPCapable     bool   `json:"dop_capable"`
	Converted      bool   `json:"converted"`
	OutputFallback string `json:"output_fallback,omitempty"`
	Local          bool   `json:"local,omitempty"`
}

var (
	// ErrMQACapability is returned when the terminal lacks strict MQA support.
	ErrMQACapability = errors.New("终端版本不支持 MQA 位完美输出，请先升级终端")
	// ErrMQADevice is returned when the chosen output device converts audio.
	ErrMQADevice = errors.New("MQA 位完美输出要求直连 hw: 设备")
	// ErrDoPCapability is returned when the terminal cannot carry DoP.
	ErrDoPCapability = errors.New("终端版本不支持 DSD DoP 直通，请先升级终端")
	// ErrDoPDevice is returned when the output device would convert DoP PCM.
	ErrDoPDevice = errors.New("DSD 位完美输出要求直连 hw: 或已确认的 USB DAC")
	// ErrLocalBitPerfect is returned because the Windows PCM sink has no MQA/DoP path.
	ErrLocalBitPerfect = errors.New("服务端本机输出不支持 MQA/DSD 位完美直通")
)

// Server accepts ZAT endpoint connections and drives push playback.
type Server struct {
	addr  string
	nodes *node.Service
	lib   *library.Service
	db    *sql.DB
	// rdb is the store's read-only pool: queue loads, DSP lookups and other hot
	// reads that must not queue behind whichever statement holds the single
	// writer (a browse aggregation, a scan commit). Writes stay on db.
	rdb *sql.DB

	ln  net.Listener
	tls tlsState

	mu    sync.Mutex
	conns map[string]*endpoint

	libraryGate sync.RWMutex
	qmu         sync.Mutex // serializes queue read-modify-write cycles
	handoffMu   sync.Mutex // serializes cross-device queue and session migration
	flightMu    sync.Mutex // guards flights, the in-flight play requests
	flights     map[string]*playCall
	advanceMu   sync.Mutex // guards advancing, one auto-advance per device
	advancing   map[string]bool
	// pbMu guards the playback watch (pbRev plus the re-armed pbCh notify channel)
	// the console's SSE stream rides to learn that transport state, the live
	// session, the queue or the volume moved, instead of waiting out its status
	// poll. Leaf lock on purpose — nothing else is taken under it — so bump sites
	// may call it while holding an endpoint's e.mu.
	pbMu  sync.Mutex
	pbRev uint64
	pbCh  chan struct{}
	// radio holds the "随意听" sessions, an in-memory mirror of the one server_state row
	// that records them, plus the per-device top-up single-flight flag.
	radio radioStore
	detectSem   chan struct{}
	sleepMu     sync.Mutex
	sleepStop   map[string]int64
	// dlnaSvc is the SSDP discovery loop, set only when DLNA support is enabled.
	dlnaMu  sync.Mutex
	dlnaSvc *dlna.Service
	// dlnaPull is the HTTP listener an approved renderer fetches audio from. It is the one
	// inbound audio surface in the product, and it is a separate port from the management API
	// on purpose: a renderer authenticates with nothing but the token in its URL.
	dlnaPull *dlna.Broker
	// dlnaStreamHost overrides the address a renderer is told to dial, for a host whose route
	// lookup does not name the interface the device can actually reach.
	dlnaStreamHost string
	// dlnaArtPort is the TCP port of the public cover endpoint. Zero means artwork is left out
	// of the metadata rather than pointed at an address the device cannot resolve.
	dlnaArtPort int
	// clockSync manages UDP-based clock synchronization with agents.
	clockSync *clockSync
	// resumeMu guards resumeMarks, the T12 auto-resume breakpoints recorded when a
	// terminal drops mid-playback, keyed by playback device key (see resume.go).
	resumeMu    sync.Mutex
	resumeMarks map[string]*resumeMark
	// demoteMu guards demoting, the T13 device-gone outputs with a fallback
	// re-aim already running (one demotion per output at a time).
	demoteMu sync.Mutex
	demoting map[string]bool
	// airplaySvc is the DNS-SD browse loop and airplaySidecar the binary its sessions run. Both are
	// nil when AirPlay is switched off or this platform cannot drive a speaker — which is every
	// platform but Linux, because the sidecar is published for Linux only.
	airplayMu       sync.Mutex
	airplaySvc      *airplay.Service
	airplaySidecar  *airplay.Sidecar
	airplayPairer   *airplay.Pairer
	airplayIdentity airplay.Identity
	airplayDebug    int
	// airplaySpecs records what each published output was built from, so a browse pass that saw the
	// same speaker the same way does not replace a spec — and a live session's scratch directory —
	// behind the operator's back.
	airplaySpecs map[string]string
}

// New builds a ZAT server. st is used to record playback sessions.
//
// The host's in-process endpoint is registered wherever this build can own an output at all: a
// sound-card player, or — on Linux — a network receiver driven by a sidecar. Asking only about a
// player would leave an AirPlay-only machine without the node its speaker rows hang off: no entry in
// the terminal center, no switch in 播放设备管理 for a discovered receiver, and a play request that
// answers "终端未连接" about a machine that is running the server.
func New(addr string, nodes *node.Service, lib *library.Service, st *store.Store) *Server {
	return newServer(addr, nodes, lib, st, localaudio.New, localaudio.Available() || localaudio.RemoteSupported)
}

func newServer(addr string, nodes *node.Service, lib *library.Service, st *store.Store, sinkFactory localaudio.Factory, localAvailable bool) *Server {
	s := &Server{addr: addr, nodes: nodes, lib: lib, db: st.DB, rdb: st.RDB, conns: map[string]*endpoint{}, detectSem: make(chan struct{}, 2),
		sleepStop: map[string]int64{}, flights: map[string]*playCall{}, advancing: map[string]bool{}, clockSync: newClockSync()}
	if s.rdb == nil {
		s.rdb = st.DB
	}
	s.clockSync.sendClockSync = s.sendClockSyncToAgent
	s.loadSleepTimers()
	if localAvailable {
		s.registerLocalAudio(sinkFactory)
	}
	return s
}

// sendClockSyncToAgent sends a CLOCK_SYNC frame to the specified agent with the estimated offset.
func (s *Server) sendClockSyncToAgent(nodeID string, offsetNs, rttNs int64) {
	s.mu.Lock()
	e, ok := s.conns[nodeID]
	s.mu.Unlock()
	if !ok || e == nil {
		return
	}
	msg := zat.ClockSyncMessage{OffsetNS: offsetNs, RTTNs: rttNs}
	if err := e.control(zat.TypeClockSync, msg); err != nil {
		slog.Debug("clock sync send to agent", "node", nodeID, "err", err)
	}
}

func (s *Server) WithLibraryMaintenance(fn func()) {
	s.libraryGate.Lock()
	defer s.libraryGate.Unlock()
	fn()
}

// reader answers with the store's read-only pool for hot playback reads (queue,
// device DSP). Falls back to the writer when no pool exists — a Server built on a
// bare *sql.DB in tests keeps working. Never read through it inside an open
// transaction on db; uncommitted rows of that transaction stay invisible here.
func (s *Server) reader() *sql.DB {
	if s.rdb != nil {
		return s.rdb
	}
	return s.db
}

// Addr returns the bound listen address (valid after Listen).
func (s *Server) Addr() string {
	if s.ln == nil {
		return s.addr
	}
	return s.ln.Addr().String()
}

// Listen binds the TCP listener.
func (s *Server) Listen() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// ListenClockSync binds the UDP listener for clock synchronization.
// The UDP address is derived from the bound TCP address by incrementing the
// port by 1, so 0.0.0.0:7800 gives 0.0.0.0:7801. The bound listener is
// preferred over the configured address because tests and single-host setups
// bind port 0 and only learn the real port after Listen.
func (s *Server) ListenClockSync() error {
	host, port, err := net.SplitHostPort(s.clockSyncBase())
	if err != nil {
		return err
	}
	portNum, err := net.LookupPort("udp", port)
	if err != nil {
		return err
	}
	if portNum >= 65535 {
		return fmt.Errorf("zat: no UDP port above %d for clock sync", portNum)
	}
	udpAddr := net.JoinHostPort(host, fmt.Sprintf("%d", portNum+1))
	return s.clockSync.Listen(udpAddr)
}

// clockSyncBase is the TCP address the UDP sync port is derived from.
func (s *Server) clockSyncBase() string {
	if s.ln != nil {
		return s.ln.Addr().String()
	}
	return s.addr
}

// ClockSyncAddr returns the bound UDP address for clock sync, or "" when the
// server is running without it.
func (s *Server) ClockSyncAddr() string {
	return s.clockSync.Addr()
}

// Serve accepts connections until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	if s.ln == nil {
		if err := s.Listen(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	workers.Add(3)
	go func() {
		defer workers.Done()
		<-ctx.Done()
		s.Close()
	}()
	go func() {
		defer workers.Done()
		s.runSleepTimers(ctx)
	}()
	go func() {
		defer workers.Done()
		s.watchLocalDevices(ctx)
	}()
	// Clock sync is best effort: playback over TCP does not depend on the UDP
	// side, so a busy or blocked sync port is reported and skipped instead of
	// taking the transport down with it. With no socket bound, clockSync.Serve
	// returns on its own and no worker is started.
	if err := s.ListenClockSync(); err != nil {
		slog.Warn("zat clock sync unavailable: terminal clocks stay unsynchronised",
			"base", s.clockSyncBase(), "err", err)
	} else {
		workers.Add(1)
		go func() {
			defer workers.Done()
			s.clockSync.Serve(ctx)
		}()
		slog.Info("zat clock sync listening", "udp", s.clockSync.Addr())
	}
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handleConn(ctx, conn)
	}
}

// ListenAndServe binds and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	if err := s.Listen(); err != nil {
		return err
	}
	return s.Serve(ctx)
}

// Close stops the listener and drops all endpoints.
func (s *Server) Close() error {
	s.mu.Lock()
	endpoints := make([]*endpoint, 0, len(s.conns))
	for _, e := range s.conns {
		endpoints = append(endpoints, e)
		_ = s.nodes.SetPlaying(e.nodeID, false, "", 0)
	}
	s.conns = map[string]*endpoint{}
	s.mu.Unlock()
	if len(endpoints) > 0 {
		s.nodes.NotifyChanges()
	}
	for _, e := range endpoints {
		if e.local != nil {
			e.mu.Lock()
			if e.play != nil {
				e.play.cancel()
			}
			e.mu.Unlock()
			e.local.stop()
			continue
		}
		if e.dlna != nil {
			e.mu.Lock()
			if e.play != nil {
				e.play.cancel()
			}
			e.mu.Unlock()
			continue
		}
		_ = e.conn.Close()
	}
	// The pull listener outlives no session: after the endpoints are gone there is no play left
	// for a token to authorise, and a LAN port that serves audio with no log is not worth
	// keeping open for the seconds between shutdown and exit.
	_ = s.pullBroker().Close()
	s.clockSync.Stop()
	if s.ln != nil {
		return s.ln.Close()
	}
	return nil
}

// endpoint is one authenticated terminal connection.
type endpoint struct {
	nodeID string
	conn   net.Conn
	srv    *Server
	local  *localOutput
	// dlna marks an endpoint that stands for a UPnP renderer instead of a socket: an
	// approved device the console can select, and that takes no PCM over a connection.
	dlna   *dlnaOutput
	secure bool // the connection was upgraded to TLS

	wmu     sync.Mutex // serializes frame writes
	ctrlSeq uint32
	// playMu serializes the supersede-and-install step of a play request: two
	// concurrent requests must never both see the same e.play, because the one
	// that installs second would replace it without cancelling it, leaving two
	// live sessions pushing PCM into one ALSA sink.
	playMu sync.Mutex

	mu        sync.Mutex
	setupAcks map[string]chan zat.SetupAck // pending SETUP_ACKs routed by session id
	play      *playState
	state     zat.State
	pts       uint64
	bufferMS  int
	// bufferKnown is set by the only two sources that actually measure the level:
	// a terminal STATUS report and the server-local sink. Endpoints that stand for
	// a UPnP renderer leave it false, so their zero buffer is not shown as 0 ms.
	bufferKnown bool
	// queueMS and hwMS are the two stages the terminal split bufferMS into, kept
	// separately so the console can tell a network backlog from a DAC that is
	// simply slow to drain. A terminal predating the split leaves them zero and
	// bufferMS carries everything it measures.
	queueMS int
	hwMS    int
	// clockPPM is the terminal's measured clock drift, fed back into pacing.
	clockPPM int
	// Pacing state: keeps in-flight audio near paceMaxMS so control frames
	// (PAUSE/SEEK/STOP) never queue behind seconds of buffered PCM.
	bytesPerMS  int
	paceBlocked bool
	// paceCeilMS raises the pacing ceiling above paceMaxMS for plays that pre-buffer
	// deeply (a slow cloud link). Zero means the default cap. Set per play by resetPacing.
	paceCeilMS int
	lastStatus time.Time
	sentSince  int64
	trackID    string
	title      string
	meta       zat.TrackMeta
	// caps is set at HELLO; STATUS may refresh capabilities and device names.
	caps       zat.Caps
	alsaDevice string
	prefDevice string
	// notice is the console-visible one-liner from the last device event (a T13
	// removal report and its demotion outcome). Advisory only; playback never
	// blocks on it.
	notice string
	// playErr is the reason the last play tail that owned this endpoint failed
	// before sound started. Cleared when a new play installs; never records a
	// play that lost to a newer request (the winner owns the endpoint). Read by
	// StatusDevice so the console learns of an asynchronous failure.
	playErr string
	// localDetail explains, for the server's own output, why the enumerated
	// device list is empty or partial. Empty when enumeration is healthy.
	localDetail string
	underruns   int
	volume      int // last server-set soft volume; STATUS does not carry it
	mqa         bool
	mqaDegraded bool // MQA track played as core PCM per device opt-in (mqa stays true)
	dop         bool
	dsdRate     int
	converted   bool
	bitPerfect  bool
	// hwVolume marks the live strict session as carrying the listener's gain
	// in the DAC's own writable UAC2 master volume: the bits stay exact, so
	// the volume term must not void the bit-perfect claim.
	hwVolume bool
	// volumeFixed marks the live strict session as played on a device pinned to
	// the "fixed" gain policy: the console slider neither degrades the path nor
	// programs the DAC, so it must not void the bit-perfect claim either.
	volumeFixed bool
	// volumeStrict marks the live session as played on a "strict" device: the
	// play started untouched by choice, so a mid-flight slider or EQ edit is
	// refused rather than silently renegotiating the stream.
	volumeStrict bool
	// dspApplied records that the live session's stream really runs through the
	// EQ engine. A strict passthrough never does; a software-path session with an
	// enabled curve does even at unity gain, which voids the bit-perfect claim.
	dspApplied bool
	outputRate int
	// outputFallback names the ALSA plug device the terminal reopened after a
	// strict hw direct-out failed (T3① disclosure; empty when never applicable).
	outputFallback string
	// degrade is the pending software-degrade restart armed when a listener moves
	// the volume or enables EQ on a live strict session. One timer per endpoint,
	// re-armed by each slider tick, so a drag costs a single renegotiation.
	degrade *time.Timer
}

// playState is one active push-playback stream.
type playState struct {
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	sessionID  string
	trackID    string
	deviceKey  string
	lockDevice bool
	listening  listeningClock

	format       zat.Format
	channels     int
	device       string
	totalSamples uint64
	rate         int
	mqa          bool
	dop          bool
	dsdRate      int
	converted    bool
	// bitstream is the contract a surround disc was re-aimed at, zero when the source is a
	// file whose own header can be trusted. A seek has to rebuild the same chain rather than
	// the generic conversion, which would read the fake PCM header and stream the bitstream.
	bitstream  decode.PCMFormat
	bitPerfect bool
	// hwVolume mirrors the device's writable UAC2 master volume so the tail
	// can keep strict sessions fed with live VOLUME frames.
	hwVolume bool
	// volumeFixed mirrors the device's "fixed" gain policy for the badge.
	volumeFixed bool
	// volumeStrict mirrors the device's "strict" gain policy: the session may
	// not be renegotiated onto the processed chain, only refused.
	volumeStrict bool
	dsp        *dsp.Engine
	spectrum   *spectrumAnalyzer
	// latency carries the T8 start-of-play milestones (decoder ready, first
	// SETUP_ACK, first STATUS with BufferMS>0). The play path fills it in; the
	// first buffered sample commits the stage timings to the /metrics histograms.
	latency *metrics.PlayTimeline
	// dlna is set for a renderer session: the pull stream the device was given and the
	// position bookkeeping behind it. A renderer takes no frames, so nothing here is consulted
	// by the pump — it is consulted by the poll that asks the device where it has got to.
	dlna *dlnaSession
	// eos carries the live bit-perfect verdict read from the player's own
	// output stage (Eversolo streamers only), guarded by ps.mu like the rest.
	eos eversolo.Verdict

	mu       sync.Mutex
	paused   bool
	resumeCh chan struct{} // closed on resume; replaced on each pause
	seeking  bool
	// seekLive outlives takeSeek: the visible seeking state ends only when the
	// first post-seek frame is written to the terminal (T4).
	seekLive         bool
	seekTo           uint64
	seekWake         chan struct{} // closed on seek; wakes awaitPlaybackEnd
	pumpCancel       context.CancelFunc
	lastLocalObserve time.Time
	// resumeFallback arms the T12 restart-from-zero path in the stream pump: this
	// play was auto-resumed at a breakpoint, and if the first pump cannot deliver
	// it (a transcoded chain cannot seek back), the stream reopens the decoder at
	// the track start instead of tearing the session down.
	resumeFallback bool

	// Remote (WebDAV) playback. A track with no file is decoded from a loopback stream
	// URL that internal/remotestream turns into range requests against the share. The URL
	// is an authorisation, so it has a release: a seek reopens the decoder and the PCM
	// fallback closes one decoder to open another, which means the session — not any
	// single decoder — owns it.
	streamURL     string
	remoteStream  bool
	releaseStream func()
	releaseOnce   sync.Once
	// Adaptive start-up buffering for a cloud stream: the prebuffer the SETUP asks the
	// terminal to accumulate, and the pacing ceiling that must let the pump reach it.
	// Both 0 on every other play, which keeps the historic defaults.
	remotePrebufferMS int
	remotePaceCeilMS  int
}

// setupPrebufferMS is the PrebufferMS a SETUP for this play should carry.
func (ps *playState) setupPrebufferMS() int {
	if ps.remotePrebufferMS > 0 {
		return ps.remotePrebufferMS
	}
	return defaultPrebufferMS
}

// setupBufferCeilMS is the terminal-side buffer ceiling a SETUP should advertise: the
// same effective cap the pacing loop will enforce (max of paceMaxMS and the per-play
// raise), so the sink grows its PCM queue to exactly what this stream can bank. A
// queue shallower than the ceiling caps the reservoir below the plan; deeper just
// parks bytes the pump is not allowed to send.
func (ps *playState) setupBufferCeilMS() int {
	if ps.remotePaceCeilMS > paceMaxMS {
		return ps.remotePaceCeilMS
	}
	return paceMaxMS
}

// revokeStream ends this session's right to read the remote source. Idempotent: the
// decoder ladder and the play teardown can both reach it.
func (ps *playState) revokeStream() {
	if ps.releaseStream == nil {
		return
	}
	ps.releaseOnce.Do(ps.releaseStream)
}

func (ps *playState) setPump(cancel context.CancelFunc) {
	ps.mu.Lock()
	ps.pumpCancel = cancel
	ps.mu.Unlock()
}

// waitWhilePaused gates the PCM pump while paused. The terminal discards audio
// sent during pause, so the server must stop sending too or resume loses data.
func (ps *playState) waitWhilePaused(ctx context.Context) error {
	ps.mu.Lock()
	for ps.paused {
		ch := ps.resumeCh
		ps.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		ps.mu.Lock()
	}
	ps.mu.Unlock()
	return nil
}

func (ps *playState) isPaused() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.paused
}

// requestSeek records a seek target and interrupts the current pump (or the
// end-of-stream drain wait). The stream loop restarts decoding from the target.
func (ps *playState) requestSeek(target uint64) {
	ps.mu.Lock()
	ps.seeking = true
	ps.seekLive = true
	ps.seekTo = target
	close(ps.seekWake)
	ps.seekWake = make(chan struct{})
	cancel := ps.pumpCancel
	ps.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (ps *playState) takeSeek() (uint64, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if !ps.seeking {
		return 0, false
	}
	ps.seeking = false
	return ps.seekTo, true
}

func (ps *playState) seekPending() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.seeking
}

// seekLiveVisible reports whether a seek is still waiting for its first frame.
func (ps *playState) seekLiveVisible() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.seekLive
}

// endSeekLive ends the visible seeking state. The pump calls it after every
// accepted frame; a plain locked clear keeps it race-free without a second
// flag read, and an uncontended mutex is noise next to the frame write.
func (ps *playState) endSeekLive() {
	ps.mu.Lock()
	ps.seekLive = false
	ps.mu.Unlock()
}

// paceMaxMS caps the estimated terminal-side audio buffer. The terminal reads
// frames sequentially and blocks when its PCM queue is full, so a deep buffer
// delays PAUSE/SEEK by seconds; a shallow one keeps controls responsive while
// tolerating LAN jitter.
const paceMaxMS = 600

// defaultPrebufferMS is how much audio the terminal accumulates before it hands
// the device its first sample of a stream. It is advertised in HELLO_ACK and
// re-tuned per SETUP, so a caller that wants a different start delay changes it
// here rather than at each call site. The cost is one-time start latency, the
// gain is a stream that survives the jitter of the first chunks.
const defaultPrebufferMS = 200

// The pacing loop closes on the terminal's own clock report (T6-4). A DAC whose
// clock runs slow drains less audio than the server's wall clock advances, so an
// uncorrected estimate under-counts what is in flight and the pump keeps pushing
// until the queue is over the ceiling. The correction is deliberately conservative
// — a deadband, a gain below one and a hard cap — because an over-eager trim turns
// a smooth pump into a stop/go/stop oscillation, which is audible as stutter.
const (
	paceDriftCorrect = true
	// paceDriftDeadbandPPM treats a clock this close to the server's as exact.
	paceDriftDeadbandPPM = 10
	// paceDriftGain scales the applied correction; 1 would trust the estimate fully.
	paceDriftGain = 0.5
	// paceDriftCapPPM bounds a single noisy measurement.
	paceDriftCapPPM = 300
	// paceResumeMarginMS is the hysteresis band under paceMaxMS: a pump blocked at
	// the ceiling waits for the buffer to fall this far below it before resuming, so
	// one chunk landing on the boundary does not start a stop/go cycle.
	paceResumeMarginMS = 60
)

// paceDriftPPM clamps the terminal's reported clock drift into the band the
// pacing loop is allowed to act on. Positive means the terminal clock is slow.
func paceDriftPPM(ppm int) int {
	if !paceDriftCorrect || ppm < paceDriftDeadbandPPM && ppm > -paceDriftDeadbandPPM {
		return 0
	}
	if ppm > paceDriftCapPPM {
		ppm = paceDriftCapPPM
	} else if ppm < -paceDriftCapPPM {
		ppm = -paceDriftCapPPM
	}
	return int(float64(ppm) * paceDriftGain)
}

// paceElapsedMS converts milliseconds of server wall time since the last STATUS
// into the audio milliseconds the terminal is expected to have rendered.
func paceElapsedMS(wallMS int64, ppm int) int64 {
	if wallMS <= 0 {
		return 0
	}
	drift := paceDriftPPM(ppm)
	if drift == 0 {
		return wallMS
	}
	// A slow terminal clock (positive ppm) renders fewer samples per second here,
	// so the buffer drains slower than this wall interval implies.
	return wallMS * (1_000_000 - int64(drift)) / 1_000_000
}

// resetPacing restarts the pacing window for a new (re)SETUP. paceCeilMS raises the ceiling
// past paceMaxMS when the play pre-buffers deeply: a terminal told to accumulate more than
// the default cap would never reach its prebuffer target if the pump stalled at paceMaxMS,
// so the ceiling and the prebuffer amount must move together. 0 keeps the default cap.
func (e *endpoint) resetPacing(bytesPerMS, paceCeilMS int) {
	e.mu.Lock()
	e.bytesPerMS = bytesPerMS
	e.bufferMS = 0
	// A pacing reset throws the level away rather than measuring it: until the next
	// STATUS (or the local sink's next poll) we simply do not know how full the
	// pipe is, and the console should not draw a red 0 ms for that.
	e.bufferKnown = false
	e.queueMS, e.hwMS = 0, 0
	e.sentSince = 0
	e.paceBlocked = false
	if paceCeilMS > paceMaxMS {
		e.paceCeilMS = paceCeilMS
	} else {
		e.paceCeilMS = 0
	}
	e.lastStatus = time.Now()
	e.mu.Unlock()
}

// bufferedEstimateMS estimates terminal-side buffered audio: the last reported
// queue plus what was sent since, minus what the sample clock consumed meanwhile.
func (e *endpoint) bufferedEstimateMS() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bufferedEstimateLocked()
}

func (e *endpoint) bufferedEstimateLocked() int {
	if e.bytesPerMS <= 0 {
		return 0
	}
	consumed := paceElapsedMS(time.Since(e.lastStatus).Milliseconds(), e.clockPPM)
	est := int64(e.bufferMS) + e.sentSince/int64(e.bytesPerMS) - consumed
	if est < 0 {
		est = 0
	}
	return int(est)
}

// paceAllows reports whether the pump may put another frame on the wire, applying
// the ceiling with hysteresis so the loop does not flap around the cap.
func (e *endpoint) paceAllows() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	ceil := paceMaxMS
	if e.paceCeilMS > ceil {
		ceil = e.paceCeilMS
	}
	if e.bufferedEstimateLocked() > ceil {
		e.paceBlocked = true
		return false
	}
	if e.paceBlocked && e.bufferedEstimateLocked() <= ceil-paceResumeMarginMS {
		e.paceBlocked = false
	}
	return !e.paceBlocked
}

func (e *endpoint) noteAudioSent(n int) {
	e.mu.Lock()
	e.sentSince += int64(n)
	e.mu.Unlock()
}

// errSeekInterrupt unwinds the pump when a seek lands mid-stream (including
// during a reSetup wait, when the previous pump cancel is already spent).
var errSeekInterrupt = errors.New("seek interrupt")

func (e *endpoint) writeFrame(f zat.Frame) error {
	if e.local != nil {
		return e.local.writeFrame(f)
	}
	if e.dlna != nil {
		return e.dlna.writeFrame(f)
	}
	// FlagTLS only tells a peer that the frame arrived encrypted; nothing in the
	// protocol changes because of it, so a terminal predating TLS parses it as usual.
	if e.secure {
		f.Flags |= zat.FlagTLS
	}
	e.wmu.Lock()
	defer e.wmu.Unlock()
	return zat.WriteFrame(e.conn, f)
}

func (e *endpoint) control(t zat.Type, v any) error {
	if e.dlna != nil {
		// A renderer has no socket to write to, so a control frame becomes the SOAP action it
		// names. Frames with no renderer equivalent answer nil: the device is fetching a URL,
		// and there is no SETUP for it to acknowledge.
		return e.dlnaControl(t, v)
	}
	f, err := zat.ControlFrame(t, atomic.AddUint32(&e.ctrlSeq, 1), v)
	if err != nil {
		return err
	}
	return e.writeFrame(f)
}

// handleConn authenticates one endpoint then runs its read loop.
//
// The connection is classified before anything is parsed (see tls.go): a TLS client
// is upgraded and the HELLO is read from inside the tunnel, a plaintext client keeps
// the original path. The local output endpoint is built in-process and never reaches
// this function, so it stays unencrypted by construction.
func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	wire, secure, err := s.upgrade(ctx, conn)
	if err != nil {
		if errors.Is(err, errPlaintextRefused) {
			s.sendError(conn, zat.ErrTLSRequired, "this source requires TLS")
		}
		slog.Warn("zat transport rejected", "remote", conn.RemoteAddr(), "err", err)
		return
	}
	defer wire.Close()
	f, err := zat.ReadFrame(wire)
	if err != nil {
		return
	}
	if f.Type != zat.TypeHello {
		return
	}
	var hello zat.Hello
	if err := json.Unmarshal(f.Payload, &hello); err != nil {
		return
	}
	n, err := s.nodes.Get(hello.NodeID)
	if err != nil {
		s.sendError(wire, zat.ErrAuthFailed, "unknown node")
		return
	}
	if n.Local {
		s.sendError(wire, zat.ErrAuthFailed, "reserved node")
		return
	}
	if !n.Authorized {
		s.sendError(wire, zat.ErrNotAuthorized, "node not authorized")
		return
	}
	if subtle.ConstantTimeCompare([]byte(secretHash(n.Secret)), []byte(hello.SecretSHA256)) != 1 {
		s.sendError(wire, zat.ErrAuthFailed, "secret mismatch")
		return
	}
	_ = wire.SetReadDeadline(time.Time{})
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	e := &endpoint{nodeID: hello.NodeID, conn: wire, secure: secure, srv: s, state: zat.StateAuthenticated, caps: hello.Caps, volume: 100}
	s.mu.Lock()
	old := s.conns[hello.NodeID]
	s.conns[hello.NodeID] = e
	_ = s.nodes.SetPlaying(hello.NodeID, false, "", 0)
	s.mu.Unlock()
	if old != nil && old.conn != nil {
		// The replaced socket's play dies with it; record the breakpoint first so a
		// reconnect that raced the old readLoop's teardown still resumes.
		s.markResume(old)
		_ = old.conn.Close()
	}
	// Register with clock sync if the agent reported a UDP port. The address is
	// kept so the teardown can match it: a reconnecting terminal is already
	// registered under a new socket by then and must not be dropped.
	var clockAddr *net.UDPAddr
	if hello.UDPPort > 0 {
		if tcpAddr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			clockAddr = &net.UDPAddr{IP: tcpAddr.IP, Port: hello.UDPPort, Zone: tcpAddr.Zone}
			s.clockSync.Register(hello.NodeID, clockAddr)
		}
	}
	defer func() {
		s.clockSync.Unregister(hello.NodeID, clockAddr)
		s.unregister(e)
	}()
	reported := make(map[string]string, len(hello.Caps.ALSADevices))
	for _, d := range hello.Caps.ALSADeviceInfo {
		reported[d.HW] = d.Name
	}
	for _, hw := range hello.Caps.ALSADevices {
		if _, ok := reported[hw]; !ok {
			reported[hw] = ""
		}
	}
	if err := s.nodes.SyncDevices(hello.NodeID, reported); err != nil {
		slog.Warn("zat register devices", "node", hello.NodeID, "err", err)
	}
	// Record the transport this terminal reached the source over, together with what
	// it says it can do. The value outlives the session: the console is reporting on
	// the terminal's configuration, not on whether a socket happens to be open.
	if err := s.nodes.SetTransport(hello.NodeID, ObservedTransport(wire, hello.Caps)); err != nil {
		slog.Warn("zat register transport", "node", hello.NodeID, "err", err)
	}
	s.nodes.NotifyChanges()

	ack := zat.HelloAck{
		SessionID:     "",
		ServerVersion: "zat/0.1",
		Caps: zat.Caps{
			Codecs:      AdvertisedCodecs(),
			Formats:     []zat.Format{zat.S16LE, zat.S24LE, zat.S32LE},
			Rates:       serverPCMRates,
			MaxChannels: 2,
		},
		PrebufferMS: defaultPrebufferMS,
	}
	if err := e.control(zat.TypeHelloAck, ack); err != nil {
		return
	}
	slog.Info("zat endpoint connected", "node", hello.NodeID, "remote", conn.RemoteAddr(), "transport", TLSLabel(wire))
	s.maybeResume(e)
	e.readLoop(ctx)
}

func (s *Server) sendError(conn net.Conn, code, detail string) {
	f, _ := zat.ControlFrame(zat.TypeError, 0, zat.Error{Code: code, Detail: detail, Fatal: true})
	_ = zat.WriteFrame(conn, f)
}

func secretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Server) unregister(e *endpoint) {
	// Capture the auto-resume breakpoint before the play is cancelled, and only for
	// the endpoint that is still live on the map: a replaced connection was already
	// marked by handleConn, and marking again here would leave an orphan breakpoint
	// that a later reconnect could resurrect.
	s.mu.Lock()
	current := s.conns[e.nodeID] == e
	s.mu.Unlock()
	if current {
		s.markResume(e)
	}
	e.mu.Lock()
	if e.play != nil {
		e.play.cancel()
	}
	s.mu.Lock()
	removed := s.conns[e.nodeID] == e
	if removed {
		delete(s.conns, e.nodeID)
		_ = s.nodes.SetPlaying(e.nodeID, false, "", 0)
	}
	s.mu.Unlock()
	e.mu.Unlock()
	if removed {
		s.nodes.NotifyChanges()
		// /play reads connectivity off this map: console readers get nudged the moment the
		// endpoint is gone instead of staring at a phantom stream for a second.
		s.notePlayChanged()
		slog.Info("zat endpoint disconnected", "node", e.nodeID)
	}
}

// readLoop consumes endpoint→server frames until the connection closes.
func (e *endpoint) readLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		f, err := zat.ReadFrame(e.conn)
		if err != nil {
			return
		}
		switch f.Type {
		case zat.TypeSetupAck:
			var ack zat.SetupAck
			if json.Unmarshal(f.Payload, &ack) == nil {
				e.deliverSetupAck(ack)
			}
		case zat.TypeStatus:
			var st zat.Status
			if json.Unmarshal(f.Payload, &st) == nil {
				e.acceptStatus(st, time.Now())
			}
		case zat.TypePing:
			var p zat.Ping
			_ = json.Unmarshal(f.Payload, &p)
			_ = e.control(zat.TypePong, zat.Pong{Nonce: p.Nonce})
		case zat.TypeTeardown:
			return
		case zat.TypeError:
			var ze zat.Error
			_ = json.Unmarshal(f.Payload, &ze)
			slog.Warn("zat endpoint error", "node", e.nodeID, "code", ze.Code, "detail", ze.Detail)
			if ze.Code == zat.ErrDeviceGone && !ze.Fatal {
				// T13: the terminal's output device vanished. Demote the session to
				// the node's fallback output over this same connection.
				e.handleDeviceGone(ze)
			}
			if ze.Fatal {
				return
			}
		}
	}
}

// detectMQABounded scans a file for MQA with a hard deadline. A stuck network
// read must not block playback forever, so the scan runs detached: the play
// path waits only mqaDetectTimeout — long enough for a healthy local read, far
// shorter than one cold network mount — and a result that arrives later is still
// persisted for subsequent plays by the detached worker. A play that outruns the
// budget goes out as plain PCM this time and is recognised on the next one.
// The semaphore keeps stalled scans from accumulating worker goroutines and
// open handles.
func (s *Server) detectMQABounded(path, trackID string) (mqa.Result, bool) {
	select {
	case s.detectSem <- struct{}{}:
	default:
		slog.Warn("zat mqa detect busy, skipping", "track", trackID)
		return mqa.Result{}, false
	}
	type outcome struct{ res mqa.Result }
	done := make(chan outcome, 1)
	start := time.Now()
	go func() {
		defer func() { <-s.detectSem }()
		res, err := mqa.DetectFile(path)
		if err != nil {
			slog.Warn("zat mqa detect", "track", trackID, "err", err)
			return
		}
		if merr := s.lib.MarkMQA(trackID, res.Detected); merr != nil {
			slog.Warn("zat mark mqa", "track", trackID, "err", merr)
		}
		slog.Info("zat mqa detect done", "track", trackID, "detected", res.Detected, "elapsed", time.Since(start).Round(time.Millisecond).String())
		done <- outcome{res: res}
	}()
	select {
	case o := <-done:
		return o.res, true
	case <-time.After(mqaDetectTimeout):
		slog.Warn("zat mqa detect timeout, playing unchecked", "track", trackID, "timeout", mqaDetectTimeout.String())
		return mqa.Result{}, false
	}
}

// mqaDetectTimeout bounds how long the play request waits for the scan at all.
// It sits on the synchronous half of a play, so it stays in the seconds that an
// operator feels, not the twenty a dead SMB handle once cost.
const mqaDetectTimeout = 1500 * time.Millisecond

// StartPlay pushes a library track to a connected terminal. It returns the
// session id once that session is installed on the endpoint; the SETUP
// handshake, the fallback ladder and the stream pump run in the background and
// converge through the status poll (a tail failure appears as play_error).
// The stream runs until Stop or EOF.
func (s *Server) StartPlay(ctx context.Context, nodeID, trackID string) (string, error) {
	return s.StartPlayDevice(ctx, nodeID, trackID, "")
}

func (s *Server) StartPlayDevice(ctx context.Context, nodeID, trackID, deviceKey string) (string, error) {
	return s.startPlayDevice(ctx, nodeID, trackID, deviceKey, 0, false)
}

// startPlayResume is StartPlayDevice pinned to a breakpoint, armed with the
// stream pump's restart-from-zero fallback (see resume.go).
func (s *Server) startPlayResume(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64) (string, error) {
	return s.startPlayDeviceFull(ctx, nodeID, trackID, deviceKey, startMS, false, true)
}

// playCall lets duplicate play requests for the same terminal and track share a
// single execution and its result.
type playCall struct {
	done      chan struct{}
	sessionID string
	err       error
}

// startPlayDevice coalesces requests that ask for the same thing at the same
// time. A single gesture in the console can reach this function several times
// within a few milliseconds (the play tap, the queue starting because it was
// idle, an auto-advance that has not noticed the tap yet), and each request used
// to negotiate its own decoder and send its own SETUP.
func (s *Server) startPlayDevice(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64, paused bool) (string, error) {
	return s.startPlayDeviceFull(ctx, nodeID, trackID, deviceKey, startMS, paused, false)
}

func (s *Server) startPlayDeviceFull(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64, paused bool, resumeFallback bool) (string, error) {
	if startMS != 0 || paused {
		return s.startPlayDeviceOnce(ctx, nodeID, trackID, deviceKey, startMS, paused, resumeFallback, false, false)
	}
	key := nodeID + "\x00" + deviceKey + "\x00" + trackID
	s.flightMu.Lock()
	if call, ok := s.flights[key]; ok {
		s.flightMu.Unlock()
		select {
		case <-call.done:
			return call.sessionID, call.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if s.flights == nil {
		s.flights = make(map[string]*playCall, 4)
	}
	call := &playCall{done: make(chan struct{})}
	s.flights[key] = call
	s.flightMu.Unlock()
	defer func() {
		s.flightMu.Lock()
		if s.flights[key] == call {
			delete(s.flights, key)
		}
		s.flightMu.Unlock()
		close(call.done)
	}()
	call.sessionID, call.err = s.startPlayDeviceOnce(ctx, nodeID, trackID, deviceKey, startMS, paused, resumeFallback, false, false)
	return call.sessionID, call.err
}

// capsHwVolume reports whether the selected output carries a host-writable
// UAC2 master volume, as declared by the endpoint's device inventory. Older
// agents omit the bit, which reads as false and keeps the degrade semantics.
func capsHwVolume(caps zat.Caps, hw string) bool {
	for _, d := range caps.ALSADeviceInfo {
		if d.HW == hw {
			return d.HwVolume
		}
	}
	return false
}

// startPlayDegrade restarts a live strict (bit-perfect MQA/DoP) session on the
// software path: same track, same device, resumed from the terminal's current
// position, but negotiated as plain PCM so the volume the listener just moved
// and the EQ curve they just enabled actually reach the DAC. The bit-perfect
// badge drops with the passthrough; the next play starts strict again unless
// the device settings say otherwise. Called from the debounce timer armed by
// SetVolume/SetDeviceDSP, never from a request.
func (s *Server) startPlayDegrade(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64, paused bool) (string, error) {
	return s.startPlayDeviceOnce(ctx, nodeID, trackID, deviceKey, startMS, paused, true, false, true)
}

// startPlayDeviceSync negotiates with the terminal before it returns, the way
// the play path used to behave end to end. Handoff needs that contract: the
// rollback (restore both queues, resume the source) is decided by whether the
// target's SETUP was accepted, and a status poll arriving later cannot undo a
// transfer already reported as successful.
func (s *Server) startPlayDeviceSync(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64, paused bool) (string, error) {
	return s.startPlayDeviceOnce(ctx, nodeID, trackID, deviceKey, startMS, paused, false, true, false)
}

func (s *Server) startPlayDeviceOnce(ctx context.Context, nodeID, trackID, deviceKey string, startMS uint64, paused bool, resumeFallback bool, awaitTail bool, software bool) (sessionID string, err error) {
	// T8 start-of-play instrumentation: t0 is the moment the server takes the
	// request. The timeline is only committed once every milestone is seen, so
	// aborted or superseded plays never enter the histograms.
	tl := metrics.BeginPlayTrack(nodeID)
	s.libraryGate.RLock()
	defer s.libraryGate.RUnlock()
	e, target, err := s.resolveConnectedTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	track, err := s.lib.GetTrack(trackID)
	if err != nil {
		return "", err
	}
	// A WebDAV track has no file for any process to open: PlaybackSource answers with a
	// loopback stream URL whose byte ranges the server proxies to the share, plus the
	// release that revokes it. For a local folder or an SMB share it is exactly the path
	// PlaybackPath always returned, with a release that does nothing.
	sourcePath, remoteSource, release, err := s.lib.PlaybackSource(ctx, track.ID)
	if err != nil {
		return "", err
	}
	// Kept separately from sourcePath because ps.streamURL is the branch marker for every
	// later decoder open: a local file must never look like a session URL.
	var remoteURL string
	if remoteSource {
		remoteURL = sourcePath
	}
	// One release for the whole session, reachable from two places: this request's own
	// failure path, and the teardown of the stream that took ownership. A seek reopens the
	// decoder and the PCM fallback replaces it, so neither of those may revoke the stream —
	// but an abort after playState exists must, and both routes run.
	var revokeOnce sync.Once
	revoke := func() {
		revokeOnce.Do(release)
	}
	defer func() {
		if err != nil {
			revoke()
		}
	}()
	if e.dlna != nil {
		// A renderer pulls, so no decoder is opened here and no PCM pipeline is started: this
		// names a URL, tells the device, and lets the session's own poll follow it. The play
		// request returns as soon as the device has accepted the URI.
		sessionID, err = s.dlnaPlay(e, target, track, sourcePath, remoteSource, startMS, paused)
		return sessionID, err
	}
	if !remoteSource && !track.Decodable && track.Codec != "dsd" {
		return "", fmt.Errorf("该格式暂不支持解码播放：%s", track.Codec)
	}
	// Untagged MQA streams hide their sync word in the PCM; detect once here and
	// persist so later plays and the browse UI see the marker without a rescan.
	// Detection reads over the network mount and has been observed to stall
	// indefinitely on a dead SMB handle, so it must never hold the play request
	// hostage: bound it, and let a late result persist in the background. A remote
	// source is skipped entirely: unfolding needs the same bytes re-read from the start
	// after the analysis, and a one-shot loopback stream cannot be rewound for that.
	if !remoteSource && !track.MQAChecked && mqaCandidate(track) {
		if res, ok := s.detectMQABounded(sourcePath, track.ID); ok {
			track.MQAChecked = true
			track.MQA = res.Detected
		}
	}
	slog.Info("zat play prepare", "node", nodeID, "track", trackID, "mqa", track.MQA, "checked", track.MQAChecked)
	e.mu.Lock()
	caps := e.caps
	e.mu.Unlock()
	// The endpoint's capabilities are read before the decoder opens because a remote track
	// has one decoder only: ffmpeg reading HTTP. internal/decode's native paths need a
	// seekable file, so the format the terminal asked for has to be known up front rather
	// than negotiated after a probe.
	// forcedConvert says the file has no native decoder at all and already opened on the
	// conversion chain, which is a format fact rather than a quality downgrade: a strict
	// session takes it, because refusing it would refuse the track outright.
	dec, forcedConvert, err := s.openTrackSource(sourcePath, track, remoteSource, caps)
	if err != nil {
		return "", err
	}
	slog.Info("zat play decoder open", "node", nodeID, "track", trackID, "codec", track.Codec,
		"format", dec.Format().Format, "rate", dec.Format().Rate, "channels", dec.Format().Channels,
		"cue_start", track.CueStart, "cue_end", track.CueEnd)
	tl.Mark(metrics.PlayStagePrepare)
	dop, dsdRate := false, 0
	if info, ok := dec.(interface {
		DoP() bool
		DSDRate() int
	}); ok && info.DoP() {
		dop, dsdRate = true, info.DSDRate()
		if track.Rate <= 0 {
			track.Rate = dsdRate
		}
		if track.Bits <= 0 {
			track.Bits = 1
		}
	}
	// Bit-perfect no longer wins over the device's own settings: an output that
	// is dialled below unity gain or carries an enabled EQ curve starts on the
	// software chain right away, so the volume and the curve are true from the
	// first sample. At 100 with EQ off the untouched passthrough still negotiates.
	// A DAC with a host-writable UAC2 master volume rescues the gain term: the
	// strict session keeps its exact bits and attenuates in the hardware stage.
	// EQ still forces software, because a biquad cannot ride a passthrough.
	// The per-device volume mode overrides the smart choice: "software" always
	// plays through the processed chain, "fixed" pins bit-perfect output at
	// unity (a downstream preamp owns the gain), "strict" keeps every honest
	// passthrough lever (hardware volume included) but refuses a play that
	// could only run degraded, and "auto" is the default.
	hwVol := capsHwVolume(caps, target.HW)
	volMode := s.deviceVolumeMode(nodeID, target.HW)
	swEq := s.deviceDSPEnabled(target.DeviceKey)
	// A DAC that does not decode DoP renders the carrier as white noise, and the
	// SETUP ack cannot reveal that. Default DSD to safe server-side PCM; DoP is
	// opt-in per device for confirmed DoP-capable DACs. A track that only got here
	// through the format fallback starts on that chain already.
	earlyConverted := forcedConvert
	if volMode == "strict" && dop && s.deviceDSDMode(nodeID, target.HW) != "dop" {
		dec.Close()
		return "", fmt.Errorf("%w：DSD 曲目需转为 PCM（该输出未启用 DoP）", ErrStrictRefused)
	}
	if volMode == "software" || volMode == "fixed" {
		hwVol = false
	}
	swGain := software || (s.deviceVolume(nodeID, target.HW) != 100 && !hwVol && volMode != "fixed") || swEq
	if volMode == "software" {
		swGain = true
	}
	if volMode == "strict" && swGain {
		dec.Close()
		switch {
		case swEq:
			return "", fmt.Errorf("%w：该输出已启用 EQ 曲线", ErrStrictRefused)
		case software:
			return "", fmt.Errorf("%w：本次播放请求走软件处理链", ErrStrictRefused)
		case s.deviceVolume(nodeID, target.HW) != 100:
			return "", fmt.Errorf("%w：音量不在 100 且输出无主机可写的硬件音量", ErrStrictRefused)
		default:
			return "", fmt.Errorf("%w：处理链已启用", ErrStrictRefused)
		}
	}
	// bitstreamTarget is the contract a surround disc ends up served at, empty otherwise.
	var bitstreamTarget decode.PCMFormat
	if dop && (swGain || s.deviceDSDMode(nodeID, target.HW) != "dop") {
		want := negotiatePCM(decode.PCMFormat{Format: zat.S24LE, Rate: dec.Format().Rate, Channels: dec.Format().Channels}, caps)
		dec.Close()
		nd, ferr := openConvertedWindow(sourcePath, want.Format, want.Rate, want.Channels, track.CueStart, track.CueEnd, track.DurationMS)
		if ferr != nil {
			return "", fmt.Errorf("DSD 默认 PCM 转换不可用：%w", ferr)
		}
		dec, dop, earlyConverted = nd, false, true
	}
	format := dec.Format()
	// MQA follows the chain it lands on, with no per-device opt-in: a software
	// chain serves the track as its decoded core PCM — negotiated, EQ'd,
	// volume-scaled like any other — and every strict-path rule below treats it
	// as plain PCM. The DAC's unfold and auth cannot survive software gain or
	// filtering, so the honest price of a live volume slider here is an
	// unauthenticated, unfolded stream; a bit-perfect chain keeps the strict
	// passthrough.
	mqaDegraded := track.MQA && swGain
	if !dop && (!track.MQA || mqaDegraded) {
		want := negotiatePCM(format, caps)
		if want != format {
			if volMode == "strict" {
				dec.Close()
				return "", fmt.Errorf("%w：终端需重协商采样格式（%d Hz/%d ch/%s）", ErrStrictRefused, want.Rate, want.Channels, want.Format)
			}
			nd, isBit, cerr := convertedSource(sourcePath, dec, want, track.CueStart, track.CueEnd, track.DurationMS)
			dec.Close()
			if cerr != nil {
				return "", fmt.Errorf("终端 PCM 能力转换不可用（%d Hz/%d ch/%s）：%w", want.Rate, want.Channels, want.Format, cerr)
			}
			dec, format, earlyConverted = nd, nd.Format(), true
			if isBit {
				bitstreamTarget = want
			}
		}
	}

	// The prior stream is cancelled further down, inside the endpoint.playMu
	// install step, and its teardown is awaited by this session's background tail
	// before its first SETUP. Doing it here, hundreds of milliseconds earlier, is
	// what let two requests read the same e.play.

	sessionID = "zat-" + uuid.NewString()
	playCtx, cancel := context.WithCancel(context.Background())
	// A cloud play decides its start-up buffering from the mount's measured throughput, so
	// a slow link buffers (and waits) before sound starts instead of stuttering through.
	remotePrebufferMS, remotePaceCeilMS := 0, 0
	if remoteSource {
		remotePrebufferMS, remotePaceCeilMS = s.remotePrebufferPlan(track)
	}
	ps := &playState{ctx: playCtx, cancel: cancel, done: make(chan struct{}), sessionID: sessionID, trackID: trackID,
		deviceKey: target.DeviceKey, lockDevice: deviceKey != "", paused: paused, resumeCh: make(chan struct{}), seekWake: make(chan struct{}),
		streamURL: remoteURL, remoteStream: remoteSource, releaseStream: revoke, latency: tl,
		remotePrebufferMS: remotePrebufferMS, remotePaceCeilMS: remotePaceCeilMS,
		resumeFallback: resumeFallback && startMS > 0}
	if dop {
		total := dec.TotalSamples()
		dur := 0
		if format.Rate > 0 {
			dur = int(total * 1000 / uint64(format.Rate))
		}
		if track.TotalSamples != total || track.DurationMS != dur || !track.Decodable {
			track.TotalSamples, track.DurationMS, track.Decodable = total, dur, true
			if err := s.lib.MarkDSD(track.ID, dsdRate, format.Channels, 1, total, dur); err != nil {
				slog.Warn("zat mark dsd", "track", track.ID, "err", err)
			}
		}
	}
	meta := zat.TrackMeta{
		TrackID: trackID, Title: track.Title, Artist: track.Artist, Album: track.Album,
		DurationMS: track.DurationMS, Codec: track.Codec, Rate: format.Rate, Channels: format.Channels,
		SourceRate: track.Rate, SourceBits: track.Bits, BitRate: track.EffectiveBitRate(),
		CoverURL: coverPath(track),
		MQA:      track.MQA, DoP: dop, DSDRate: dsdRate,
	}
	device := target.HW
	volume := s.deviceVolume(nodeID, device)
	mqaCapable, dopCapable := caps.MQA, caps.DoP
	// MQA and DoP need an untouched bit path: a capable agent, strict hw output,
	// and no software volume. Refuse early instead of playing degraded audio.
	// (A degraded MQA session is plain PCM and skips this whole gate.)
	if (track.MQA && !mqaDegraded) || dop {
		if e.local != nil {
			dec.Close()
			return "", ErrLocalBitPerfect
		}
		if track.MQA && !mqaCapable {
			dec.Close()
			return "", ErrMQACapability
		}
		if dop && !dopCapable {
			dec.Close()
			return "", ErrDoPCapability
		}
		// hw: (ALSA exclusive) and usb: (raw usbfs claim) are the two untouched
		// bit paths; the endpoint only advertises MQA per user-confirmed DAC.
		if track.MQA && !strings.HasPrefix(device, "hw:") && !strings.HasPrefix(device, "usb:") {
			dec.Close()
			return "", fmt.Errorf("%w（当前 %s）", ErrMQADevice, device)
		}
		if dop && !strings.HasPrefix(device, "hw:") && !strings.HasPrefix(device, "usb:") {
			dec.Close()
			return "", fmt.Errorf("%w（当前 %s）", ErrDoPDevice, device)
		}
	}
	// ps.mqa means "strict MQA passthrough": a degraded MQA play is plain PCM to
	// every gate (SETUP wire flag, DSP bypass, volume lock, ack ladder), while
	// e.mqa below still records the track as MQA for the console badge.
	ps.format, ps.channels, ps.device, ps.totalSamples, ps.rate, ps.mqa = format.Format, format.Channels, device, dec.TotalSamples(), format.Rate, track.MQA && !mqaDegraded
	ps.dop, ps.dsdRate, ps.converted = dop, dsdRate, earlyConverted
	ps.bitstream = bitstreamTarget
	ps.hwVolume = hwVol
	ps.volumeFixed = volMode == "fixed"
	ps.volumeStrict = volMode == "strict"
	// Superseding the previous stream and installing this one is a single step.
	// Reading e.play, cancelling it and replacing it have to be atomic per
	// endpoint: spread across this function they let two requests that start
	// together (a tap plus a queue auto-advance, or a burst from the console)
	// each read the same e.play, so the second replaced it without cancelling
	// the first. Both then waited for an acknowledgement, only the last SETUP
	// had a reply route, and the terminal rendered two sessions' PCM into one
	// DAC — audible as tracks interleaving.
	e.playMu.Lock()
	old := e.play
	// A tap that lands after the current session's POST returned but before its
	// background handshake reached the terminal joins that session instead of
	// cancelling and restarting the same track: while the endpoint still reads
	// Ready, the exact same request shape is already being served.
	if old != nil && startMS == 0 && !paused && old.trackID == trackID && old.deviceKey == target.DeviceKey {
		e.mu.Lock()
		preparing := e.state == zat.StateReady && e.play == old
		e.mu.Unlock()
		if preparing {
			e.playMu.Unlock()
			return old.sessionID, nil
		}
	}
	if old != nil {
		old.cancel()
		if e.local != nil {
			e.local.stop()
		}
	}
	e.mu.Lock()
	e.play = ps
	e.trackID = trackID
	e.title = track.Title
	e.meta = meta
	e.state = zat.StateReady
	e.volume = volume
	if ps.mqa || dop {
		e.volume = 100 // strict sessions force unity gain on the terminal
	}
	e.playErr = "" // an earlier tail's failure must not shadow this attempt
	// Bump even when the superseded session sat in the same state: track, meta
	// and volume all moved, and the console should read right now.
	s.notePlayChanged()
	e.mu.Unlock()
	e.playMu.Unlock()

	// The install above is where the play request ends: this session owns the
	// endpoint (state Ready) and the caller holds its session id. Everything
	// that used to keep the POST waiting — the superseded stream's teardown,
	// the SETUP round trip and its retry, the PCM fallback ladder, the history
	// write, the opening control burst — runs in the tail below and converges
	// through the status poll the console already does. The request context is
	// deliberately not carried across the go: it dies with the response, while
	// supersede cancellation rides ps.ctx. The tail keeps the synchronous
	// path's (string, error) contract; launching it normally discards the
	// result, and a failure instead lands on endpoint.playErr for the status
	// poll to carry. startPlayDeviceSync is the exception: handoff waits the
	// tail out and takes the error directly.
	tailErr := make(chan error, 1)
	runTail := func() (string, error) {
		reqCtx := context.Background()
		hwVolumeMissing := false
		// Give the superseded stream its STOP frame on the wire before this
		// session puts its first SETUP there, bounded so a wedged agent cannot
		// stall the new play behind the old one forever.
		if old != nil {
			select {
			case <-old.done:
			case <-time.After(3 * time.Second):
				slog.Warn("zat superseded play did not finish in time", "node", nodeID, "session", old.sessionID)
			}
		}

		bytesPerMS := format.Rate * format.Channels * format.Format.BytesPerSample() / 1000
		if e.local != nil {
			bytesPerMS = 0
		}
		e.resetPacing(bytesPerMS, ps.remotePaceCeilMS)
		setup := zat.Setup{
			SessionID: sessionID, TrackID: trackID, Format: format.Format, Rate: format.Rate,
			Channels: format.Channels, PrebufferMS: ps.setupPrebufferMS(), BufferCeilMS: ps.setupBufferCeilMS(),
			ALSADevice: device, LockDevice: ps.lockDevice,
			TotalSamples: dec.TotalSamples(), MQA: ps.mqa, DoP: dop, DSDRate: dsdRate,
		}
		// abort tears down a play that never reached the stream goroutine; it must
		// close done so a concurrent StartPlay waiting on us can proceed. The POST
		// was answered at the install, so the reason is recorded on the endpoint
		// rather than returned: the status poll surfaces it as play_error.
		abort := func(err error) (string, error) {
			cancel()
			dec.Close()
			if e.local != nil {
				e.local.stop()
			}
			e.clearPlay(ps)
			ps.revokeStream()
			close(ps.done)
			// Losing to a newer request is not a fault to display: the winner owns
			// the endpoint from here, and its own tail reports any real failure.
			if !errors.Is(err, errSuperseded) {
				e.mu.Lock()
				if e.play == nil {
					e.playErr = err.Error()
					// Surface the reason with the next read instead of after up to a second of status polling.
					s.notePlayChanged()
				}
				e.mu.Unlock()
			}
			return "", err
		}
		slog.Info("zat play setup sent", "node", nodeID, "track", trackID, "device", device, "rate", format.Rate)
		ack, ackErr := s.awaitSetup(e, ps, setup, reqCtx)
		slog.Info("zat play setup ack", "node", nodeID, "track", trackID, "ok", ack.OK, "bit_perfect", ack.BitPerfect, "err", ackErr)
		// A play that a newer request superseded bails here. Falling through to the
		// PCM fallback would send another SETUP to a terminal the newer request has
		// already claimed, and report two failures for one event.
		if ps.ctx.Err() != nil {
			return abort(errSuperseded)
		}
		// A timeout says nothing about what the terminal can do. At a queue boundary it
		// is still tearing down the previous session, and its own stop/drain/open budget
		// can overrun this wait; treating the silence as incapability drops DoP (or
		// resamples PCM) for a track the DAC is perfectly able to play. Put one identical
		// SETUP on the wire before entering the fallback ladder.
		if !ps.mqa && errors.Is(ackErr, errSetupTimeout) {
			ack, ackErr = s.awaitSetup(e, ps, setup, reqCtx)
			slog.Info("zat play setup retry", "node", nodeID, "track", trackID, "ok", ack.OK, "bit_perfect", ack.BitPerfect, "err", ackErr)
		}
		if ackErr == nil && ack.OK && ps.hwVolume && (ps.mqa || dop) && !ack.HwVolume {
			// The caps promised a writable master the endpoint could not arm.
			// The session installs bit-perfect at unity, the VOLUME frame below
			// is skipped, and the settled degrade restart moves it onto the
			// software chain, exactly like a mid-play volume change would.
			ps.hwVolume = false
			hwVolumeMissing = volume != 100
		}
		if ackErr == nil && ack.OK && (!(ps.mqa || dop) || ack.BitPerfect) {
			// The ack only speaks for the terminal's own output: an ffmpeg PCM stream lands on
			// the DAC untouched and comes back bit_perfect=true. Whatever the server already
			// converted is not a bit-perfect play, whoever wrote the samples afterwards.
			ps.bitPerfect = ack.BitPerfect && !ps.converted
		} else if ps.mqa {
			return abort(setupFailure(ack, ackErr))
		} else {
			firstFailure := setupFailure(ack, ackErr)
			dsdRequested := dop
			convertToPCM := func(rate int) error {
				if ps.ctx.Err() != nil {
					return errSuperseded
				}
				wantFormat := selectFormat(format.Format, caps)
				wantChannels := selectChannels(format.Channels, caps)
				want := decode.PCMFormat{Format: wantFormat, Rate: rate, Channels: wantChannels}
				bitstream := decode.IsBitstream(dec)
				dec.Close()
				var nd decode.Decoder
				var cerr error
				if bitstream {
					// Same reason as the capability downgrade above: the generic conversion believes
					// the disc's own header. A terminal that needs a different *rate* cannot be served
					// at all, because the cue window and every seek position are disc samples.
					if rate != format.Rate {
						return fmt.Errorf("环绕碟按 %d Hz 解码，终端要求的 %d Hz 会移动曲目边界", format.Rate, rate)
					}
					nd, cerr = reopenBitstreamSource(sourcePath, track.CueStart, track.CueEnd, want)
				} else {
					nd, cerr = openConvertedWindow(sourcePath, wantFormat, rate, wantChannels, track.CueStart, track.CueEnd, track.DurationMS)
				}
				if cerr != nil {
					return cerr
				}
				if bitstream {
					// Only once the new chain exists: a seek must rebuild this contract, and a failed
					// attempt has to leave the session on whatever path it actually ended up on.
					ps.bitstream = want
				}
				dec = nd
				format = dec.Format()
				dop = false
				ps.format, ps.channels, ps.rate = format.Format, format.Channels, format.Rate
				ps.totalSamples, ps.dop, ps.converted, ps.bitPerfect = dec.TotalSamples(), false, true, false
				meta.Rate, meta.Channels, meta.DoP, meta.DSDRate = format.Rate, format.Channels, false, dsdRate
				if format.Rate > 0 {
					meta.DurationMS = int(dec.TotalSamples() * 1000 / uint64(format.Rate))
				}
				e.mu.Lock()
				e.meta = meta
				e.volume = volume
				e.mu.Unlock()
				bytesPerMS := format.Rate * format.Channels * format.Format.BytesPerSample() / 1000
				if e.local != nil {
					bytesPerMS = 0
				}
				e.resetPacing(bytesPerMS, ps.remotePaceCeilMS)
				setup = zat.Setup{
					SessionID: sessionID, TrackID: trackID, Format: format.Format, Rate: format.Rate,
					Channels: format.Channels, PrebufferMS: ps.setupPrebufferMS(), BufferCeilMS: ps.setupBufferCeilMS(),
					ALSADevice: device, LockDevice: ps.lockDevice,
					TotalSamples: dec.TotalSamples(), MQA: false, DoP: false, DSDRate: dsdRate,
				}
				ack, ackErr = s.awaitSetup(e, ps, setup, reqCtx)
				if ackErr != nil || !ack.OK {
					return setupFailure(ack, ackErr)
				}
				ps.bitPerfect = false
				return nil
			}

			tried := map[int]bool{ps.rate: true}
			currentRate := ps.rate
			fallbackErr := firstFailure
			if dop {
				currentRate = selectRate(format.Rate, caps)
				tried[currentRate] = true
				fallbackErr = convertToPCM(currentRate)
			}
			for fallbackErr != nil {
				if errors.Is(fallbackErr, errSuperseded) {
					break
				}
				next, ok := nextLowerRate(caps, currentRate)
				if !ok || tried[next] {
					break
				}
				tried[next] = true
				currentRate = next
				fallbackErr = convertToPCM(next)
			}
			if fallbackErr != nil {
				if errors.Is(fallbackErr, errSuperseded) {
					return abort(errSuperseded)
				}
				return abort(fmt.Errorf("终端 SETUP 失败（%v），服务端 PCM 回退失败：%w", firstFailure, fallbackErr))
			}
			// Losing a DSD/DoP session is audible in the worst way (the DAC hears a
			// different stream), so it must be visible in the log with the reason that
			// forced the ladder. Plain PCM renegotiation stays at INFO.
			level := slog.LevelInfo
			if dsdRequested {
				level = slog.LevelWarn
			}
			slog.Log(reqCtx, level, "zat pcm fallback ready", "node", nodeID, "track", trackID, "rate", ps.rate,
				"channels", ps.channels, "format", ps.format, "dsd", dsdRequested, "reason", firstFailure)
		}

		startSamples := uint64(0)
		if format.Rate > 0 && startMS > 0 {
			startSamples = startMS * uint64(format.Rate) / 1000
			if ps.totalSamples > 0 && startSamples > ps.totalSamples {
				startSamples = ps.totalSamples
			}
		}
		// Last gate before the terminal is told to consume: a PLAY here after we were
		// superseded would start a second session alongside the newer one.
		if ps.ctx.Err() != nil {
			return abort(errSuperseded)
		}
		if err := e.control(zat.TypePlay, zat.Play{SessionID: sessionID, StartPTS: startSamples}); err != nil {
			return abort(err)
		}
		if paused {
			if err := e.control(zat.TypePause, zat.Pause{SessionID: sessionID}); err != nil {
				return abort(err)
			}
		}
		_ = e.control(zat.TypeTrackMeta, meta)
		// Strict sessions ignore soft volume — unless the DAC owns the gain, in
		// which case the same frame programs the master volume instead.
		if volume != 100 && (!(ps.mqa || dop) || ps.hwVolume) {
			if err := e.control(zat.TypeVolume, zat.Volume{SessionID: sessionID, Volume: volume}); err != nil {
				return abort(err)
			}
		}

		now := time.Now().Unix()
		_, _ = s.db.Exec(`INSERT INTO sessions
		(id,node_id,proto,source_client,state,format,volume,dac_device,device_key,started_at,ended_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,0)`,
			sessionID, nodeID, "zat", "library", string(zat.StatePlaying), string(format.Format), 100, device, target.DeviceKey, now)
		historyID := "h-" + uuid.NewString()
		_, historyErr := s.db.Exec(`INSERT INTO play_history
		(id,node_id,device_key,track_id,started_at,title,artist,group_artist,album,genre,cover_hash,measured) VALUES(?,?,?,?,?,?,?,?,?,?,?,1)`,
			historyID, nodeID, target.DeviceKey, trackID, now, track.Title, track.Artist, library.AlbumGroupArtistKey(track), track.Album, track.Genre, track.CoverHash)
		if historyErr != nil {
			slog.Warn("zat record history", "node", nodeID, "err", historyErr)
		} else {
			// A recorded play changes the play_count column every browse page aggregates,
			// but it touches no catalog content: bump the stats generation only, so the
			// durable folder snapshots and live directory windows survive the play and the
			// next directory click stays warm.
			if s.lib != nil {
				s.lib.BumpStatsGeneration()
			}
			ps.listening.start(historyID, format.Rate, time.Now())
			if paused {
				ps.listening.gate(false)
			}
		}
		e.mu.Lock()
		e.state = zat.StatePlaying
		if paused {
			e.state = zat.StatePaused
		}
		e.pts = startSamples
		e.mqa = track.MQA
		e.mqaDegraded = mqaDegraded
		e.dop = dop
		e.dsdRate = dsdRate
		e.converted = ps.converted
		e.bitPerfect = ps.bitPerfect
		e.hwVolume = ps.hwVolume && (ps.mqa || ps.dop)
		e.volumeFixed = ps.volumeFixed && (ps.mqa || ps.dop)
		e.volumeStrict = ps.volumeStrict
		e.dspApplied = !ps.mqa && !dop && swEq
		e.outputFallback = zat.SetupFallbackDevice(ack.Detail)
		s.notePlayChanged()
		s.syncNodePlayingLocked(e)
		e.mu.Unlock()
		if hwVolumeMissing {
			e.mu.Lock()
			s.scheduleSoftwareDegrade(e, target)
			e.mu.Unlock()
		}

		go s.stream(e, ps, dec, track, startSamples)
		return sessionID, nil
	}
	go func() {
		_, terr := runTail()
		tailErr <- terr
	}()
	if awaitTail {
		select {
		case err := <-tailErr:
			return sessionID, err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return sessionID, nil
}

// stream pumps PCM to the endpoint until EOF, error or cancellation, then tears
// down the session. It owns the STOP frame and the playing=false transition.
// Pause gates the pump; a seek cancels the pump and restarts decoding from the
// target sample with a fresh SETUP, without touching history or auto-advance.
func (s *Server) stream(e *endpoint, ps *playState, dec decode.Decoder, track library.Track, startSample uint64) {
	reason := "eof"
	pumpRounds := 0
	// localGoneErr records a server-machine output that vanished mid-stream
	// (localaudio.ErrDeviceGone through the sink write); the teardown below
	// demotes through the same T13 fallback a terminal's device_gone ERROR
	// would have triggered.
	var localGoneErr error
	s.attachDSP(ps, ps.channels)
	ps.attachSpectrumAnalyzer()
	for {
		pumpCtx, pumpCancel := context.WithCancel(ps.ctx)
		ps.setPump(pumpCancel)
		var sentThisPump bool
		sink := func(f zat.Frame) error {
			for {
				if err := ps.waitWhilePaused(pumpCtx); err != nil {
					return err
				}
				if pumpCtx.Err() != nil {
					return pumpCtx.Err()
				}
				if ps.seekPending() {
					return errSeekInterrupt
				}
				if e.paceAllows() {
					break
				}
				select {
				case <-pumpCtx.Done():
					return pumpCtx.Err()
				case <-time.After(40 * time.Millisecond):
				}
			}
			processAudioFrame(ps, f)
			if err := e.writeFrame(f); err != nil {
				return err
			}
			sentThisPump = true
			ps.endSeekLive()
			e.noteAudioSent(len(f.Payload))
			if e.local != nil {
				s.observeLocalPlayback(e, ps)
			}
			return nil
		}
		_, err := decode.StreamFramesFrom(sink, dec, track.ID, 0, startSample)
		pumpRounds++
		pumpCancel()
		dec.Close()
		if ps.ctx.Err() != nil {
			reason = "stopped"
			break
		}
		if target, ok := ps.takeSeek(); ok {
			nd, oerr := s.openTrackDecoder(track, ps)
			if oerr != nil {
				reason = "error"
				slog.Warn("zat seek reopen", "node", e.nodeID, "err", oerr)
				break
			}
			dec = nd
			startSample = target
			if serr := s.reSetup(e, ps, track, target); serr != nil {
				if ps.ctx.Err() != nil {
					reason = "stopped"
				} else {
					reason = "error"
					slog.Warn("zat seek setup", "node", e.nodeID, "err", serr)
				}
				break
			}
			s.attachDSP(ps, ps.channels)
			continue
		}
		if err != nil {
			// T12: an auto-resumed play that cannot reach its breakpoint on the very
			// first pump — a transcoded (ffmpeg) chain rejects a target it cannot seek
			// back to — restarts from the track start instead of tearing the session
			// down: history, queue cursor and auto-advance stay tied to this playState.
			if pumpRounds == 1 && startSample > 0 && !sentThisPump && ps.allowResumeFallback() {
				nd, oerr := s.openTrackDecoder(track, ps)
				if oerr != nil {
					slog.Warn("zat resume fallback reopen", "node", e.nodeID, "err", oerr)
				} else if serr := s.reSetup(e, ps, track, 0); serr != nil {
					_ = nd.Close()
					slog.Warn("zat resume fallback setup", "node", e.nodeID, "err", serr)
				} else {
					slog.Info("zat resume seek failed, restarting from track start", "node", e.nodeID,
						"track", track.ID, "breakpoint_samples", startSample, "err", err)
					dec, startSample = nd, 0
					s.attachDSP(ps, ps.channels)
					continue
				}
			}
			reason = "error"
			if e.local != nil && errors.Is(err, localaudio.ErrDeviceGone) {
				localGoneErr = err
			}
			slog.Warn("zat stream", "node", e.nodeID, "err", err)
			break
		}
		// Sending all PCM is not the end of playback: the terminal still drains
		// its buffer at the ALSA clock. Keep the session live until the terminal
		// reports completion, a seek restarts it, or the user stops.
		ar := s.awaitPlaybackEnd(e, ps, track)
		if ar == "seek" {
			target, _ := ps.takeSeek()
			nd, oerr := s.openTrackDecoder(track, ps)
			if oerr != nil {
				reason = "error"
				slog.Warn("zat seek reopen", "node", e.nodeID, "err", oerr)
				break
			}
			dec = nd
			startSample = target
			if serr := s.reSetup(e, ps, track, target); serr != nil {
				if ps.ctx.Err() != nil {
					reason = "stopped"
				} else {
					reason = "error"
					slog.Warn("zat seek setup", "node", e.nodeID, "err", serr)
				}
				break
			}
			s.attachDSP(ps, ps.channels)
			continue
		}
		reason = ar
		break
	}
	ps.listening.gate(false)
	slog.Info("zat stream ended", "node", e.nodeID, "reason", reason)
	// A natural EOF is followed by spawnAdvance below, so the STOP carries the
	// advance hint: a gapless-capable terminal keeps the output handle open and
	// reuses it if the next track negotiated the identical format (T10 phase one).
	// Every other end (user stop, error) is a plain release.
	_ = e.control(zat.TypeStop, zat.Stop{SessionID: ps.sessionID, Advance: reason == "eof"})
	// Claim the advance synchronously, before the endpoint clears: an observer
	// waiting for the node to go idle must never see the gap between one session
	// ending and the advance goroutine reserving the next one.
	if reason == "eof" {
		s.spawnAdvance(ps.deviceKey, ps.trackID)
	}
	e.mu.Lock()
	if e.play == ps {
		e.state = zat.StateStopped
		e.play = nil
		e.mqa = false
		e.mqaDegraded = false
		e.dop = false
		e.dsdRate = 0
		e.converted = false
		e.bitPerfect = false
		e.hwVolume = false
		e.volumeFixed = false
		e.volumeStrict = false
		e.dspApplied = false
		e.outputRate = 0
		e.outputFallback = ""
		s.notePlayChanged()
		s.syncNodePlayingLocked(e)
	}
	e.mu.Unlock()
	_, _ = s.db.Exec(`UPDATE sessions SET state=?,ended_at=? WHERE id=?`,
		string(zat.StateStopped), time.Now().Unix(), ps.sessionID)
	// The decoder is gone, so nobody will read this session's ranges again. Revoking here
	// rather than at the next idle deadline is what stops a paused-then-abandoned queue
	// from holding one of the broker's few slots against a NAS that is still streaming.
	ps.revokeStream()
	close(ps.done)
	if localGoneErr != nil {
		go s.demoteDeviceGone(e, zat.DeviceGoneDetail(localDeviceGoneToken(), localGoneErr.Error()), ps)
	}
}

// registerSetupAck reserves the SETUP_ACK channel for one session. Acks are
// matched by session id rather than by a single slot on the endpoint: when two
// plays overlap, whichever wrote the slot last would collect both acks and the
// other would wait out the full timeout and report a phantom failure.
// The returned release function must run when the wait ends so a stale session
// cannot keep receiving acks.
func (e *endpoint) registerSetupAck(sessionID string) (chan zat.SetupAck, func()) {
	ch := make(chan zat.SetupAck, 1)
	e.mu.Lock()
	if e.setupAcks == nil {
		e.setupAcks = make(map[string]chan zat.SetupAck, 2)
	}
	e.setupAcks[sessionID] = ch
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		if e.setupAcks[sessionID] == ch {
			delete(e.setupAcks, sessionID)
		}
		e.mu.Unlock()
	}
}

// deliverSetupAck hands an acknowledgement to the waiter for its session, and
// drops it when nobody is waiting (a play that was superseded mid-flight).
func (e *endpoint) deliverSetupAck(ack zat.SetupAck) {
	e.mu.Lock()
	ch := e.setupAcks[ack.SessionID]
	e.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ack:
	default:
	}
}

// awaitSetup sends SETUP and waits for its acknowledgement.
func (s *Server) awaitSetup(e *endpoint, ps *playState, setup zat.Setup, ctx context.Context) (zat.SetupAck, error) {
	// A request that a newer play already superseded must not put another SETUP
	// on the wire: the terminal would open a second render session and interleave
	// both streams into one DAC.
	if ps.ctx.Err() != nil {
		return zat.SetupAck{}, errSuperseded
	}
	ackCh, release := e.registerSetupAck(setup.SessionID)
	defer release()
	if err := e.control(zat.TypeSetup, setup); err != nil {
		return zat.SetupAck{}, err
	}
	select {
	case ack := <-ackCh:
		// T8: the first SETUP_ACK on the wire is the milestone; retries and
		// fallback-ladder acks never overwrite it (Mark is first-write-wins).
		ps.latency.Mark(metrics.PlayStageSetup)
		if ack.OK {
			e.mu.Lock()
			if e.play == ps {
				e.outputRate = ack.Opened.Rate
			}
			e.mu.Unlock()
		}
		return ack, nil
	case <-ps.ctx.Done():
		return zat.SetupAck{}, errSuperseded
	case <-time.After(setupWait):
		return zat.SetupAck{}, errSetupTimeout
	case <-ctx.Done():
		return zat.SetupAck{}, ctx.Err()
	}
}

// errSuperseded marks a play request that lost to a newer request for the same
// terminal. It is a normal outcome of a double tap or a queue auto-advance that
// races a user click, not a terminal fault, so the play path must stop quietly
// instead of retrying with another SETUP.
var errSuperseded = errors.New("播放被新请求取代")

// errSetupTimeout marks a SETUP whose acknowledgement never arrived. The play path
// gets one identical retry for it because the terminal may simply have been busy,
// unlike an explicit refusal, which is a real capability statement.
var errSetupTimeout = errors.New("终端 SETUP 超时")

// setupWait bounds one SETUP acknowledgement wait. A var so the timeout-driven
// negotiation paths stay testable without an eight-second suite; production keeps
// the 8s budget that covers the terminal's stop/drain/open sequence.
var setupWait = 8 * time.Second

func setupFailure(ack zat.SetupAck, err error) error {
	if err != nil {
		return err
	}
	if !ack.OK {
		return fmt.Errorf("终端拒绝播放：%s", ack.Detail)
	}
	return fmt.Errorf("终端未能建立位完美输出：%s", ack.Detail)
}

// openTrackFile opens the decoder, limiting CUE virtual tracks to their window.
func openTrackFile(path string, track library.Track) (decode.Decoder, error) {
	if track.CueEnd > track.CueStart {
		return decode.OpenSegment(path, track.CueStart, track.CueEnd)
	}
	return decode.Open(path)
}

// openTrackDecoder reopens the current track for seek, preserving the ffmpeg
// PCM fallback choice once DoP was rejected.
func (s *Server) openTrackDecoder(track library.Track, ps *playState) (decode.Decoder, error) {
	if ps.remoteStream {
		// The session, not the file, owns the source: the URL stays valid for the whole
		// play and the broker answers the new decoder's ranges from byte zero. ps.format
		// is what the terminal was told, so a seek cannot quietly change the output format.
		if ps.streamURL == "" {
			return nil, library.ErrRemoteUnavailable
		}
		return openConvertedPCM(ps.streamURL, ps.format, ps.rate, ps.channels, track.DurationMS)
	}
	path, err := s.lib.PlaybackPath(track.ID)
	if err != nil {
		return nil, err
	}
	return reopenLocalSource(path, track, ps)
}

// reopenLocalSource is openTrackDecoder's file half, split out so the routing between the three
// ways a reopened track can be produced is testable without a library, a disc or ffmpeg. The
// order is the point: a surround disc outranks the generic window conversion, because the
// conversion would ask ffmpeg to read the WAV as the PCM its header claims — the noise this path
// exists to prevent — and a seek that fell off the disc chain would also change what the
// terminal was promised.
var reopenLocalSource = func(path string, track library.Track, ps *playState) (decode.Decoder, error) {
	if ps.bitstream.Rate > 0 {
		return reopenBitstreamSource(path, track.CueStart, track.CueEnd, ps.bitstream)
	}
	if ps.converted {
		return openConvertedWindow(path, ps.format, ps.rate, ps.channels, track.CueStart, track.CueEnd, track.DurationMS)
	}
	return openTrackFile(path, track)
}

// convertedSource picks the decoder that serves the terminal's PCM contract for a track whose
// first decoder did not. A bitstream disc is re-aimed, which keeps the downmix and the limiter in
// the chain; anything else takes the generic window conversion, which is correct exactly when the
// file's own header describes its audio. The second result says the disc chain was used, and the
// seek path needs it to rebuild the same one rather than falling back to the generic converter.
var convertedSource = func(path string, dec decode.Decoder, want decode.PCMFormat, start, end uint64, durationMS int) (decode.Decoder, bool, error) {
	if decode.IsBitstream(dec) {
		nd, err := reopenBitstream(dec, want)
		if err != nil {
			return nil, true, err
		}
		return nd, true, nil
	}
	nd, err := openConvertedWindow(path, want.Format, want.Rate, want.Channels, start, end, durationMS)
	if err != nil {
		return nil, false, err
	}
	return nd, false, nil
}

// reopenBitstream is the re-aim seam for the capability downgrade: it turns the decoder that
// was just opened into one that serves the terminal's format. It is a var so the routing tests
// can watch which chain a surround track ends up on without ffmpeg or a disc.
var reopenBitstream = func(dec decode.Decoder, want decode.PCMFormat) (decode.Decoder, error) {
	nd, ok, err := decode.Reaim(dec, want)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("decode: this source cannot be served as %s", want.Format)
	}
	return nd, nil
}

// reopenBitstreamSource is the same re-aim on the seek path, where no decoder is in hand: the
// source is opened, windowed like any other cue track, and aimed at the stored contract.
var reopenBitstreamSource = func(path string, start, end uint64, target decode.PCMFormat) (decode.Decoder, error) {
	dec, err := decode.OpenSegment(path, start, end)
	if err != nil {
		return nil, err
	}
	nd, err := reopenBitstream(dec, target)
	dec.Close()
	if err != nil {
		return nil, err
	}
	return nd, nil
}

// reSetup rebuilds the terminal's render session at a seek target: a fresh
// SETUP drops stale buffered PCM, then PLAY with StartPTS skips any decoder
// lead-in. The session id and history are unchanged.
func (s *Server) reSetup(e *endpoint, ps *playState, track library.Track, target uint64) error {
	if ps.ctx.Err() != nil {
		return errSuperseded
	}
	ackCh, release := e.registerSetupAck(ps.sessionID)
	defer release()
	// The terminal drops its old queue on re-SETUP; restart the pacing window.
	bytesPerMS := ps.rate * ps.channels * ps.format.BytesPerSample() / 1000
	if e.local != nil {
		bytesPerMS = 0
	}
	e.resetPacing(bytesPerMS, ps.remotePaceCeilMS)
	setup := zat.Setup{
		SessionID: ps.sessionID, TrackID: track.ID, Format: ps.format, Rate: ps.rate,
		Channels: ps.channels, PrebufferMS: ps.setupPrebufferMS(), BufferCeilMS: ps.setupBufferCeilMS(),
		ALSADevice: ps.device, LockDevice: ps.lockDevice,
		TotalSamples: ps.totalSamples, MQA: ps.mqa, DoP: ps.dop, DSDRate: ps.dsdRate,
	}
	if err := e.control(zat.TypeSetup, setup); err != nil {
		return err
	}
	select {
	case ack := <-ackCh:
		if !ack.OK {
			return fmt.Errorf("终端拒绝播放：%s", ack.Detail)
		}
		if (ps.mqa || ps.dop) && !ack.BitPerfect {
			return fmt.Errorf("终端未能建立位完美输出：%s", ack.Detail)
		}
		e.mu.Lock()
		// A seek reopen must not resurrect the claim the play path withheld: the converted
		// chain is still the one running, whatever the terminal says about its own DAC write.
		e.bitPerfect = ack.BitPerfect && !ps.converted
		e.outputFallback = zat.SetupFallbackDevice(ack.Detail)
		if e.play == ps {
			e.outputRate = ack.Opened.Rate
			if ps.hwVolume && (ps.mqa || ps.dop) && !ack.HwVolume {
				// The master volume this session relied on is not armed after
				// the reopen: drop the claim and renegotiate onto the software
				// chain while the console is below unity.
				ps.hwVolume = false
				e.hwVolume = false
				if e.volume != 100 {
					s.scheduleSoftwareDegrade(e, playbackTarget{NodeID: e.nodeID, DeviceKey: ps.deviceKey, HW: ps.device})
				}
			} else {
				e.hwVolume = ps.hwVolume && (ps.mqa || ps.dop)
			}
			e.volumeFixed = ps.volumeFixed && (ps.mqa || ps.dop)
			e.volumeStrict = ps.volumeStrict
		}
		e.mu.Unlock()
	case <-ps.ctx.Done():
		return ps.ctx.Err()
	case <-time.After(setupWait):
		return errSetupTimeout
	}
	if err := e.control(zat.TypePlay, zat.Play{SessionID: ps.sessionID, StartPTS: target}); err != nil {
		return err
	}
	state := zat.StatePlaying
	if ps.isPaused() {
		if err := e.control(zat.TypePause, zat.Pause{SessionID: ps.sessionID}); err != nil {
			return err
		}
		state = zat.StatePaused
	}
	ps.listening.gate(state == zat.StatePlaying)
	e.mu.Lock()
	e.pts = target
	e.setStateLocked(state)
	e.mu.Unlock()
	return nil
}

func (s *Server) observeLocalPlayback(e *endpoint, ps *playState) {
	pts, state, ok := e.refreshLocalPosition()
	if !ok {
		return
	}
	now := time.Now()
	ps.mu.Lock()
	if !ps.lastLocalObserve.IsZero() && now.Sub(ps.lastLocalObserve) < 500*time.Millisecond {
		ps.mu.Unlock()
		return
	}
	ps.lastLocalObserve = now
	ps.mu.Unlock()
	st := zat.Status{SessionID: ps.sessionID, State: string(state), PTS: pts}
	if err := ps.listening.observe(s.db, st, now); err != nil {
		slog.Warn("zat record local listening", "node", e.nodeID, "err", err)
	}
}

// awaitPlaybackEnd blocks after the source finished sending until the terminal
// finishes playing (STATUS PTS reaches total_samples or it leaves the playing
// state), a seek restarts the stream, the user stops, or a grace deadline
// passes. It returns the teardown reason ("eof", "stopped" or "seek").
func (s *Server) awaitPlaybackEnd(e *endpoint, ps *playState, track library.Track) string {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var deadline time.Time
	lastPTS := ^uint64(0)
	for {
		if e.local != nil {
			s.observeLocalPlayback(e, ps)
		}
		e.mu.Lock()
		pts, state := e.pts, e.state
		e.mu.Unlock()
		// Extend the grace deadline only while the terminal clock advances, so a
		// seek back near the start gets full remaining time but a stalled
		// terminal still times out.
		if pts != lastPTS {
			lastPTS = pts
			remaining := time.Duration(track.DurationMS) * time.Millisecond
			if ps.totalSamples > 0 && ps.rate > 0 && pts < ps.totalSamples {
				remaining = time.Duration((ps.totalSamples-pts)*1000/uint64(ps.rate)) * time.Millisecond
			}
			deadline = time.Now().Add(remaining + 5*time.Second)
		}
		ps.mu.Lock()
		wake := ps.seekWake
		seeking := ps.seeking
		ps.mu.Unlock()
		// A seek that landed before this capture closed the previous wake
		// channel; catching it here avoids missing it when the tick wins the
		// select race against the close.
		if seeking {
			return "seek"
		}
		select {
		case <-ps.ctx.Done():
			return "stopped"
		case <-wake:
			return "seek"
		case <-tick.C:
			if state == zat.StateStopped || state == zat.StateIdle {
				return "eof"
			}
			if ps.totalSamples > 0 && pts >= ps.totalSamples {
				return "eof"
			}
			if time.Now().After(deadline) {
				return "eof"
			}
		}
	}
}

func (e *endpoint) clearPlay(ps *playState) {
	e.mu.Lock()
	if e.play == ps {
		e.play = nil
		delete(e.setupAcks, ps.sessionID)
		e.outputRate = 0
		e.srv.notePlayChanged()
		e.srv.syncNodePlayingLocked(e)
	}
	e.mu.Unlock()
}

func (s *Server) syncNodePlayingLocked(e *endpoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conns[e.nodeID] != e {
		return
	}
	// The protocol names how this node is being fed, and the console shows it. A renderer is
	// served by an HTTP pull the device starts itself, which is not the ZAT stream and must not
	// be reported as though it were.
	proto := "zat"
	if e.dlna != nil {
		proto = "upnp"
	}
	_ = s.nodes.SetPlaying(e.nodeID, e.play != nil, proto, 0)
}

// Stop cancels the active stream and waits for teardown. It is idempotent.
func (s *Server) Stop(nodeID string) error { return s.StopDevice(nodeID, "") }

func (s *Server) StopDevice(nodeID, deviceKey string) error {
	var target playbackTarget
	if deviceKey != "" {
		var err error
		target, err = parseDeviceKey(nodeID, deviceKey)
		if err != nil {
			return err
		}
	}
	e := s.endpoint(nodeID)
	if e == nil {
		return ErrNotConnected
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil || (deviceKey != "" && ps.deviceKey != target.DeviceKey) {
		return nil
	}
	ps.cancel()
	if e.local != nil {
		e.local.stop()
	}
	select {
	case <-ps.done:
	case <-time.After(8 * time.Second):
		return errors.New("停止播放超时")
	}
	return nil
}

// ErrNoSession is returned when a transport control targets a terminal with no
// active push-playback session.
var ErrNoSession = errors.New("当前没有正在播放的会话")

// activePlay returns the endpoint and its live play state, or an error.
func (s *Server) activePlay(nodeID, deviceKey string) (*endpoint, *playState, error) {
	e, target, err := s.resolveConnectedTarget(nodeID, deviceKey)
	if err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	if ps == nil || ps.deviceKey != target.DeviceKey {
		return nil, nil, ErrNoSession
	}
	return e, ps, nil
}

// Pause holds playback: the terminal releases its ALSA handle (or silences its
// stream without closing it on Android) and discards incoming PCM, so the
// server gates its pump too. Idempotent.
func (s *Server) Pause(nodeID string) error { return s.PauseDevice(nodeID, "") }

func (s *Server) PauseDevice(nodeID, deviceKey string) error {
	e, ps, err := s.activePlay(nodeID, deviceKey)
	if err != nil {
		return err
	}
	ps.mu.Lock()
	if ps.paused {
		ps.mu.Unlock()
		return nil
	}
	ps.paused = true
	ps.resumeCh = make(chan struct{})
	ps.mu.Unlock()
	ps.listening.gate(false)
	if err := e.control(zat.TypePause, zat.Pause{SessionID: ps.sessionID}); err != nil {
		return err
	}
	e.mu.Lock()
	e.setStateLocked(zat.StatePaused)
	e.mu.Unlock()
	return nil
}

// notePlayChanged invalidates the current playback watch: readers snapshot it through
// PlayChanges and their held channel closes once the revision moves. State flips bump
// themselves through endpoint.setStateLocked; sections that move the status payload
// without a guaranteed state change (session install, setup ack, queue writes, volume)
// call this directly. A leaf lock with no side calls, safe to take under e.mu.
func (s *Server) notePlayChanged() {
	s.pbMu.Lock()
	s.pbRev++
	if s.pbCh != nil {
		close(s.pbCh)
	}
	s.pbCh = make(chan struct{})
	s.pbMu.Unlock()
}

// PlayChanges atomically snapshots the playback revision and the next change channel,
// mirroring node.Service.Changes so the console SSE loop can watch inventories and
// transport state on one connection.
func (s *Server) PlayChanges() (uint64, <-chan struct{}) {
	s.pbMu.Lock()
	defer s.pbMu.Unlock()
	if s.pbCh == nil {
		s.pbCh = make(chan struct{})
	}
	return s.pbRev, s.pbCh
}

// setStateLocked records a transport state and notifies playback watchers only when it
// actually moved. The change test is the choke point that keeps the event hint honest:
// the STATUS loop measures the endpoint every ~100ms and the DLNA poller syncs on its
// own beat, so bumping per report would turn the SSE hint into a heartbeat and leave
// the console reading on every event plus its fallback poll instead of slower.
// Callers must hold e.mu.
func (e *endpoint) setStateLocked(next zat.State) {
	if e.state == next {
		return
	}
	e.state = next
	e.srv.notePlayChanged()
}

// Resume releases the pause gate and continues streaming from the held position.
func (s *Server) Resume(nodeID string) error { return s.ResumeDevice(nodeID, "") }

func (s *Server) ResumeDevice(nodeID, deviceKey string) error {
	// No libraryGate here, unlike the start path: resume drives an already-installed
	// session — activePlay reads the endpoint map and node registry, control writes a
	// PLAY frame, and the held decoder keeps pumping the track the SETUP already
	// validated. None of that touches s.lib, so a resume must never queue behind a
	// long maintenance write lock (organize / restore / cleanup / mount-delete), which
	// is what made the resume key lag while its pause twin stayed instant. If the
	// underlying source vanished during the pause, the pump errors on the next read and
	// stream() tears the session down as it would for any gone source.
	e, ps, err := s.activePlay(nodeID, deviceKey)
	if err != nil {
		return err
	}
	ps.mu.Lock()
	if !ps.paused {
		ps.mu.Unlock()
		return nil
	}
	ps.mu.Unlock()
	// PLAY must reach the terminal before the pump is released: audio that
	// overtakes it is discarded while the terminal still considers itself paused.
	if err := e.control(zat.TypePlay, zat.Play{SessionID: ps.sessionID}); err != nil {
		return err
	}
	ps.mu.Lock()
	if ps.paused {
		ps.paused = false
		close(ps.resumeCh)
	}
	ps.mu.Unlock()
	ps.listening.gate(true)
	e.mu.Lock()
	e.setStateLocked(zat.StatePlaying)
	e.mu.Unlock()
	return nil
}

// Seek jumps to an absolute sample position (forward or backward). The pump
// restarts decoding from the target with a fresh SETUP so stale terminal
// buffers are dropped; history and auto-advance are unaffected.
func (s *Server) Seek(nodeID string, samples uint64) error { return s.SeekDevice(nodeID, "", samples) }

func (s *Server) SeekDevice(nodeID, deviceKey string, samples uint64) error {
	e, ps, err := s.activePlay(nodeID, deviceKey)
	if err != nil {
		return err
	}
	if ps.totalSamples > 0 && samples > ps.totalSamples {
		samples = ps.totalSamples
	}
	ps.listening.gate(false)
	ps.requestSeek(samples)
	return e.control(zat.TypeSeek, zat.Seek{SessionID: ps.sessionID, PTS: samples})
}

// SetVolume sets the terminal's soft volume (0..100). Works with or without an
// active session; the value is tracked server-side for the console.
func (s *Server) SetVolume(nodeID string, volume int) error {
	return s.SetVolumeDevice(nodeID, "", volume)
}

func (s *Server) SetVolumeDevice(nodeID, deviceKey string, volume int) error {
	e, target, err := s.resolveConnectedTarget(nodeID, deviceKey)
	if err != nil {
		return err
	}
	if volume < 0 {
		volume = 0
	}
	if volume > 100 {
		volume = 100
	}
	e.mu.Lock()
	active := e.play != nil && e.play.deviceKey == target.DeviceKey
	strict := active && (e.play.mqa || e.play.dop)
	if err := s.nodes.SetDeviceVolume(nodeID, target.HW, volume); err != nil {
		e.mu.Unlock()
		return err
	}
	if active && e.volumeStrict {
		// A "strict" output never renegotiates under a live play: the value is
		// stored for the next session and this stream is left exactly as it is.
		e.mu.Unlock()
		return nil
	}
	if active && strict {
		if e.degrade != nil {
			e.degrade.Stop()
			e.degrade = nil
		}
		if e.volumeFixed {
			// The device is pinned to "fixed": a downstream preamp owns the
			// gain, so the value is stored for future software sessions and
			// this passthrough is left exactly as it is.
			e.mu.Unlock()
			return nil
		}
		if !e.hwVolume {
			// The terminal's passthrough path ignores soft volume, so the value
			// is kept for the next play and this session is renegotiated on the
			// software chain instead of being silently lied to. Back at unity
			// gain there is nothing to apply, so the pending restart is withdrawn.
			if volume != 100 {
				s.scheduleSoftwareDegrade(e, target)
			}
			e.mu.Unlock()
			return nil
		}
		// A strict session on a DAC with a writable UAC2 master volume keeps its
		// exact bits: fall through so the VOLUME frame programs the hardware
		// stage instead of renegotiating onto the software chain.
	}
	sid := ""
	if active {
		sid = e.play.sessionID
		e.volume = volume
	} else if deviceKey == "" {
		e.volume = volume
	}
	e.mu.Unlock()
	if !active && deviceKey != "" {
		return nil
	}
	if err := e.control(zat.TypeVolume, zat.Volume{SessionID: sid, Volume: volume}); err != nil {
		return err
	}
	// The bar mirrors e.volume and the DSP readouts ride the same payload, so the
	// settled value should read back once the frame is on the wire.
	s.notePlayChanged()
	return nil
}

// softwareDegradeWindow coalesces a volume drag or an EQ slider sweep into one
// renegotiation: the timer is re-armed on every request and only the settled
// value restarts the session.
const softwareDegradeWindow = 350 * time.Millisecond

// scheduleSoftwareDegrade arms (or re-arms) the restart of a live strict session
// onto the software chain. Caller holds e.mu. The restart is conditional when it
// fires: whatever session is still live is re-checked, so a track change or stop
// that beat the timer needs no cancellation.
func (s *Server) scheduleSoftwareDegrade(e *endpoint, target playbackTarget) {
	if e.degrade != nil {
		e.degrade.Stop()
	}
	e.degrade = time.AfterFunc(softwareDegradeWindow, func() {
		e.mu.Lock()
		e.degrade = nil
		ps := e.play
		var trackID string
		var startMS uint64
		restart := false
		paused := e.state == zat.StatePaused
		if ps != nil && ps.deviceKey == target.DeviceKey && (ps.mqa || ps.dop) {
			restart = true
			trackID = ps.trackID
			if ps.rate > 0 {
				startMS = e.pts * 1000 / uint64(ps.rate)
			}
		}
		e.mu.Unlock()
		if !restart {
			return
		}
		if _, err := s.startPlayDegrade(context.Background(), e.nodeID, trackID, target.DeviceKey, startMS, paused); err != nil {
			slog.Warn("zat software degrade", "node", e.nodeID, "track", trackID, "err", err)
		}
	})
}

// Status reports the live playback state of a terminal.
func (s *Server) Status(nodeID string) (PlayStatus, error) { return s.StatusDevice(nodeID, "") }

func (s *Server) StatusDevice(nodeID, deviceKey string) (PlayStatus, error) {
	if deviceKey != "" {
		if _, err := parseDeviceKey(nodeID, deviceKey); err != nil {
			return PlayStatus{}, err
		}
	}
	st := PlayStatus{NodeID: nodeID, State: string(zat.StateIdle), Devices: []string{}, Volume: 100}
	st.SleepStopAt = s.SleepStopAtDevice(nodeID, deviceKey)
	if n, err := s.nodes.Get(nodeID); err == nil {
		st.ConfiguredDevice = n.DacDevice
		st.Local = n.Local
	}
	e := s.endpoint(nodeID)
	if e == nil {
		if deviceKey != "" {
			return PlayStatus{}, ErrNotConnected
		}
		st.PlayDevices = s.playDevices(nodeID, nil, nil)
		return st, nil
	}
	if deviceKey != "" {
		target, err := s.resolveTargetEndpoint(nodeID, deviceKey, e)
		if err != nil {
			return PlayStatus{}, err
		}
		st.DeviceKey = target.DeviceKey
		st.ALSADevice, st.PrefDevice, st.ConfiguredDevice = target.HW, target.HW, target.HW
	}
	if e.local != nil {
		e.refreshLocalPosition()
	}
	e.mu.Lock()
	st.Connected = true
	st.State = string(e.state)
	st.PTS = e.pts
	st.BufferMS = e.bufferMS
	st.BufferKnown = e.bufferKnown
	st.QueueMS, st.HwMS = e.queueMS, e.hwMS
	st.Underruns = e.underruns
	st.TrackID = e.trackID
	st.Title = e.title
	st.Artist = e.meta.Artist
	st.Album = e.meta.Album
	st.DurationMS = e.meta.DurationMS
	st.Codec = e.meta.Codec
	st.Rate = e.meta.Rate
	st.OutputRate = e.outputRate
	st.SourceRate = e.meta.SourceRate
	st.SourceBits = e.meta.SourceBits
	st.BitRate = e.meta.BitRate
	st.Channels = e.meta.Channels
	st.ALSADevice = e.alsaDevice
	st.PrefDevice = e.prefDevice
	st.Notice = e.notice
	st.PlayError = e.playErr
	st.Volume = e.volume
	st.MQA = e.mqa
	st.MQADegraded = e.mqaDegraded
	// e.bitPerfect is the path verdict from the setup ack; a soft-volume
	// turn-down multiplies samples on the agent, which voids it. Strict
	// MQA/DoP streams bypass the soft volume, so their verdict stands
	// regardless — a degraded MQA session is on the soft path and does not.
	// e.hwVolume is the honest exception inside the bypassed case: the DAC's
	// own master volume changes loudness after the bit path, so the stream
	// stays exact even below unity. e.dspApplied covers the remaining case:
	// the engine is rewriting the frames server-side even at unity gain, so
	// the bits are no longer the recording's.
	st.BitPerfect = e.bitPerfect && ((e.mqa && !e.mqaDegraded) || e.dop || ((e.volume == 100 || e.hwVolume || e.volumeFixed || e.volumeStrict) && !e.dspApplied))
	st.DSPApplied = e.dspApplied
	st.HwVolume = e.hwVolume
	st.VolumeFixed = e.volumeFixed
	st.MQACapable = e.caps.MQA
	st.DoP = e.dop
	st.DSDRate = e.dsdRate
	st.DoPCapable = e.caps.DoP
	st.Converted = e.converted
	st.OutputFallback = e.outputFallback
	if e.play != nil {
		st.SessionID = e.play.sessionID
		if deviceKey == "" || e.play.deviceKey == deviceKey {
			st.DeviceKey = e.play.deviceKey
		}
		st.Playing = e.state == zat.StatePlaying
		st.Seeking = e.play.seekLiveVisible()
	}
	if len(e.caps.ALSADevices) > 0 {
		st.Devices = e.caps.ALSADevices
	}
	if len(e.caps.ALSADeviceInfo) > 0 {
		st.DeviceInfo = e.caps.ALSADeviceInfo
	}
	e.mu.Unlock()
	// One synthesized figure for everything that still has to become sound,
	// including the frames this process pushed since the terminal last reported.
	st.BufferedMS = e.bufferedEstimateMS()
	if deviceKey != "" {
		e.mu.Lock()
		matches := e.play != nil && e.play.deviceKey == deviceKey
		e.mu.Unlock()
		if !matches {
			st.SessionID, st.TrackID, st.Title, st.Artist, st.Album = "", "", "", "", ""
			st.DurationMS, st.Codec, st.Rate, st.OutputRate, st.SourceRate, st.SourceBits, st.BitRate, st.Channels = 0, "", 0, 0, 0, 0, 0, 0
			st.State, st.PTS, st.BufferMS, st.Underruns = string(zat.StateIdle), 0, 0, 0
			st.QueueMS, st.HwMS, st.BufferedMS = 0, 0, 0
			st.Playing, st.MQA, st.MQADegraded, st.BitPerfect, st.DoP, st.DSDRate, st.Converted = false, false, false, false, false, 0, false
			st.DSPApplied, st.HwVolume, st.VolumeFixed = false, false, false
			st.Seeking = false
			st.OutputFallback = ""
			st.PlayError = ""
			st.ALSADevice, st.PrefDevice = deviceKey[len(nodeID)+2:], deviceKey[len(nodeID)+2:]
			st.Volume = s.deviceVolume(nodeID, st.ALSADevice)
		}
	}
	// The stored gain policy belongs to the output this status describes: the
	// live card when there is one, otherwise the node's configured DAC.
	modeHW := st.ALSADevice
	if modeHW == "" {
		modeHW = st.ConfiguredDevice
	}
	st.VolumeMode = s.deviceVolumeMode(nodeID, modeHW)
	st.PlayDevices = s.playDevices(nodeID, st.Devices, st.DeviceInfo)
	return st, nil
}

// playDevices merges the activated registry with the live reported list so the
// player picker only offers curated outputs, flagged when absent.
func (s *Server) playDevices(nodeID string, reported []string, info []zat.ALSADevice) []PlayDevice {
	rows, err := s.nodes.Devices(nodeID)
	if err != nil || len(rows) == 0 {
		return nil
	}
	names := make(map[string]string, len(info))
	for _, d := range info {
		names[d.HW] = d.Name
	}
	present := make(map[string]bool, len(reported))
	for _, hw := range reported {
		present[hw] = true
	}
	// The machine running the server has no agent to guarantee a machine default,
	// so on that row only what enumeration found counts as an output.
	host := s.nodes.IsLocal(nodeID)
	// The live session is read once here: playDevices runs outside the endpoint
	// lock (StatusDevice unlocks before calling it), so it takes the lock itself.
	var activeKey, activeState string
	if e := s.endpoint(nodeID); e != nil {
		e.mu.Lock()
		if e.play != nil {
			activeKey = e.play.deviceKey
			switch e.state {
			case zat.StatePlaying:
				activeState = "playing"
			case zat.StatePaused:
				activeState = "paused"
			}
		}
		e.mu.Unlock()
	}
	var out []PlayDevice
	for _, r := range rows {
		if !r.Enabled {
			continue
		}
		name := r.Name
		if name == "" {
			name = r.ReportedName
		}
		if name == "" {
			name = names[r.HW]
		}
		if name == "" {
			name = r.HW
		}
		// A terminal's agent always has a machine default, so that row counts as
		// present. On the server itself only what enumeration found counts, which
		// is how a leftover default shows up as needing a new choice.
		isPresent := (r.HW == "default" && !host) || present[r.HW]
		transport := ""
		if r.Transport != "alsa" {
			transport = r.Transport
		}
		key := makeDeviceKey(nodeID, r.HW)
		state := ""
		if key == activeKey {
			state = activeState
		}
		out = append(out, PlayDevice{NodeID: nodeID, DeviceKey: key, HW: r.HW, Name: name, Present: isPresent, Online: s.endpoint(nodeID) != nil, Volume: r.Volume, DSPEnabled: r.DSPEnabled, Local: host, Transport: transport, PlayState: state})
	}
	return out
}

// openFallbackPCM is the S24 conversion seam used by tests; production shells
// out to ffmpeg. Other output formats use decode.OpenFFmpegPCMFormat directly.
var openFallbackPCM = decode.OpenFFmpegPCM
var openFallbackPCMFormat = decode.OpenFFmpegPCMFormat

// mqaCandidate limits the sample scan to stereo PCM at rates MQA delivers.
func mqaCandidate(t library.Track) bool {
	switch t.Codec {
	case "flac", "pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm":
	default:
		return false
	}
	if t.Channels != 2 {
		return false
	}
	switch t.Rate {
	case 44100, 48000, 88200, 96000, 176400, 192000:
		return true
	}
	return false
}

// SetDevice selects the terminal's preferred ALSA output device. The choice is
// persisted as the node's DAC device (the SETUP suggestion) and pushed over ZAT;
// the terminal applies it at the next SETUP, like its local device picker.
func (s *Server) SetDevice(nodeID, device string) error { return s.SetDeviceKey(nodeID, "", device) }

func (s *Server) SetDeviceKey(nodeID, deviceKey, device string) error {
	if deviceKey != "" {
		target, err := parseDeviceKey(nodeID, deviceKey)
		if err != nil {
			return err
		}
		device = target.HW
	}
	e := s.endpoint(nodeID)
	if e == nil {
		// The same two answers a play gives: an output that exists but was switched off is the
		// device gate, not a cable that came loose.
		if err := s.disabledDeviceReason(nodeID, device); err != nil {
			return err
		}
		return ErrNotConnected
	}
	if device == "" {
		return ErrUnknownDevice
	}
	if device != "default" {
		e.mu.Lock()
		known := false
		for _, d := range e.caps.ALSADevices {
			if d == device {
				known = true
				break
			}
		}
		e.mu.Unlock()
		if !known {
			return ErrUnknownDevice
		}
	}
	rows, err := s.nodes.Devices(nodeID)
	if err != nil {
		return err
	}
	activated := false
	for _, d := range rows {
		if d.HW == device && d.Enabled {
			activated = true
			break
		}
	}
	if !activated {
		return ErrDeviceNotActivated
	}
	if _, err := s.nodes.Patch(nodeID, node.Patch{DacDevice: &device}); err != nil {
		return err
	}
	return e.control(zat.TypeSetDevice, zat.SetDevice{Device: device})
}

// Connected reports whether a terminal currently holds a ZAT connection.
func (s *Server) Connected(nodeID string) bool { return s.endpoint(nodeID) != nil }

func (s *Server) endpoint(nodeID string) *endpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[nodeID]
}
