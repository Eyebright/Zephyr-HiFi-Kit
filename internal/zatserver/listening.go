package zatserver

import (
	"database/sql"
	"log/slog"
	"slices"
	"sync"
	"time"

	"hifihub/server/internal/metrics"
	"hifihub/zat"
)

// markFirstBuffered observes the terminal's first STATUS with BufferMS>0 for
// this session and commits the play's start-of-play stage timings (T8).
func (ps *playState) markFirstBuffered() {
	if ps == nil || ps.latency == nil {
		return
	}
	ps.latency.Mark(metrics.PlayStageBuffer)
	ps.latency.Commit()
}

func (e *endpoint) acceptStatus(st zat.Status, now time.Time) {
	e.mu.Lock()
	e.alsaDevice, e.prefDevice, e.underruns = st.ALSADevice, st.PrefDevice, st.Underruns
	ps := e.play
	valid := ps != nil && st.SessionID == ps.sessionID && ps.ctx.Err() == nil
	previous := e.caps
	if st.Caps != nil {
		e.caps = *st.Caps
	} else {
		if st.ALSADevices != nil {
			e.caps.ALSADevices = st.ALSADevices
		}
		if st.ALSADeviceInfo != nil {
			e.caps.ALSADeviceInfo = st.ALSADeviceInfo
		}
	}
	devicesChanged := !slices.Equal(previous.ALSADevices, e.caps.ALSADevices) ||
		!slices.Equal(previous.ALSADeviceInfo, e.caps.ALSADeviceInfo)
	capsChanged := !sameCaps(previous, e.caps)
	var reportedHWs []string
	var reportedInfo []zat.ALSADevice
	if devicesChanged {
		reportedHWs = slices.Clone(e.caps.ALSADevices)
		reportedInfo = slices.Clone(e.caps.ALSADeviceInfo)
	}
	if valid {
		e.pts = st.PTS
		// The stage split wins when the terminal publishes it; an older sink only
		// knows one number, and BufferTotalMS falls back to it.
		e.queueMS, e.hwMS = max(st.QueueMS, 0), max(st.HwMS, 0)
		e.bufferMS, e.lastStatus, e.sentSince = st.BufferTotalMS(), now, 0
		// A STATUS report is a measurement, even when the terminal is idle at zero.
		e.bufferKnown = true
		e.clockPPM = st.ClockPPM
		// A fresh report replaces the estimate the gate was flapping on, so the
		// next frame decides on current data instead of a stale blocked verdict.
		e.paceBlocked = false
		if st.OutputRate > 0 {
			e.outputRate = st.OutputRate
		}
		e.setStateLocked(zat.State(st.State))
	}
	// T8: the first STATUS that reports a non-empty terminal buffer closes the
	// start-of-play timeline. Mark is first-write-wins and Commit idempotent, so
	// later reports are free no-ops once the sample exists.
	if valid && e.bufferMS > 0 {
		ps.markFirstBuffered()
	}
	e.mu.Unlock()
	if devicesChanged {
		reported := make(map[string]string, len(reportedHWs))
		for _, d := range reportedInfo {
			reported[d.HW] = d.Name
		}
		for _, hw := range reportedHWs {
			if _, ok := reported[hw]; !ok {
				reported[hw] = ""
			}
		}
		if err := e.srv.nodes.SyncDevices(e.nodeID, reported); err != nil {
			slog.Warn("zat sync devices", "node", e.nodeID, "err", err)
		}
	}
	if capsChanged {
		// Removed hardware retains its settings row but still invalidates live inventory.
		e.srv.nodes.NotifyChanges()
	}
	if valid {
		if err := ps.listening.observe(e.srv.db, st, now); err != nil {
			slog.Warn("zat record listening", "node", e.nodeID, "err", err)
		}
	}
}

// Omitted and empty capability lists are equivalent; playback progress is excluded.
func sameCaps(a, b zat.Caps) bool {
	return a.MaxChannels == b.MaxChannels && a.MQA == b.MQA && a.DoP == b.DoP && a.TLS == b.TLS &&
		slices.Equal(a.Codecs, b.Codecs) && slices.Equal(a.Formats, b.Formats) &&
		slices.Equal(a.Rates, b.Rates) && slices.Equal(a.Power, b.Power) &&
		slices.Equal(a.ALSADevices, b.ALSADevices) && slices.Equal(a.ALSADeviceInfo, b.ALSADeviceInfo)
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type listeningClock struct {
	mu        sync.Mutex
	historyID string
	rate      int
	enabled   bool
	lastAt    time.Time
	lastPTS   uint64
	playing   bool
	creditMS  int64
	pendingMS int64
}

func (c *listeningClock) start(id string, rate int, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.historyID, c.rate, c.enabled = id, rate, true
	c.lastAt, c.lastPTS, c.playing = now, 0, true
}

func (c *listeningClock) gate(enabled bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enabled = enabled
	c.lastAt = time.Time{}
	c.playing = false
	c.creditMS, c.pendingMS = 0, 0
}

func (c *listeningClock) observe(db *sql.DB, st zat.Status, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled || c.historyID == "" || c.rate <= 0 {
		return nil
	}
	at, pts, playing := c.lastAt, c.lastPTS, c.playing
	c.lastAt, c.lastPTS, c.playing = now, st.PTS, st.State == string(zat.StatePlaying)
	elapsed := now.Sub(at)
	if at.IsZero() || !playing || elapsed <= 0 || elapsed > 5*time.Second || st.PTS <= pts {
		c.creditMS, c.pendingMS = 0, 0
		return nil
	}
	if st.State != string(zat.StatePlaying) && st.State != string(zat.StateStopped) && st.State != string(zat.StatePaused) {
		c.creditMS, c.pendingMS = 0, 0
		return nil
	}
	// Reports can be jittery, but discontinuities and unobserved gaps are not listening.
	delta := st.PTS - pts
	maxSamples := uint64(elapsed+250*time.Millisecond) * uint64(c.rate) / uint64(time.Second)
	if delta > maxSamples {
		c.creditMS, c.pendingMS = 0, 0
		return nil
	}
	// Carry chunk/report quantization across ticks, bounded by both samples and wall time.
	c.creditMS += elapsed.Milliseconds()
	c.pendingMS += int64(delta) * 1000 / int64(c.rate)
	ms := min(c.pendingMS, c.creditMS)
	c.pendingMS -= ms
	c.creditMS -= ms
	if ms <= 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	from := now.Add(-time.Duration(ms) * time.Millisecond)
	for from.Before(now) {
		day := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, from.Location())
		end := day.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		part := end.Sub(from).Milliseconds()
		if part > 0 {
			_, err = tx.Exec(`INSERT INTO listen_daily(history_id,day,listen_ms,last_played_at) VALUES(?,?,?,?)
				ON CONFLICT(history_id,day) DO UPDATE SET listen_ms=listen_ms+excluded.listen_ms,
				last_played_at=MAX(last_played_at,excluded.last_played_at)`, c.historyID, day.Unix(), part, end.Unix())
			if err != nil {
				return err
			}
		}
		from = end
	}
	return tx.Commit()
}
