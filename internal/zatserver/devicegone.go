package zatserver

// T13: unified DAC-removal fallback.
//
// A terminal whose output device vanishes mid-render (ALSA write against a
// disappeared card, a waveOut index that Windows dropped, an AAudio stream the
// OS re-routed) parks its session and files a non-fatal ERROR{code:device_gone}
// with a machine-readable reason leading the detail, keeping the connection up.
// This file consumes that report server-side: the interrupted stream is re-aimed
// at the node's fallback output — the configured default (node.dac_device) when
// it is not the vanished device, the machine "default" otherwise — with the
// session muted first so a built-in speaker never blasts the tail of the track,
// and the original volume restored only once the new stream is stable. With no
// usable fallback the node keeps a console-visible notice naming the reason and
// nothing is restarted.
//
// The same entry point serves the server's own machine (internal/localaudio
// sinks report localaudio.ErrDeviceGone through the stream pump's write error),
// so Linux terminals, Windows hosts and Android endpoints converge on one
// demotion flow.

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"time"

	"hifihub/server/internal/node"
	"hifihub/zat"
)

// localDeviceGoneToken names the host machine's output backend for the detail.
// The server's own machine renders through waveOut on Windows and through the
// player pipe on Linux; only the waveOut sink carries a resolvable device
// index, so Linux local reports keep the ALSA token.
func localDeviceGoneToken() string {
	if runtime.GOOS == "windows" {
		return zat.DeviceGoneWaveOut
	}
	return zat.DeviceGoneAlsa
}

// deviceGoneSettle* bound the wait for the demoted stream to prove it is
// rendering before the volume comes back. Vars so tests shrink the window.
var (
	deviceGoneSettleEvery   = 100 * time.Millisecond
	deviceGoneSettleTimeout = 15 * time.Second
)

// handleDeviceGone routes a device_gone ERROR off the endpoint read loop. The
// demotion drives SETUP/PLAY through the very loop that delivered this frame
// (the SETUP_ACK is read here), so it must not run inline. The live play is
// captured before spawning: by the time the goroutine runs, teardown may have
// cleared e.play.
func (e *endpoint) handleDeviceGone(ze zat.Error) {
	if e.dlna != nil {
		return // a renderer pulls; there is no terminal handle to demote
	}
	e.mu.Lock()
	ps := e.play
	e.mu.Unlock()
	go e.srv.demoteDeviceGone(e, ze.Detail, ps)
}

// demoteDeviceGone re-aims the interrupted stream on the node's fallback
// output. reason is the raw device_gone detail; the notice shows the machine
// token when the terminal sent one, the human text otherwise. ps is the play
// that owned the vanished output (nil when nothing was live).
func (s *Server) demoteDeviceGone(e *endpoint, reason string, ps *playState) {
	nodeID := e.nodeID
	e.mu.Lock()
	volume := e.volume
	e.mu.Unlock()
	token := zat.DeviceGoneReason(reason)
	label := token
	if label == "" {
		label = reason
	}
	if ps == nil {
		slog.Warn("zat device gone with no live session", "node", nodeID, "reason", label)
		e.setNotice(fmt.Sprintf("输出设备消失（%s），当前没有播放中的会话", label))
		return
	}
	if !s.beginDemote(ps.deviceKey) {
		return // a concurrent report for the same output is already demoting
	}
	defer s.endDemote(ps.deviceKey)

	goneHW := ps.device
	fallback := s.fallbackDevice(nodeID, goneHW)
	if fallback == "" {
		slog.Warn("zat device gone, no fallback output", "node", nodeID, "device", goneHW, "reason", label)
		s.clearResumeMark(ps.deviceKey) // a dead output must not auto-resume either
		_ = s.StopDevice(nodeID, ps.deviceKey)
		e.setNotice(fmt.Sprintf("输出设备 %s 消失（%s），该节点没有可用的默认设备，已停止播放", goneHW, label))
		return
	}
	startMS := uint64(0)
	e.mu.Lock()
	if ps.rate > 0 {
		startMS = e.pts * 1000 / uint64(ps.rate)
	}
	e.mu.Unlock()

	// Mute before anything moves: the old handle is already released on the
	// terminal, and the fallback device must not start audible at the old
	// session's volume (T13 hard requirement).
	_ = e.control(zat.TypeVolume, zat.Volume{Volume: 0})
	fallbackKey := makeDeviceKey(nodeID, fallback)
	s.clearResumeMark(ps.deviceKey) // the gone output must not auto-resume later
	slog.Info("zat device gone, demoting", "node", nodeID, "device", goneHW, "reason", label,
		"fallback", fallback, "resume_ms", startMS)

	sid, err := s.startPlayResume(context.Background(), nodeID, ps.trackID, fallbackKey, startMS)
	if err != nil && startMS > 0 {
		sid, err = s.StartPlayDevice(context.Background(), nodeID, ps.trackID, fallbackKey)
	}
	if err != nil {
		slog.Warn("zat device gone demotion failed", "node", nodeID, "fallback", fallback, "err", err)
		e.setNotice(fmt.Sprintf("输出设备 %s 消失（%s），降级到 %s 续播失败：%v", goneHW, label, fallback, err))
		return
	}
	// The play tail runs in the background now: a VOLUME aimed at the demoted
	// session may only be asserted once that session's own SETUP and PLAY are
	// on the wire, or it lands before the terminal even knows the session and
	// the tail's stored-volume burst unmutes behind it. The first audible write
	// waits behind the terminal's prebuffer, so the re-asserted mute still lands
	// before sound.
	if s.awaitDemotedPlay(e, sid) {
		_ = e.control(zat.TypeVolume, zat.Volume{SessionID: sid, Volume: 0})
	}
	if s.awaitDemotedStream(e, sid) {
		if volume > 0 {
			_ = e.control(zat.TypeVolume, zat.Volume{SessionID: sid, Volume: volume})
		}
		e.mu.Lock()
		e.volume = volume
		e.mu.Unlock()
	}
	e.setNotice(fmt.Sprintf("输出设备 %s 消失（%s），已自动降级到 %s 静音续播并恢复音量", goneHW, label, fallback))
}

