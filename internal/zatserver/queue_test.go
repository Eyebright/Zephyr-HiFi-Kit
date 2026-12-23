package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hifihub/server/internal/library"
	"hifihub/zat"
)

// tempMount creates a mount row backed by a temp dir (no real CIFS mount).
func (h *harness) tempMount(t *testing.T) (sourceID, target string) {
	t.Helper()
	m, err := h.lib.AddMount(library.AddMountRequest{Host: "nas", Share: "music"})
	if err != nil {
		t.Fatal(err)
	}
	target = t.TempDir()
	if _, err := h.st.DB.Exec(`UPDATE mounts SET target=?,status='mounted' WHERE id=?`, target, m.ID); err != nil {
		t.Fatal(err)
	}
	return m.ID, target
}

// addTwoTracks scans one mount holding two short WAVs and returns them in
// album-order-independent fashion (looked up by title).
func TestQueueIncludesCoverHash(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "queue-cover", true)
	a, b, _, _ := h.addTwoTracks(t)
	cover := strings.Repeat("a", 64)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET cover_hash=? WHERE id=?`, cover, a); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.Queue(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tracks) != 2 || q.Tracks[0].CoverHash != cover {
		t.Fatalf("queue cover hashes = %+v", q.Tracks)
	}
}

func TestQueueIncludesSourceMetadata(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "queue-metadata", true)
	a, b, _, _ := h.addTwoTracks(t)
	if _, err := h.st.DB.Exec(`UPDATE tracks SET album_artist='Album Artist',composer='Composer',genre='Jazz;Rock',year=2024,disc_number=2,track_number=7,rel_path='Artist/Album/alpha.wav',size=123456 WHERE id=?`, a); err != nil {
		t.Fatal(err)
	}
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.Queue(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Tracks) != 2 {
		t.Fatalf("queue tracks = %d", len(q.Tracks))
	}
	track := q.Tracks[0]
	if track.Rate != 44100 || track.Channels != 2 || track.Bits != 16 || track.BitRate != 1411200 {
		t.Fatalf("queue source metadata = %+v", track)
	}
	if track.AlbumArtist != "Album Artist" || track.Composer != "Composer" || track.Genre != "Jazz;Rock" || track.Year != 2024 || track.DiscNumber != 2 || track.TrackNumber != 7 || track.RelPath != "Artist/Album/alpha.wav" || track.Size != 123456 || track.Container != "wav" {
		t.Fatalf("queue library metadata = %+v", track)
	}
}

func (h *harness) addTwoTracks(t *testing.T) (a, b string, pcmA, pcmB []byte) {
	t.Helper()
	sourceID, target := h.tempMount(t)
	dir := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pcmA = rampPCM(2000, 2, 2)
	pcmB = rampPCM(3000, 2, 2)
	writeWAV(t, filepath.Join(dir, "alpha.wav"), 44100, 2, 16, pcmA)
	writeWAV(t, filepath.Join(dir, "beta.wav"), 44100, 2, 16, pcmB)
	if _, err := h.lib.Scan(context.Background(), sourceID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(sourceID)
	if err != nil || len(tracks) != 2 {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	for _, tr := range tracks {
		switch tr.Title {
		case "alpha":
			a = tr.ID
		case "beta":
			b = tr.ID
		}
	}
	if a == "" || b == "" {
		t.Fatalf("tracks not found: %+v", tracks)
	}
	return a, b, pcmA, pcmB
}

// runEndpointMulti is runEndpoint but stays connected across sessions: each
// STOP delivers one epResult and the loop keeps serving the next SETUP.
func runEndpointMulti(t *testing.T, addr, nodeID, secret string, ready chan<- struct{}, results chan<- epResult) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		results <- epResult{err: err}
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	hello := zat.Hello{NodeID: nodeID, SecretSHA256: hash(secret), AgentVersion: "test", Caps: zat.Caps{MaxChannels: 2}}
	f, _ := zat.ControlFrame(zat.TypeHello, 1, hello)
	if err := zat.WriteFrame(conn, f); err != nil {
		results <- epResult{err: err}
		return
	}
	ack, err := zat.ReadFrame(conn)
	if err != nil || ack.Type != zat.TypeHelloAck {
		results <- epResult{err: err}
		return
	}
	ready <- struct{}{}
	var res epResult
	for {
		fr, err := zat.ReadFrame(conn)
		if err != nil {
			res.err = err
			results <- res
			return
		}
		switch fr.Type {
		case zat.TypeSetup:
			res = epResult{}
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
				results <- res
				return
			}
			res.pcm = append(res.pcm, ap.PCM...)
			res.pts = append(res.pts, ap.PTS)
			st := zat.Status{SessionID: res.setup.SessionID, State: "playing",
				PTS: ap.PTS + uint64(len(ap.PCM)/4), BufferMS: 100}
			stf, _ := zat.ControlFrame(zat.TypeStatus, 3, st)
			_ = zat.WriteFrame(conn, stf)
		case zat.TypeStop:
			res.stop = true
			results <- res
		case zat.TypeError:
			res.err = errUnexpected(zat.TypeError)
			results <- res
			return
		}
	}
}

func nextResult(t *testing.T, results <-chan epResult) epResult {
	t.Helper()
	select {
	case res := <-results:
		if res.err != nil {
			t.Fatalf("endpoint: %v", res.err)
		}
		return res
	case <-time.After(10 * time.Second):
		t.Fatal("endpoint timed out waiting for playback result")
		return epResult{}
	}
}

func TestEnqueueManyOrderAndAtomicValidation(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "batch", true)
	a, b, _, _ := h.addTwoTracks(t)
	ctx := context.Background()
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	q, _, err := h.srv.EnqueueMany(ctx, nodeID, []string{b, a}, true)
	if err != nil || len(q.Tracks) != 4 || q.Position != 0 {
		t.Fatalf("insert next: %+v %v", q, err)
	}
	for i, id := range []string{a, b, a, b} {
		if q.Tracks[i].TrackID != id {
			t.Fatalf("wrong order at %d", i)
		}
	}
	if _, _, err := h.srv.EnqueueMany(ctx, nodeID, []string{a, "missing"}, false); err == nil {
		t.Fatal("invalid batch accepted")
	}
	q, err = h.srv.Queue(nodeID)
	if err != nil || len(q.Tracks) != 4 {
		t.Fatalf("invalid batch changed queue: %+v %v", q, err)
	}
	q, _, err = h.srv.EnqueueMany(ctx, nodeID, []string{a, b}, false)
	if err != nil || len(q.Tracks) != 6 || q.Tracks[4].TrackID != a || q.Tracks[5].TrackID != b {
		t.Fatalf("append: %+v %v", q, err)
	}
	if _, _, err := h.srv.EnqueueMany(ctx, nodeID, nil, false); err == nil {
		t.Fatal("empty batch accepted")
	}
}

func TestQueueLifecycleAndAutoAdvance(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-q", true)
	a, b, pcmA, pcmB := h.addTwoTracks(t)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 8)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	// Enqueue on an empty queue starts playback immediately.
	q, sessionID, err := h.srv.Enqueue(context.Background(), nodeID, a)
	if err != nil || sessionID == "" {
		t.Fatalf("enqueue start-now: %v session=%q", err, sessionID)
	}
	if len(q.Tracks) != 1 || q.Position != 0 || q.Tracks[0].Title != "alpha" {
		t.Fatalf("queue after enqueue: %+v", q)
	}
	res := nextResult(t, results)
	if string(res.pcm) != string(pcmA) || !res.stop {
		t.Fatalf("first playback wrong: stop=%v bytes=%d", res.stop, len(res.pcm))
	}
	waitQuiet(t, h, nodeID)

	// Appending while idle starts the appended track and moves the cursor to it.
	q, sessionID, err = h.srv.Enqueue(context.Background(), nodeID, b)
	if err != nil || sessionID == "" {
		t.Fatalf("enqueue while idle: %v session=%q", err, sessionID)
	}
	if len(q.Tracks) != 2 || q.Position != 1 {
		t.Fatalf("queue after append: %+v", q)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != b || string(res.pcm) != string(pcmB) {
		t.Fatalf("appended track did not play: %s bytes=%d", res.setup.TrackID, len(res.pcm))
	}
	waitQuiet(t, h, nodeID)

	// At the last entry, next errors without wrapping.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); err != ErrQueueEnd {
		t.Fatalf("expected ErrQueueEnd, got %v", err)
	}

	// prev -> alpha; its natural EOF then auto-advances to beta (pos 0 of 2).
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); err != nil {
		t.Fatalf("prev: %v", err)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != a || string(res.pcm) != string(pcmA) {
		t.Fatalf("prev played wrong track: %s", res.setup.TrackID)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != b {
		t.Fatalf("prev playback did not auto-advance: %s", res.setup.TrackID)
	}
	waitQuiet(t, h, nodeID)

	// prev at the head of a single-track queue restarts the current track.
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatalf("set single queue: %v", err)
	}
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); err != nil {
		t.Fatalf("prev at head: %v", err)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != a || string(res.pcm) != string(pcmA) {
		t.Fatalf("prev at head played %s", res.setup.TrackID)
	}
	waitQuiet(t, h, nodeID)

	// Natural EOF auto-advances: play alpha at position 0 of [alpha, beta] and
	// expect beta to start without any explicit next call.
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatalf("set queue: %v", err)
	}
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 0); err != nil {
		t.Fatalf("jump: %v", err)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != a {
		t.Fatalf("auto-advance first track: %s", res.setup.TrackID)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != b || string(res.pcm) != string(pcmB) {
		t.Fatalf("auto-advance did not play beta: %s bytes=%d", res.setup.TrackID, len(res.pcm))
	}
	waitQuiet(t, h, nodeID)
	q, err = h.srv.Queue(nodeID)
	if err != nil || q.Position != 1 {
		t.Fatalf("queue position after auto-advance: %+v %v", q, err)
	}

	// A user stop must NOT auto-advance.
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 0); err != nil {
		t.Fatalf("jump 0: %v", err)
	}
	waitPlaying(t, h.nodes, nodeID, true)
	if err := h.srv.Stop(nodeID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != a || !res.stop {
		t.Fatalf("stopped playback wrong: %+v", res.setup)
	}
	waitQuiet(t, h, nodeID)
	select {
	case extra := <-results:
		t.Fatalf("user stop auto-advanced: %+v", extra.setup)
	case <-time.After(500 * time.Millisecond):
	}

	// Jump out of range and empty-queue moves are rejected.
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 5); err != ErrQueueIndex {
		t.Fatalf("expected ErrQueueIndex, got %v", err)
	}
	if err := h.srv.SetQueue(nodeID, nil, 0); err != nil {
		t.Fatalf("clear queue: %v", err)
	}
	if _, err := h.srv.QueueNext(context.Background(), nodeID); err != ErrQueueEmpty {
		t.Fatalf("expected ErrQueueEmpty, got %v", err)
	}
	if err := h.srv.SetQueue(nodeID, []string{"trk-missing"}, 0); err == nil {
		t.Fatal("SetQueue accepted an unknown track")
	}
}

func TestQueueEditsStartPlaybackWhenIdle(t *testing.T) {
	h := setup(t)
	nodeID, secret := h.register(t, "ep-idle", true)
	a, b, _, pcmB := h.addTwoTracks(t)

	ready := make(chan struct{}, 1)
	results := make(chan epResult, 8)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	// A pre-existing queue must not suppress playback of newly added tracks.
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	q, sessionID, err := h.srv.EnqueueMany(context.Background(), nodeID, []string{b}, false)
	if err != nil || sessionID == "" {
		t.Fatalf("enqueue-many while idle: %v session=%q", err, sessionID)
	}
	if len(q.Tracks) != 2 || q.Position != 1 {
		t.Fatalf("queue after append: %+v", q)
	}
	res := nextResult(t, results)
	if res.setup.TrackID != b || string(res.pcm) != string(pcmB) {
		t.Fatalf("appended track did not play: %s", res.setup.TrackID)
	}
	waitQuiet(t, h, nodeID)

	// play-next while idle plays the inserted track at pos+1 (last entry, so its
	// natural end does not auto-advance and cannot leak into later assertions).
	if err := h.srv.SetQueue(nodeID, []string{a}, 0); err != nil {
		t.Fatal(err)
	}
	q, sessionID, err = h.srv.EnqueueMany(context.Background(), nodeID, []string{b}, true)
	if err != nil || sessionID == "" {
		t.Fatalf("play-next while idle: %v session=%q", err, sessionID)
	}
	if len(q.Tracks) != 2 || q.Position != 1 {
		t.Fatalf("queue after play-next: %+v", q)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != b {
		t.Fatalf("play-next played %s", res.setup.TrackID)
	}
	waitQuiet(t, h, nodeID)

	// Replacing the queue while idle starts the new first entry.
	sessionID, err = h.srv.ReplaceQueue(context.Background(), nodeID, []string{b}, 0)
	if err != nil || sessionID == "" {
		t.Fatalf("replace while idle: %v session=%q", err, sessionID)
	}
	res = nextResult(t, results)
	if res.setup.TrackID != b || string(res.pcm) != string(pcmB) {
		t.Fatalf("replace played %s", res.setup.TrackID)
	}
	waitQuiet(t, h, nodeID)

	// Console-style SetQueue still never starts playback on an idle terminal.
	if err := h.srv.SetQueue(nodeID, []string{a, b}, 0); err != nil {
		t.Fatal(err)
	}
	select {
	case extra := <-results:
		t.Fatalf("SetQueue started playback: %+v", extra.setup)
	case <-time.After(300 * time.Millisecond):
	}
}

// --- playback queue modes ---

// addTracks scans one mount holding the named WAVs and returns title->track ID.
func (h *harness) addTracks(t *testing.T, names ...string) map[string]string {
	t.Helper()
	sourceID, target := h.tempMount(t)
	dir := filepath.Join(target, "Artist", "Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, name := range names {
		writeWAV(t, filepath.Join(dir, name+".wav"), 44100, 2, 16, rampPCM(2000+i*100, 2, 2))
	}
	if _, err := h.lib.Scan(context.Background(), sourceID); err != nil {
		t.Fatal(err)
	}
	tracks, err := h.lib.ListTracks(sourceID)
	if err != nil || len(tracks) != len(names) {
		t.Fatalf("scan: %v len=%d", err, len(tracks))
	}
	out := make(map[string]string, len(tracks))
	for _, tr := range tracks {
		out[tr.Title] = tr.ID
	}
	for _, name := range names {
		if out[name] == "" {
			t.Fatalf("track %q not scanned: %+v", name, tracks)
		}
	}
	return out
}

// storedQueueMeta reads the raw persisted mode, shuffle order and position.
func storedQueueMeta(t *testing.T, h *harness, deviceKey string) (mode string, order []string, pos int) {
	t.Helper()
	var orderJSON string
	if err := h.st.DB.QueryRow(`SELECT mode,shuffle_order,position FROM playback_queue WHERE device_key=?`, deviceKey).
		Scan(&mode, &orderJSON, &pos); err != nil {
		t.Fatalf("read queue row: %v", err)
	}
	if err := json.Unmarshal([]byte(orderJSON), &order); err != nil {
		t.Fatalf("stored shuffle order: %v", err)
	}
	return mode, order, pos
}

// storedQueueSequenceOrder reads the persisted linear order column directly.
func storedQueueSequenceOrder(t *testing.T, h *harness, deviceKey string) []string {
	t.Helper()
	var sequenceJSON string
	if err := h.st.DB.QueryRow(`SELECT sequence_order FROM playback_queue WHERE device_key=?`, deviceKey).Scan(&sequenceJSON); err != nil {
		t.Fatalf("read queue sequence order: %v", err)
	}
	var sequence []string
	if err := json.Unmarshal([]byte(sequenceJSON), &sequence); err != nil {
		t.Fatalf("stored sequence order: %v", err)
	}
	return sequence
}

func sameMultiset(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, s := range a {
		counts[s]++
	}
	for _, s := range b {
		counts[s]--
		if counts[s] < 0 {
			return false
		}
	}
	for _, n := range counts {
		if n != 0 {
			return false
		}
	}
	return true
}

func equalStrings(a, b []string) bool {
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

// queuePosition returns the persisted cursor and the track it points at.
func queuePosition(t *testing.T, h *harness, nodeID string) (int, string, QueueState) {
	t.Helper()
	q, err := h.srv.Queue(nodeID)
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	if q.Position < 0 || q.Position >= len(q.Tracks) {
		return q.Position, "", q
	}
	return q.Position, q.Tracks[q.Position].TrackID, q
}

// queueIDs returns the track ids of a queue state, i.e. its playback order.
func queueIDs(q QueueState) []string {
	out := make([]string, 0, len(q.Tracks))
	for _, tr := range q.Tracks {
		out = append(out, tr.TrackID)
	}
	return out
}

// storedQueueIDs reads the persisted track_ids column directly.
func storedQueueIDs(t *testing.T, h *harness, deviceKey string) []string {
	t.Helper()
	var idsJSON string
	if err := h.st.DB.QueryRow(`SELECT track_ids FROM playback_queue WHERE device_key=?`, deviceKey).Scan(&idsJSON); err != nil {
		t.Fatalf("read queue row: %v", err)
	}
	var ids []string
	if err := json.Unmarshal([]byte(idsJSON), &ids); err != nil {
		t.Fatalf("stored track_ids: %v", err)
	}
	return ids
}

func TestQueueModePersistenceAndLegacyRows(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "mode", true)
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	devKey := makeDeviceKey(nodeID, "default")
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}

	// New queues default to sequence.
	q, err := h.srv.Queue(nodeID)
	if err != nil || q.Mode != QueueModeSequence || len(q.ShuffleOrder) != 0 {
		t.Fatalf("default mode: %+v %v", q, err)
	}
	for _, m := range []string{QueueModeSequence, QueueModeLoopAll, QueueModeLoopOne, QueueModeShuffle} {
		if !ValidQueueMode(m) {
			t.Fatalf("ValidQueueMode rejected %q", m)
		}
	}
	if ValidQueueMode("bogus") || ValidQueueMode("") {
		t.Fatal("ValidQueueMode accepted an unknown mode")
	}

	// Enabling shuffle materialises a permutation into track_ids itself: the
	// current track stays at the cursor, the stored shuffle_order stays empty.
	q, err = h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 || len(q.Tracks) != 3 {
		t.Fatalf("enable shuffle: %+v %v", q, err)
	}
	materialised := queueIDs(q)
	if !sameMultiset(materialised, list) {
		t.Fatalf("materialised order is not a permutation of the queue: %v", materialised)
	}
	if q.Position != 0 || materialised[0] != ids["a"] {
		t.Fatalf("shuffle did not anchor the current track: pos=%d ids=%v", q.Position, materialised)
	}
	mode, order, _ := storedQueueMeta(t, h, devKey)
	if mode != QueueModeShuffle || len(order) != 0 || !equalStrings(storedQueueIDs(t, h, devKey), materialised) {
		t.Fatalf("shuffle not materialised in storage: mode=%q order=%v ids=%v", mode, order, storedQueueIDs(t, h, devKey))
	}

	// A repeated shuffle request keeps the materialised order (no re-shuffle).
	again, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || !equalStrings(queueIDs(again), materialised) || again.Position != 0 || len(again.ShuffleOrder) != 0 {
		t.Fatalf("repeated shuffle re-rolled the order: %+v %v", again, err)
	}

	// Leaving shuffle restores the original linear order instead of carrying
	// the shuffled order forward.
	q, err = h.srv.SetQueueMode(nodeID, QueueModeLoopOne)
	if err != nil || q.Mode != QueueModeLoopOne || len(q.ShuffleOrder) != 0 || !equalStrings(queueIDs(q), list) || q.Position != 0 {
		t.Fatalf("loop_one mode did not restore the original order: %+v %v", q, err)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); len(got) != 0 {
		t.Fatalf("sequence order not cleared after leaving shuffle: %v", got)
	}
	if _, err := h.srv.SetQueueMode(nodeID, "bogus"); !errors.Is(err, ErrQueueMode) {
		t.Fatalf("expected ErrQueueMode, got %v", err)
	}

	// Re-enabling shuffle re-rolls from the current track and stays anchored.
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeSequence); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || q.Position != 0 || queueIDs(q)[0] != ids["a"] || !sameMultiset(queueIDs(q), list) || len(q.ShuffleOrder) != 0 {
		t.Fatalf("re-enabled shuffle: %+v %v", q, err)
	}

	// A whole-table edit while shuffling keeps the mode and the user's new order.
	if err := h.srv.SetQueue(nodeID, []string{ids["a"], ids["b"], ids["c"], ids["a"]}, 0); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.Queue(nodeID)
	if err != nil || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 ||
		!equalStrings(queueIDs(q), []string{ids["a"], ids["b"], ids["c"], ids["a"]}) {
		t.Fatalf("queue edit during shuffle: %+v %v", q, err)
	}

	// Rows written without the mode column behave as sequence.
	if _, err := h.st.DB.Exec(`DELETE FROM playback_queue WHERE device_key=?`, devKey); err != nil {
		t.Fatal(err)
	}
	idsJSON, _ := json.Marshal(list)
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at) VALUES(?,?,?,?)`,
		devKey, string(idsJSON), 1, 7); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.Queue(nodeID)
	if err != nil || q.Mode != QueueModeSequence || len(q.ShuffleOrder) != 0 || q.Position != 1 || len(q.Tracks) != 3 {
		t.Fatalf("legacy row: %+v %v", q, err)
	}
	// Editing a legacy row persists the default mode explicitly.
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	if mode, order, _ = storedQueueMeta(t, h, devKey); mode != QueueModeSequence || len(order) != 0 {
		t.Fatalf("legacy edit persisted mode=%q order=%v", mode, order)
	}

	// A legacy shuffle row (frozen shuffle_order column, cursor mid-list) is
	// materialised lazily by the next step: the played prefix and current row
	// keep their stored positions, only the unplayed suffix folds in the
	// frozen order's relative sequence, and the order column clears.
	orderJSON, _ := json.Marshal([]string{ids["c"], ids["b"], ids["a"]})
	if _, err := h.st.DB.Exec(`DELETE FROM playback_queue WHERE device_key=?`, devKey); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)`,
		devKey, string(idsJSON), 1, 9, QueueModeShuffle, string(orderJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("legacy shuffle next: %v", err)
	}
	// The cursor sat on b (index 1), so the prefix [a,b] stays put; the frozen
	// order [c,b,a] only names the unplayed suffix (c), giving [a,b,c], and the
	// step lands on c (index 2).
	if mode, order, pos := storedQueueMeta(t, h, devKey); mode != QueueModeShuffle || len(order) != 0 || pos != 2 {
		t.Fatalf("legacy shuffle row not materialised by step: mode=%q order=%v pos=%d", mode, order, pos)
	}
	if got := storedQueueIDs(t, h, devKey); !equalStrings(got, list) {
		t.Fatalf("materialised ids moved the played prefix: %v", got)
	}
}

func TestQueueModeSequenceStopsAtEnd(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "seq", true)
	ids := h.addTracks(t, "a", "b")
	list := []string{ids["a"], ids["b"]}
	if err := h.srv.SetQueue(nodeID, list, 1); err != nil {
		t.Fatal(err)
	}

	// Manual next at the tail of a sequence queue stops.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrQueueEnd) {
		t.Fatalf("expected ErrQueueEnd, got %v", err)
	}
	// Natural EOF at the tail stops too.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["b"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("sequence wrapped at EOF: pos=%d track=%s", pos, tr)
	}

	// Sequence still advances normally before the end.
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 0); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("jump: %v", err)
	}
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["a"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("sequence did not advance: pos=%d track=%s", pos, tr)
	}
	// A finished track that no longer matches the cursor suppresses the advance.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["a"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("stale finish advanced the queue: pos=%d track=%s", pos, tr)
	}
}

func TestQueueModeLoopAllWraps(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "loopall", true)
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, list, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeLoopAll); err != nil {
		t.Fatal(err)
	}

	// Manual next at the tail wraps to the head.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("loop_all next: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] {
		t.Fatalf("loop_all next did not wrap: pos=%d track=%s", pos, tr)
	}
	// Manual prev at the head wraps to the tail.
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("loop_all prev: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 2 || tr != ids["c"] {
		t.Fatalf("loop_all prev did not wrap: pos=%d track=%s", pos, tr)
	}

	// Natural EOF wraps as well.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["c"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] {
		t.Fatalf("loop_all EOF did not wrap: pos=%d track=%s", pos, tr)
	}
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["a"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("loop_all EOF did not advance: pos=%d track=%s", pos, tr)
	}
	// Stale finish is ignored.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["c"])
	if pos, _, _ := queuePosition(t, h, nodeID); pos != 1 {
		t.Fatalf("loop_all advanced on a stale finish: pos=%d", pos)
	}
	if mode, _, pos := storedQueueMeta(t, h, makeDeviceKey(nodeID, "default")); mode != QueueModeLoopAll || pos != 1 {
		t.Fatalf("loop_all not persisted: mode=%q pos=%d", mode, pos)
	}
}

func TestQueueModeLoopOneRepeatsAndManualNextAdvances(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "loopone", true)
	ids := h.addTracks(t, "a", "b")
	list := []string{ids["a"], ids["b"]}
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeLoopOne); err != nil {
		t.Fatal(err)
	}

	// Natural EOF repeats the same track without moving the cursor.
	for i := 0; i < 2; i++ {
		h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["a"])
		if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] {
			t.Fatalf("loop_one EOF moved the cursor: pos=%d track=%s", pos, tr)
		}
	}
	// Manual next still advances instead of sticking.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("loop_one manual next: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("loop_one manual next stuck: pos=%d track=%s", pos, tr)
	}
	// The last entry also repeats naturally.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["b"])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 1 || tr != ids["b"] {
		t.Fatalf("loop_one tail EOF moved the cursor: pos=%d track=%s", pos, tr)
	}
	// Manual next at the tail still stops; prev restarts the head.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrQueueEnd) {
		t.Fatalf("expected ErrQueueEnd, got %v", err)
	}
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("loop_one prev: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] {
		t.Fatalf("loop_one prev: pos=%d track=%s", pos, tr)
	}
	// A stale finish (queue edited meanwhile) must not replay.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), ids["b"])
	if pos, _, _ := queuePosition(t, h, nodeID); pos != 0 {
		t.Fatalf("stale finish replayed: pos=%d", pos)
	}
}

func TestQueueModeShuffleMaterialisedCycle(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle", true)
	ids := h.addTracks(t, "a", "b", "c", "d", "e")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"], ids["e"]}
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	// The shuffled order lives in track_ids: current track anchored at the
	// front, no separate frozen permutation stored.
	playing := queueIDs(q)
	if len(q.ShuffleOrder) != 0 || q.Position != 0 || playing[0] != ids["a"] || !sameMultiset(playing, list) {
		t.Fatalf("shuffle not materialised: pos=%d ids=%v order=%v", q.Position, playing, q.ShuffleOrder)
	}

	// Natural EOF walks the materialised order once and ends at its tail: no
	// immediate repeat, no wrap, and the order never re-rolls.
	start := playing[0]
	cur := start
	visited := make([]string, 0, len(playing))
	for i := 0; i+1 < len(playing); i++ {
		h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), cur)
		pos, tr, st := queuePosition(t, h, nodeID)
		want := playing[i+1]
		if tr != want || pos != i+1 {
			t.Fatalf("shuffle step %d: got pos=%d track=%s want %s", i, pos, tr, want)
		}
		if tr == cur {
			t.Fatalf("immediate repeat of %s inside one shuffle cycle", cur)
		}
		if !equalStrings(queueIDs(st), playing) || len(st.ShuffleOrder) != 0 {
			t.Fatalf("shuffle order drifted mid-cycle: ids=%v order=%v", queueIDs(st), st.ShuffleOrder)
		}
		visited = append(visited, tr)
		cur = tr
	}
	if cur != playing[len(playing)-1] {
		t.Fatalf("shuffle did not reach its tail: %s != %s", cur, playing[len(playing)-1])
	}
	if !equalStrings(visited, playing[1:]) {
		t.Fatalf("shuffle played %v, want every unplayed entry %v", visited, playing[1:])
	}
	// EOF on the last entry ends playback: the cursor stays on the tail instead of
	// folding back to the start.
	h.srv.autoAdvance(makeDeviceKey(nodeID, "default"), cur)
	if pos, tr, st := queuePosition(t, h, nodeID); pos != len(playing)-1 || tr != cur || !equalStrings(queueIDs(st), playing) {
		t.Fatalf("shuffle wrapped past the end: pos=%d track=%s", pos, tr)
	}

	// Manual next/prev still step the same materialised order and wrap, so the
	// listener at the end of a shuffled queue can start it over by hand.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle next: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); tr != start || pos != 0 {
		t.Fatalf("shuffle manual next past the tail: pos=%d track=%s want %s", pos, tr, start)
	}
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle prev: %v", err)
	}
	if _, tr, _ := queuePosition(t, h, nodeID); tr != cur {
		t.Fatalf("shuffle manual prev: %s want %s", tr, cur)
	}
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle prev wrap: %v", err)
	}
	if _, tr, _ := queuePosition(t, h, nodeID); tr != playing[len(playing)-2] {
		t.Fatalf("shuffle manual prev step: %s want %s", tr, playing[len(playing)-2])
	}

	// A drag-style reorder while shuffling becomes the playback order as-is:
	// no re-roll, no regeneration, and steps continue from the new index.
	dragged := []string{ids["e"], ids["d"], ids["c"], ids["b"], ids["a"]}
	if err := h.srv.SetQueue(nodeID, dragged, 0); err != nil {
		t.Fatal(err)
	}
	_, _, q = queuePosition(t, h, nodeID)
	if q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 || !equalStrings(queueIDs(q), dragged) {
		t.Fatalf("reorder during shuffle was not honoured: %+v", q)
	}
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle next after reorder: %v", err)
	}
	if pos, tr, q := queuePosition(t, h, nodeID); pos != 1 || tr != ids["d"] || len(q.ShuffleOrder) != 0 {
		t.Fatalf("shuffle step after reorder: pos=%d track=%s order=%v", pos, tr, q.ShuffleOrder)
	}

	// Appending tracks (enqueue-style edit) extends the materialised order at
	// the tail without re-rolling what is already stored.
	if err := h.srv.SetQueue(nodeID, []string{ids["d"], ids["a"], ids["b"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle next after trim: %v", err)
	}
	if pos, tr, q := queuePosition(t, h, nodeID); pos != 1 || tr != ids["a"] || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("shuffle step after trim: pos=%d track=%s %+v", pos, tr, q)
	}
}

func TestQueueModeShuffleStopsAtEnd(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-stop", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c")
	list := []string{ids["a"], ids["b"], ids["c"]}
	ctx := context.Background()

	// A queue that only ever held one track has nothing left to play at EOF.
	if err := h.srv.SetQueue(nodeID, []string{ids["a"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	h.srv.autoAdvance(devKey, ids["a"])
	if pos, tr, st := queuePosition(t, h, nodeID); pos != 0 || tr != ids["a"] || len(queueIDs(st)) != 1 {
		t.Fatalf("single-track shuffle wrapped: pos=%d track=%s", pos, tr)
	}

	// A full queue plays every entry once and then stops on the last one.
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	playing := queueIDs(q)
	if _, err := h.srv.QueueJump(ctx, nodeID, len(playing)-1); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("jump to tail: %v", err)
	}
	tail := playing[len(playing)-1]
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != len(playing)-1 || tr != tail {
		t.Fatalf("jump to tail: pos=%d track=%s want %s", pos, tr, tail)
	}
	for i := 0; i < 3; i++ {
		h.srv.autoAdvance(devKey, tail)
		if pos, tr, st := queuePosition(t, h, nodeID); pos != len(playing)-1 || tr != tail || !equalStrings(queueIDs(st), playing) {
			t.Fatalf("EOF past the end of a shuffled queue wrapped: pos=%d track=%s", pos, tr)
		}
	}
	// A late EOF for a track that already played cannot revive the finished queue.
	h.srv.autoAdvance(devKey, playing[0])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != len(playing)-1 || tr != tail {
		t.Fatalf("stale EOF restarted a finished shuffle: pos=%d track=%s", pos, tr)
	}

	// Deleting the playing last entry ends the queue too: the cursor stays on the
	// last remaining row rather than folding back to the first.
	if _, session, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, len(playing)-1, ""); err != nil {
		t.Fatal(err)
	} else if session != "" {
		t.Fatalf("removing the tail started a successor session: %s", session)
	}
	left := append([]string{}, playing[:len(playing)-1]...)
	if pos, tr, st := queuePosition(t, h, nodeID); pos != len(left)-1 || tr != left[len(left)-1] || !equalStrings(queueIDs(st), left) {
		t.Fatalf("remove tail cursor: pos=%d track=%s ids=%v want %v on %s", pos, tr, queueIDs(st), left, left[len(left)-1])
	}
	// The rows still ahead of the end keep playing in order, so the queue can
	// still be finished by hand.
	h.srv.autoAdvance(devKey, left[len(left)-1])
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != len(left)-1 || tr != left[len(left)-1] {
		t.Fatalf("EOF after the tail deletion moved the queue: pos=%d track=%s", pos, tr)
	}

	// Only an explicit loop asks for another pass: switching to loop_all lets the
	// same finished cursor wrap, and manual next does too.
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeLoopAll); err != nil {
		t.Fatal(err)
	}
	h.srv.autoAdvance(devKey, left[len(left)-1])
	if pos, _, _ := queuePosition(t, h, nodeID); pos != 0 {
		t.Fatalf("loop_all stopped at the end: pos=%d", pos)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.QueueJump(ctx, nodeID, len(left)-1); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("jump for manual next: %v", err)
	}
	_, _, before := queuePosition(t, h, nodeID)
	shuffled := queueIDs(before)
	if _, err := h.srv.QueueNext(ctx, nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("manual next at the tail: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 0 || tr != shuffled[0] {
		t.Fatalf("manual next stopped instead of wrapping: pos=%d track=%s", pos, tr)
	}
}

func TestShuffleModeRestoresOriginalOrderOnExit(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-restore", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c", "d", "e")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"], ids["e"]}
	if err := h.srv.SetQueue(nodeID, list, 2); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	// Entering shuffle only rolls the unplayed suffix: the played prefix
	// [a,b] and the current c (index 2) stay put, [d,e] reverse to [e,d].
	shuffled := []string{ids["a"], ids["b"], ids["c"], ids["e"], ids["d"]}
	if !equalStrings(queueIDs(q), shuffled) || q.Position != 2 {
		t.Fatalf("initial shuffle = %v pos=%d, want %v at 2", queueIDs(q), q.Position, shuffled)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, list) {
		t.Fatalf("stored sequence order = %v, want %v", got, list)
	}
	// Move the cursor to e: the saved linear order still survives for the
	// eventual switch back to sequence.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle next: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 3 || tr != ids["e"] {
		t.Fatalf("shuffle cursor = pos %d track %s, want e at 3", pos, tr)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, list) {
		t.Fatalf("shuffle stepping changed sequence order: %v", got)
	}

	// Switching to sequence keeps the played prefix [a,b,c,e] and the cursor
	// at index 3; only the unplayed suffix (d) is restored to its saved
	// linear order, so the queue stays [a,b,c,e,d].
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	if q.Mode != QueueModeSequence || !equalStrings(queueIDs(q), shuffled) || q.Position != 3 || q.Tracks[3].TrackID != ids["e"] {
		t.Fatalf("sequence restore = %v pos=%d mode=%s, want %v at 3", queueIDs(q), q.Position, q.Mode, shuffled)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); len(got) != 0 {
		t.Fatalf("sequence order not cleared: %v", got)
	}
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("sequence next: %v", err)
	}
	if pos, tr, _ := queuePosition(t, h, nodeID); pos != 4 || tr != ids["d"] {
		t.Fatalf("sequence step after restore = pos %d track %s, want d at 4", pos, tr)
	}

	// Loop-all behaves the same: leaving shuffle with the cursor mid-queue
	// keeps the played prefix and restores only the unplayed suffix. Step back
	// to e (index 3), re-enter shuffle (suffix [d] cannot move) and leave to
	// loop_all with d restored after e per the saved linear order.
	if _, err := h.srv.QueuePrev(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("sequence prev: %v", err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeLoopAll)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids["a"], ids["b"], ids["c"], ids["e"], ids["d"]}
	if q.Mode != QueueModeLoopAll || !equalStrings(queueIDs(q), want) || q.Position != 3 || q.Tracks[3].TrackID != ids["e"] {
		t.Fatalf("loop_all restore = %v pos=%d mode=%s, want %v at 3", queueIDs(q), q.Position, q.Mode, want)
	}
}

func TestShuffleQueueEditsKeepRestoredOrder(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-edits-restore", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c", "d", "e", "f")
	original := []string{ids["a"], ids["b"], ids["c"], ids["d"]}
	ctx := context.Background()
	if err := h.srv.SetQueue(nodeID, original, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}

	// A drag while shuffling names the playback order but must not overwrite
	// the original sequence order.
	dragged := []string{ids["b"], ids["a"], ids["d"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, dragged, 0); err != nil {
		t.Fatal(err)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, original) {
		t.Fatalf("drag changed saved sequence order: %v", got)
	}
	// Removing c from the shuffled queue drops it from the restored order too.
	q, _, err := h.srv.RemoveQueueItemDevice(ctx, nodeID, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["a"], ids["d"]}) {
		t.Fatalf("remove from shuffled queue = %v", queueIDs(q))
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, []string{ids["a"], ids["b"], ids["d"]}) {
		t.Fatalf("remove did not update sequence order: %v", got)
	}

	// Appending in shuffle adds the track at the tail of the restored order.
	q, _, err = h.srv.Enqueue(ctx, nodeID, ids["e"])
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["e"], ids["d"], ids["a"]}) {
		t.Fatalf("shuffle enqueue = %v", queueIDs(q))
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, []string{ids["a"], ids["b"], ids["d"], ids["e"]}) {
		t.Fatalf("append did not extend sequence order: %v", got)
	}

	// Insert-next while current b is playing posts f after b in the restored
	// linear order: [a,b,f,d,e].
	q, _, err = h.srv.EnqueueMany(ctx, nodeID, []string{ids["f"]}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), []string{ids["b"], ids["a"], ids["d"], ids["e"], ids["f"]}) {
		t.Fatalf("shuffle insert-next = %v", queueIDs(q))
	}
	wantSequence := []string{ids["a"], ids["b"], ids["f"], ids["d"], ids["e"]}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, wantSequence) {
		t.Fatalf("insert-next sequence order = %v, want %v", got, wantSequence)
	}

	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	// Leaving shuffle keeps the played/current row b at the front and restores
	// only the unplayed suffix to the saved linear order's relative sequence:
	// [a,f,d,e] after b.
	restored := []string{ids["b"], ids["a"], ids["f"], ids["d"], ids["e"]}
	if !equalStrings(queueIDs(q), restored) || q.Position != 0 || q.Tracks[0].TrackID != ids["b"] {
		t.Fatalf("restored edits = %v pos=%d, want %v at b", queueIDs(q), q.Position, restored)
	}
}

func TestShuffleReplacePushAndLegacyRestoreOriginalSequence(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-replace-restore", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c", "d")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"]}
	if err := h.srv.SetQueue(nodeID, []string{ids["a"], ids["b"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.ReplaceQueue(context.Background(), nodeID, list, 1); err != nil {
		t.Fatal(err)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, list) {
		t.Fatalf("replace in shuffle saved sequence order %v, want %v", got, list)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	// The replace anchored b at the front (pos 0); leaving shuffle keeps that
	// played/current row and restores only the suffix per the saved linear
	// order: [b] + [a,c,d].
	restored := []string{ids["b"], ids["a"], ids["c"], ids["d"]}
	if !equalStrings(queueIDs(q), restored) || q.Position != 0 || q.Tracks[0].TrackID != ids["b"] {
		t.Fatalf("sequence after replace = %v pos=%d, want %v at b", queueIDs(q), q.Position, restored)
	}

	// Pushing a playlist while shuffling saves that playlist's own order.
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	pushed := []string{ids["c"], ids["a"], ids["d"]}
	if _, err := h.srv.PushQueueDevice(context.Background(), nodeID, pushed, ""); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("push in shuffle: %v", err)
	}
	if got := storedQueueSequenceOrder(t, h, devKey); !equalStrings(got, pushed) {
		t.Fatalf("push saved sequence order %v, want %v", got, pushed)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), pushed) || q.Position != 0 || q.Tracks[0].TrackID != ids["c"] {
		t.Fatalf("sequence after push = %v pos=%d, want %v at c", queueIDs(q), q.Position, pushed)
	}

	// A legacy frozen shuffle row keeps the pre-shuffle track_ids as its
	// original sequence order when materialised and then restored.
	legacy := []string{ids["a"], ids["b"], ids["c"]}
	legacyJSON, _ := json.Marshal(legacy)
	orderJSON, _ := json.Marshal([]string{ids["c"], ids["a"], ids["b"]})
	if _, err := h.st.DB.Exec(`DELETE FROM playback_queue WHERE device_key=?`, devKey); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)`,
		devKey, string(legacyJSON), 1, 9, QueueModeShuffle, string(orderJSON)); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), legacy) || q.Position != 1 || q.Tracks[1].TrackID != ids["b"] {
		t.Fatalf("legacy restore = %v pos=%d, want %v at b", queueIDs(q), q.Position, legacy)
	}

	// A row materialised by an older shuffle implementation has no saved
	// sequence order; leaving shuffle keeps its current order and cursor.
	seed := []string{ids["c"], ids["b"], ids["a"]}
	seedJSON, _ := json.Marshal(seed)
	if _, err := h.st.DB.Exec(`DELETE FROM playback_queue WHERE device_key=?`, devKey); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order,sequence_order) VALUES(?,?,?,?,?,?,?)`,
		devKey, string(seedJSON), 1, 9, QueueModeShuffle, `[]`, `[]`); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), seed) || q.Position != 1 || q.Tracks[1].TrackID != ids["b"] {
		t.Fatalf("legacy materialised fallback = %v pos=%d, want %v at b", queueIDs(q), q.Position, seed)
	}
}

// forceReverseShuffle makes the shuffle deterministic: shuffleUnplayed reverses
// the unplayed suffix in place, and shuffleAnchored keeps the anchored track
// first and reverses the rest.
func forceReverseShuffle(t *testing.T) {
	t.Helper()
	old := shuffleShuffle
	shuffleShuffle = func(n int, swap func(i, j int)) {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			swap(i, j)
		}
	}
	t.Cleanup(func() { shuffleShuffle = old })
}

func TestShuffleEnqueueRerollsUnplayedSuffixOnly(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-enqueue", true)
	ids := h.addTracks(t, "a", "b", "c", "d", "e", "f")
	list := []string{ids["a"], ids["b"], ids["c"]}
	if err := h.srv.SetQueue(nodeID, list, 0); err != nil {
		t.Fatal(err)
	}
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	// Prefix [a] stays, suffix [b,c] reversed -> [a,c,b].
	playing := queueIDs(q)
	want := []string{ids["a"], ids["c"], ids["b"]}
	if !equalStrings(playing, want) {
		t.Fatalf("initial shuffle = %v want %v", playing, want)
	}
	// Move the cursor to c so adding a track proves the played prefix (now
	// [a,c]) is never re-rolled.
	if _, err := h.srv.QueueNext(context.Background(), nodeID); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("shuffle next: %v", err)
	}

	// Adding a single track only re-rolls the unplayed suffix after c:
	// [a,c,b,d] -> suffix [b,d] reversed -> [a,c,d,b], cursor stays at 1.
	q, _, err = h.srv.Enqueue(context.Background(), nodeID, ids["d"])
	if err != nil {
		t.Fatal(err)
	}
	want = []string{ids["a"], ids["c"], ids["d"], ids["b"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 1 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("enqueue in shuffle: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}

	// Insert-next merges e after the cursor, then re-rolls the suffix only:
	// [a,c,e,d,b] -> suffix [e,d,b] reversed -> [a,c,b,d,e].
	q, _, err = h.srv.EnqueueMany(context.Background(), nodeID, []string{ids["e"]}, true)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{ids["a"], ids["c"], ids["b"], ids["d"], ids["e"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 1 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("insert-next in shuffle: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}

	// Plain batch add appends f, then re-rolls the suffix after c:
	// [a,c,b,d,e,f] -> suffix [b,d,e,f] reversed -> [a,c,f,e,d,b].
	q, _, err = h.srv.EnqueueMany(context.Background(), nodeID, []string{ids["f"]}, false)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{ids["a"], ids["c"], ids["f"], ids["e"], ids["d"], ids["b"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 1 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("batch append in shuffle: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
	mode, order, pos := storedQueueMeta(t, h, makeDeviceKey(nodeID, "default"))
	if mode != QueueModeShuffle || len(order) != 0 || pos != 1 {
		t.Fatalf("stored meta mode=%s order=%v pos=%d", mode, order, pos)
	}
}

func TestShuffleEnqueueBatchIntoEmptyQueueAnchorsFirst(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-empty", true)
	ids := h.addTracks(t, "a", "b", "c")
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	q, _, err := h.srv.EnqueueMany(context.Background(), nodeID, []string{ids["a"], ids["b"], ids["c"]}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids["a"], ids["c"], ids["b"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 0 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("batch into empty shuffle queue: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
}

func TestShuffleEnqueueWhileIdleKeepsPlayedRowsAndStartsAdded(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	ids := h.addTracks(t, "a", "b", "c", "d", "e", "f")

	// Single enqueue on an idle shuffle queue starts the new track: the cursor
	// lands on it at the tail, so nothing unplayed remains and the stored order
	// [a,c,b,d] is left alone.
	nodeID, secret := h.register(t, "shuffle-idle", true)
	if err := h.srv.SetQueue(nodeID, []string{ids["a"], ids["b"], ids["c"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 1)
	results := make(chan epResult, 8)
	go runEndpointMulti(t, h.srv.Addr(), nodeID, secret, ready, results)
	<-ready

	q, sessionID, err := h.srv.Enqueue(context.Background(), nodeID, ids["d"])
	if err != nil || sessionID == "" {
		t.Fatalf("enqueue while idle: %v session=%q", err, sessionID)
	}
	want := []string{ids["a"], ids["c"], ids["b"], ids["d"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 3 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("idle enqueue in shuffle: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
	if res := nextResult(t, results); res.setup.TrackID != ids["d"] {
		t.Fatalf("idle enqueue played %s want d", res.setup.TrackID)
	}

	// Batch enqueue on another idle shuffle queue starts its first added track:
	// [a,c,b] + after current [e,f] -> [a,e,f,c,b] with the cursor on e (index
	// 1); only the suffix [f,c,b] re-rolls (reversed) -> [a,e,b,c,f]. A fresh
	// node keeps EOF auto-advance of the first playback from making the queue
	// busy.
	batchNode, batchSecret := h.register(t, "shuffle-idle-batch", true)
	if err := h.srv.SetQueue(batchNode, []string{ids["a"], ids["b"], ids["c"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(batchNode, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	batchReady := make(chan struct{}, 1)
	batchResults := make(chan epResult, 8)
	go runEndpointMulti(t, h.srv.Addr(), batchNode, batchSecret, batchReady, batchResults)
	<-batchReady

	q, sessionID, err = h.srv.EnqueueMany(context.Background(), batchNode, []string{ids["e"], ids["f"]}, true)
	if err != nil || sessionID == "" {
		t.Fatalf("batch enqueue while idle: %v session=%q", err, sessionID)
	}
	want = []string{ids["a"], ids["e"], ids["b"], ids["c"], ids["f"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 1 || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 {
		t.Fatalf("idle batch in shuffle: ids=%v pos=%d mode=%s order=%v", queueIDs(q), q.Position, q.Mode, q.ShuffleOrder)
	}
	if res := nextResult(t, batchResults); res.setup.TrackID != ids["e"] {
		t.Fatalf("idle batch played %s want e", res.setup.TrackID)
	}
}

func TestLegacyShuffleOrderMaterialisesBeforeEdits(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "legacy-edits", true)
	ids := h.addTracks(t, "a", "b", "c", "d")
	devKey := makeDeviceKey(nodeID, "default")
	seedLegacy := func() {
		t.Helper()
		idsJSON, _ := json.Marshal([]string{ids["a"], ids["b"], ids["c"]})
		orderJSON, _ := json.Marshal([]string{ids["c"], ids["a"], ids["b"]})
		if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)
			ON CONFLICT(device_key) DO UPDATE SET track_ids=excluded.track_ids,position=excluded.position,updated_at=excluded.updated_at,mode=excluded.mode,shuffle_order=excluded.shuffle_order`,
			devKey, string(idsJSON), 0, time.Now().Unix(), QueueModeShuffle, string(orderJSON)); err != nil {
			t.Fatalf("seed legacy row: %v", err)
		}
	}

	// Enqueue folds the legacy order in first: the cursor sat on a (index 0),
	// so the fold keeps [a] and arranges the unplayed suffix per the frozen
	// order [c,a,b] -> [a,c,b]; adding d then re-rolls the suffix only:
	// [a,c,b,d] -> [a,d,b,c].
	seedLegacy()
	q, _, err := h.srv.Enqueue(context.Background(), nodeID, ids["d"])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids["a"], ids["d"], ids["b"], ids["c"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 0 || len(q.ShuffleOrder) != 0 || q.Mode != QueueModeShuffle {
		t.Fatalf("legacy enqueue: ids=%v pos=%d order=%v", queueIDs(q), q.Position, q.ShuffleOrder)
	}

	// Batch insert-next likewise materialises before inserting after current,
	// then re-rolls the suffix around a: [a,d,c,b] -> [a,b,c,d].
	seedLegacy()
	q, _, err = h.srv.EnqueueMany(context.Background(), nodeID, []string{ids["d"]}, true)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{ids["a"], ids["b"], ids["c"], ids["d"]}
	if !equalStrings(queueIDs(q), want) || q.Position != 0 || len(q.ShuffleOrder) != 0 {
		t.Fatalf("legacy insert-next: ids=%v pos=%d order=%v", queueIDs(q), q.Position, q.ShuffleOrder)
	}

	// Jump indexes the materialised playback order, not the untouched list:
	// the fold keeps prefix [a] and orders the suffix per the frozen order,
	// giving [a,c,b].
	seedLegacy()
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 2); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("legacy jump: %v", err)
	}
	_, tr, st := queuePosition(t, h, nodeID)
	want = []string{ids["a"], ids["c"], ids["b"]}
	if tr != ids["b"] || st.Position != 2 || !equalStrings(queueIDs(st), want) || len(st.ShuffleOrder) != 0 {
		t.Fatalf("legacy jump: pos=%d track=%s ids=%v order=%v", st.Position, tr, queueIDs(st), st.ShuffleOrder)
	}
}

