package zatserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/node"
	"hifihub/zat"
)

type fakeLocalSink struct {
	mu       sync.Mutex
	align    int
	pcm      []byte
	position uint64
	volume   int
	paused   bool
	resets   int
	closes   int
}

func (s *fakeLocalSink) Write(pcm []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closes > 0 {
		return localaudio.ErrStopped
	}
	s.pcm = append(s.pcm, pcm...)
	s.position += uint64(len(pcm) / s.align)
	return nil
}

func (s *fakeLocalSink) Pause() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = true
	return nil
}

func (s *fakeLocalSink) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = false
	return nil
}

func (s *fakeLocalSink) SetVolume(volume int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.volume = volume
}

func (s *fakeLocalSink) Position() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.position, nil
}

func (s *fakeLocalSink) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resets++
	s.position = 0
	s.paused = false
}

func (s *fakeLocalSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	return nil
}

func localFrame(t *testing.T, typ zat.Type, payload any) zat.Frame {
	t.Helper()
	f, err := zat.ControlFrame(typ, 1, payload)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestLocalOutputLifecycle(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID)
	if local == nil || local.local == nil {
		t.Fatal("local endpoint unavailable")
	}
	sink := &fakeLocalSink{align: 4}
	local.local.factory = func(o localaudio.Open) (localaudio.Sink, error) {
		if o.Format != zat.S16LE || o.Rate != 44100 || o.Channels != 2 || o.Volume != 35 {
			t.Fatalf("factory params = %s/%d/%d/%d", o.Format, o.Rate, o.Channels, o.Volume)
		}
		if o.Device != node.LocalDeviceHW {
			t.Fatalf("factory device = %q, want the machine default", o.Device)
		}
		return sink, nil
	}
	setup := zat.Setup{SessionID: "local-session", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: node.LocalDeviceHW}
	ack, releaseAck := local.registerSetupAck(setup.SessionID)
	defer releaseAck()
	if err := h.nodes.SetDeviceVolume(node.LocalNodeID, node.LocalDeviceHW, 35); err != nil {
		t.Fatal(err)
	}
	local.local.mu.Lock()
	local.local.volume = 35
	local.local.mu.Unlock()

	if err := local.local.writeFrame(localFrame(t, zat.TypeSetup, setup)); err != nil {
		t.Fatal(err)
	}
	if got := <-ack; !got.OK || got.SessionID != setup.SessionID || got.Opened.Format != zat.S16LE {
		t.Fatalf("setup ack = %+v", got)
	}
	pcm := rampPCM(100, 2, 2)
	if err := local.local.writeFrame(zat.AudioFrame(2, zat.AudioPayload{PCM: pcm})); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sink.pcm, pcm) {
		t.Fatal("local PCM was not written unchanged")
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypePlay, zat.Play{SessionID: setup.SessionID, StartPTS: 1000})); err != nil {
		t.Fatal(err)
	}
	if pos, err := local.local.position(); err != nil || pos != 1100 {
		t.Fatalf("position = %d, %v", pos, err)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypePause, zat.Pause{SessionID: setup.SessionID})); err != nil || !sink.paused {
		t.Fatalf("pause = %v, %v", sink.paused, err)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypeVolume, zat.Volume{SessionID: setup.SessionID, Volume: 150})); err != nil || sink.volume != 100 {
		t.Fatalf("volume = %d, %v", sink.volume, err)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypeSeek, zat.Seek{SessionID: setup.SessionID, PTS: 2000})); err != nil {
		t.Fatal(err)
	}
	if pos, _ := local.local.position(); pos != 2000 || sink.resets != 1 {
		t.Fatalf("seek position/resets = %d/%d", pos, sink.resets)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypeStop, zat.Stop{SessionID: "wrong"})); !errors.Is(err, localaudio.ErrStopped) {
		t.Fatalf("wrong session stop = %v", err)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypeSetDevice, zat.SetDevice{Device: "hw:9,9"})); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("unknown local device = %v", err)
	}
	if err := local.local.writeFrame(localFrame(t, zat.TypeStop, zat.Stop{SessionID: setup.SessionID})); err != nil {
		t.Fatal(err)
	}
	if sink.closes != 1 || sink.resets != 2 {
		t.Fatalf("stop reset/close = %d/%d", sink.resets, sink.closes)
	}
	if err := local.local.writeAudio(pcm); !errors.Is(err, localaudio.ErrStopped) {
		t.Fatalf("write after stop = %v", err)
	}
}

type bufferedLocalSink struct {
	fakeLocalSink
	fillMS  int
	starveN uint64
}

func (s *bufferedLocalSink) BufferMS() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fillMS
}

func (s *bufferedLocalSink) Underruns() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starveN
}