// awaitDemotedPlay waits for the demoted session's background play tail to
// reach the playing state — SETUP acked, PLAY sent, state committed — so the
// mute re-assert cannot overtake its own PLAY. It gives up when another session
// replaced this one or the window expires, leaving the stream-muted fallback of
// awaitDemotedStream to decide the volume restore.
func (s *Server) awaitDemotedPlay(e *endpoint, sessionID string) bool {
	deadline := time.Now().Add(deviceGoneSettleTimeout)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		live := e.play != nil && e.play.sessionID == sessionID
		state := e.state
		e.mu.Unlock()
		if !live {
			return false
		}
		if state == zat.StatePlaying || state == zat.StatePaused {
			return true
		}
		time.Sleep(deviceGoneSettleEvery)
	}
	return false
}

// awaitDemotedStream waits until the demoted session reports live rendering —
// a STATUS with the session playing and a non-empty device buffer — so the
// volume restore cannot land on a stream that never started. It reports false
// (mute kept) when the window expires or another session replaced this one.
func (s *Server) awaitDemotedStream(e *endpoint, sessionID string) bool {
	deadline := time.Now().Add(deviceGoneSettleTimeout)
	for time.Now().Before(deadline) {
		if e.local != nil {
			// The host machine has no STATUS frames; this is what fills
			// e.bufferMS for the settle check.
			e.refreshLocalPosition()
		}
		e.mu.Lock()
		live := e.play != nil && e.play.sessionID == sessionID
		state, buffer := e.state, e.bufferMS
		e.mu.Unlock()
		if !live {
			return false
		}
		if state == zat.StatePlaying && buffer > 0 {
			return true
		}
		time.Sleep(deviceGoneSettleEvery)
	}
	e.mu.Lock()
	live := e.play != nil && e.play.sessionID == sessionID
	e.mu.Unlock()
	if live {
		slog.Warn("zat demoted stream not stable in time, keeping mute", "node", e.nodeID, "session", sessionID)
	}
	return false
}

// fallbackDevice names the output a demoted session moves to, checked against
// what is actually playable: the node's configured default first, the machine
// "default" on a terminal second, then any other activated output the machine
// still lists. "" means nowhere to demote and the console gets the notice.
// The operator's activation gate is respected throughout — a demotion must not
// smuggle audio through an output someone switched off on purpose.
func (s *Server) fallbackDevice(nodeID, goneHW string) string {
	n, err := s.nodes.Get(nodeID)
	if err != nil {
		return ""
	}
	// Devices() seeds the terminal's machine-default row, so this sees the
	// same activation table the console shows.
	rows, err := s.nodes.Devices(nodeID)
	if err != nil {
		return ""
	}
	usable := func(hw string) bool {
		if hw == "" || hw == goneHW {
			return false
		}
		activated := false
		for _, d := range rows {
			if d.HW == hw {
				activated = d.Enabled
				break
			}
		}
		if !activated {
			return false
		}
		// "default" is OS routing and exists wherever a sink opens at all; an
		// explicitly named card must still be in the live report.
		return hw == node.LocalDeviceHW || s.deviceReported(nodeID, hw)
	}
	if usable(n.DacDevice) {
		return n.DacDevice
	}
	if !n.Local && usable(node.LocalDeviceHW) {
		return node.LocalDeviceHW
	}
	for _, d := range rows {
		if d.Enabled && d.HW != goneHW && d.HW != node.LocalDeviceHW && s.deviceReported(nodeID, d.HW) {
			return d.HW
		}
	}
	return ""
}

// deviceReported asks the live endpoint whether the terminal still lists this
// output, so a configured default that is itself unplugged is skipped.
func (s *Server) deviceReported(nodeID, hw string) bool {
	e := s.endpoint(nodeID)
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, d := range e.caps.ALSADevices {
		if d == hw {
			return true
		}
	}
	return false
}

// setNotice publishes a one-line explanation of the last device event for the
// console's status read (PlayStatus.notice). It never interrupts playback.
func (e *endpoint) setNotice(text string) {
	e.mu.Lock()
	e.notice = text
	e.mu.Unlock()
}

// beginDemote/endDemote serialize demotion attempts per output so a terminal
// that reports the removal twice (write error plus a late STATUS) starts one
// fallback stream, not two.
func (s *Server) beginDemote(deviceKey string) bool {
	s.demoteMu.Lock()
	defer s.demoteMu.Unlock()
	if s.demoting == nil {
		s.demoting = make(map[string]bool, 2)
	}
	if s.demoting[deviceKey] {
		return false
	}
	s.demoting[deviceKey] = true
	return true
}

func (s *Server) endDemote(deviceKey string) {
	s.demoteMu.Lock()
	delete(s.demoting, deviceKey)
	s.demoteMu.Unlock()
}
