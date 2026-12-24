package zatserver

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/server/internal/localaudio"
	"hifihub/server/internal/mount"
	"hifihub/server/internal/node"
	"hifihub/server/internal/store"
	"hifihub/zat"
)

type noopRunner struct{}

func (noopRunner) Run(context.Context, string, ...string) (string, error) { return "", nil }

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

type harness struct {
	srv   *Server
	nodes *node.Service
	lib   *library.Service
	st    *store.Store
}

func setup(t *testing.T) *harness {
	t.Helper()
	return setupServer(t, false)
}

func setupLocal(t *testing.T) *harness {
	t.Helper()
	return setupServer(t, true)
}

func setupServer(t *testing.T, localAvailable bool) *harness {
	t.Helper()
	// The server machine's own outputs come from enumeration, which on a test
	// host is whatever audio that box happens to have. Stub it so local-device
	// assertions mean the same thing everywhere.
	stubLocalDevices(t, []localaudio.Device{{ID: "hw:0,0", Name: "测试声卡"}, {ID: "hw:1,0", Name: "USB DAC"}}, "")
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	nodes := node.New(st, 45*time.Second)
	lib := library.New(st, mount.NewManager(noopRunner{}, t.TempDir()), "/mnt/zephyr", "")
	var srv *Server
	if localAvailable {
		srv = newServer("127.0.0.1:0", nodes, lib, st, nil, true)
	} else {
		srv = New("127.0.0.1:0", nodes, lib, st)
	}
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.Serve(ctx)
	}()
	t.Cleanup(func() { cancel(); srv.Close(); <-served; st.Close() })
	return &harness{srv: srv, nodes: nodes, lib: lib, st: st}
}

// Keep the enumeration function stable while Serve's worker is running. Tests
// can replace the fixture concurrently with a background hotplug check.
var localDeviceFixture = struct {
	sync.RWMutex
	enumerate func() ([]localaudio.Device, string)
}{enumerate: localDevices}

func init() {
	localDevices = func() ([]localaudio.Device, string) {
		localDeviceFixture.RLock()
		defer localDeviceFixture.RUnlock()
		return localDeviceFixture.enumerate()
	}
}

func stubLocalDevices(t *testing.T, list []localaudio.Device, detail string) {
	t.Helper()
	localDeviceFixture.Lock()
	original := localDeviceFixture.enumerate
	localDeviceFixture.enumerate = func() ([]localaudio.Device, string) {
		return append([]localaudio.Device(nil), list...), detail
	}
	localDeviceFixture.Unlock()
	t.Cleanup(func() {
		localDeviceFixture.Lock()
		localDeviceFixture.enumerate = original
		localDeviceFixture.Unlock()
	})
}

func assertInventoryRevision(t *testing.T, nodes *node.Service, changed bool, update func()) {
	t.Helper()
	before, next := nodes.Changes()
	update()
	after, _ := nodes.Changes()
	if (after != before) != changed {
		t.Fatalf("inventory revision %d -> %d, want changed=%v", before, after, changed)
	}
	select {
	case <-next:
		if !changed {
			t.Fatal("unchanged inventory woke subscribers")
		}
	default:
		if changed {
			t.Fatal("inventory change did not wake subscribers")
		}
	}
}