func TestShuffleReplaceAndPushAnchorFirstTrack(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-replace", true)
	ids := h.addTracks(t, "a", "b", "c", "d")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"]}
	if err := h.srv.SetQueue(nodeID, []string{ids["a"], ids["b"]}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}

	// Replacing the queue while shuffling randomises it immediately; the
	// requested starting entry stays first and becomes the cursor.
	if _, err := h.srv.ReplaceQueue(context.Background(), nodeID, list, 1); err != nil {
		t.Fatal(err)
	}
	pos, tr, q := queuePosition(t, h, nodeID)
	// anchor b, rest [a,c,d] reversed -> [b,d,c,a].
	want := []string{ids["b"], ids["d"], ids["c"], ids["a"]}
	if pos != 0 || tr != ids["b"] || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 || !equalStrings(queueIDs(q), want) {
		t.Fatalf("replace in shuffle: pos=%d track=%s mode=%s order=%v ids=%v", pos, tr, q.Mode, q.ShuffleOrder, queueIDs(q))
	}

	// Pushing a playlist follows the same rule: first entry anchored, rest shuffled.
	if _, err := h.srv.PushQueueDevice(context.Background(), nodeID, list, ""); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("push in shuffle: %v", err)
	}
	pos, tr, q = queuePosition(t, h, nodeID)
	// anchor a, rest [b,c,d] reversed -> [a,d,c,b].
	want = []string{ids["a"], ids["d"], ids["c"], ids["b"]}
	if pos != 0 || tr != ids["a"] || q.Mode != QueueModeShuffle || len(q.ShuffleOrder) != 0 || !equalStrings(queueIDs(q), want) {
		t.Fatalf("push in shuffle: pos=%d track=%s mode=%s order=%v ids=%v", pos, tr, q.Mode, q.ShuffleOrder, queueIDs(q))
	}

	// Outside shuffle, replacement and push keep the caller's order and cursor.
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeSequence); err != nil {
		t.Fatal(err)
	}
	if _, err := h.srv.ReplaceQueue(context.Background(), nodeID, list, 2); err != nil {
		t.Fatal(err)
	}
	if pos, tr, q := queuePosition(t, h, nodeID); pos != 2 || tr != ids["c"] || !equalStrings(queueIDs(q), list) {
		t.Fatalf("sequence replace: pos=%d track=%s ids=%v", pos, tr, queueIDs(q))
	}
}

