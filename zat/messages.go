package zat

import (
	"encoding/json"
	"strings"
)

// ALSADevice is a named ALSA playback device. Older sinks only report the HW
// string in Caps.ALSADevices; ALSADeviceInfo carries the friendly card name
// without breaking that field.
type ALSADevice struct {
	HW   string `json:"hw"`
	Name string `json:"name,omitempty"`
	// HwVolume reports a raw-USB device whose UAC2 feature unit exposes a
	// host-writable master volume: a strict session can carry the listener's
	// gain in the DAC instead of degrading onto the software chain, and the
	// endpoint promises to program it when a VOLUME frame arrives. Absent
	// means the terminal applies soft volume only (the old behaviour).
	HwVolume bool `json:"hw_volume,omitempty"`
}

// Caps describes an endpoint's or source's audio capabilities (PROTOCOL.md §6).
type Caps struct {
	Codecs         []string     `json:"codecs"`
	Formats        []Format     `json:"formats,omitempty"`
	Rates          []int        `json:"rates,omitempty"`
	MaxChannels    int          `json:"max_channels,omitempty"`
	ALSADevices    []string     `json:"alsa_devices,omitempty"`
	ALSADeviceInfo []ALSADevice `json:"alsa_device_info,omitempty"`
	// MQA reports bit-perfect MQA passthrough support (strict ALSA hw path).
	MQA bool `json:"mqa,omitempty"`
	// DoP reports DSD-over-PCM passthrough support on a verified strict PCM path.
	DoP bool `json:"dop,omitempty"`
	// TLS reports that this build speaks ZAT-over-TLS on the session it just
	// opened. It is a capability, not a promise about the current connection: a
	// terminal configured off, or one that fell back after a refused handshake,
	// still declares it. The source knows whether the bytes in front of it were
	// encrypted, so the two together separate "plaintext by choice" from an agent
	// that predates the transport. Absent means the latter.
	TLS bool `json:"tls,omitempty"`
	// Power lists the HOST_ACTION actions this machine will accept, by name. An
	// endpoint that can do nothing about its own power state, or an agent that
	// predates the message, leaves it empty rather than claiming a verb it will
	// refuse — the console shows a power control only for what is listed here.
	Power []string `json:"power,omitempty"`
}

// Hello is sent sink→source to authenticate and declare capabilities.
type Hello struct {
	NodeID       string `json:"node_id"`
	SecretSHA256 string `json:"secret_sha256"`
	AgentVersion string `json:"agent_version"`
	Caps         Caps   `json:"caps"`
	// UDPPort is the port the agent's clock sync UDP socket is bound to.
	// Zero means the agent does not support clock sync (older version).
	UDPPort int `json:"udp_port,omitempty"`
}

// HelloAck is sent source→sink with the session id and server capabilities.
type HelloAck struct {
	SessionID     string `json:"session_id"`
	ServerVersion string `json:"server_version"`
	Caps          Caps   `json:"caps"`
	PrebufferMS   int    `json:"prebuffer_ms"`
}

// Setup is sent source→sink to describe the track and negotiated PCM format.
type Setup struct {
	SessionID    string  `json:"session_id"`
	TrackID      string  `json:"track_id"`
	Format       Format  `json:"format"`
	Rate         int     `json:"rate"`
	Channels     int     `json:"channels"`
	PrebufferMS  int     `json:"prebuffer_ms"`
	// BufferCeilMS is the terminal-side buffer ceiling the source's pacing loop
	// enforces for this stream. A sink sizes its PCM queue to hold at least this
	// much, because a deeper prebuffer target than the queue can hold is never
	// reached and a shallower one wastes the ceiling. Zero (an older source)
	// leaves the sink on its historical queue depth.
	BufferCeilMS int     `json:"buffer_ceil_ms,omitempty"`
	ALSADevice   string  `json:"alsa_device"`
	LockDevice   bool    `json:"lock_device,omitempty"`
	TotalSamples uint64  `json:"total_samples"`
	GainDB       float64 `json:"gain_db"`
	// MQA asks the sink for strict bit-perfect output; software volume and
	// converting plugins are not allowed for this session.
	MQA bool `json:"mqa,omitempty"`
	// DoP marks the PCM as DSD-over-PCM; DSDRate is the source 1-bit rate.
	DoP     bool `json:"dop,omitempty"`
	DSDRate int  `json:"dsd_rate,omitempty"`
}