func (h *harness) register(t *testing.T, alias string, authorized bool) (nodeID, secret string) {
	t.Helper()
	tok, _, err := h.nodes.IssueToken(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n, sec, err := h.nodes.Register(node.RegisterRequest{Token: tok, Alias: alias, Arch: "arm64"}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if authorized {
		if err := h.nodes.SetAuthorized(n.NodeID, true); err != nil {
			t.Fatal(err)
		}
	}
	return n.NodeID, sec
}

func TestConnectionInventoryRevisions(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "connection-revisions", true)
	connect := func() <-chan struct{} {
		t.Helper()
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.srv.handleConn(context.Background(), server)
		}()
		t.Cleanup(func() { client.Close(); <-done })
		_ = client.SetDeadline(time.Now().Add(3 * time.Second))
		if err := zat.WriteFrame(client, helloPayload(nodeID, secret)); err != nil {
			t.Fatal(err)
		}
		wantFrame(t, client, zat.TypeHelloAck)
		return done
	}
	var oldDone <-chan struct{}
	assertInventoryRevision(t, h.nodes, true, func() { oldDone = connect() })
	old := h.srv.endpoint(nodeID)
	assertInventoryRevision(t, h.nodes, true, func() { connect() })
	current := h.srv.endpoint(nodeID)
	if old == current || current == nil {
		t.Fatal("new connection did not replace the old endpoint")
	}
	select {
	case <-oldDone:
	case <-time.After(3 * time.Second):
		t.Fatal("replaced connection did not exit")
	}
	if err := h.nodes.SetPlaying(nodeID, true, "zat", 0); err != nil {
		t.Fatal(err)
	}
	assertInventoryRevision(t, h.nodes, false, func() { h.srv.unregister(old) })
	n, err := h.nodes.Get(nodeID)
	if err != nil || !n.Playing || h.srv.endpoint(nodeID) != current {
		t.Fatalf("stale unregister changed the replacement: %+v, %v", n, err)
	}
	assertInventoryRevision(t, h.nodes, true, func() { h.srv.unregister(current) })
	assertInventoryRevision(t, h.nodes, false, func() { h.srv.unregister(current) })
	if h.srv.Connected(nodeID) {
		t.Fatal("removed endpoint still connected")
	}
}

func TestCloseClearsDetachedPlaybackState(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "close-playing", true)
	server, client := net.Pipe()
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := &endpoint{nodeID: nodeID, conn: server, srv: h.srv, play: &playState{ctx: ctx, cancel: cancel}}
	h.srv.mu.Lock()
	h.srv.conns[nodeID] = e
	h.srv.mu.Unlock()
	if err := h.nodes.SetPlaying(nodeID, true, "zat", 123); err != nil {
		t.Fatal(err)
	}
	h.srv.Close()
	n, err := h.nodes.Get(nodeID)
	if err != nil || n.Playing || n.ActiveProto != "" || n.DacHolderPID != 0 {
		t.Fatalf("close retained playback state: %+v, %v", n, err)
	}
	h.srv.unregister(e)
	if h.srv.Connected(nodeID) {
		t.Fatal("closed endpoint remains connected")
	}
}

func TestCloseInventoryRevisionOnlyOnce(t *testing.T) {
	h := setupLocal(t)
	assertInventoryRevision(t, h.nodes, true, func() { h.srv.Close() })
	assertInventoryRevision(t, h.nodes, false, func() { h.srv.Close() })
}

