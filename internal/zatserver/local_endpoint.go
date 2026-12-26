package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"hifihub/server/internal/hostinfo"
	"hifihub/server/internal/hostpower"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/metrics"
	"hifihub/server/internal/node"
	"hifihub/zat"
)

// localDevices is the enumeration seam: the same list the terminal center
// shows for the server's own machine. Tests replace it.
var localDevices = localaudio.Devices

// hostPower and hostPowerCapabilities are the power seams for the in-process
// endpoint: asking a machine to reboot is not something a test suite can let
// through, and the advertised verbs depend on the host's logind policy.
var (
	hostPower             = hostpower.Do
	hostPowerCapabilities = hostpower.Capabilities
)

type localOutput struct {
	e       *endpoint
	factory localaudio.Factory

	opMu        sync.Mutex
	audioMu     sync.Mutex
	inventoryMu sync.Mutex // serializes background and status-triggered rescans

	mu           sync.Mutex
	sink         localaudio.Sink
	sessionID    string
	device       string
	volume       int
	basePTS      uint64
	paused       bool
	startPending bool
}

func (s *Server) registerLocalAudio(factory localaudio.Factory) {
	volume := s.deviceVolume(node.LocalNodeID, node.LocalDeviceHW)
	local := &localOutput{factory: factory, volume: volume, device: node.LocalDeviceHW}
	e := &endpoint{
		nodeID: node.LocalNodeID,
		srv:    s,
		local:  local,
		state:  zat.StateIdle,
		volume: volume,
		caps: zat.Caps{
			Codecs:      []string{"pcm_s16le"},
			Formats:     []zat.Format{zat.S16LE},
			Rates:       serverPCMRates,
			MaxChannels: 2,
			// The host's power verbs come from logind itself, so a machine whose
			// policy denies reboot shows no reboot button.
			Power: hostPowerCapabilities(),
		},
		alsaDevice: node.LocalDeviceHW,
		prefDevice: node.LocalDeviceHW,
	}
	local.e = e
	s.mu.Lock()
	s.conns[node.LocalNodeID] = e
	s.mu.Unlock()
	host := hostinfo.Current()
	if _, err := s.nodes.EnsureLocalHost(node.LocalHostInfo{
		Arch: host.Arch, Distro: host.Distro, Kernel: host.Kernel, ServerVersion: metrics.Version,
	}); err != nil {
		slog.Warn("zat host node", "err", err)
	}
	s.syncLocalDevices(e)
	s.nodes.NotifyChanges()
}

// Detect hotplug without browser polling; Serve owns cancellation.
func (s *Server) watchLocalDevices(ctx context.Context) {
	if !s.LocalAudioAvailable() {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if e := s.endpoint(node.LocalNodeID); e != nil && e.local != nil {
				s.syncLocalDevices(e)
			}
		}
	}
}

// syncLocalDevices keeps the host node row current: its outputs, its version and
// its own resource usage. It runs at startup, in Serve and on every status read, so
// plugging in a USB DAC reaches the server the same way an agent's ALSA rescan
// reaches a terminal. localaudio caches the enumeration, so refreshing is cheap
// until the device list actually changes; the row's identity and last_seen do
// not depend on that cache, because the console shows a stale CPU number far
// more readily than it notices a stale alias.
func (s *Server) syncLocalDevices(e *endpoint) {
	e.local.inventoryMu.Lock()
	defer e.local.inventoryMu.Unlock()
	list, detail := localDevices()
	e.mu.Lock()
	changed := detail != e.localDetail || len(list) != len(e.caps.ALSADevices) || len(list) != len(e.caps.ALSADeviceInfo)
	if !changed {
		known := make(map[string]string, len(e.caps.ALSADeviceInfo))
		for _, d := range e.caps.ALSADeviceInfo {
			known[d.HW] = d.Name
		}
		for _, d := range list {
			if name, ok := known[d.ID]; !ok || name != d.Name {
				changed = true
				break
			}
		}
	}
	playing := e.play != nil
	if changed {
		e.localDetail = detail
		ids := make([]string, 0, len(list))
		info := make([]zat.ALSADevice, 0, len(list))
		for _, d := range list {
			ids = append(ids, d.ID)
			info = append(info, zat.ALSADevice{HW: d.ID, Name: d.Name})
		}
		e.caps.ALSADevices = ids
		e.caps.ALSADeviceInfo = info
	}
	e.mu.Unlock()
	if changed {
		reported := make(map[string]string, len(list))
		for _, d := range list {
			reported[d.ID] = d.Name
		}
		if err := s.nodes.SyncDevices(node.LocalNodeID, reported); err != nil {
			slog.Warn("zat host devices", "err", err)
		}
		// Removed hardware retains its configuration row, but is no longer present.
		s.nodes.NotifyChanges()
	}
	s.hostHeartbeat(playing)
}

