package zatserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/zat"
)

type localOutput struct {
	e       *endpoint
	factory localaudio.Factory

	opMu    sync.Mutex
	audioMu sync.Mutex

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
			Codecs:         []string{"pcm_s16le"},
			Formats:        []zat.Format{zat.S16LE},
			Rates:          serverPCMRates,
			MaxChannels:    2,
			ALSADevices:    []string{node.LocalDeviceHW},
			ALSADeviceInfo: []zat.ALSADevice{{HW: node.LocalDeviceHW, Name: "系统默认输出"}},
		},
		alsaDevice: node.LocalDeviceHW,
		prefDevice: node.LocalDeviceHW,
	}
	local.e = e
	s.mu.Lock()
	s.conns[node.LocalNodeID] = e
	s.mu.Unlock()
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
		if setDevice.Device != node.LocalDeviceHW {
			return ErrUnknownDevice
		}
		l.e.mu.Lock()
		l.e.prefDevice = setDevice.Device
		l.e.mu.Unlock()
		return nil
	case zat.TypeTrackMeta:
		return nil
	default:
		return fmt.Errorf("本地音频不支持帧类型 %s", f.Type)
	}
}

func (l *localOutput) setup(setup zat.Setup) error {
	if setup.ALSADevice != node.LocalDeviceHW {
		return ErrUnknownDevice
	}
	if setup.Format != zat.S16LE {
		return errors.New("本地音频仅支持 S16LE PCM")
	}
	l.opMu.Lock()
	defer l.opMu.Unlock()
	l.stopLocked()

	l.audioMu.Lock()
	defer l.audioMu.Unlock()
	l.mu.Lock()
	volume := l.volume
	l.mu.Unlock()
	sink, err := l.factory(setup.Format, setup.Rate, setup.Channels, volume)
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
	l.e.mu.Lock()
	ch := l.e.setupAck
	l.e.mu.Unlock()
	if ch != nil {
		select {
		case ch <- ack:
		default:
		}
	}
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
	pts, err := e.local.position()
	e.mu.Lock()
	if err == nil && e.play != nil {
		e.pts = pts
	}
	state := e.state
	e.mu.Unlock()
	return pts, state, err == nil
}
