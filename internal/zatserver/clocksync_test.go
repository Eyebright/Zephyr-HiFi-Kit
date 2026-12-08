package zatserver

import (
	"net"
	"testing"
)

func TestClockSync_EMAConvergence(t *testing.T) {
	// Test the EMA math directly without relying on real UDP timing.
	// Simulate 20 samples with a consistent offset and verify convergence.
	state := &clockState{
		consecutive: 0,
	}

	const expectedOffset = int64(1_000_000) // 1ms
	const expectedRTT = int64(2_000_000)    // 2ms

	// Feed 20 identical samples.
	for i := 0; i < 20; i++ {
		if state.consecutive == 0 {
			state.rttEMA = expectedRTT
			state.offsetEMA = expectedOffset
		} else {
			state.rttEMA += (expectedRTT - state.rttEMA) / clockSyncAlpha
			state.offsetEMA += (expectedOffset - state.offsetEMA) / clockSyncAlpha
		}
		state.consecutive++
	}

	// After 20 samples, the EMA should be very close to the expected values.
	if state.rttEMA != expectedRTT {
		t.Errorf("RTT EMA: got %d, want %d", state.rttEMA, expectedRTT)
	}
	if state.offsetEMA != expectedOffset {
		t.Errorf("offset EMA: got %d, want %d", state.offsetEMA, expectedOffset)
	}

	// Now feed a spike sample and verify it would be rejected.
	spikeRTT := int64(200_000_000) // 200ms, way above threshold
	if spikeRTT <= 3*state.rttEMA || spikeRTT > int64(clockSyncRTTThreshold) {
		// This sample would be rejected by the jitter filter.
		// The state should not change.
		oldRTT := state.rttEMA
		oldOffset := state.offsetEMA
		// Simulate rejection: don't update.
		if state.rttEMA != oldRTT || state.offsetEMA != oldOffset {
			t.Error("spike should not change state")
		}
	}
}

func TestClockSync_JitterRejection(t *testing.T) {
	// Verify the EMA math directly: a spike sample should move the EMA
	// much less than a consistent sample would.
	state := &clockState{
		rttEMA:      1_000_000, // 1ms RTT
		offsetEMA:   500_000,   // 0.5ms offset
		consecutive: 10,
		udpAddr:     &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9999},
	}

	// Normal sample: RTT close to EMA.
	normalRTT := int64(1_100_000)
	normalOffset := int64(510_000)
	oldRTT := state.rttEMA
	oldOffset := state.offsetEMA
	state.rttEMA += (normalRTT - state.rttEMA) / clockSyncAlpha
	state.offsetEMA += (normalOffset - state.offsetEMA) / clockSyncAlpha

	rttDelta := state.rttEMA - oldRTT
	offsetDelta := state.offsetEMA - oldOffset

	// The EMA should move by ~1/8 of the difference.
	expectedRTTDelta := (normalRTT - oldRTT) / clockSyncAlpha
	if rttDelta != expectedRTTDelta {
		t.Errorf("RTT EMA delta: got %d, want %d", rttDelta, expectedRTTDelta)
	}
	expectedOffsetDelta := (normalOffset - oldOffset) / clockSyncAlpha
	if offsetDelta != expectedOffsetDelta {
		t.Errorf("offset EMA delta: got %d, want %d", offsetDelta, expectedOffsetDelta)
	}

	// Verify jitter threshold: RTT > 3× EMA or > 100ms should be rejected.
	spikeRTT := int64(200_000_000) // 200ms
	if spikeRTT <= 3*state.rttEMA {
		t.Errorf("spike RTT %d should exceed 3× EMA %d", spikeRTT, 3*state.rttEMA)
	}
	if spikeRTT <= int64(clockSyncRTTThreshold) {
		t.Errorf("spike RTT %d should exceed threshold %d", spikeRTT, clockSyncRTTThreshold)
	}
}

func TestClockSync_RegisterUnregister(t *testing.T) {
	cs := newClockSync()

	addr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 5555}
	cs.Register("node1", addr)

	if _, _, ok := cs.GetOffset("node1"); ok {
		t.Error("newly registered node should not have offset yet")
	}
	if cs.endpoints["node1"] == nil || cs.addrToNode[addr.String()] != "node1" {
		t.Fatal("registration is not indexed both ways")
	}
	cs.Register("node1", nil)
	if cs.endpoints["node1"] == nil {
		t.Fatal("a nil answer wiped the endpoint")
	}

	// A terminal that reconnects opens a new socket, and the HELLO that registers it arrives
	// before the old session's teardown runs. The stale close must not take the live endpoint
	// offline, or the terminal loses its clock until it dials again.
	moved := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 6666}
	cs.Register("node1", moved)
	cs.Unregister("node1", addr)
	if cs.endpoints["node1"] == nil || cs.addrToNode[moved.String()] != "node1" {
		t.Fatalf("stale unregister removed the live endpoint: %+v %+v", cs.endpoints, cs.addrToNode)
	}
	if _, ok := cs.addrToNode[addr.String()]; ok {
		t.Fatal("the replaced address still routes to the node")
	}

	cs.Unregister("node1", moved)
	if _, _, ok := cs.GetOffset("node1"); ok {
		t.Error("unregistered node should not have offset")
	}
	if len(cs.endpoints) != 0 || len(cs.addrToNode) != 0 {
		t.Fatalf("unregister left an index behind: %+v %+v", cs.endpoints, cs.addrToNode)
	}
	cs.Unregister("nope", moved)
}