// addWAVTrack mounts a temp share, writes a ramp WAV, scans and returns the track.
func (h *harness) addWAVTrack(t *testing.T, frames int) (trackID string, pcm []byte) {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	album := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(album, 0o755); err != nil {
		t.Fatal(err)
	}
	pcm = rampPCM(frames, 2, 2)
	writeWAV(t, filepath.Join(album, "song.wav"), 44100, 2, 16, pcm)
	if _, err := h.lib.Scan(context.Background(), m.ID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(m.ID)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	return tracks[0].ID, pcm
}

func rampPCM(frames, channels, bps int) []byte {
	out := make([]byte, frames*channels*bps)
	for i := 0; i < frames*channels; i++ {
		v := int16((i * 7) % 32768)
		off := i * bps
		out[off] = byte(v)
		out[off+1] = byte(v >> 8)
	}
	return out
}

func writeWAV(t *testing.T, path string, rate, channels, bits int, pcm []byte) {
	t.Helper()
	blockAlign := channels * bits / 8
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(36+len(pcm)))
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)
	binary.LittleEndian.PutUint16(hdr[22:24], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:32], uint32(rate*blockAlign))
	binary.LittleEndian.PutUint16(hdr[32:34], uint16(blockAlign))
	binary.LittleEndian.PutUint16(hdr[34:36], uint16(bits))
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], uint32(len(pcm)))
	if err := os.WriteFile(path, append(hdr[:], pcm...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// endpointStatus lets one test shape the STATUS frames the fake terminal reports,
// so a live projection can be asserted without duplicating this harness.
var endpointStatus func(sessionID string, pts uint64) zat.Status

type epResult struct {
	pcm   []byte
	pts   []uint64
	setup zat.Setup
	meta  zat.TrackMeta
	play  bool
	stop  bool
	err   error
}

// runEndpoint connects, authenticates and consumes one playback, returning the
// reassembled PCM. It signals ready after HELLO_ACK and completes on STOP.
func runEndpoint(t *testing.T, addr, nodeID, secret string, ready chan<- struct{}, done chan<- epResult) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		done <- epResult{err: err}
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: zat.Caps{MaxChannels: 2}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		done <- epResult{err: err}
		return
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil {
		done <- epResult{err: err}
		return
	}
	if ack.Type != zat.TypeHelloAck {
		done <- epResult{err: errUnexpected(ack.Type)}
		return
	}
	ready <- struct{}{}
	var res epResult
	for {
		fr, err := zat.ReadFrame(conn)
		if err != nil {
			res.err = err
			done <- res
			return
		}
		switch fr.Type {
		case zat.TypeSetup:
			_ = json.Unmarshal(fr.Payload, &res.setup)
			sa := zat.SetupAck{SessionID: res.setup.SessionID, OK: true,
				Opened:       zat.OpenedParams{Format: res.setup.Format, Rate: res.setup.Rate, Channels: res.setup.Channels},
				BufferFrames: 1024}
			sf, _ := zat.ControlFrame(zat.TypeSetupAck, 2, sa)
			_ = zat.WriteFrame(conn, sf)
		case zat.TypePlay:
			res.play = true
		case zat.TypeTrackMeta:
			_ = json.Unmarshal(fr.Payload, &res.meta)
		case zat.TypeAudio:
			ap, err := zat.DecodeAudio(fr.Payload)
			if err != nil {
				res.err = err
				done <- res
				return
			}
			res.pcm = append(res.pcm, ap.PCM...)
			res.pts = append(res.pts, ap.PTS)
			// Report playback position like a real terminal so the source can
			// detect completion when PTS reaches total_samples.
			st := zat.Status{SessionID: res.setup.SessionID, State: "playing",
				PTS: ap.PTS + uint64(len(ap.PCM)/4), BufferMS: 100}
			if endpointStatus != nil {
				st = endpointStatus(res.setup.SessionID, st.PTS)
			}
			stf, _ := zat.ControlFrame(zat.TypeStatus, 3, st)
			_ = zat.WriteFrame(conn, stf)
		case zat.TypeStop:
			res.stop = true
			done <- res
			return
		case zat.TypeError:
			var ze zat.Error
			_ = json.Unmarshal(fr.Payload, &ze)
			res.err = errUnexpected(zat.TypeError)
			done <- res
			return
		}
	}
}

type errUnexpected zat.Type

func (e errUnexpected) Error() string { return "unexpected frame: " + zat.Type(e).String() }

func waitPlaying(t *testing.T, nodes *node.Service, nodeID string, want bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		n, err := nodes.Get(nodeID)
		if err == nil && n.Playing == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	n, _ := nodes.Get(nodeID)
	t.Fatalf("playing=%v, want %v", n.Playing, want)
}

// waitQuiet waits for the terminal to be idle AND for any auto-advance claimed
// by the ending stream to settle. Queue rewrites between sections must use this
// instead of waitPlaying(false): an advance reads the queue from its own
// goroutine, and racing it against SetQueue lets a stale EOF start a phantom
// next track on the fresh queue.
func waitQuiet(t *testing.T, h *harness, nodeID string) {
	t.Helper()
	waitPlaying(t, h.nodes, nodeID, false)
	key := makeDeviceKey(nodeID, "default")
	deadline := time.Now().Add(15 * time.Second)
	for h.srv.advanceInflight(key) {
		if time.Now().After(deadline) {
			t.Fatal("auto-advance for the device never settled")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitStatus polls the terminal's play status until ok holds. The play POST is
// answered at the install, so fields the background tail learns from the
// terminal's SETUP_ACK — MQA/DoP flags, the PCM conversion verdict, the output
// rate — converge a beat after the SETUP event itself.
func waitStatus(t *testing.T, srv *Server, nodeID string, ok func(PlayStatus) bool, what string) PlayStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var st PlayStatus
	var err error
	for {
		st, err = srv.Status(nodeID)
		if err == nil && ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %s: %+v err=%v", what, st, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestPushPlaybackRoundTrip(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep1", true)
	trackID, pcm := h.addWAVTrack(t, 40000) // >64KiB => multi-chunk
	if _, err := h.st.DB.Exec(`UPDATE tracks SET path=? WHERE id=?`, filepath.Join(t.TempDir(), "untrusted.wav"), trackID); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{}, 1)
	done := make(chan epResult, 1)
	go runEndpoint(t, h.srv.Addr(), nodeID, secret, ready, done)
	<-ready

	if !h.srv.Connected(nodeID) {
		t.Fatal("endpoint not registered")
	}
	st0, err := h.srv.Status(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !st0.Connected || st0.Playing {
		t.Fatalf("pre-play status wrong: %+v", st0)
	}
	sessionID, err := h.srv.StartPlay(context.Background(), nodeID, trackID)
	if err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	if sessionID == "" {
		t.Fatal("empty session id")
	}
	waitPlaying(t, h.nodes, nodeID, true)

	var res epResult
	select {
	case res = <-done:
	case <-time.After(12 * time.Second):
		t.Fatal("endpoint timed out")
	}
	if res.err != nil {
		t.Fatalf("endpoint: %v", res.err)
	}
	if !res.play || !res.stop {
		t.Fatalf("missing play/stop: %+v", res)
	}
	if res.setup.Format != zat.S16LE || res.setup.Rate != 44100 || res.setup.Channels != 2 {
		t.Fatalf("setup wrong: %+v", res.setup)
	}
	if res.setup.ALSADevice != "default" {
		t.Fatalf("alsa device wrong: %q", res.setup.ALSADevice)
	}
	if res.meta.Title != "song" || res.meta.Artist != "Artist" || res.meta.Album != "Album" {
		t.Fatalf("track meta wrong: %+v", res.meta)
	}
	if string(res.pcm) != string(pcm) {
		t.Fatalf("PCM round-trip mismatch: got %d bytes want %d", len(res.pcm), len(pcm))
	}
	// 40000 frames * 4 bytes = 160000 bytes => chunks of 16384 frames.
	if len(res.pts) < 2 {
		t.Fatalf("expected multi-chunk, got %d frames", len(res.pts))
	}
	if res.pts[0] != 0 || res.pts[1] != 16384 {
		t.Fatalf("PTS clock wrong: %v", res.pts)
	}
	waitPlaying(t, h.nodes, nodeID, false)

	// The fake endpoint closes after STOP, so the server has unregistered it.
	st1, err := h.srv.Status(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if st1.Playing {
		t.Fatalf("post-stop still playing: %+v", st1)
	}
}

func TestStopCancelsStream(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep2", true)
	trackID, _ := h.addWAVTrack(t, 200000) // large enough to still be streaming

	ready := make(chan struct{}, 1)
	done := make(chan epResult, 1)
	go runEndpoint(t, h.srv.Addr(), nodeID, secret, ready, done)
	<-ready
	if _, err := h.srv.StartPlay(context.Background(), nodeID, trackID); err != nil {
		t.Fatalf("StartPlay: %v", err)
	}
	waitPlaying(t, h.nodes, nodeID, true)
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitPlaying(t, h.nodes, nodeID, false)
	select {
	case res := <-done:
		if !res.stop {
			t.Fatalf("expected STOP, got %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no STOP after Stop()")
	}
}

func TestAuthWrongSecret(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "ep3", true)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash("wrong")}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Fatal(err)
	}
	fr, err := zat.ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	if fr.Type != zat.TypeError {
		t.Fatalf("expected ERROR, got %s", fr.Type)
	}
	var ze zat.Error
	_ = json.Unmarshal(fr.Payload, &ze)
	if ze.Code != zat.ErrAuthFailed {
		t.Fatalf("expected auth_failed, got %s", ze.Code)
	}
}

func TestAuthUnauthorized(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep4", false)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret)}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	_ = zat.WriteFrame(conn, f)
	fr, err := zat.ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	var ze zat.Error
	_ = json.Unmarshal(fr.Payload, &ze)
	if fr.Type != zat.TypeError || ze.Code != zat.ErrNotAuthorized {
		t.Fatalf("expected not_authorized, got %s %+v", fr.Type, ze)
	}
}

func TestStartPlayNotConnected(t *testing.T) {
	h := setup(t)
	if _, err := h.srv.StartPlay(context.Background(), "n-missing", "trk-x"); err != ErrNotConnected {
		t.Fatalf("expected ErrNotConnected, got %v", err)
	}
}

func TestSetDeviceAndStatusReport(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-dev", true)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test",
		Caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"},
			ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}, {HW: "hw:1,0", Name: "AUDIO"}}}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Fatal(err)
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil || ack.Type != zat.TypeHelloAck {
		t.Fatalf("hello ack: %v %s", err, ack.Type)
	}

	st, err := h.srv.Status(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Connected || len(st.Devices) != 2 || st.Devices[1] != "hw:1,0" {
		t.Fatalf("device caps not reported: %+v", st)
	}
	if len(st.DeviceInfo) != 2 || st.DeviceInfo[1].Name != "AUDIO" || st.DeviceInfo[1].HW != "hw:1,0" {
		t.Fatalf("device names not reported: %+v", st.DeviceInfo)
	}
	if err := h.srv.SetDevice(nodeID, "hw:9,9"); err != ErrUnknownDevice {
		t.Fatalf("expected ErrUnknownDevice, got %v", err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetDevice(nodeID, "hw:1,0"); err != nil {
		t.Fatalf("SetDevice: %v", err)
	}
	fr, err := zat.ReadFrame(conn)
	if err != nil || fr.Type != zat.TypeSetDevice {
		t.Fatalf("expected SET_DEVICE, got %v %s", err, fr.Type)
	}
	var sd zat.SetDevice
	_ = json.Unmarshal(fr.Payload, &sd)
	if sd.Device != "hw:1,0" {
		t.Fatalf("SET_DEVICE payload wrong: %+v", sd)
	}
	n, err := h.nodes.Get(nodeID)
	if err != nil || n.DacDevice != "hw:1,0" {
		t.Fatalf("dac_device not persisted: %+v %v", n, err)
	}

	// The terminal echoes its preferred/opened device in STATUS.
	stf, _ := zat.ControlFrame(zat.TypeStatus, 2, zat.Status{
		State: "authenticated", ALSADevice: "hw:1,0", PrefDevice: "hw:1,0", BufferMS: 0})
	if err := zat.WriteFrame(conn, stf); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = h.srv.Status(nodeID)
		if st.ALSADevice == "hw:1,0" && st.PrefDevice == "hw:1,0" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st.ALSADevice != "hw:1,0" || st.PrefDevice != "hw:1,0" {
		t.Fatalf("STATUS device report not adopted: %+v", st)
	}
	if st.ConfiguredDevice != "hw:1,0" {
		t.Fatalf("configured device wrong: %+v", st)
	}

	_ = conn.Close()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && h.srv.Connected(nodeID) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := h.srv.SetDevice(nodeID, "hw:0,0"); err != ErrNotConnected {
		t.Fatalf("expected ErrNotConnected after disconnect, got %v", err)
	}
}

func TestSetDeviceRequiresActivation(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-act", true)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test",
		Caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0", "hw:1,0"},
			ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}, {HW: "hw:1,0", Name: "AUDIO"}}}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Fatal(err)
	}
	if ack, err := zat.ReadFrame(conn); err != nil || ack.Type != zat.TypeHelloAck {
		t.Fatalf("hello ack: %v %s", err, ack.Type)
	}

	if err := h.srv.SetDevice(nodeID, "hw:1,0"); err != ErrDeviceNotActivated {
		t.Fatalf("reported but unactivated device must be rejected, got %v", err)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:1,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetDevice(nodeID, "hw:1,0"); err != nil {
		t.Fatalf("activated device must be selectable: %v", err)
	}
	st, err := h.srv.Status(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	var found *PlayDevice
	for i := range st.PlayDevices {
		if st.PlayDevices[i].HW == "hw:1,0" {
			found = &st.PlayDevices[i]
		}
	}
	if found == nil || found.Name != "AUDIO" || !found.Present {
		t.Fatalf("activated list wrong: %+v", st.PlayDevices)
	}
}

func TestStatusRefreshesHotpluggedDevices(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-hotplug", true)
	conn, err := net.Dial("tcp", h.srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test",
		Caps: zat.Caps{MaxChannels: 2, ALSADevices: []string{"hw:0,0"},
			ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}}}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		t.Fatal(err)
	}
	if ack, err := zat.ReadFrame(conn); err != nil || ack.Type != zat.TypeHelloAck {
		t.Fatalf("hello ack: %v %s", err, ack.Type)
	}

	stf, _ := zat.ControlFrame(zat.TypeStatus, 2, zat.Status{State: "authenticated",
		ALSADevices:    []string{"hw:0,0", "hw:3,0"},
		ALSADeviceInfo: []zat.ALSADevice{{HW: "hw:0,0", Name: "b1"}, {HW: "hw:3,0", Name: "AUDIO"}}})
	if err := zat.WriteFrame(conn, stf); err != nil {
		t.Fatal(err)
	}
	var st PlayStatus
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = h.srv.Status(nodeID)
		if len(st.Devices) == 2 && st.Devices[1] == "hw:3,0" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(st.Devices) != 2 || st.Devices[1] != "hw:3,0" || len(st.DeviceInfo) != 2 || st.DeviceInfo[1].Name != "AUDIO" {
		t.Fatalf("hotplugged devices not adopted from STATUS: %+v", st)
	}
	if err := h.nodes.SetDeviceEnabled(nodeID, "hw:3,0", true); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetDevice(nodeID, "hw:3,0"); err != nil {
		t.Fatalf("SetDevice on hotplugged device: %v", err)
	}

	// A STATUS without device fields must keep the refreshed list.
	stf, _ = zat.ControlFrame(zat.TypeStatus, 3, zat.Status{State: "authenticated", ALSADevice: "hw:3,0"})
	if err := zat.WriteFrame(conn, stf); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	st, _ = h.srv.Status(nodeID)
	if len(st.Devices) != 2 || st.Devices[1] != "hw:3,0" {
		t.Fatalf("plain STATUS cleared device list: %+v", st)
	}
}

// TestSeekLiveState pins T4: the pump interrupt lives from requestSeek to
// takeSeek, while the visible seeking state lives until the first frame written
// past the seek — the gap is the seconds-long reopen of a transcoded chain.
func TestSeekLiveState(t *testing.T) {
	ps := &playState{seekWake: make(chan struct{})}
	if ps.seekLiveVisible() {
		t.Fatal("fresh play state must not report seeking")
	}
	ps.requestSeek(44100)
	if !ps.seekPending() || !ps.seekLiveVisible() {
		t.Fatal("requestSeek must arm the pump interrupt and the visible state")
	}
	if _, ok := ps.takeSeek(); !ok {
		t.Fatal("takeSeek lost the target")
	}
	if ps.seekPending() {
		t.Fatal("takeSeek must clear the pump interrupt")
	}
	if !ps.seekLiveVisible() {
		t.Fatal("visible seeking must survive takeSeek until the first post-seek frame")
	}
	ps.endSeekLive()
	if ps.seekLiveVisible() {
		t.Fatal("the first post-seek frame must end the visible seeking state")
	}
}
