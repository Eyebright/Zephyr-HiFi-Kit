package localaudio

import (
	"errors"
	"sort"
	"strings"
	"sync"

	"hifihub/zat"
)

// RemoteSpec describes an output the server reaches through an external process
// that stays up across a pause because it takes runtime commands on a named pipe:
// an AirPlay speaker driven by a sidecar. The local players in pipe_linux.go are
// killed and restarted on every pause, which is right for a sound card and wrong
// for a network receiver — that would answer with a reconnect and a hole in the
// timeline. The difference belongs to the player, not to the pacing, so a spec
// plugs into the sink machinery instead of replacing it: localaudio keeps the
// buffer ceiling, the drain clock and the position estimate, and the spec supplies
// the process, the command lines, and what a reported status means.
//
// Discovery lives elsewhere (internal/airplay, wired through zatserver). A spec is
// registered while its device is selectable and unregistered when it is not, which
// is the same life a hotplugged sound card has.
type RemoteSpec struct {
	// ID is the device id a session selects, e.g. "airplay:c8:0d:..". It must be
	// stable across restarts, because device keys and stored volumes are built on it.
	ID string
	// Name is what the picker shows.
	Name string
	// Transport names how the server reaches this output for the picker's badge and
	// the stored device row. Empty means the only remote kind there is today.
	Transport string
	// Bin is the sidecar executable. It is looked up again when the process starts,
	// so an install that arrives after registration still works.
	Bin string
	// Rate is the only sample rate the output accepts, 0 for no ceiling. The play
	// path trims its PCM ladder to it, so audio reaches the sidecar already at the
	// rate the receiver expects.
	Rate int
	// Args builds the command line for one start attempt. fifo is the path of the
	// command pipe localaudio created for this sink; include it with
	// WithCmdPipe/FifoArg below, or ignore it for a player that takes no commands.
	Args func(fifo string, rate, channels int) []string
	// PauseCmd, ResumeCmd, FlushCmd and StopCmd are the lines written to the pipe,
	// in order, for those events. An empty Pause/Resume falls back to killing and
	// restarting the process, and an empty Flush does the same for a seek. StopCmd
	// is written before the process is killed on close, which is what lets a
	// receiver show "Not Playing" instead of losing its session.
	PauseCmd  []string
	ResumeCmd []string
	FlushCmd  []string
	StopCmd   []string
	// StartCmd is written as soon as the process is up, before the level. It is
	// where a player that needs per-session setup outside its command line gets it.
	StartCmd []string
	// MetaCmd formats a now-playing update for the device. When it is set, the
	// TRACK_META frame the play path already sends reaches the output.
	MetaCmd func(meta zat.TrackMeta) []string
	// VolumeCmd formats a level for the device. When set, the sink stops scaling
	// samples and hands the level to the receiver, which keeps the bit path intact.
	VolumeCmd func(volume int) string
	// SessionEnd turns one stdout/stderr line into a failure that ends the session,
	// or returns nil. A receiver that drops the stream itself (another sender took
	// over, an idle park timed out) exits 0, so the failed write that would
	// otherwise reveal it may never come: the pacer has nothing left to send.
	SessionEnd func(line string) error
	// Prepare runs before the process starts and can refuse the session with a
	// reason; Cleanup runs once, when the sink closes.
	Prepare func() error
	Cleanup func()
}

// ErrRemoteInvalid rejects a spec that could not be opened even if its device is
// reachable. Registration is where a discovery bug becomes a loud failure instead
// of a play request that mysteriously never starts.
var ErrRemoteInvalid = errors.New("本机音频远端输出参数无效")

var remoteTable = struct {
	mu   sync.RWMutex
	spec map[string]RemoteSpec
	// gen bumps on every change so the device cache invalidates without polling
	// anything: a registered speaker is a new output on this machine.
	gen int64
}{spec: map[string]RemoteSpec{}}

// RegisterRemote makes one remote output selectable and playable. Re-registering
// the same id replaces the spec — a speaker that changed address or name is the
// same device, and its stored volume and activation must survive that.
func RegisterRemote(spec RemoteSpec) error {
	if spec.ID == "" || spec.Bin == "" || spec.Args == nil {
		return ErrRemoteInvalid
	}
	if !deviceIDPattern.MatchString(spec.ID) {
		return ErrRemoteInvalid
	}
	if strings.TrimSpace(spec.Name) == "" {
		return ErrRemoteInvalid
	}
	remoteTable.mu.Lock()
	if old, ok := remoteTable.spec[spec.ID]; ok && old.Cleanup != nil {
		// The previous session's scratch directory goes with the replaced spec.
		old.Cleanup()
	}
	remoteTable.spec[spec.ID] = spec
	remoteTable.gen++
	remoteTable.mu.Unlock()
	return nil
}

// UnregisterRemote drops one output. A session already playing through it keeps
// its own spec: registration governs what can be opened, not what is open.
func UnregisterRemote(id string) {
	remoteTable.mu.Lock()
	spec, ok := remoteTable.spec[id]
	if ok {
		delete(remoteTable.spec, id)
		remoteTable.gen++
	}
	remoteTable.mu.Unlock()
	if ok && spec.Cleanup != nil {
		spec.Cleanup()
	}
}

// ForgetRemoves drops every registered output, used when the feature is switched
// off. Like UnregisterRemote, it leaves a running session alone.
func ForgetRemotes() {
	remoteTable.mu.Lock()
	old := remoteTable.spec
	remoteTable.spec = map[string]RemoteSpec{}
	remoteTable.gen++
	remoteTable.mu.Unlock()
	for _, spec := range old {
		if spec.Cleanup != nil {
			spec.Cleanup()
		}
	}
}

// hasRemotes reports whether anything is registered, which is what lets a machine
// with no sound card player still offer its network outputs.
func hasRemotes() bool {
	remoteTable.mu.RLock()
	defer remoteTable.mu.RUnlock()
	return len(remoteTable.spec) > 0
}

func remoteSpecFor(id string) (RemoteSpec, bool) {
	remoteTable.mu.RLock()
	defer remoteTable.mu.RUnlock()
	spec, ok := remoteTable.spec[id]
	return spec, ok
}

// RemoteRate reports the sample-rate ceiling of one registered output, 0 when the id is not
// a remote output or has no ceiling. The play path needs it before it opens a decoder: a
// track above the ceiling has to be resampled on the way out, and a sink that refuses the
// rate it was handed would only report the failure after the work was done.
func RemoteRate(id string) int {
	spec, ok := remoteSpecFor(id)
	if !ok {
		return 0
	}
	return spec.Rate
}

// remoteDevices is the picker-visible half of the registry: a remote output is an
// output of this machine, so it joins the list the host node reports.
func remoteDevices() []Device {
	remoteTable.mu.RLock()
	defer remoteTable.mu.RUnlock()
	out := make([]Device, 0, len(remoteTable.spec))
	for _, spec := range remoteTable.spec {
		out = append(out, Device{ID: spec.ID, Name: spec.Name, Transport: spec.Transport, MaxRate: spec.Rate})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func remoteGeneration() int64 {
	remoteTable.mu.RLock()
	defer remoteTable.mu.RUnlock()
	return remoteTable.gen
}
