// Package ui serves the terminal's local web console (Zephyr HiFi Kit
// style): browse to the terminal's IP to install/uninstall/enable/disable the
// audio services the server provides, watch performance, run system updates and
// network diagnostics, and reboot/shutdown. The UI depends only on the Backend
// interface so it can be tested with a fake. All asset and API paths are
// relative so the console also works behind the server reverse proxy at
// /api/v1/nodes/{id}/console/.
package ui

import (
	"context"

	"hifihub/agent/internal/audio"
	"hifihub/agent/internal/model"
	"hifihub/agent/internal/serverclient"
	"hifihub/agent/internal/sysinfo"
)

// Identity describes the terminal and its link to the server.
type Identity struct {
	NodeID          string `json:"node_id"`
	Alias           string `json:"alias"`
	IP              string `json:"ip"`
	Arch            string `json:"arch"`
	Registered      bool   `json:"registered"`
	ServerURL       string `json:"server_url"`
	ServerReachable bool   `json:"server_reachable"`
	SystemAvailable bool   `json:"system_available"`
	AllowPower      bool   `json:"allow_power"`
	AllowLocal      bool   `json:"allow_local"`
	AgentVersion    string `json:"agent_version"`
	BuildFlavor     string `json:"build_flavor"`
	Playing         bool   `json:"playing"`
	PlayProtect     bool   `json:"play_protect"`
	DacArbitration  string `json:"dac_arbitration"`
}

// GateState carries the cheap inputs for local mutation gates (no network).
// Secret is server-side only and is never rendered into GET responses.
type GateState struct {
	AllowLocal  bool
	Secret      string
	Playing     bool
	PlayProtect bool
}

// ServiceStatus is one managed component's full state.
type ServiceStatus struct {
	AppID        string              `json:"app_id"`
	Name         string              `json:"name"`
	Protocol     string              `json:"protocol,omitempty"`
	Category     string              `json:"category"`
	Description  string              `json:"description,omitempty"`
	Primary      bool                `json:"primary"`
	Installed    bool                `json:"installed"`
	Source       string              `json:"source,omitempty"`
	Version      string              `json:"version,omitempty"`
	Enabled      bool                `json:"enabled"`
	Running      bool                `json:"running"`
	ActiveState  string              `json:"active_state,omitempty"`
	SubState     string              `json:"sub_state,omitempty"`
	Unit         string              `json:"unit,omitempty"`
	Process      string              `json:"process,omitempty"`
	PIDs         []int               `json:"pids,omitempty"`
	OccupiesDAC  bool                `json:"occupies_dac"`
	Helpers      []string            `json:"helpers,omitempty"`
	Config       map[string]string   `json:"config,omitempty"`
	ConfigFields []model.ConfigField `json:"config_fields,omitempty"`
}

// CatalogEntry is an installable app with its available versions.
type CatalogEntry struct {
	AppID    string   `json:"app_id"`
	Name     string   `json:"name"`
	Versions []string `json:"versions"`
}

// PlaybackState is the live ZAT now-playing snapshot for the local console.
type PlaybackState struct {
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
	Channels   int    `json:"channels,omitempty"`
	PTS        uint64 `json:"pts"`
	BufferMS   int    `json:"buffer_ms"`
	Volume     int    `json:"volume"`
	ALSADevice string `json:"alsa_device,omitempty"`
	Device     string `json:"device,omitempty"`
}

// SleepState is the effective sleep deadline for the playing device. A locally
// armed deadline overrides the server-side timer (T15); the source tells the
// console which side owns the visible deadline.
type SleepState struct {
	LocalStopAt  int64  `json:"local_stop_at"`
	ServerStopAt int64  `json:"server_stop_at"`
	StopAt       int64  `json:"stop_at"`
	Source       string `json:"source,omitempty"` // local | server | "" when off
}

// Backend is everything the local UI needs from the agent core.
type Backend interface {
	Identity(ctx context.Context) Identity
	Services(ctx context.Context) []ServiceStatus
	Metrics() sysinfo.Metrics
	Compatibility(audio.DeviceReport) sysinfo.CompatibilityReport
	RefreshCompatibility(audio.DeviceReport) sysinfo.CompatibilityReport
	DAC() []audio.Holder
	DeviceStatus() audio.DeviceReport
	Devices() []audio.ALSADevice
	Catalog(ctx context.Context) ([]CatalogEntry, error)
	Install(ctx context.Context, appID, version string, cfg map[string]string) error
	Uninstall(ctx context.Context, appID string) error
	Enable(appID string) error
	Disable(appID string) error
	Configure(appID string, cfg map[string]string) error
	Power(action string) error
	// SetServerEndpoint persists the management server address pushed by the
	// server and restarts the agent when it changed. The TLS policy and pinned
	// key are optional: an empty pair leaves the configured transport alone.
	SetServerEndpoint(serverURL, zatAddr, tlsMode, spki string) (bool, error)
	// GateState reports the local mutation gate inputs; Secret returns the
	// stored node secret (loopback-only endpoint). OSCheck/OSUpgrade/Netdiag run
	// terminal commands through the shared executor and return their results.
	GateState() GateState
	Secret() string
	OSCheck(ctx context.Context) serverclient.CommandResult
	OSUpgrade(ctx context.Context, packages []string) serverclient.CommandResult
	Netdiag(ctx context.Context) serverclient.CommandResult
	// Playback returns the live ZAT now-playing state. The control methods drive
	// the local render pipeline; they are playback controls and are NOT subject to
	// the play-protection gate (PROTOCOL.md §11), only ALLOW_LOCAL + node secret.
	Playback() PlaybackState
	PlaybackPlay(ctx context.Context) error
	PlaybackPause() (bool, error)
	PlaybackStop() error
	PlaybackSeek(pts uint64) error
	PlaybackVolume(v int) error
	PlaybackDevice(dev string) error
	// The playlist lives server-side: queue reads and prev/next proxy to the
	// management server, which owns queue position and auto-advance.
	PlaybackQueue(ctx context.Context) (serverclient.QueueState, error)
	// PlaybackHistory reads the node's recent finished plays from the server's
	// history endpoint (also server-side), newest first, capped at limit.
	PlaybackHistory(ctx context.Context, limit int) ([]serverclient.HistoryEntry, error)
	PlaybackNext(ctx context.Context) error
	PlaybackPrev(ctx context.Context) error
	// PlaybackJump starts the queue entry at index on the playing output.
	PlaybackJump(ctx context.Context, index int) error
	// The local sleep timer overrides the server-side one: arming locally clears
	// the server deadline best-effort and fires even while the server is
	// unreachable; CancelSleep clears both sides (T15).
	SleepState(ctx context.Context) SleepState
	SetSleepTimer(ctx context.Context, minutes int) (int64, error)
	CancelSleep(ctx context.Context) error
}