// hostHeartbeatInterval matches what an agent waits between heartbeats. A console
// poll must not rewrite the row on every read: two fleet reads would then disagree
// about this machine's CPU and memory, and numbers that jitter on refresh say
// nothing about the load. The playing flag does not wait — syncNodePlayingLocked
// writes it the moment a stream starts or stops.
const hostHeartbeatInterval = 15 * time.Second

// hostHeartbeat refreshes the fields a terminal would report about itself. The
// machine running the server has no agent, so the server publishes these numbers:
// version, whether it is the active player, and the machine's own CPU, memory and
// temperature.
//
// CPU and memory here mean the whole machine, the same claim an agent's heartbeat
// makes, because the console renders the two node kinds side by side in one column.
// The server process's own share goes into agent_cpu and agent_mem_mb, which is
// what an agent puts its /proc/self reading into. Reporting the process under the
// machine's field is how the host row used to read a 3 % process as an idle
// machine while the box next to it saturated.
func (s *Server) hostHeartbeat(playing bool) {
	proto := ""
	if playing {
		proto = "zat"
	}
	n, err := s.nodes.Host()
	if err == nil && time.Since(time.Unix(n.LastSeen, 0)) < hostHeartbeatInterval {
		return
	}
	stats := hostinfo.Sample()
	cpu, mem := metrics.ProcessStats()
	if _, err := s.nodes.Heartbeat(node.LocalNodeID, node.Heartbeat{
		AgentVersion: metrics.Version,
		Playing:      playing,
		ActiveProto:  proto,
		CPU:          stats.CPUPercent,
		MemMB:        stats.MemUsedMB,
		TempC:        stats.TempC,
		AgentCPU:     cpu,
		AgentMemMB:   mem,
	}, "127.0.0.1"); err != nil {
		slog.Warn("zat host heartbeat", "err", err)
	}
}

func (s *Server) LocalAudioAvailable() bool {
	e := s.endpoint(node.LocalNodeID)
	return e != nil && e.local != nil
}

func (l *localOutput) writeFrame(f zat.Frame) error {
	switch f.Type {
	case zat.TypeSetup:
		var setup zat.Setup
		if err := json.Unmarshal(f.Payload, &setup); err != nil {
			return err
		}
		return l.setup(setup)
	case zat.TypeAudio:
		audio, err := zat.DecodeAudio(f.Payload)
		if err != nil {
			return err
		}
		return l.writeAudio(audio.PCM)
	case zat.TypePlay:
		var play zat.Play
		if err := json.Unmarshal(f.Payload, &play); err != nil {
			return err
		}
		return l.play(play)
	case zat.TypePause:
		var pause zat.Pause
		if err := json.Unmarshal(f.Payload, &pause); err != nil {
			return err
		}
		return l.pause(pause.SessionID)
	case zat.TypeVolume:
		var volume zat.Volume
		if err := json.Unmarshal(f.Payload, &volume); err != nil {
			return err
		}
		return l.setVolume(volume)
	case zat.TypeSeek:
		var seek zat.Seek
		if err := json.Unmarshal(f.Payload, &seek); err != nil {
			return err
		}
		return l.seek(seek)
	case zat.TypeStop:
		var stop zat.Stop
		if err := json.Unmarshal(f.Payload, &stop); err != nil {
			return err
		}
		if err := l.checkSession(stop.SessionID); err != nil {
			return err
		}
		l.stop()
		return nil
	case zat.TypeTeardown:
		var teardown zat.Teardown
		if err := json.Unmarshal(f.Payload, &teardown); err != nil {
			return err
		}
		if err := l.checkSession(teardown.SessionID); err != nil {
			return err
		}
		l.stop()
		return nil
	case zat.TypeSetDevice:
		var setDevice zat.SetDevice
		if err := json.Unmarshal(f.Payload, &setDevice); err != nil {
			return err
		}
		if !l.knowsDevice(setDevice.Device) {
			return ErrUnknownDevice
		}
		l.e.mu.Lock()
		l.e.prefDevice = setDevice.Device
		l.e.mu.Unlock()
		return nil
	case zat.TypeTrackMeta:
		var meta zat.TrackMeta
		if err := json.Unmarshal(f.Payload, &meta); err != nil {
			return err
		}
		// A sound card has nowhere to show this, so the sink decides by not implementing
		// the optional half. A network receiver does show it, and the frame the terminal
		// path already sends is the only source the speaker would otherwise lack.
		l.writeMeta(meta)
		return nil
	case zat.TypeHostAction:
		var host zat.HostAction
		if err := json.Unmarshal(f.Payload, &host); err != nil {
			return err
		}
		// The stream is already stopped by the time this arrives: audio outlives
		// neither a reboot nor a suspend, and a half-written ALSA buffer is exactly
		// what would come back as noise.
		return hostPower(context.Background(), host.Action)
	default:
		return fmt.Errorf("本地音频不支持帧类型 %s", f.Type)
	}
}

