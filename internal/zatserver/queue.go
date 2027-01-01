package zatserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"
)

// Per-device playback queue. The queue lives server-side (one row per playback
// target); the terminal's prev/next controls and the console both drive it, and
// natural end-of-track advances it automatically.

var (
	// ErrQueueEmpty is returned when prev/next targets a node with no queue.
	ErrQueueEmpty = errors.New("播放队列为空")
	// ErrQueueEnd is returned when next is pressed on the last queue entry.
	ErrQueueEnd = errors.New("已是队列最后一首")
	// ErrQueueIndex is returned when a jump index is out of range.
	ErrQueueIndex = errors.New("队列位置无效")
	// ErrQueueMode is returned when an unknown playback mode is requested.
	ErrQueueMode = errors.New("队列播放模式无效")
)

// Persisted per-device playback modes.
const (
	QueueModeSequence = "sequence" // stop at the end of the queue
	QueueModeLoopAll  = "loop_all" // wrap to the first track after the last
	QueueModeLoopOne  = "loop_one" // repeat the current track at natural EOF
	QueueModeShuffle  = "shuffle"  // walk the materialised shuffled order once, then stop
)

// ValidQueueMode reports whether mode is a supported playback mode.
func ValidQueueMode(mode string) bool {
	switch mode {
	case QueueModeSequence, QueueModeLoopAll, QueueModeLoopOne, QueueModeShuffle:
		return true
	}
	return false
}

// shuffleShuffle is a seam for tests; production uses the global math/rand/v2
// source, which is seeded from the OS at startup.
var shuffleShuffle = rand.Shuffle

// QueueTrack is one queue entry with resolved library metadata. Missing marks
// entries whose track disappeared from the library since enqueueing.
type QueueTrack struct {
	TrackID     string `json:"track_id"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album"`
	AlbumArtist string `json:"album_artist,omitempty"`
	Composer    string `json:"composer,omitempty"`
	Genre       string `json:"genre,omitempty"`
	Year        int    `json:"year,omitempty"`
	DiscNumber  int    `json:"disc_number,omitempty"`
	TrackNumber int    `json:"track_number,omitempty"`
	RelPath     string `json:"rel_path,omitempty"`
	DurationMS  int    `json:"duration_ms"`
	Codec       string `json:"codec"`
	Container   string `json:"container,omitempty"`
	Rate        int    `json:"rate,omitempty"`
	Channels    int    `json:"channels,omitempty"`
	Bits        int    `json:"bits,omitempty"`
	BitRate     int    `json:"bit_rate,omitempty"`
	Size        int64  `json:"size,omitempty"`
	CoverHash   string `json:"cover_hash,omitempty"`
	Decodable   bool   `json:"decodable"`
	MQA         bool   `json:"mqa"`
	Missing     bool   `json:"missing"`
	// Reason is the 随意听 disclosure for this entry, filled in only by the web queue
	// handler from the live radio session. The queue itself stores ids, so no terminal
	// traffic carries this field and none has to know the radio exists.
	Reason string `json:"reason,omitempty"`
}

// QueueState is the persisted queue plus resolved track metadata.
type QueueState struct {
	NodeID       string       `json:"node_id"`
	DeviceKey    string       `json:"device_key"`
	HW           string       `json:"hw"`
	Tracks       []QueueTrack `json:"tracks"`
	Position     int          `json:"position"`
	Mode         string       `json:"mode"`
	ShuffleOrder []string     `json:"shuffle_order,omitempty"`
	UpdatedAt    int64        `json:"updated_at"`
}

// queueRow is the raw persisted queue: track order, cursor and mode metadata.
type queueRow struct {
	IDs           []string
	Position      int
	UpdatedAt     int64
	Mode          string
	ShuffleOrder  []string
	SequenceOrder []string
}

func (s *Server) loadQueue(deviceKey string) (queueRow, error) {
	var idsJSON, mode, orderJSON, sequenceJSON string
	var pos int
	var updatedAt int64
	err := s.reader().QueryRow(`SELECT track_ids,position,updated_at,mode,shuffle_order,sequence_order FROM playback_queue WHERE device_key=?`, deviceKey).
		Scan(&idsJSON, &pos, &updatedAt, &mode, &orderJSON, &sequenceJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return queueRow{IDs: []string{}, Mode: QueueModeSequence, ShuffleOrder: []string{}, SequenceOrder: []string{}}, nil
	}
	if err != nil {
		return queueRow{}, err
	}
	var ids []string
	if err := json.Unmarshal([]byte(idsJSON), &ids); err != nil {
		return queueRow{}, err
	}
	var order []string
	if orderJSON != "" {
		if err := json.Unmarshal([]byte(orderJSON), &order); err != nil {
			return queueRow{}, err
		}
	}
	var sequence []string
	if sequenceJSON != "" {
		if err := json.Unmarshal([]byte(sequenceJSON), &sequence); err != nil {
			return queueRow{}, err
		}
	}
	if ids == nil {
		ids = []string{}
	}
	if order == nil {
		order = []string{}
	}
	if sequence == nil {
		sequence = []string{}
	}
	// Rows written before the mode column existed (or by an older binary) keep
	// the historical behaviour.
	if !ValidQueueMode(mode) {
		mode = QueueModeSequence
	}
	return queueRow{IDs: ids, Position: pos, UpdatedAt: updatedAt, Mode: mode, ShuffleOrder: order, SequenceOrder: sequence}, nil
}

