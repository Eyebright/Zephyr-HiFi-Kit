// Local sleep timers (T15). The server owns sleep timers too
// (playback_sleep_timer), but the Linux terminal console must be able to put
// itself to sleep on its own: a locally armed deadline is authoritative — it
// overrides the server timer for the same device_key and fires even while the
// management server is unreachable.

package core

import (
	"context"
	"errors"
	"log"
	"time"

	"hifihub/agent/internal/ui"
)

const (
	sleepMaxMinutes = 1440
	sleepAPITimeout = 5 * time.Second
)

// ErrSleepMinutes mirrors the server-side validation message range.
var ErrSleepMinutes = errors.New("定时时长需为 1..1440 分钟")

// SetSleepTimer arms (or replaces) the local sleep deadline for the device that
// is playing now. Timers are keyed by the same device_key the server uses, so
// repeated taps on one output deduplicate onto one deadline instead of stacking.
// Arming locally cancels the server-side timer best-effort: "local overrides
// server" must not leave a competing deadline behind. When the server cannot be
// reached the local timer still runs.
func (c *Core) SetSleepTimer(ctx context.Context, minutes int) (int64, error) {
	if minutes < 1 || minutes > sleepMaxMinutes {
		return 0, ErrSleepMinutes
	}
	key := c.sleepKey(ctx)
	stopAt := time.Now().Add(time.Duration(minutes) * time.Minute).Unix()
	c.sleepMu.Lock()
	if c.sleepTimers == nil {
		c.sleepTimers = make(map[string]*time.Timer, 2)
	}
	if old := c.sleepTimers[key]; old != nil {
		old.Stop()
	}
	c.sleepStop[key] = stopAt
	c.sleepTimers[key] = time.AfterFunc(time.Duration(minutes)*time.Minute, func() {
		c.fireSleep(key)
	})
	c.sleepMu.Unlock()
	log.Printf("agent local sleep timer armed device_key=%q stop_at=%d", key, stopAt)
	c.clearServerSleep(key)
	return stopAt, nil
}

// fireSleep stops local playback at the deadline and forgets the timer. A dead
// session still consumes the deadline: the entry is cleared either way. A late
// duplicate fire (cancel/re-arm raced the AfterFunc) finds no entry and must not
// stop playback again.
func (c *Core) fireSleep(key string) {
	c.sleepMu.Lock()
	_, armed := c.sleepStop[key]
	delete(c.sleepStop, key)
	delete(c.sleepTimers, key)
	c.sleepMu.Unlock()
	if !armed {
		return
	}
	log.Printf("agent local sleep timer fired device_key=%q", key)
	if err := c.sleepStopFn(); err != nil {
		log.Printf("agent local sleep stop failed: %v", err)
	}
}

// CancelSleep removes the local timer for the playing device and best-effort
// clears the server-side one too, so a cancel from the terminal is final on
// both sides.
func (c *Core) CancelSleep(ctx context.Context) error {
	key := c.sleepKey(ctx)
	c.sleepMu.Lock()
	if t := c.sleepTimers[key]; t != nil {
		t.Stop()
	}
	delete(c.sleepStop, key)
	delete(c.sleepTimers, key)
	c.sleepMu.Unlock()
	c.clearServerSleep(key)
	return nil
}

// clearServerSleep is the override half of the local-vs-server semantics. It
// runs detached so an unreachable server never delays the local action.
func (c *Core) clearServerSleep(key string) {
	st := c.st.Snapshot()
	if !st.Registered {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sleepAPITimeout)
		defer cancel()
		if err := c.client.CancelSleepDevice(ctx, st.NodeID, key); err != nil {
			log.Printf("agent sleep: server timer not cleared: %v", err)
		}
	}()
}

// sleepKey is the dedup key for timers: the output playing now, same shape as
// the server's device_key. An unregistered/unknown output groups under "".
func (c *Core) sleepKey(ctx context.Context) string {
	return c.playbackDeviceKey(ctx)
}

// SleepState reports the effective deadline: the local timer wins over the
// server's when both exist, and either alone shows through.
func (c *Core) SleepState(ctx context.Context) ui.SleepState {
	key := c.sleepKey(ctx)
	c.sleepMu.Lock()
	local := c.sleepStop[key]
	c.sleepMu.Unlock()
	server := int64(0)
	st := c.st.Snapshot()
	if st.Registered {
		if ps, err := c.client.PlayStatus(ctx, st.NodeID); err == nil {
			server = ps.SleepStopAt
		}
	}
	effective := local
	source := "local"
	if effective == 0 {
		effective, source = server, "server"
	}
	if effective == 0 {
		source = ""
	}
	return ui.SleepState{LocalStopAt: local, ServerStopAt: server, StopAt: effective, Source: source}
}