// knowsDevice reports whether the machine currently has this output. The
// unresolved default is always accepted: it names no hardware, just whatever
// the OS routes to, which is what a session with no chosen device gets.
func (l *localOutput) knowsDevice(device string) bool {
	if device == "" || device == node.LocalDeviceHW {
		return true
	}
	l.e.mu.Lock()
	defer l.e.mu.Unlock()
	for _, hw := range l.e.caps.ALSADevices {
		if hw == device {
			return true
		}
	}
	return false
}

func (l *localOutput) setup(setup zat.Setup) error {
	if setup.Format != zat.S16LE {
		return errors.New("本地音频仅支持 S16LE PCM")
	}
	if !l.knowsDevice(setup.ALSADevice) {
		return localaudio.ErrUnknownDevice
	}
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.stopLocked()

	l.audioMu.Lock()
	defer l.audioMu.Unlock()
	l.mu.Lock()
	volume := l.volume
	l.mu.Unlock()
	sink, err := l.factory(localaudio.Open{
		Format: setup.Format, Rate: setup.Rate, Channels: setup.Channels,
		Volume: volume, Device: setup.ALSADevice,
	})
	if err != nil {
		return fmt.Errorf("打开本地音频输出失败：%w", err)
	}
	l.mu.Lock()
	l.sink = sink
	l.sessionID = setup.SessionID
	l.device = setup.ALSADevice
	l.basePTS = 0
	l.paused = false
	l.startPending = true
	l.mu.Unlock()

	ack := zat.SetupAck{
		SessionID: setup.SessionID,
		OK:        true,
		Opened: zat.OpenedParams{
			Format: setup.Format, Rate: setup.Rate, Channels: setup.Channels,
		},
	}
	l.e.deliverSetupAck(ack)
	return nil
}

func (l *localOutput) writeAudio(pcm []byte) error {
	l.audioMu.Lock()
	defer l.audioMu.Unlock()
	l.mu.Lock()
	sink := l.sink
	l.mu.Unlock()
	if sink == nil {
		return localaudio.ErrStopped
	}
	return sink.Write(pcm)
}

// writeMeta forwards what is playing to an output that can show it. A sink that
// cannot simply is not one: the terminal path sends this frame for every track, and
// a sound card has no screen to put it on.
func (l *localOutput) writeMeta(meta zat.TrackMeta) {
	l.mu.Lock()
	sink := l.sink
	l.mu.Unlock()
	if sink == nil {
		return
	}
	shown, ok := sink.(localaudio.MetaSink)
	if !ok {
		return
	}
	if err := shown.WriteMeta(meta); err != nil {
		slog.Debug("local audio metadata", "err", err)
	}
}