// TestLocalEndpointProjectsBufferStats pins the local leg of the underrun
// telemetry: the in-process endpoint never sees STATUS frames, so its fill
// level and starvation count must come from the sink itself and land in the
// same endpoint fields the web console reads. Sinks without the watcher and
// the idle gap both stay at zero.
func TestLocalEndpointProjectsBufferStats(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID)
	sink := &bufferedLocalSink{fakeLocalSink: fakeLocalSink{align: 4}, fillMS: 350, starveN: 2}
	local.local.factory = func(localaudio.Open) (localaudio.Sink, error) { return sink, nil }
	if err := local.local.setup(zat.Setup{SessionID: "stats-1", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: node.LocalDeviceHW}); err != nil {
		t.Fatal(err)
	}
	local.refreshLocalPosition()
	if ms, n := endpointBufferStats(local); ms != 350 || n != 2 {
		t.Fatalf("watched sink projects %d ms / %d underruns, want 350 / 2", ms, n)
	}

	local.local.stop()
	plain := &fakeLocalSink{align: 4}
	local.local.factory = func(localaudio.Open) (localaudio.Sink, error) { return plain, nil }
	if err := local.local.setup(zat.Setup{SessionID: "stats-2", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: node.LocalDeviceHW}); err != nil {
		t.Fatal(err)
	}
	local.refreshLocalPosition()
	if ms, n := endpointBufferStats(local); ms != 0 || n != 0 {
		t.Fatalf("a sink without the watcher projects %d ms / %d underruns, want zeros", ms, n)
	}

	local.local.stop()
	local.refreshLocalPosition()
	if ms, n := endpointBufferStats(local); ms != 0 || n != 0 {
		t.Fatalf("idle local output projects %d ms / %d underruns, want zeros", ms, n)
	}
}

func endpointBufferStats(e *endpoint) (int, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.bufferMS, e.underruns
}

type blockingLocalSink struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingLocalSink) Write([]byte) error {
	s.once.Do(func() { close(s.started) })
	<-s.release
	return localaudio.ErrStopped
}
func (*blockingLocalSink) Pause() error              { return nil }
func (*blockingLocalSink) Resume() error             { return nil }
func (*blockingLocalSink) SetVolume(int)             {}
func (*blockingLocalSink) Position() (uint64, error) { return 0, nil }
func (s *blockingLocalSink) Reset() {
	select {
	case <-s.release:
	default:
		close(s.release)
	}
}
func (*blockingLocalSink) Close() error { return nil }

func TestLocalStopUnblocksWrite(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID).local
	sink := &blockingLocalSink{started: make(chan struct{}), release: make(chan struct{})}
	local.factory = func(localaudio.Open) (localaudio.Sink, error) { return sink, nil }
	if err := local.setup(zat.Setup{SessionID: "blocked", Format: zat.S16LE, Rate: 44100, Channels: 2, ALSADevice: node.LocalDeviceHW}); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() { written <- local.writeAudio(make([]byte, 4)) }()
	<-sink.started
	stopped := make(chan struct{})
	go func() { local.stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not unblock local write")
	}
	if err := <-written; !errors.Is(err, localaudio.ErrStopped) {
		t.Fatalf("blocked write = %v", err)
	}
}

func TestLocalPlaybackRoundTripAndMQAGuard(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID).local
	sink := &fakeLocalSink{align: 4}
	local.factory = func(localaudio.Open) (localaudio.Sink, error) { return sink, nil }
	trackID, pcm := h.addWAVTrack(t, 4000)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET path=? WHERE id=?`, filepath.Join(t.TempDir(), "untrusted.wav"), trackID); err != nil {
		t.Fatal(err)
	}
	sessionID, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID)
	if err != nil || sessionID == "" {
		t.Fatalf("local StartPlay = %q, %v", sessionID, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := h.srv.Status(node.LocalNodeID)
		if !st.Playing && sink.closes > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !bytes.Equal(sink.pcm, pcm) {
		t.Fatalf("local round trip = %d bytes, want %d", len(sink.pcm), len(pcm))
	}
	if sink.closes != 1 {
		t.Fatalf("local sink closes = %d", sink.closes)
	}

	if _, err := h.st.DB.Exec(`UPDATE tracks SET mqa=1,mqa_checked=1 WHERE id=?`, trackID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.StartPlay(context.Background(), node.LocalNodeID, trackID); !errors.Is(err, ErrLocalBitPerfect) {
		t.Fatalf("local MQA = %v", err)
	}
}

func TestRemoteCannotImpersonateLocalNode(t *testing.T) {
	h := setupLocal(t)
	local := h.srv.endpoint(node.LocalNodeID)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := zat.WriteFrame(conn, localFrame(t, zat.TypeHello, zat.Hello{NodeID: node.LocalNodeID, SecretSHA256: hash("irrelevant")})); err != nil {
		t.Fatal(err)
	}
	fr, err := zat.ReadFrame(conn)
	if err != nil || fr.Type != zat.TypeError {
		t.Fatalf("reserved node hello = %v, %v", fr.Type, err)
	}
	var ze zat.Error
	if err := json.Unmarshal(fr.Payload, &ze); err != nil || ze.Code != zat.ErrAuthFailed {
		t.Fatalf("reserved node error = %+v, %v", ze, err)
	}
	if h.srv.endpoint(node.LocalNodeID) != local {
		t.Fatal("remote connection replaced local endpoint")
	}
}