// saveQueue persists track order and cursor, preserving the device's playback
// mode. A stored shuffle order survives only untouched position writes: once the
// track list itself changes, the row is materialised or the order is dropped, so
// the visible track_ids always name the playback order.
func (s *Server) saveQueue(deviceKey string, ids []string, pos int) error {
	cur, err := s.loadQueue(deviceKey)
	if err != nil {
		return err
	}
	order := cur.ShuffleOrder
	switch {
	case !shuffleOrderValid(order, ids):
		order = []string{}
	case cur.Mode == QueueModeShuffle && !equalIDs(ids, cur.IDs):
		// A whole-table rewrite while shuffling (a drag reorder) is the user
		// naming the new playback order: the legacy frozen order must not
		// silently outrank it.
		order = []string{}
	}
	sequence := cur.SequenceOrder
	if cur.Mode != QueueModeShuffle {
		sequence = []string{}
	} else if !equalIDs(ids, cur.IDs) {
		sequence = reconcileSequenceOrder(sequence, cur.IDs, ids)
	}
	return s.saveQueueFull(deviceKey, ids, pos, cur.Mode, order, sequence)
}

// saveQueueFull writes every queue field at once (used by edits and mode changes).
func (s *Server) saveQueueFull(deviceKey string, ids []string, pos int, mode string, order, sequence []string) error {
	if ids == nil {
		ids = []string{}
	}
	if !ValidQueueMode(mode) {
		mode = QueueModeSequence
	}
	if order == nil {
		order = []string{}
	}
	if mode != QueueModeShuffle || !sequenceOrderValid(sequence, ids) {
		sequence = []string{}
	}
	if sequence == nil {
		sequence = []string{}
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	ob, err := json.Marshal(order)
	if err != nil {
		return err
	}
	sb, err := json.Marshal(sequence)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order,sequence_order) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(device_key) DO UPDATE SET track_ids=excluded.track_ids,position=excluded.position,
		updated_at=excluded.updated_at,mode=excluded.mode,shuffle_order=excluded.shuffle_order,sequence_order=excluded.sequence_order`,
		deviceKey, string(b), pos, time.Now().Unix(), mode, string(ob), string(sb))
	if err == nil {
		// The queue panel shares the bar's read: a reorder, a cursor move or a mode
		// switch should show up without waiting out the next poll.
		s.notePlayChanged()
	}
	return err
}

// sequenceOrderValid reports whether order is a permutation of ids, including
// the empty queue case.
func sequenceOrderValid(order, ids []string) bool {
	if len(ids) == 0 {
		return len(order) == 0
	}
	return shuffleOrderValid(order, ids)
}

// reconcileSequenceOrder carries a saved linear order across an edit of the
// shuffled queue: surviving entries keep their original relative positions and
// newly added entries are appended in their new order.
func reconcileSequenceOrder(order, oldIDs, newIDs []string) []string {
	if len(newIDs) == 0 {
		return []string{}
	}
	remaining := make(map[string]int, len(newIDs))
	for _, id := range newIDs {
		remaining[id]++
	}
	out := make([]string, 0, len(newIDs))
	if sequenceOrderValid(order, oldIDs) {
		for _, id := range order {
			if remaining[id] > 0 {
				out = append(out, id)
				remaining[id]--
			}
		}
	}
	for _, id := range newIDs {
		if remaining[id] > 0 {
			out = append(out, id)
			remaining[id]--
		}
	}
	return out
}

func insertIDs(base, added []string, at int) []string {
	if at < 0 {
		at = 0
	}
	if at > len(base) {
		at = len(base)
	}
	out := make([]string, 0, len(base)+len(added))
	out = append(out, base[:at]...)
	out = append(out, added...)
	out = append(out, base[at:]...)
	return out
}

// shuffleOrderValid reports whether order is a permutation of ids (same track
// multiset), i.e. it was generated for exactly this queue content.
func shuffleOrderValid(order, ids []string) bool {
	if len(order) != len(ids) || len(order) == 0 {
		return false
	}
	counts := make(map[string]int, len(ids))
	for _, id := range ids {
		counts[id]++
	}
	for _, id := range order {
		counts[id]--
		if counts[id] < 0 {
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

// shuffleAnchored builds a permutation of ids that keeps the current track at
// the front and randomises the rest, so the requested starting track plays
// first. A current track missing from the queue falls back to a plain
// permutation. This is whole-queue semantics and is only valid where no played
// history exists (ReplaceQueue / PushQueueDevice install a brand-new list);
// mode switches, adds and legacy folds must use shuffleUnplayed instead, which
// never touches rows before the cursor.
func shuffleAnchored(ids []string, current string) []string {
	if len(ids) < 2 {
		return append([]string(nil), ids...)
	}
	rest := make([]string, 0, len(ids)-1)
	found := false
	for _, id := range ids {
		if !found && id == current {
			found = true
			continue
		}
		rest = append(rest, id)
	}
	if !found {
		rest = append([]string(nil), ids...)
	}
	shuffleShuffle(len(rest), func(i, j int) { rest[i], rest[j] = rest[j], rest[i] })
	if !found {
		return rest
	}
	return append([]string{current}, rest...)
}

// shuffleUnplayed randomises only the unplayed tail of the queue. Rows before
// the cursor are already played and the current row stays put — the same rule
// the console applies to drag reorders (only rows after the cursor carry a
// grip) — so ids[:pos+1] is preserved verbatim while ids[pos+1:] becomes a
// fresh Fisher-Yates permutation. The cursor does not move. An out-of-range
// cursor or a tail shorter than two entries safely degrades to the original
// order.
func shuffleUnplayed(ids []string, pos int) []string {
	out := append([]string(nil), ids...)
	if pos < 0 || pos+1 >= len(out) {
		return out
	}
	tail := out[pos+1:]
	shuffleShuffle(len(tail), func(i, j int) { tail[i], tail[j] = tail[j], tail[i] })
	return out
}

// restoreUnplayed is the inverse of shuffleUnplayed for a saved linear order:
// the played prefix ids[:pos+1] (history plus the current row) keeps its
// materialised order and cursor, while the unplayed suffix is re-sorted to
// follow the relative order recorded in seq. Entries seq does not name keep
// their current relative order at the tail, so a stale or partial seq degrades
// to "leave the suffix alone" instead of corrupting the queue.
func restoreUnplayed(ids []string, pos int, seq []string) []string {
	out := append([]string(nil), ids...)
	if pos < 0 || pos >= len(out) {
		return out
	}
	suffix := out[pos+1:]
	remaining := make(map[string]int, len(suffix))
	for _, id := range suffix {
		remaining[id]++
	}
	picked := make([]string, 0, len(suffix))
	for _, id := range seq {
		if remaining[id] > 0 {
			picked = append(picked, id)
			remaining[id]--
		}
	}
	for _, id := range suffix {
		if remaining[id] > 0 {
			picked = append(picked, id)
			remaining[id]--
		}
	}
	head := append([]string(nil), out[:pos+1]...)
	return append(head, picked...)
}

func equalIDs(a, b []string) bool {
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

// materialiseShuffle folds a legacy frozen shuffle_order into the queue's own
// track list so track_ids alone describe the playback order, then clears the
// stored order. The fold only touches the unplayed suffix: the played prefix
// and the current row keep their stored positions and the cursor does not move
// (the same rule as mode switches and shuffle adds), with the suffix arranged
// by the frozen order's relative sequence. An invalid frozen order falls back
// to a fresh suffix-only shuffle. The pre-shuffle track_ids are kept as
// sequence_order so leaving shuffle still restores the original linear queue.
// It is idempotent: rows that are already materialised (no stored order) are
// returned untouched. Callers hold qmu.
func (s *Server) materialiseShuffle(deviceKey string, row queueRow) (queueRow, error) {
	if row.Mode != QueueModeShuffle || len(row.ShuffleOrder) == 0 {
		return row, nil
	}
	pos := row.Position
	if pos < 0 || pos >= len(row.IDs) {
		pos = 0
	}
	sequence := append([]string(nil), row.IDs...)
	var ids []string
	if shuffleOrderValid(row.ShuffleOrder, row.IDs) {
		ids = restoreUnplayed(row.IDs, pos, row.ShuffleOrder)
	} else {
		ids = shuffleUnplayed(row.IDs, pos)
	}
	if err := s.saveQueueFull(deviceKey, ids, pos, row.Mode, nil, sequence); err != nil {
		return row, err
	}
	return queueRow{IDs: ids, Position: pos, UpdatedAt: row.UpdatedAt, Mode: row.Mode, ShuffleOrder: []string{}, SequenceOrder: sequence}, nil
}

func indexOf(list []string, v string) int {
	for i, s := range list {
		if s == v {
			return i
		}
	}
	return -1
}

// Queue reports the node's active queue with resolved track metadata.
func (s *Server) Queue(nodeID string) (QueueState, error) {
	return s.queueDevice(s.activeTarget(nodeID))
}

func (s *Server) QueueDevice(nodeID, deviceKey string) (QueueState, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, err
	}
	return s.queueDevice(target)
}

func (s *Server) queueDevice(target playbackTarget) (QueueState, error) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	return s.queueLocked(target)
}

func (s *Server) queueLocked(target playbackTarget) (QueueState, error) {
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		return QueueState{}, err
	}
	q := QueueState{NodeID: target.NodeID, DeviceKey: target.DeviceKey, HW: target.HW,
		Tracks: []QueueTrack{}, Position: row.Position, Mode: row.Mode,
		ShuffleOrder: row.ShuffleOrder, UpdatedAt: row.UpdatedAt}
	for _, id := range row.IDs {
		qt := QueueTrack{TrackID: id}
		if t, err := s.lib.GetTrack(id); err == nil {
			qt.Title, qt.Artist, qt.Album = t.Title, t.Artist, t.Album
			qt.AlbumArtist, qt.Composer, qt.Genre, qt.Year = t.AlbumArtist, t.Composer, t.Genre, t.Year
			qt.DiscNumber, qt.TrackNumber, qt.RelPath = t.DiscNumber, t.TrackNumber, t.RelPath
			qt.DurationMS, qt.Codec, qt.Container, qt.Decodable, qt.MQA = t.DurationMS, t.Codec, t.Container, t.Decodable, t.MQA
			qt.Rate, qt.Channels, qt.Bits, qt.BitRate = t.Rate, t.Channels, t.Bits, t.EffectiveBitRate()
			qt.Size, qt.CoverHash = t.Size, t.CoverHash
		} else {
			qt.Missing = true
		}
		q.Tracks = append(q.Tracks, qt)
	}
	return q, nil
}

// SetQueue replaces the whole queue (console reorder / remove / clear). It does
// not start playback; position is clamped into range. The playback mode is
// preserved; a shuffle order is dropped because the track set changed.
func (s *Server) SetQueue(nodeID string, ids []string, pos int) error {
	return s.setQueueDevice(s.activeTarget(nodeID), ids, pos)
}

func (s *Server) SetQueueDevice(nodeID, deviceKey string, ids []string, pos int) error {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return err
	}
	return s.setQueueDevice(target, ids, pos)
}

func (s *Server) setQueueDevice(target playbackTarget, ids []string, pos int) error {
	for _, id := range ids {
		if _, err := s.lib.GetTrack(id); err != nil {
			return fmt.Errorf("曲目不存在：%s", id)
		}
	}
	if pos < 0 {
		pos = 0
	}
	if pos >= len(ids) {
		pos = len(ids) - 1
	}
	if pos < 0 {
		pos = 0
	}
	s.qmu.Lock()
	err := s.saveQueue(target.DeviceKey, ids, pos)
	s.qmu.Unlock()
	if err != nil {
		return err
	}
	// 清空整条队列是「这条串我不想再听」的明确说法，所以顺手停掉随意听：不停的话下一拍
	// 补排就会把曲目填回来，清空看起来像失灵。放在 qmu 释放之后做，radio 的补排链路反过来
	// 是持着 radio 锁再拿队列锁，嵌套顺序不能在这里颠倒。
	if len(ids) == 0 {
		if _, err := s.radioStopTarget(target); err != nil {
			slog.Warn("radio stop after queue clear failed", "device", target.DeviceKey, "err", err)
		}
	}
	return nil
}

// SetQueueMode persists the device's playback mode and returns the new state.
// Playback modes only ever act on the unplayed part of the queue: rows before
// the cursor are already played and the current row stays put, mirroring the
// console rule that only the unplayed suffix can be reordered. Enabling
// shuffle materialises a Fisher-Yates permutation of the unplayed suffix into
// the queue itself while the played prefix and cursor keep their positions;
// the pre-shuffle order is kept in sequence_order. Leaving shuffle keeps the
// played prefix in its materialised order and restores only the unplayed
// suffix to its saved relative linear order; rows that never stored one (such
// as legacy materialised rows) keep their current order.
func (s *Server) SetQueueMode(nodeID, mode string) (QueueState, error) {
	return s.setQueueModeDevice(s.activeTarget(nodeID), mode)
}

func (s *Server) SetQueueModeDevice(nodeID, deviceKey, mode string) (QueueState, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, err
	}
	return s.setQueueModeDevice(target, mode)
}

func (s *Server) setQueueModeDevice(target playbackTarget, mode string) (QueueState, error) {
	if !ValidQueueMode(mode) {
		return QueueState{}, ErrQueueMode
	}
	s.qmu.Lock()
	defer s.qmu.Unlock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		return QueueState{}, err
	}
	if row.Mode == QueueModeShuffle {
		if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
			return QueueState{}, err
		}
	}
	ids, pos := row.IDs, row.Position
	sequence := row.SequenceOrder
	switch {
	case mode == QueueModeShuffle && row.Mode != QueueModeShuffle:
		// Entering shuffle only randomises the unplayed suffix: the played
		// prefix and the current row keep their positions (played history must
		// never be rearranged) and the cursor stays where it is.
		sequence = append([]string(nil), ids...)
		ids = shuffleUnplayed(ids, pos)
	case mode != QueueModeShuffle && row.Mode == QueueModeShuffle:
		// Leaving shuffle keeps the played prefix and the current row in their
		// materialised order and restores only the unplayed suffix to the saved
		// linear order's relative sequence; without a valid saved order the
		// suffix stays as it is.
		if sequenceOrderValid(sequence, ids) {
			ids = restoreUnplayed(ids, pos, sequence)
		}
		sequence = nil
	case mode != QueueModeShuffle:
		sequence = nil
	}
	if err := s.saveQueueFull(target.DeviceKey, ids, pos, mode, nil, sequence); err != nil {
		return QueueState{}, err
	}
	return s.queueLocked(target)
}

// startsIdle reports whether queue edits on this device should start playback:
// the terminal is connected and this device is neither playing nor paused.
func (s *Server) startsIdle(nodeID, deviceKey string) bool {
	if !s.Connected(nodeID) {
		return false
	}
	st, err := s.StatusDevice(nodeID, deviceKey)
	return err == nil && st.Connected && !st.Playing && st.State != "paused"
}

// Enqueue appends a track and starts it when the device is idle, even if the
// queue already holds entries, so library actions always produce sound.
func (s *Server) Enqueue(ctx context.Context, nodeID, trackID string) (QueueState, string, error) {
	return s.enqueueDevice(ctx, s.activeTarget(nodeID), trackID)
}

func (s *Server) EnqueueDevice(ctx context.Context, nodeID, trackID, deviceKey string) (QueueState, string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, "", err
	}
	return s.enqueueDevice(ctx, target, trackID)
}

func (s *Server) enqueueDevice(ctx context.Context, target playbackTarget, trackID string) (QueueState, string, error) {
	if _, err := s.lib.GetTrack(trackID); err != nil {
		return QueueState{}, "", fmt.Errorf("曲目不存在：%s", trackID)
	}
	autoPlay := s.startsIdle(target.NodeID, target.DeviceKey)
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	ids, pos := row.IDs, row.Position
	ids = append(ids, trackID)
	if autoPlay {
		pos = len(ids) - 1
	}
	// In shuffle mode adding entries only re-rolls the unplayed suffix: the
	// played prefix, the current row and the cursor keep their positions. When
	// the add itself starts playback the cursor lands on the new track, so
	// nothing unplayed remains and the order is left alone.
	if row.Mode == QueueModeShuffle {
		ids = shuffleUnplayed(ids, pos)
	}
	if err := s.saveQueue(target.DeviceKey, ids, pos); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	q, err := s.queueLocked(target)
	s.qmu.Unlock()
	if err != nil {
		return QueueState{}, "", err
	}
	sessionID := ""
	if autoPlay {
		sessionID, err = s.StartPlayDevice(ctx, target.NodeID, trackID, target.DeviceKey)
		if err != nil {
			return q, "", err
		}
	}
	return q, sessionID, nil
}

// EnqueueMany appends or inserts tracks. When the device is idle the first
// added track becomes current and plays immediately, regardless of queue
// content; while playing, queue edits never interrupt the stream.
func (s *Server) EnqueueMany(ctx context.Context, nodeID string, trackIDs []string, next bool) (QueueState, string, error) {
	return s.enqueueManyDevice(ctx, s.activeTarget(nodeID), trackIDs, next, startAddedRow)
}

func (s *Server) EnqueueManyDevice(ctx context.Context, nodeID string, trackIDs []string, next bool, deviceKey string) (QueueState, string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, "", err
	}
	return s.enqueueManyDevice(ctx, target, trackIDs, next, startAddedRow)
}

// autoStart decides which row an idle device begins playing once a batch enqueue lands.
type autoStart int

const (
	// noAutoStart only extends the queue. A filler running inside a step must not choose the
	// next track, or it races the one that step is about to begin.
	noAutoStart autoStart = iota
	// startAddedRow makes the first added track current even while unplayed rows remain, so a
	// library gesture always produces sound.
	startAddedRow
	// startQueuedRow plays the oldest row already waiting and reaches the batch only once the
	// tail is gone. Radio extends the queue; it does not get to replace what the listener put
	// in it.
	startQueuedRow
)

// enqueueManyDevice appends or inserts trackIDs. start tells apart the three reasons a batch
// lands: a listener editing the queue, a background filler extending it mid-step, and radio
// starting on a queue that still has runway.
func (s *Server) enqueueManyDevice(ctx context.Context, target playbackTarget, trackIDs []string, next bool, start autoStart) (QueueState, string, error) {
	if len(trackIDs) == 0 || len(trackIDs) > 10000 {
		return QueueState{}, "", fmt.Errorf("批量曲目数量需在 1..10000")
	}
	for _, id := range trackIDs {
		t, err := s.lib.GetTrack(id)
		if err != nil || !t.Decodable {
			return QueueState{}, "", fmt.Errorf("曲目不存在或无法解码：%s", id)
		}
	}
	autoPlay := start != noAutoStart && s.startsIdle(target.NodeID, target.DeviceKey)
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	ids, pos := row.IDs, row.Position
	nextRow := max(pos+1, 0)
	cur := ""
	if pos >= 0 && pos < len(ids) {
		cur = ids[pos]
	}
	if len(ids)+len(trackIDs) > 10000 {
		s.qmu.Unlock()
		return QueueState{}, "", fmt.Errorf("队列最多容纳 10000 首曲目")
	}
	empty := len(ids) == 0
	at := len(ids)
	if next && !empty {
		at = min(max(pos+1, 0), len(ids))
	}
	merged := make([]string, 0, len(ids)+len(trackIDs))
	merged = append(merged, ids[:at]...)
	merged = append(merged, trackIDs...)
	merged = append(merged, ids[at:]...)
	if empty {
		pos = 0
	}
	if autoPlay {
		if start == startQueuedRow && nextRow < at {
			pos = nextRow
		} else {
			pos = at
		}
	}
	// In shuffle mode adding entries only re-rolls the unplayed suffix: the
	// played prefix, the current (or newly started) row and the cursor keep
	// their positions. The preserved linear order follows sequence-mode
	// insertion semantics.
	if row.Mode == QueueModeShuffle {
		hasSequence := sequenceOrderValid(row.SequenceOrder, ids)
		var sequence []string
		if hasSequence {
			atSeq := len(row.SequenceOrder)
			if next && cur != "" {
				if idx := indexOf(row.SequenceOrder, cur); idx >= 0 {
					atSeq = idx + 1
				}
			}
			sequence = insertIDs(row.SequenceOrder, trackIDs, atSeq)
		} else {
			sequence = append([]string(nil), merged...)
		}
		merged = shuffleUnplayed(merged, pos)
		if err = s.saveQueueFull(target.DeviceKey, merged, pos, row.Mode, nil, sequence); err != nil {
			s.qmu.Unlock()
			return QueueState{}, "", err
		}
	} else if err = s.saveQueue(target.DeviceKey, merged, pos); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	q, err := s.queueLocked(target)
	s.qmu.Unlock()
	if err != nil {
		return QueueState{}, "", err
	}
	sessionID := ""
	if autoPlay {
		// merged[pos] is trackIDs[0] whenever the cursor lands on the insertion point, and the
		// queued row ahead of it otherwise. The shuffle branch re-rolls only the unplayed
		// suffix, so the cursor row survives the re-roll either way.
		sessionID, err = s.StartPlayDevice(ctx, target.NodeID, merged[pos], target.DeviceKey)
	}
	return q, sessionID, err
}

// ReplaceQueue swaps the queue and, unlike SetQueue, starts the selected entry
// when the device is idle. Console reorders keep using SetQueue.
func (s *Server) ReplaceQueue(ctx context.Context, nodeID string, ids []string, pos int) (string, error) {
	return s.replaceQueueDevice(ctx, s.activeTarget(nodeID), ids, pos)
}

func (s *Server) ReplaceQueueDevice(ctx context.Context, nodeID string, ids []string, pos int, deviceKey string) (string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	return s.replaceQueueDevice(ctx, target, ids, pos)
}

func (s *Server) replaceQueueDevice(ctx context.Context, target playbackTarget, ids []string, pos int) (string, error) {
	for _, id := range ids {
		if _, err := s.lib.GetTrack(id); err != nil {
			return "", fmt.Errorf("曲目不存在：%s", id)
		}
	}
	if pos < 0 {
		pos = 0
	}
	if pos >= len(ids) {
		pos = len(ids) - 1
	}
	if pos < 0 {
		pos = 0
	}
	autoPlay := s.startsIdle(target.NodeID, target.DeviceKey)
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return "", err
	}
	order, at := ids, pos
	sequence := []string(nil)
	if row.Mode == QueueModeShuffle {
		sequence = append([]string(nil), ids...)
		if len(ids) > 1 {
			// Playing a new album or list while shuffling randomises it at once,
			// keeping the requested starting track first so it still plays next.
			// A replacement installs a brand-new queue with no played history,
			// so the whole-queue shuffleAnchored semantics are correct here
			// (unlike mode switches and adds, which only touch the unplayed
			// suffix).
			order, at = shuffleAnchored(ids, ids[pos]), 0
		}
	}
	if err := s.saveQueueFull(target.DeviceKey, order, at, row.Mode, nil, sequence); err != nil {
		s.qmu.Unlock()
		return "", err
	}
	s.qmu.Unlock()
	if !autoPlay || len(order) == 0 {
		return "", nil
	}
	return s.StartPlayDevice(ctx, target.NodeID, order[at], target.DeviceKey)
}

// PushQueueDevice replaces the queue and starts its first entry. In shuffle
// mode the new order is shuffled immediately with the first entry anchored at
// the front, so playlists behave like any other replaced queue.
func (s *Server) PushQueueDevice(ctx context.Context, nodeID string, ids []string, deviceKey string) (string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	return s.pushQueueDevice(ctx, target, ids)
}

func (s *Server) pushQueueDevice(ctx context.Context, target playbackTarget, ids []string) (string, error) {
	if len(ids) == 0 {
		return "", ErrQueueEmpty
	}
	for _, id := range ids {
		if _, err := s.lib.GetTrack(id); err != nil {
			return "", fmt.Errorf("曲目不存在：%s", id)
		}
	}
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return "", err
	}
	order := ids
	sequence := []string(nil)
	if row.Mode == QueueModeShuffle {
		sequence = append([]string(nil), ids...)
		order = shuffleAnchored(ids, ids[0])
	}
	if err := s.saveQueueFull(target.DeviceKey, order, 0, row.Mode, nil, sequence); err != nil {
		s.qmu.Unlock()
		return "", err
	}
	s.qmu.Unlock()
	return s.StartPlayDevice(ctx, target.NodeID, order[0], target.DeviceKey)
}

// QueueJump plays the entry at index and persists the new position.
func (s *Server) QueueJump(ctx context.Context, nodeID string, index int) (string, error) {
	return s.queueJumpDevice(ctx, s.activeTarget(nodeID), index)
}

func (s *Server) QueueJumpDevice(ctx context.Context, nodeID string, index int, deviceKey string) (string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	return s.queueJumpDevice(ctx, target, index)
}

func (s *Server) queueJumpDevice(ctx context.Context, target playbackTarget, index int) (string, error) {
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return "", err
	}
	if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
		s.qmu.Unlock()
		return "", err
	}
	if len(row.IDs) == 0 {
		s.qmu.Unlock()
		return "", ErrQueueEmpty
	}
	if index < 0 || index >= len(row.IDs) {
		s.qmu.Unlock()
		return "", ErrQueueIndex
	}
	if err := s.saveQueue(target.DeviceKey, row.IDs, index); err != nil {
		s.qmu.Unlock()
		return "", err
	}
	s.qmu.Unlock()
	return s.StartPlayDevice(ctx, target.NodeID, row.IDs[index], target.DeviceKey)
}

// QueueNext advances to the next entry and plays it. sequence/loop_one stop at
// the last entry; loop_all and shuffle wrap around.
func (s *Server) QueueNext(ctx context.Context, nodeID string) (string, error) {
	return s.queueStep(ctx, s.activeTarget(nodeID), 1)
}

func (s *Server) QueueNextDevice(ctx context.Context, nodeID, deviceKey string) (string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	return s.queueStep(ctx, target, 1)
}

// QueuePrev goes back one entry and plays it; at the first entry sequence and
// loop_one restart the current track while loop_all and shuffle wrap to the last.
func (s *Server) QueuePrev(ctx context.Context, nodeID string) (string, error) {
	return s.queueStep(ctx, s.activeTarget(nodeID), -1)
}

func (s *Server) QueuePrevDevice(ctx context.Context, nodeID, deviceKey string) (string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return "", err
	}
	return s.queueStep(ctx, target, -1)
}

func (s *Server) queueStep(ctx context.Context, target playbackTarget, delta int) (string, error) {
	if delta > 0 {
		// Radio keeps a runway ahead of the cursor, so a manual next on the last entry
		// plays the newly appended track instead of reporting the queue end. No-op, at
		// the cost of one map read, when the device has no session.
		s.radioTopUp(ctx, target, noAutoStart)
	}
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return "", err
	}
	ids, pos := row.IDs, row.Position
	if len(ids) == 0 {
		s.qmu.Unlock()
		return "", ErrQueueEmpty
	}
	next := pos
	switch row.Mode {
	case QueueModeShuffle:
		// The materialised list is the playback order: step it with wraparound,
		// folding a legacy frozen order in first if one is still stored.
		if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
			s.qmu.Unlock()
			return "", err
		}
		ids, pos = row.IDs, row.Position
		if pos < 0 || pos >= len(ids) {
			pos = 0
		}
		next = pos + delta
		if next >= len(ids) {
			next = 0
		}
		if next < 0 {
			next = len(ids) - 1
		}
		if err := s.saveQueue(target.DeviceKey, ids, next); err != nil {
			s.qmu.Unlock()
			return "", err
		}
	case QueueModeLoopAll:
		next = pos + delta
		if next >= len(ids) {
			next = 0
		}
		if next < 0 {
			next = len(ids) - 1
		}
		if err := s.saveQueue(target.DeviceKey, ids, next); err != nil {
			s.qmu.Unlock()
			return "", err
		}
	default: // sequence, loop_one: manual next does not stick or wrap
		next = pos + delta
		if next >= len(ids) {
			s.qmu.Unlock()
			return "", ErrQueueEnd
		}
		if next < 0 {
			next = 0
		}
		if err := s.saveQueue(target.DeviceKey, ids, next); err != nil {
			s.qmu.Unlock()
			return "", err
		}
	}
	s.qmu.Unlock()
	return s.StartPlayDevice(ctx, target.NodeID, ids[next], target.DeviceKey)
}

// beginAdvance claims the one auto-advance allowed per device. Every superseded
// stream still reports its own end, so several finished sessions can each ask
// for the "next" track; without this they race into startPlayDevice together.
func (s *Server) beginAdvance(deviceKey string) bool {
	s.advanceMu.Lock()
	defer s.advanceMu.Unlock()
	if s.advancing == nil {
		s.advancing = make(map[string]bool, 2)
	}
	if s.advancing[deviceKey] {
		return false
	}
	s.advancing[deviceKey] = true
	return true
}

func (s *Server) endAdvance(deviceKey string) {
	s.advanceMu.Lock()
	delete(s.advancing, deviceKey)
	s.advanceMu.Unlock()
}

// spawnAdvance claims the device's single auto-advance slot synchronously, then
// runs the advance in the background. The stream teardown calls it while the
// endpoint still reads as playing, so an observer that waits for the node to go
// idle can never slip a queue rewrite into the window between the old session
// ending and the advance reserving the next one.
func (s *Server) spawnAdvance(deviceKey, finishedTrackID string) {
	if !s.beginAdvance(deviceKey) {
		slog.Info("zat queue auto-advance skipped", "device_key", deviceKey, "track", finishedTrackID)
		return
	}
	go func() {
		defer s.endAdvance(deviceKey)
		s.autoAdvanceClaimed(deviceKey, finishedTrackID)
	}()
}

// advanceInflight reports whether an auto-advance currently holds this device's
// claim. Together with an idle-node check it lets a caller wait for the queue to
// settle, not merely for the old stream to stop.
func (s *Server) advanceInflight(deviceKey string) bool {
	s.advanceMu.Lock()
	defer s.advanceMu.Unlock()
	return s.advancing[deviceKey]
}

// autoAdvance runs after a stream ends naturally (EOF): if the finished track
// is still the queued current entry, apply that device's playback mode. Only
// loop_all and loop_one keep playing past the last entry; sequence and shuffle
// end playback there, so a shuffled queue plays every track exactly once.
func (s *Server) autoAdvance(deviceKey, finishedTrackID string) {
	if !s.beginAdvance(deviceKey) {
		slog.Info("zat queue auto-advance skipped", "device_key", deviceKey, "track", finishedTrackID)
		return
	}
	defer s.endAdvance(deviceKey)
	s.autoAdvanceClaimed(deviceKey, finishedTrackID)
}

// autoAdvanceClaimed is autoAdvance with the single-flight claim already held;
// callers must pair it with endAdvance when they return.
func (s *Server) autoAdvanceClaimed(deviceKey, finishedTrackID string) {
	nodeID, err := s.targetNodeID(deviceKey)
	if err != nil {
		return
	}
	target, err := parseDeviceKey(nodeID, deviceKey)
	if err != nil {
		return
	}
	// End of track is the other way a queue runs out, so the runway is filled here too:
	// that is what makes sequence mode's stop-at-the-tail unreachable while radio is on.
	s.radioTopUp(context.Background(), target, noAutoStart)
	s.qmu.Lock()
	row, err := s.loadQueue(deviceKey)
	ids, pos := row.IDs, row.Position
	if err != nil || len(ids) == 0 || pos < 0 || pos >= len(ids) || ids[pos] != finishedTrackID {
		s.qmu.Unlock()
		return
	}
	next := pos
	order := row.ShuffleOrder
	sequence := row.SequenceOrder
	switch row.Mode {
	case QueueModeLoopOne:
		// Replay the same entry; the queue position does not move.
	case QueueModeLoopAll:
		next = (pos + 1) % len(ids)
	case QueueModeShuffle:
		// Walk the materialised order once and stop at its tail: "随机" re-rolls
		// the order, it does not promise an endless cycle. EOF on the last entry
		// leaves the cursor there and ends playback, exactly like sequence. The
		// legacy frozen order is still folded in first, but only when the queue
		// has somewhere left to go, so a finished shuffle row is never rewritten.
		if pos+1 >= len(ids) {
			s.qmu.Unlock()
			return
		}
		if row, err = s.materialiseShuffle(deviceKey, row); err != nil {
			s.qmu.Unlock()
			return
		}
		ids, pos, order = row.IDs, row.Position, row.ShuffleOrder
		sequence = row.SequenceOrder
		next = pos + 1
	default: // sequence: stop at the end
		if pos+1 >= len(ids) {
			s.qmu.Unlock()
			return
		}
		next = pos + 1
	}
	if next != pos || row.Mode == QueueModeShuffle {
		if err := s.saveQueueFull(deviceKey, ids, next, row.Mode, order, sequence); err != nil {
			s.qmu.Unlock()
			return
		}
	}
	trackID := ids[next]
	s.qmu.Unlock()
	if _, err := s.StartPlayDevice(context.Background(), nodeID, trackID, deviceKey); err != nil {
		slog.Warn("zat queue auto-advance", "node", nodeID, "device_key", deviceKey, "track", trackID, "err", err)
	}
}

// peekNextTrack reports the entry the queue would advance to after currentID,
// without moving the cursor. It mirrors autoAdvanceClaimed's selection so the
// DLNA next-URI preload names exactly what the advance would play; when the
// two ever disagree, the preload is merely wasted work, never a wrong track.
func (s *Server) peekNextTrack(deviceKey, currentID string) (string, bool) {
	s.qmu.Lock()
	defer s.qmu.Unlock()
	row, err := s.loadQueue(deviceKey)
	if err != nil || len(row.IDs) == 0 {
		return "", false
	}
	pos := row.Position
	if pos < 0 || pos >= len(row.IDs) || row.IDs[pos] != currentID {
		return "", false
	}
	switch row.Mode {
	case QueueModeLoopOne:
		return currentID, true
	case QueueModeLoopAll:
		return row.IDs[(pos+1)%len(row.IDs)], true
	default: // sequence and materialised shuffle both walk the stored order
		if pos+1 >= len(row.IDs) {
			return "", false
		}
		return row.IDs[pos+1], true
	}
}