func (l *localOutput) play(play zat.Play) error {
	l.mu.Lock()
	sink := l.sink
	if sink == nil || (play.SessionID != "" && play.SessionID != l.sessionID) {
		l.mu.Unlock()
		return localaudio.ErrStopped
	}
	if l.startPending || play.StartPTS != 0 {
		l.basePTS = play.StartPTS
	}
	l.startPending = false
	l.paused = false
	l.mu.Unlock()
	return sink.Resume()
}

func (l *localOutput) pause(sessionID string) error {
	l.mu.Lock()
	sink := l.sink
	if sink == nil || (sessionID != "" && sessionID != l.sessionID) {
		l.mu.Unlock()
		return localaudio.ErrStopped
	}
	l.paused = true
	l.mu.Unlock()
	return sink.Pause()
}

func (l *localOutput) setVolume(volume zat.Volume) error {
	if volume.Volume < 0 {
		volume.Volume = 0
	}
	if volume.Volume > 100 {
		volume.Volume = 100
	}
	l.mu.Lock()
	l.volume = volume.Volume
	sink := l.sink
	matches := volume.SessionID == "" || l.sessionID == volume.SessionID
	l.mu.Unlock()
	if sink != nil && matches {
		sink.SetVolume(volume.Volume)
	}
	return nil
}

func (l *localOutput) seek(seek zat.Seek) error {
	l.mu.Lock()
	sink := l.sink
	if sink == nil || (seek.SessionID != "" && seek.SessionID != l.sessionID) {
		l.mu.Unlock()
		return localaudio.ErrStopped
	}
	l.basePTS = seek.PTS
	l.paused = false
	l.startPending = false
	l.mu.Unlock()
	sink.Reset()
	return nil
}

func (l *localOutput) checkSession(sessionID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sink == nil || (sessionID != "" && sessionID != l.sessionID) {
		return localaudio.ErrStopped
	}
	return nil
}

func (l *localOutput) position() (uint64, error) {
	l.mu.Lock()
	sink, base := l.sink, l.basePTS
	l.mu.Unlock()
	if sink == nil {
		return base, nil
	}
	pos, err := sink.Position()
	if err != nil {
		return base, err
	}
	return base + pos, nil
}

// bufferStats projects the sink's own fill level and starvation count into the
// same endpoint fields a remote terminal fills through its STATUS frames. A
// sink that does not watch its feed reports zeros, as before.
func (l *localOutput) bufferStats() (int, int) {
	l.mu.Lock()
	sink := l.sink
	l.mu.Unlock()
	bs, ok := sink.(localaudio.BufferSink)
	if !ok {
		return 0, 0
	}
	return bs.BufferMS(), int(bs.Underruns())
}

func (l *localOutput) stop() {
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.stopLocked()
}

func (l *localOutput) stopLocked() {
	l.mu.Lock()
	sink := l.sink
	if sink != nil {
		l.sink = nil
		l.sessionID = ""
		l.paused = false
		l.startPending = false
	}
	l.mu.Unlock()
	if sink == nil {
		return
	}
	sink.Reset()
	l.audioMu.Lock()
	defer l.audioMu.Unlock()
	_ = sink.Close()
}

func (e *endpoint) refreshLocalPosition() (uint64, zat.State, bool) {
	if e.local == nil {
		return 0, zat.StateIdle, false
	}
	e.srv.syncLocalDevices(e)
	pts, err := e.local.position()
	bufferMS, underruns := e.local.bufferStats()
	e.mu.Lock()
	if err == nil && e.play != nil {
		e.pts = pts
	}
	var ps *playState
	if bufferMS > 0 {
		ps = e.play
	}
	// A local sink has no transport queue of its own: everything it reports is
	// already accepted by the device, so it lands in the hardware stage and the
	// synthesized total matches what the terminal would have reported.
	e.bufferMS, e.underruns = bufferMS, underruns
	// The sink measured this level locally, so a zero is a real empty pipe.
	e.bufferKnown = true
	e.queueMS, e.hwMS = 0, bufferMS
	state := e.state
	e.mu.Unlock()
	// T8: the local sink's fill level stands in for the terminal's first
	// BufferMS>0 STATUS, same as the remote path in acceptStatus.
	if ps != nil {
		ps.markFirstBuffered()
	}
	return pts, state, err == nil
}