// --- playback modes act on the unplayed suffix only ---

// TestShuffleUnplayedKeepsPlayedPrefix runs the suffix roll repeatedly with the
// real random source: the played prefix and the cursor never move, the suffix is
// always a permutation of itself, and it actually varies between rolls.
func TestShuffleUnplayedKeepsPlayedPrefix(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "g"}
	const pos = 3
	prefix := ids[:pos+1]
	suffix := ids[pos+1:]
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		got := shuffleUnplayed(ids, pos)
		if !equalStrings(got[:pos+1], prefix) {
			t.Fatalf("roll %d moved the played prefix: %v", i, got)
		}
		if !sameMultiset(got[pos+1:], suffix) {
			t.Fatalf("roll %d suffix is not a permutation: %v", i, got)
		}
		if !equalStrings(ids, []string{"a", "b", "c", "d", "e", "f", "g"}) {
			t.Fatalf("roll %d mutated the input slice: %v", i, ids)
		}
		seen[strings.Join(got[pos+1:], ",")] = true
	}
	if len(seen) < 2 {
		t.Fatalf("suffix never varied across 64 rolls: %v", seen)
	}
}

// TestShuffleUnplayedBoundaries covers the degenerate cursors and queues.
func TestShuffleUnplayedBoundaries(t *testing.T) {
	// Empty queue and nil stay empty.
	if got := shuffleUnplayed(nil, 0); len(got) != 0 {
		t.Fatalf("nil queue: %v", got)
	}
	if got := shuffleUnplayed([]string{}, 0); len(got) != 0 {
		t.Fatalf("empty queue: %v", got)
	}
	// Single element: nothing after the cursor.
	if got := shuffleUnplayed([]string{"a"}, 0); !equalStrings(got, []string{"a"}) {
		t.Fatalf("single element: %v", got)
	}
	ids := []string{"a", "b", "c"}
	// pos=0 keeps the current row and rolls the rest.
	if got := shuffleUnplayed(ids, 0); got[0] != "a" || !sameMultiset(got, ids) {
		t.Fatalf("pos 0: %v", got)
	}
	// pos at the tail: everything is played, the order is returned unchanged.
	if got := shuffleUnplayed(ids, 2); !equalStrings(got, ids) {
		t.Fatalf("pos at tail: %v", got)
	}
	// Out-of-range cursors degrade to the original order.
	for _, pos := range []int{-1, 3, 99} {
		if got := shuffleUnplayed(ids, pos); !equalStrings(got, ids) {
			t.Fatalf("pos %d: %v", pos, got)
		}
	}
}

