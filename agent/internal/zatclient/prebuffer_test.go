package zatclient

import (
	"sync/atomic"
	"testing"
	"time"

	"hifihub/agent/internal/player"
	"hifihub/zat"
)

// stagePlayer holds the render loop inside its first Write and publishes a
// device-side backlog, so a test can watch both halves of the water level.
type stagePlayer struct {
	*testPlayer
	delay atomic.Int64
	gate  chan struct{}
}

func (p *stagePlayer) Write(pcmbuf []byte) error {
	<-p.gate
	return p.testPlayer.Write(pcmbuf)
}

func (p *stagePlayer) DelayMS() int { return int(p.delay.Load()) }

// nextStatus reads frames off the source side until a STATUS satisfies want.
// The fake source sets a 5s deadline at accept, so it is pushed back per read.
func nextStatus(t *testing.T, src *fakeSource, want func(zat.Status) bool) zat.Status {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		_ = src.conn.SetReadDeadline(deadline)
		fr, err := zat.ReadFrame(src.conn)
		if err != nil {
			t.Fatalf("source read: %v", err)
		}
		if fr.Header.Type != zat.TypeStatus {
			continue
		}
		var st zat.Status
		if err := zat.UnmarshalPayload(fr.Payload, &st); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		if want(st) {
			return st
		}
	}
	t.Fatal("no matching STATUS frame arrived")
	return zat.Status{}
}

// TestStatusSplitsQueueAndHardware proves the terminal reports its in-flight
// audio as two stages (T6-1): what the source has pushed and not yet rendered,
// plus what the device accepted, against one legacy total.
func TestStatusSplitsQueueAndHardware(t *testing.T) {
	tp := &testPlayer{}
	sp := &stagePlayer{testPlayer: tp, gate: make(chan struct{})}
	sp.delay.Store(120)
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), tp)
	c.WithPlayerFactory(func() player.Player { return sp })
	done := runClient(c)
	src.accept()
	src.read() // HELLO
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1",
		Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read() // SETUP_ACK
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	// 8820 frames = 35280 bytes at 176 B/ms ≈ 200 ms, all stuck behind the gate.
	src.sendAudio(0, rampPCM(4410, 2, 2))
	src.sendAudio(4410, rampPCM(4410, 2, 2))
	st := nextStatus(t, src, func(s zat.Status) bool { return s.HwMS == 120 && s.QueueMS >= 180 })
	if st.QueueMS > 220 {
		t.Fatalf("queue stage off the software backlog: %d want ~200", st.QueueMS)
	}
	if st.BufferMS != st.QueueMS+st.HwMS {
		t.Fatalf("legacy total does not carry the split: %+v", st)
	}
	close(sp.gate)
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

// TestPrebufferGatesFirstWrite proves PLAY does not reach the device until the
// queue holds the negotiated prebuffer, then starts on its own (T6-3).
func TestPrebufferGatesFirstWrite(t *testing.T) {
	tp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), tp)
	done := runClient(c)
	src.accept()
	src.read()
	// 200 ms at 44.1 kHz stereo S16LE is 35280 bytes.
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 200})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1",
		Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)

	src.sendAudio(0, rampPCM(4000, 2, 2))    // 16000 B
	src.sendAudio(4000, rampPCM(4000, 2, 2)) // 32000 B, still 3280 B short
	// The queue must be visible to the source while nothing reaches the device.
	st := nextStatus(t, src, func(s zat.Status) bool { return s.QueueMS >= 150 })
	if st.QueueMS < 150 || st.QueueMS > 220 {
		t.Fatalf("gated queue not visible to the source: %+v", st)
	}
	if st.BufferMS != st.QueueMS {
		t.Fatalf("unmeasured hardware stage leaked into the total: %+v", st)
	}
	if _, writes, _, _ := tp.snapshot(); writes != 0 {
		t.Fatalf("device wrote below the prebuffer target: writes=%d", writes)
	}

	src.sendAudio(8000, rampPCM(1000, 2, 2)) // crosses the target
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := tp.snapshot(); writes == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, writes, _, _ := tp.snapshot(); writes != 3 {
		t.Fatalf("prebuffer never released the queue: writes=%d want 3", writes)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}

// TestSetupPrebufferOverridesShortTrack checks the per-stream tuning: a track
// shorter than the HELLO_ACK target must still start, and SETUP's own value wins.
func TestSetupPrebufferOverridesShortTrack(t *testing.T) {
	tp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), tp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 1000})
	// 2000 samples is 45 ms of audio, far below the 1000 ms the source asked for.
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1",
		Format: zat.S16LE, Rate: 44100, Channels: 2, PrebufferMS: 20,
		ALSADevice: "default", TotalSamples: 2000})
	src.read()
	src.send(zat.TypePlay, zat.Play{SessionID: "s-1"})
	waitPlaying(t, c, true)
	src.sendAudio(0, rampPCM(2000, 2, 2))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, writes, _, _ := tp.snapshot(); writes > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, writes, _, _ := tp.snapshot(); writes == 0 {
		t.Fatal("short track never started: SETUP prebuffer not applied")
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}