// OpenedParams echoes the ALSA hw params the sink actually opened.
type OpenedParams struct {
	Format   Format `json:"format"`
	Rate     int    `json:"rate"`
	Channels int    `json:"channels"`
}

// SetupAck is sent sink→source confirming the ALSA device is ready.
type SetupAck struct {
	SessionID    string       `json:"session_id"`
	OK           bool         `json:"ok"`
	Opened       OpenedParams `json:"opened"`
	BufferFrames int          `json:"buffer_frames"`
	Detail       string       `json:"detail,omitempty"`
	// BitPerfect is set when the sink opened a strict hw path without format
	// conversion, resampling or software gain.
	BitPerfect bool `json:"bit_perfect,omitempty"`
	// HwVolume is set when that strict path also read and armed the DAC's own
	// master volume: VOLUME frames program the hardware instead of forcing the
	// server to degrade the session to the software chain.
	HwVolume bool `json:"hw_volume,omitempty"`
}

// Play starts or resumes playback, optionally from a sample position.
type Play struct {
	SessionID string `json:"session_id"`
	StartPTS  uint64 `json:"start_pts"`
}

// Pause holds playback (ALSA handle kept open).
type Pause struct {
	SessionID string `json:"session_id"`
}

// Seek jumps to a sample position.
type Seek struct {
	SessionID string `json:"session_id"`
	PTS       uint64 `json:"pts"`
}

// Stop ends playback. The sink drops pending audio immediately unless it has
// already rendered the full track, in which case it drains the final buffer.
type Stop struct {
	SessionID string `json:"session_id"`
	// Advance marks a stop that the source expects to follow with a fresh SETUP
	// for the next queued track (queue auto-advance at EOF). A sink that supports
	// gapless track changes may then keep the output device open pending the next
	// SETUP, reusing the handle when the negotiated format is unchanged. It is a
	// hint only: sinks that ignore it behave exactly as before, and a sink that
	// holds must still release the device when the follow-up SETUP never arrives
	// or changes format.
	Advance bool `json:"advance,omitempty"`
}

// Volume sets soft volume 0..100.
type Volume struct {
	SessionID string `json:"session_id"`
	Volume    int    `json:"volume"`
}

// SetDevice sets the sink's preferred ALSA output device, overriding the SETUP
// suggestion. Like the local console's device picker it applies at next SETUP.
type SetDevice struct {
	Device string `json:"device"`
}

// Power actions accepted in HostAction. They are the machine's own power state,
// never a stream control, and a sink refuses anything it did not list in
// Caps.Power.
const (
	PowerReboot   = "reboot"
	PowerShutdown = "shutdown"
	PowerSuspend  = "suspend"
)

// HostAction asks the machine at the other end of the session to reboot, power
// off or suspend itself. It carries no session id because it is about the host,
// not about a stream: the sink stops any live session first, then acts. An
// unknown or unadvertised action is refused with ERROR/power_unsupported.
type HostAction struct {
	Action string `json:"action"`
}

// Status is the periodic sink→source report.
type Status struct {
	SessionID string `json:"session_id"`
	State     string `json:"state"`
	PTS       uint64 `json:"pts"`
	BufferMS  int    `json:"buffer_ms"`
	Underruns int    `json:"underruns"`
	// QueueMS and HwMS split BufferMS into the two stages a sink fills before
	// sound comes out: QueueMS is PCM still sitting in the sink's own software
	// queue (received, not yet handed to the device), HwMS is what the device
	// accepted but has not rendered. BufferMS stays the total, so a source that
	// predates the split still sees one number; a sink that cannot measure the
	// device side leaves HwMS 0 and reports the queue alone.
	QueueMS      int    `json:"queue_ms,omitempty"`
	HwMS         int    `json:"hw_ms,omitempty"`
	ALSADevice   string `json:"alsa_device"`
	PrefDevice   string `json:"pref_device,omitempty"`
	OutputRate   int    `json:"output_rate,omitempty"`
	ClockPPM     int    `json:"clock_ppm"`
	DacHolderPID int    `json:"dac_holder_pid"`
	// ClockOffsetNS is the estimated offset between server and agent clocks.
	// Positive means agent clock is ahead of server clock. Zero means no measurement yet.
	ClockOffsetNS int64 `json:"clock_offset_ns,omitempty"`
	// Optional hotplug refresh: present only when the endpoint's playback
	// device list changed since HELLO, so older sources simply ignore it.
	ALSADevices    []string     `json:"alsa_devices,omitempty"`
	ALSADeviceInfo []ALSADevice `json:"alsa_device_info,omitempty"`
	// Caps refreshes formats, rates and hotplugged outputs without reconnecting.
	Caps *Caps `json:"caps,omitempty"`
}

