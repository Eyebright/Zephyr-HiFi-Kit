package zatserver

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"time"

	"hifihub/zat"
)

// clockSync manages UDP-based clock synchronization with agents.
// It sends PINGs, receives PONGs, computes RTT and offset, and maintains
// an EMA-filtered estimate for each endpoint.
type clockSync struct {
	mu            sync.Mutex
	conn          *net.UDPConn
	endpoints     map[string]*clockState // keyed by nodeID
	addrToNode    map[string]string      // UDP address → nodeID
	seq           uint32
	running       bool
	stopCh        chan struct{}
	sendClockSync func(nodeID string, offsetNs, rttNs int64) // callback to send CLOCK_SYNC frame
}

// clockState tracks the clock sync state for one endpoint.
type clockState struct {
	mu          sync.Mutex
	rttEMA      int64 // EMA of RTT in nanoseconds
	offsetEMA   int64 // EMA of offset in nanoseconds
	lastPingSeq uint32
	lastPingNs  int64     // server send time of last PING
	consecutive int       // consecutive successful syncs
	lastSync    time.Time // last successful sync
	udpAddr     *net.UDPAddr
}

// EMA alpha = 0.125 (1/8): converges in ~8 samples (~4s @500ms), filters jitter spikes.
const clockSyncAlpha = 8

// clockSyncRTTThreshold discards samples with RTT > 3× EMA or > 100ms.
const clockSyncRTTThreshold = 100 * time.Millisecond

func newClockSync() *clockSync {
	return &clockSync{
		endpoints:  make(map[string]*clockState),
		addrToNode: make(map[string]string),
		stopCh:     make(chan struct{}),
	}
}

// Listen binds the UDP listener for clock sync. Binding twice is a no-op: a
// second socket would only shadow the estimate the first one already feeds.
func (cs *clockSync) Listen(addr string) error {
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return err
	}
	cs.mu.Lock()
	bound := cs.conn != nil
	cs.mu.Unlock()
	if bound {
		return nil
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return err
	}
	cs.mu.Lock()
	cs.conn = conn
	cs.mu.Unlock()
	return nil
}

// Addr returns the bound UDP address, or "" when clock sync is not listening.
func (cs *clockSync) Addr() string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.conn == nil {
		return ""
	}
	return cs.conn.LocalAddr().String()
}

// Serve runs the clock sync loop: sends PINGs every 500ms and processes PONGs.
// With no bound socket there is nothing to send or receive, so it returns
// instead of keeping a worker alive that only burns a ticker.
func (cs *clockSync) Serve(ctx context.Context) {
	cs.mu.Lock()
	if cs.running {
		cs.mu.Unlock()
		return
	}
	if cs.conn == nil {
		cs.mu.Unlock()
		return
	}
	cs.running = true
	cs.mu.Unlock()

	defer func() {
		cs.mu.Lock()
		cs.running = false
		cs.mu.Unlock()
		if cs.conn != nil {
			_ = cs.conn.Close()
		}
	}()

	// PONG receiver goroutine
	go cs.receivePONGs(ctx)

	// PING sender loop
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-cs.stopCh:
			return
		case <-ticker.C:
			cs.sendPINGs()
		}
	}
}

// Stop signals the clock sync loop to stop.
func (cs *clockSync) Stop() {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.running {
		cs.running = false
		close(cs.stopCh)
	}
}

// Register adds or refreshes the UDP endpoint for a node. A terminal that
// reconnects opens a new socket, so an address change moves the target instead
// of being ignored: the old port would only ever time out.
func (cs *clockSync) Register(nodeID string, udpAddr *net.UDPAddr) {
	if udpAddr == nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	key := udpAddr.String()
	if state, ok := cs.endpoints[nodeID]; ok {
		if state.udpAddr != nil && state.udpAddr.String() == key {
			return
		}
		if state.udpAddr != nil {
			delete(cs.addrToNode, state.udpAddr.String())
		}
		state.udpAddr = udpAddr
		cs.addrToNode[key] = nodeID
		return
	}
	cs.endpoints[nodeID] = &clockState{udpAddr: udpAddr}
	cs.addrToNode[key] = nodeID
}