// TestRestoreUnplayedFollowsSequenceOrder checks the exit-shuffle restore: the
// prefix and cursor stay, the suffix follows the saved order's relative
// sequence, and unusable saved orders leave the suffix alone.
func TestRestoreUnplayedFollowsSequenceOrder(t *testing.T) {
	ids := []string{"p1", "p2", "cur", "x", "y", "z"}
	const pos = 2
	// Saved linear order interleaves prefix and suffix entries; only the
	// suffix entries' relative order (z before x before y) matters.
	seq := []string{"z", "p2", "x", "p1", "y", "cur"}
	got := restoreUnplayed(ids, pos, seq)
	want := []string{"p1", "p2", "cur", "z", "x", "y"}
	if !equalStrings(got, want) {
		t.Fatalf("restore = %v, want %v", got, want)
	}
	// Duplicated tracks: the suffix keeps exactly its own multiset.
	dup := []string{"cur", "a", "b", "a"}
	got = restoreUnplayed(dup, 0, []string{"a", "b", "cur", "a"})
	if !equalStrings(got, []string{"cur", "a", "b", "a"}) || !sameMultiset(got, dup) {
		t.Fatalf("restore with duplicates = %v", got)
	}
	// A saved order missing suffix entries appends the leftovers after the
	// entries it does name, so nothing is dropped.
	got = restoreUnplayed(ids, pos, []string{"y"})
	if !equalStrings(got, []string{"p1", "p2", "cur", "y", "x", "z"}) {
		t.Fatalf("partial restore = %v", got)
	}
	// An empty saved order keeps the current suffix order.
	if got = restoreUnplayed(ids, pos, nil); !equalStrings(got, ids) {
		t.Fatalf("empty sequence restore = %v", got)
	}
	// Out-of-range cursors degrade to the current order.
	for _, p := range []int{-1, 6, 99} {
		if got = restoreUnplayed(ids, p, seq); !equalStrings(got, ids) {
			t.Fatalf("restore at pos %d = %v", p, got)
		}
	}
	// Empty queue.
	if got = restoreUnplayed([]string{}, 0, []string{}); len(got) != 0 {
		t.Fatalf("restore on empty queue = %v", got)
	}
}