// MarshalJSON preserves an explicitly empty hotplug report while omitting nil
// reports, so a sink can tell the source that its last DAC was removed.
func (s Status) MarshalJSON() ([]byte, error) {
	type alias Status
	var devices *[]string
	if s.ALSADevices != nil {
		devices = &s.ALSADevices
	}
	var info *[]ALSADevice
	if s.ALSADeviceInfo != nil {
		info = &s.ALSADeviceInfo
	}
	return json.Marshal(struct {
		alias
		ALSADevices    *[]string     `json:"alsa_devices,omitempty"`
		ALSADeviceInfo *[]ALSADevice `json:"alsa_device_info,omitempty"`
	}{alias(s), devices, info})
}

// BufferTotalMS reconciles a report into the milliseconds of audio the sink
// still holds. A sink that publishes the stage split wins over the legacy total,
// which a pre-split build fills with whatever single number it measures.
func (s Status) BufferTotalMS() int {
	if s.QueueMS > 0 || s.HwMS > 0 {
		return s.QueueMS + s.HwMS
	}
	return s.BufferMS
}

// TrackMeta carries now-playing metadata source→sink.
type TrackMeta struct {
	TrackID    string `json:"track_id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMS int    `json:"duration_ms"`
	Codec      string `json:"codec"`
	Rate       int    `json:"rate"`
	Channels   int    `json:"channels"`
	SourceRate int    `json:"source_rate,omitempty"`
	SourceBits int    `json:"source_bits,omitempty"`
	BitRate    int    `json:"bit_rate,omitempty"`
	CoverURL   string `json:"cover_url,omitempty"`
	MQA        bool   `json:"mqa,omitempty"`
	DoP        bool   `json:"dop,omitempty"`
	DSDRate    int    `json:"dsd_rate,omitempty"`
}

// Teardown closes a session.
type Teardown struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason"`
}

// Error reports a protocol or playback error.
type Error struct {
	SessionID string `json:"session_id"`
	Code      string `json:"code"`
	Detail    string `json:"detail"`
	Fatal     bool   `json:"fatal"`
}

// Ping/Pong keepalive.
type Ping struct {
	Nonce string `json:"nonce"`
}
type Pong struct {
	Nonce string `json:"nonce"`
}

// ClockSyncMessage carries the server's estimated clock offset to the agent.
// The agent uses it to align its local clock with the server's for playback scheduling.
type ClockSyncMessage struct {
	// OffsetNS is the estimated offset: agent_clock = server_clock + offset.
	// Positive means agent clock is ahead of server clock.
	OffsetNS int64 `json:"offset_ns"`
	// RTTNs is the round-trip time of the UDP ping/pong exchange.
	RTTNs int64 `json:"rtt_ns"`
}

// Error codes (PROTOCOL.md §12).
const (
	ErrAuthFailed        = "auth_failed"
	ErrNotAuthorized     = "not_authorized"
	ErrRateUnsupported   = "rate_unsupported"
	ErrFormatUnsupported = "format_unsupported"
	ErrDecodeFailed      = "decode_failed"
	ErrAlsaOpenFailed    = "alsa_open_failed"
	ErrUnderrun          = "underrun"
	ErrOverrun           = "overrun"
	ErrSessionTimeout    = "session_timeout"
	ErrMountFailed       = "mount_failed"
	ErrTLSRequired       = "tls_required"
	ErrPowerUnsupported  = "power_unsupported"
	ErrDeviceGone        = "device_gone"
	ErrInternal          = "internal"
)

