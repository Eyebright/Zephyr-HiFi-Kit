package zatclient

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"time"

	"hifihub/zat"
)

// agentClockSync manages the agent-side UDP socket for clock synchronization.
// It receives PINGs from the server and sends PONGs with timestamps.
type agentClockSync struct {
	mu         sync.Mutex
	conn       *net.UDPConn
	port       int
	running    bool
	stopCh     chan struct{}
	offsetNs   int64     // last received offset from server
	lastUpdate time.Time // when offset was last updated
	driftPPM   int       // estimated drift in parts per million
}

func newAgentClockSync() *agentClockSync {
	return &agentClockSync{
		stopCh: make(chan struct{}),
	}
}

// Listen binds the UDP socket for clock sync.
func (acs *agentClockSync) Listen() error {
	addr, err := net.ResolveUDPAddr("udp", "0.0.0.0:0")
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	acs.conn = conn
	acs.port = conn.LocalAddr().(*net.UDPAddr).Port
	return nil
}

// Port returns the bound UDP port.
func (acs *agentClockSync) Port() int {
	acs.mu.Lock()
	defer acs.mu.Unlock()
	return acs.port
}

// Offset returns the last received clock offset from the server.
func (acs *agentClockSync) Offset() int64 {
	acs.mu.Lock()
	defer acs.mu.Unlock()
	return acs.offsetNs
}

// SetOffset updates the clock offset (called when CLOCK_SYNC frame is received).
// It also estimates clock drift by tracking how the offset changes over time.
func (acs *agentClockSync) SetOffset(offsetNs int64) {
	acs.mu.Lock()
	defer acs.mu.Unlock()

	now := time.Now()
	if !acs.lastUpdate.IsZero() && acs.lastUpdate.Before(now) {
		elapsed := now.Sub(acs.lastUpdate)
		if elapsed >= 1*time.Second {
			// Compute drift: change in offset over elapsed time.
			// Positive drift means agent clock is running slow (offset increasing).
			deltaOffset := offsetNs - acs.offsetNs
			// driftPPM = (deltaOffset / elapsed) * 1e6
			// Guard against division by zero and overflow.
			elapsedNs := elapsed.Nanoseconds()
			if elapsedNs > 0 {
				acs.driftPPM = int((deltaOffset * 1e6) / elapsedNs)
				// Clamp to reasonable range (-1000 to +1000 PPM).
				if acs.driftPPM > 1000 {
					acs.driftPPM = 1000
				} else if acs.driftPPM < -1000 {
					acs.driftPPM = -1000
				}
			}
		}
	}

	acs.offsetNs = offsetNs
	acs.lastUpdate = now
}

// DriftPPM returns the estimated clock drift in parts per million.
// Positive means agent clock is running slow relative to server.
func (acs *agentClockSync) DriftPPM() int {
	acs.mu.Lock()
	defer acs.mu.Unlock()
	return acs.driftPPM
}

// Serve runs the PONG sender loop.
func (acs *agentClockSync) Serve(ctx context.Context) {
	acs.mu.Lock()
	if acs.running {
		acs.mu.Unlock()
		return
	}
	acs.running = true
	acs.mu.Unlock()

	defer func() {
		acs.mu.Lock()
		acs.running = false
		acs.mu.Unlock()
		if acs.conn != nil {
			_ = acs.conn.Close()
		}
	}()

	buf := make([]byte, 1024)
	for {
		select {
		case <-ctx.Done():
			return
		case <-acs.stopCh:
			return
		default:
		}

		if acs.conn == nil {
			return
		}

		_ = acs.conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, addr, err := acs.conn.ReadFromUDP(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			slog.Debug("clock sync read", "err", err)
			return
		}

		if n != zat.ClockSyncPacketSize {
			continue
		}

		seq, serverSendNs, _, _, err := zat.ParseClockSync(buf[:n])
		if err != nil {
			continue
		}

		agentRecvNs := time.Now().UnixNano()
		agentSendNs := time.Now().UnixNano()

		pong := zat.ClockSyncPong(seq, serverSendNs, agentRecvNs, agentSendNs)
		_, err = acs.conn.WriteToUDP(pong, addr)
		if err != nil {
			slog.Debug("clock sync send", "err", err)
		}
	}
}

// Stop signals the clock sync loop to stop.
func (acs *agentClockSync) Stop() {
	acs.mu.Lock()
	defer acs.mu.Unlock()
	if acs.running {
		acs.running = false
		close(acs.stopCh)
	}
}