// TestSetQueueModeShuffleKeepsPlayedPrefixAndCursor is the server-level contract:
// entering shuffle with a played prefix freezes that prefix and the cursor, and
// leaving shuffle restores only the unplayed suffix.
func TestSetQueueModeShuffleKeepsPlayedPrefixAndCursor(t *testing.T) {
	forceReverseShuffle(t)
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-prefix", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c", "d", "e")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"], ids["e"]}
	// The cursor sits on c after a and b already played.
	if err := h.srv.SetQueue(nodeID, list, 2); err != nil {
		t.Fatal(err)
	}

	// Entering shuffle: prefix [a,b,c] and pos 2 stay, suffix [d,e] rolls.
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil {
		t.Fatal(err)
	}
	if q.Position != 2 {
		t.Fatalf("entering shuffle moved the cursor: pos=%d", q.Position)
	}
	got := queueIDs(q)
	if !equalStrings(got[:3], list[:3]) {
		t.Fatalf("entering shuffle moved the played prefix: %v", got)
	}
	if !sameMultiset(got[3:], list[3:]) {
		t.Fatalf("suffix is not a permutation: %v", got)
	}
	if !equalStrings(got, []string{ids["a"], ids["b"], ids["c"], ids["e"], ids["d"]}) {
		t.Fatalf("deterministic suffix roll = %v", got)
	}
	if seq := storedQueueSequenceOrder(t, h, devKey); !equalStrings(seq, list) {
		t.Fatalf("sequence order = %v, want %v", seq, list)
	}

	// Leaving shuffle keeps prefix and cursor, and restores the suffix per the
	// saved linear order (d before e).
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil {
		t.Fatal(err)
	}
	if q.Position != 2 || !equalStrings(queueIDs(q), list) {
		t.Fatalf("exit shuffle = %v pos=%d, want %v at 2", queueIDs(q), q.Position, list)
	}

	// An invalid saved sequence order (a track that is not queued) leaves the
	// shuffled suffix untouched instead of corrupting the queue.
	if _, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle); err != nil {
		t.Fatal(err)
	}
	shuffled := storedQueueIDs(t, h, devKey)
	if _, err := h.st.DB.Exec(`UPDATE playback_queue SET sequence_order=? WHERE device_key=?`, `["bogus"]`, devKey); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeLoopAll)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(queueIDs(q), shuffled) || q.Position != 2 {
		t.Fatalf("invalid sequence order changed the queue: %v pos=%d, want %v at 2", queueIDs(q), q.Position, shuffled)
	}
	if seq := storedQueueSequenceOrder(t, h, devKey); len(seq) != 0 {
		t.Fatalf("sequence order not cleared on exit: %v", seq)
	}
}

