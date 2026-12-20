package zatserver

// T12 phase two: auto-resume playback after a brief terminal disconnect.
//
// The agent's reconnect loop already retries inside a 30s aggressive window
// (agent/internal/zatclient), and the queue cursor lives in the server-side
// playback_queue row, but until now nothing restarted the stream: even a
// momentary network blip dropped the current track. These hooks close that gap
// with server-internal bookkeeping only — a breakpoint is recorded when an
// endpoint dies mid-playback, and a reconnecting terminal (same node, fresh
// HELLO handshake) is re-driven through the existing SETUP/PLAY verbs with a
// start position, so no ZAT protocol change is needed.
//
// Gating (fraud prevention):
//   - only outages shorter than flashResumeWindow auto-resume; a terminal that
//     stayed gone longer stays silent until the user says otherwise;
//   - the queue cursor is captured at disconnect and re-checked at reconnect:
//     any edit during the outage (jump, reorder, clear) aborts the resume, so
//     the newest user intent always wins.

import (
	"context"
	"log/slog"
	"time"

	"hifihub/zat"
)

// flashResumeWindow bounds the outage that still auto-resumes. It matches the
// agent's reconnect aggressive window so a resume attempt lands while the
// terminal-side backoff is still in its fast phase. A var so the timing tests
// do not sleep for real seconds.
var flashResumeWindow = 30 * time.Second

// resumeMark is the breakpoint one interrupted play leaves behind, keyed by
// device key. queueUpdatedAt and hadQueue snapshot the playback_queue row at
// the moment of the outage; a mismatch at reconnect time means the user moved
// the cursor (or cleared the queue) while the terminal was gone.
type resumeMark struct {
	nodeID         string
	deviceKey      string
	trackID        string
	startMS        uint64
	interruptedAt  time.Time
	hadQueue       bool
	queueUpdatedAt int64
}

// markResume records the breakpoint of e's in-flight play, called when the
// endpoint dies (unregister) or is replaced by a fresh connection (handleConn)
// before its play is cancelled. A session that was not actively rendering, a
// local or renderer endpoint, or one already at EOF leaves no mark, and clears
// any stale mark for that device so a later reconnect cannot resurrect it.
func (s *Server) markResume(e *endpoint) {
	if e.local != nil || e.dlna != nil || e.conn == nil {
		return
	}
	e.mu.Lock()
	ps := e.play
	mark := &resumeMark{nodeID: e.nodeID}
	if ps != nil {
		mark.deviceKey, mark.trackID = ps.deviceKey, ps.trackID
	}
	capture := ps != nil && e.state == zat.StatePlaying
	if capture && ps.rate > 0 {
		mark.startMS = e.pts * 1000 / uint64(ps.rate)
	}
	e.mu.Unlock()
	if !capture {
		return
	}
	mark.interruptedAt = time.Now()
	s.qmu.Lock()
	row, err := s.loadQueue(mark.deviceKey)
	s.qmu.Unlock()
	if err != nil {
		slog.Warn("zat resume mark load queue", "node", mark.nodeID, "device_key", mark.deviceKey, "err", err)
		return
	}
	mark.hadQueue = len(row.IDs) > 0
	mark.queueUpdatedAt = row.UpdatedAt
	s.resumeMu.Lock()
	if s.resumeMarks == nil {
		s.resumeMarks = make(map[string]*resumeMark, 2)
	}
	s.resumeMarks[mark.deviceKey] = mark
	s.resumeMu.Unlock()
	slog.Info("zat play interrupted, breakpoint recorded", "node", mark.nodeID,
		"device_key", mark.deviceKey, "track", mark.trackID, "resume_ms", mark.startMS)
}

// takeResume consumes every breakpoint recorded for a node.
func (s *Server) takeResume(nodeID string) []*resumeMark {
	s.resumeMu.Lock()
	defer s.resumeMu.Unlock()
	var out []*resumeMark
	for key, m := range s.resumeMarks {
		if m.nodeID == nodeID {
			out = append(out, m)
			delete(s.resumeMarks, key)
		}
	}
	return out
}

// clearResumeMark drops one breakpoint. The T13 device-gone demotion uses it so
// a later reconnect cannot resurrect a play whose output device no longer
// exists: the stream was already re-aimed at the fallback, not interrupted.
func (s *Server) clearResumeMark(deviceKey string) {
	s.resumeMu.Lock()
	delete(s.resumeMarks, deviceKey)
	s.resumeMu.Unlock()
}