// Unregister drops an endpoint, but only the one the caller registered: on a
// reconnect the old session ends after the new one is already live, and an
// unguarded delete would leave that terminal unsynchronised until it dialed
// again.
func (cs *clockSync) Unregister(nodeID string, udpAddr *net.UDPAddr) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	state, ok := cs.endpoints[nodeID]
	if !ok {
		return
	}
	if state.udpAddr == nil {
		delete(cs.endpoints, nodeID)
		return
	}
	if udpAddr != nil && state.udpAddr.String() != udpAddr.String() {
		return
	}
	delete(cs.addrToNode, state.udpAddr.String())
	delete(cs.endpoints, nodeID)
}

// GetOffset returns the current estimated offset for an endpoint.
// Returns (offsetNs, rttNs, ok).
func (cs *clockSync) GetOffset(nodeID string) (int64, int64, bool) {
	cs.mu.Lock()
	state, ok := cs.endpoints[nodeID]
	cs.mu.Unlock()
	if !ok {
		return 0, 0, false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.consecutive == 0 {
		return 0, 0, false
	}
	return state.offsetEMA, state.rttEMA, true
}

func (cs *clockSync) sendPINGs() {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if cs.conn == nil {
		return
	}

	now := time.Now().UnixNano()
	for _, state := range cs.endpoints {
		if state.udpAddr == nil {
			continue
		}

		cs.seq++
		seq := cs.seq

		state.mu.Lock()
		state.lastPingSeq = seq
		state.lastPingNs = now
		state.mu.Unlock()

		pkt := zat.ClockSyncPing(seq, now)
		_, err := cs.conn.WriteToUDP(pkt, state.udpAddr)
		if err != nil {
			slog.Debug("clock sync send", "err", err)
		}
	}
}

func (cs *clockSync) receivePONGs(ctx context.Context) {
	buf := make([]byte, 1024)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		if cs.conn == nil {
			return
		}

		_ = cs.conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		n, addr, err := cs.conn.ReadFromUDP(buf)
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

		seq, serverSendNs, agentRecvNs, agentSendNs, err := zat.ParseClockSync(buf[:n])
		if err != nil {
			continue
		}

		serverRecvNs := time.Now().UnixNano()

		// Find the endpoint by UDP address
		cs.mu.Lock()
		nodeID, ok := cs.addrToNode[addr.String()]
		var state *clockState
		if ok {
			state = cs.endpoints[nodeID]
		}
		cs.mu.Unlock()

		if !ok || state == nil {
			continue
		}

		state.mu.Lock()
		// Verify this PONG matches our last PING
		if seq != state.lastPingSeq {
			state.mu.Unlock()
			continue
		}

		// Compute RTT and offset
		rtt := (serverRecvNs - serverSendNs) - (agentSendNs - agentRecvNs)
		offset := agentRecvNs - (serverSendNs + rtt/2)

		// Jitter spike rejection: discard if RTT > 3× EMA or > 100ms
		if state.consecutive > 0 {
			if rtt > 3*state.rttEMA || rtt > int64(clockSyncRTTThreshold) {
				state.mu.Unlock()
				continue
			}
		}

		// EMA update
		if state.consecutive == 0 {
			state.rttEMA = rtt
			state.offsetEMA = offset
		} else {
			state.rttEMA += (rtt - state.rttEMA) / clockSyncAlpha
			state.offsetEMA += (offset - state.offsetEMA) / clockSyncAlpha
		}
		state.consecutive++
		state.lastSync = time.Now()
		state.mu.Unlock()

		// Send the offset to the agent
		if cs.sendClockSync != nil {
			cs.sendClockSync(nodeID, state.offsetEMA, state.rttEMA)
		}
	}
}