// Device-gone reasons (T13). A terminal that loses its output device while
// rendering reports ERROR{code:"device_gone", fatal:false} and parks the
// session, so the source can demote the stream to a fallback output over the
// same connection. The machine-readable reason travels as the leading token of
// the detail field ("reason: human message"), which keeps the wire shape
// unchanged for every peer. The vocabulary is open: an unknown token is simply
// not a known reason, never a parse failure.
const (
	// DeviceGoneAlsa: an ALSA write failed with a removal errno (ENODEV/EBADF).
	DeviceGoneAlsa = "alsa_device_gone"
	// DeviceGoneUSB: the raw-USB DAC backing an android endpoint disappeared.
	DeviceGoneUSB = "usb_dac_gone"
	// DeviceGoneAAudio: the AAudio output disconnected (or re-routed after the
	// DAC left), and reopening the stream no longer restores it.
	DeviceGoneAAudio = "aaudio_disconnected"
	// DeviceGoneWaveOut: the Windows waveOut device vanished (detected by the
	// device poll or a failing write against a removed index).
	DeviceGoneWaveOut = "waveout_device_gone"
)

// DeviceGoneDetail formats the detail carried by a device_gone ERROR frame:
// the machine-readable reason token, then the human message.
func DeviceGoneDetail(reason, message string) string {
	if message == "" {
		return reason
	}
	return reason + ": " + message
}

// DeviceGoneReason extracts the reason token from a device_gone detail. It
// returns "" when the detail carries no known token, so callers can fall back
// to the raw text.
func DeviceGoneReason(detail string) string {
	token, _, ok := strings.Cut(detail, ": ")
	if !ok {
		token = detail
	}
	switch token {
	case DeviceGoneAlsa, DeviceGoneUSB, DeviceGoneAAudio, DeviceGoneWaveOut:
		return token
	}
	return ""
}

// T3① setup-fallback disclosure. When a strict hw: PCM open fails and the
// agent silently reopens the same card through ALSA's plug plugin, the device
// converts behind the server's back. The setup ack carries that fact as a
// machine-readable leading token in Detail ("alsa_plug_fallback: <device>:
// <original error>"), same open-vocabulary style as the device_gone reasons.
const SetupFallbackPrefix = "alsa_plug_fallback"

// SetupFallbackDetail formats the disclosed detail: token, fallback device,
// then the original open error.
func SetupFallbackDetail(device, message string) string {
	return SetupFallbackPrefix + ": " + device + ": " + message
}

// SetupFallbackDevice extracts the fallback device from a setup ack detail.
// ALSA device names never contain the ": " separator, so the second segment is
// exactly the device. "" means the detail carries no fallback disclosure.
func SetupFallbackDevice(detail string) string {
	token, rest, ok := strings.Cut(detail, ": ")
	if !ok || token != SetupFallbackPrefix {
		return ""
	}
	device, _, _ := strings.Cut(rest, ": ")
	return device
}

// MarshalPayload encodes a control message to JSON.
func MarshalPayload(v any) ([]byte, error) { return json.Marshal(v) }

// UnmarshalPayload decodes a JSON control payload into v.
func UnmarshalPayload(b []byte, v any) error { return json.Unmarshal(b, v) }

// ControlFrame builds a control frame (JSON payload) with the given type/seq.
func ControlFrame(t Type, seq uint32, v any) (Frame, error) {
	p, err := json.Marshal(v)
	if err != nil {
		return Frame{}, err
	}
	return Frame{Header: Header{Type: t, Seq: seq, PayloadLen: uint32(len(p))}, Payload: p}, nil
}

// AudioFrame builds an AUDIO frame from a payload.
func AudioFrame(seq uint32, p AudioPayload) Frame {
	body := EncodeAudio(p)
	return Frame{
		Header:  Header{Type: TypeAudio, Flags: FlagAudio, Seq: seq, PayloadLen: uint32(len(body))},
		Payload: body,
	}
}