// maybeResume runs on a reconnecting terminal right after the HELLO handshake.
// Each breakpoint for the node must be young enough and still match the queue
// cursor; anything else is dropped with a log line so an operator can tell why
// the track did not restart.
func (s *Server) maybeResume(e *endpoint) {
	for _, m := range s.takeResume(e.nodeID) {
		if age := time.Since(m.interruptedAt); age > flashResumeWindow {
			slog.Info("zat resume skipped: outage too long", "node", m.nodeID, "device_key", m.deviceKey,
				"track", m.trackID, "outage", age.Round(time.Second).String())
			continue
		}
		if !s.queueStillAt(m) {
			slog.Info("zat resume skipped: queue moved during outage", "node", m.nodeID,
				"device_key", m.deviceKey, "track", m.trackID)
			s.stopAbandonedResume(e, m)
			continue
		}
		if s.endpoint(e.nodeID) != e {
			continue // a newer connection superseded this one before we got here
		}
		go s.resumePlay(e, m)
	}
}

// stopAbandonedResume files a STOP when a breakpoint is abandoned on an
// endpoint that is already back online. The terminal parked its output for the
// resume (the T12 disconnect hold parks the PCM queue and the device for its
// whole window); the notice releases it on the spot instead of letting the
// stale hold idle on the DAC until the window expires. A live play on the
// endpoint means the user already re-commanded this terminal — a late STOP for
// the old breakpoint must not kill the new stream, so it is skipped.
func (s *Server) stopAbandonedResume(e *endpoint, m *resumeMark) {
	e.mu.Lock()
	live := e.play != nil
	e.mu.Unlock()
	if live {
		return
	}
	if err := e.control(zat.TypeStop, zat.Stop{}); err != nil {
		slog.Info("zat resume abandon stop failed", "node", m.nodeID,
			"device_key", m.deviceKey, "err", err)
	}
}

// queueStillAt reports whether the persisted cursor still describes the
// interrupted play: same track at the cursor, row untouched since the outage.
func (s *Server) queueStillAt(m *resumeMark) bool {
	s.qmu.Lock()
	row, err := s.loadQueue(m.deviceKey)
	s.qmu.Unlock()
	if err != nil {
		return false
	}
	if !m.hadQueue {
		return len(row.IDs) == 0
	}
	if row.UpdatedAt != m.queueUpdatedAt {
		return false
	}
	return row.Position >= 0 && row.Position < len(row.IDs) && row.IDs[row.Position] == m.trackID
}

// resumePlay re-issues the interrupted stream on the fresh endpoint. A
// breakpoint the terminal cannot seek back to (an ffmpeg-transcoded chain
// refuses non-rewindable targets) is handled inside the stream pump, which
// reopens the decoder from the track start; a play that fails outright
// retries once from the beginning so the session is not lost either.
func (s *Server) resumePlay(e *endpoint, m *resumeMark) {
	ctx := context.Background()
	if m.startMS > 0 {
		if _, err := s.startPlayResume(ctx, e.nodeID, m.trackID, m.deviceKey, m.startMS); err == nil {
			slog.Info("zat resumed after reconnect", "node", e.nodeID, "device_key", m.deviceKey,
				"track", m.trackID, "from_ms", m.startMS)
			return
		} else {
			slog.Info("zat resume at breakpoint failed, restarting track", "node", e.nodeID,
				"device_key", m.deviceKey, "track", m.trackID, "err", err)
		}
	}
	if _, err := s.StartPlayDevice(ctx, e.nodeID, m.trackID, m.deviceKey); err != nil {
		slog.Warn("zat resume from track start", "node", e.nodeID, "device_key", m.deviceKey,
			"track", m.trackID, "err", err)
		return
	}
	slog.Info("zat resumed after reconnect from track start", "node", e.nodeID,
		"device_key", m.deviceKey, "track", m.trackID)
}

// allowResumeFallback arms the stream pump's restart-from-zero path once: only
// the first pump of a resume play may fall back, and only one time.
func (ps *playState) allowResumeFallback() bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if !ps.resumeFallback {
		return false
	}
	ps.resumeFallback = false
	return true
}