// TestMaterialiseShuffleLegacyKeepsPlayedPrefix covers the legacy frozen-order
// fold: only the unplayed suffix follows the frozen order, the played prefix and
// the cursor stay where they were.
func TestMaterialiseShuffleLegacyKeepsPlayedPrefix(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "legacy-prefix", true)
	devKey := makeDeviceKey(nodeID, "default")
	ids := h.addTracks(t, "a", "b", "c", "d", "e")
	list := []string{ids["a"], ids["b"], ids["c"], ids["d"], ids["e"]}
	listJSON, _ := json.Marshal(list)
	// The frozen order disagrees with the stored list; the cursor sits on b.
	orderJSON, _ := json.Marshal([]string{ids["e"], ids["d"], ids["c"], ids["b"], ids["a"]})
	if _, err := h.st.DB.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order) VALUES(?,?,?,?,?,?)`,
		devKey, string(listJSON), 1, 9, QueueModeShuffle, string(orderJSON)); err != nil {
		t.Fatal(err)
	}
	// Any queue read folds the legacy row first; a jump does it explicitly.
	if _, err := h.srv.QueueJump(context.Background(), nodeID, 1); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("legacy jump: %v", err)
	}
	got := storedQueueIDs(t, h, devKey)
	// Prefix [a,b] stays; the suffix follows the frozen order: e,d,c.
	want := []string{ids["a"], ids["b"], ids["e"], ids["d"], ids["c"]}
	if !equalStrings(got, want) {
		t.Fatalf("legacy fold = %v, want %v", got, want)
	}
	if mode, order, _ := storedQueueMeta(t, h, devKey); mode != QueueModeShuffle || len(order) != 0 {
		t.Fatalf("legacy fold stored mode=%q order=%v", mode, order)
	}
	// The pre-shuffle list survives as sequence_order for the eventual exit.
	if seq := storedQueueSequenceOrder(t, h, devKey); !equalStrings(seq, list) {
		t.Fatalf("legacy fold sequence order = %v, want %v", seq, list)
	}
}

// TestShuffleModeUnplayedSuffixEdgeQueues checks the degenerate queue shapes
// end to end: an empty queue, a single track and a cursor on the last row all
// survive a shuffle round trip untouched.
func TestShuffleModeUnplayedSuffixEdgeQueues(t *testing.T) {
	h := setup(t)
	nodeID, _ := h.register(t, "shuffle-edge", true)
	ids := h.addTracks(t, "a", "b")

	// Empty queue: entering shuffle is a no-op that persists the mode.
	q, err := h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || q.Mode != QueueModeShuffle || len(q.Tracks) != 0 || q.Position != 0 {
		t.Fatalf("empty queue shuffle: %+v %v", q, err)
	}
	if q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence); err != nil || q.Mode != QueueModeSequence || len(q.Tracks) != 0 {
		t.Fatalf("empty queue exit: %+v %v", q, err)
	}

	// Single track: nothing to roll.
	if err := h.srv.SetQueue(nodeID, []string{ids["a"]}, 0); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || !equalStrings(queueIDs(q), []string{ids["a"]}) || q.Position != 0 {
		t.Fatalf("single track shuffle: %+v %v", q, err)
	}
	if q, err = h.srv.SetQueueMode(nodeID, QueueModeLoopOne); err != nil || !equalStrings(queueIDs(q), []string{ids["a"]}) || q.Position != 0 {
		t.Fatalf("single track exit: %+v %v", q, err)
	}

	// Cursor on the last row: the whole queue counts as played.
	if err := h.srv.SetQueue(nodeID, []string{ids["a"], ids["b"]}, 1); err != nil {
		t.Fatal(err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeShuffle)
	if err != nil || !equalStrings(queueIDs(q), []string{ids["a"], ids["b"]}) || q.Position != 1 {
		t.Fatalf("tail cursor shuffle: %+v %v", q, err)
	}
	q, err = h.srv.SetQueueMode(nodeID, QueueModeSequence)
	if err != nil || !equalStrings(queueIDs(q), []string{ids["a"], ids["b"]}) || q.Position != 1 {
		t.Fatalf("tail cursor exit: %+v %v", q, err)
	}
}
