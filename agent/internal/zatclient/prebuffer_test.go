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

// TestPCMQueueChunksForBoundsTheWidening pins the sizing rule: a source that
// advertises no ceiling (older server) or a stream without byte accounting keeps
// the historic eight slots; a deep cloud ceiling grows the queue to its byte
// budget at the assumed chunk granularity; the cap protects small endpoints.
func TestPCMQueueChunksForBoundsTheWidening(t *testing.T) {
	if got := pcmQueueChunksFor(0, 264); got != pcmQueueChunks {
		t.Errorf("no ceiling = %d, want %d", got, pcmQueueChunks)
	}
	if got := pcmQueueChunksFor(1400, 0); got != pcmQueueChunks {
		t.Errorf("no byte rate = %d, want %d", got, pcmQueueChunks)
	}
	// 400 ms at 264 B/ms = 105600 B, seven assumed chunks: below the floor.
	if got := pcmQueueChunksFor(400, 264); got != pcmQueueChunks {
		t.Errorf("shallow ceiling = %d, want the floor %d", got, pcmQueueChunks)
	}
	// 4000 ms at 264 B/ms = 1056000 B -> 65 slots of 16 KiB.
	if got := pcmQueueChunksFor(4000, 264); got != 65 {
		t.Errorf("deep cloud ceiling = %d, want 65", got)
	}
	// 4000 ms at 3072 B/ms (32-bit 384 kHz) would want 750 slots: cap holds.
	if got := pcmQueueChunksFor(4000, 3072); got != pcmQueueChunksMax {
		t.Errorf("extreme ceiling = %d, want the cap %d", got, pcmQueueChunksMax)
	}
}

// TestBufferCeilWidensPCMQueue proves the wire half: a SETUP advertising a deep
// pacing ceiling must leave the live queue able to hold that much audio, or the
// cloud prebuffer target is unreachable and the terminal starves on the first
// throttle dip.
func TestBufferCeilWidensPCMQueue(t *testing.T) {
	tp := &testPlayer{}
	src := newFakeSource(t)
	defer src.close()
	c := newTestClient(src.addr(), tp)
	done := runClient(c)
	src.accept()
	src.read()
	src.send(zat.TypeHelloAck, zat.HelloAck{PrebufferMS: 0})
	// S24LE stereo 44.1 kHz: 6 bytes/frame, bytesPerMS truncates to 264. A 4000 ms
	// ceiling needs 1056000 B / 16 KiB = 65 slots, far past the default eight.
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-1", TrackID: "trk-1",
		Format: zat.S24LE, Rate: 44100, Channels: 2, PrebufferMS: 2200,
		BufferCeilMS: 4000, ALSADevice: "default"})
	src.read() // SETUP_ACK arrives after handleSetup published the swap
	s := c.session()
	if s == nil {
		t.Fatal("no live session after SETUP")
	}
	if got := cap(s.queueChan()); got != 65 {
		t.Fatalf("queue capacity = %d, want 65", got)
	}
	// A later shallow SETUP (a LAN track on the same session) must not shrink the
	// queue out from under buffered audio; growth is one-way per session.
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-1"})
	src.send(zat.TypeSetup, zat.Setup{SessionID: "s-2", TrackID: "trk-2",
		Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: "default"})
	src.read()
	if got := cap(c.session().queueChan()); got != 65 {
		t.Fatalf("queue shrank on a default-ceiling SETUP: %d", got)
	}
	src.send(zat.TypeStop, zat.Stop{SessionID: "s-2"})
	src.close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("client hung")
	}
}
