package zatclient

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"hifihub/zat"
)

func TestAgentClockSync_ListenAndPort(t *testing.T) {
	acs := newAgentClockSync()
	if err := acs.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer acs.Stop()

	port := acs.Port()
	if port <= 0 {
		t.Fatalf("expected positive port, got %d", port)
	}
}

func TestAgentClockSync_SetOffset(t *testing.T) {
	acs := newAgentClockSync()
	if acs.Offset() != 0 {
		t.Fatalf("initial offset should be 0, got %d", acs.Offset())
	}
	acs.SetOffset(12345678)
	if acs.Offset() != 12345678 {
		t.Fatalf("expected 12345678, got %d", acs.Offset())
	}
}

func TestAgentClockSync_RespondsToPing(t *testing.T) {
	acs := newAgentClockSync()
	if err := acs.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go acs.Serve(ctx)

	// Resolve the agent's UDP address.
	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:"+itoa(acs.Port()))
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	// Open a UDP socket to send a PING.
	conn, err := net.DialUDP("udp", nil, addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	serverSendNs := time.Now().UnixNano()
	ping := zat.ClockSyncPing(42, serverSendNs)
	if _, err := conn.Write(ping); err != nil {
		t.Fatalf("write ping: %v", err)
	}

	// Read the PONG response.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if n != zat.ClockSyncPacketSize {
		t.Fatalf("pong size: got %d, want %d", n, zat.ClockSyncPacketSize)
	}

	seq, gotServerSend, agentRecv, agentSend, err := zat.ParseClockSync(buf[:n])
	if err != nil {
		t.Fatalf("parse pong: %v", err)
	}
	if seq != 42 {
		t.Errorf("seq: got %d, want 42", seq)
	}
	if gotServerSend != serverSendNs {
		t.Errorf("serverSendNs: got %d, want %d", gotServerSend, serverSendNs)
	}
	if agentRecv == 0 {
		t.Error("agentRecvNs should be non-zero")
	}
	if agentSend == 0 {
		t.Error("agentSendNs should be non-zero")
	}
	if agentSend < agentRecv {
		t.Errorf("agentSendNs (%d) should be >= agentRecvNs (%d)", agentSend, agentRecv)
	}

	cancel()
}

func TestAgentClockSync_DriftTracking(t *testing.T) {
	acs := newAgentClockSync()

	// First offset update establishes baseline.
	acs.SetOffset(1_000_000) // 1ms
	if acs.DriftPPM() != 0 {
		t.Errorf("initial drift should be 0, got %d", acs.DriftPPM())
	}

	// Wait 1+ second and update with a higher offset (agent clock running slow).
	time.Sleep(1100 * time.Millisecond)
	acs.SetOffset(2_000_000) // 2ms, offset increased by 1ms in ~1.1s
	// Drift should be positive (agent slow).
	// Expected: (1ms / 1.1s) * 1e6 ≈ 909 PPM.
	if acs.DriftPPM() <= 0 {
		t.Errorf("expected positive drift, got %d", acs.DriftPPM())
	}

	// Wait and update with lower offset (agent clock running fast).
	time.Sleep(1100 * time.Millisecond)
	acs.SetOffset(1_000_000) // back to 1ms
	// Drift should now be negative.
	if acs.DriftPPM() >= 0 {
		t.Errorf("expected negative drift, got %d", acs.DriftPPM())
	}
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}
