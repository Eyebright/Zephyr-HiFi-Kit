package zatserver

import (
	"context"
)

// Single-item queue edits. They expose the local verbs the console and remote
// clients were missing (remove one row, move one row) while keeping every
// invariant of the whole-table commit path: the recalculation happens under the
// queue lock, the position is clamped into range, shuffle rows are folded
// through materialiseShuffle first so track_ids always name the playback order,
// and the cursor keeps pointing at the same track.
//
// Client indexes address the queue as the console displays it (the stored
// track_ids order). On a legacy row that still carries a frozen shuffle_order
// the fold may permute that list mid-edit, so the entry is re-located by track
// id afterwards; rows already materialised (the 0.97+ shape, shuffle_order
// empty) map one-to-one.

// RemoveQueueItemDevice deletes one entry from the device queue.
//
// Deleting a non-current entry only shifts the cursor when rows before it are
// removed; playback is untouched. Deleting the current entry follows the same
// step semantics as natural end-of-track auto-advance: loop_all wraps to the
// successor, while sequence, loop_one and the (materialised) shuffle order
// advance only when one exists — with no successor left, or once the queue
// empties, playback stops. The returned state is the stored queue; sessionID is
// non-empty when a successor started playing.
func (s *Server) RemoveQueueItemDevice(ctx context.Context, nodeID string, index int, deviceKey string) (QueueState, string, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, "", err
	}
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	if len(row.IDs) == 0 {
		s.qmu.Unlock()
		return QueueState{}, "", ErrQueueEmpty
	}
	if index < 0 || index >= len(row.IDs) {
		s.qmu.Unlock()
		return QueueState{}, "", ErrQueueIndex
	}
	// Anchor on track identity: the fold below may permute the list under the
	// client's index.
	targetID := row.IDs[index]
	curID := ""
	if row.Position >= 0 && row.Position < len(row.IDs) {
		curID = row.IDs[row.Position]
	}
	if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	ids, pos, mode := row.IDs, row.Position, row.Mode
	at := indexOf(ids, targetID)
	if at >= 0 {
		index = at
	} else {
		index = min(max(index, 0), len(ids)-1)
	}
	playing := curID != ""
	if playing {
		if p := indexOf(ids, curID); p >= 0 {
			pos = p
		} else {
			playing = false
		}
	}
	next := make([]string, 0, len(ids)-1)
	next = append(next, ids[:index]...)
	next = append(next, ids[index+1:]...)

	newPos := pos
	startID := ""
	stop := false
	switch {
	case len(next) == 0:
		newPos = 0
		stop = playing
	case index < pos:
		newPos = pos - 1 // the current entry slid left; it keeps playing
	case index > pos:
		newPos = pos // the current entry is untouched
	default: // the current entry was removed: advance like end-of-track would
		switch mode {
		case QueueModeLoopAll:
			newPos = pos % len(next)
			startID = next[newPos]
		default: // sequence, loop_one, shuffle: forward only, stop at the end
			// Shuffle walks its materialised order the same way and ends with it,
			// so deleting the last playing entry finishes the queue instead of
			// jumping back to the first track.
			if pos < len(next) {
				startID = next[pos]
			} else {
				newPos = len(next) - 1
				stop = true
			}
		}
	}
	if !playing {
		newPos = min(max(pos, 0), max(len(next)-1, 0))
		stop = false
	}
	if err := s.saveQueue(target.DeviceKey, next, newPos); err != nil {
		s.qmu.Unlock()
		return QueueState{}, "", err
	}
	q, err := s.queueLocked(target)
	s.qmu.Unlock()
	if err != nil {
		return QueueState{}, "", err
	}
	// The queue write already succeeded; a transport hiccup on the follow-up
	// play/stop must not surface as a failed edit, so these errors are dropped
	// and the next status poll reconciles the terminal.
	if stop {
		_ = s.StopDevice(nodeID, target.DeviceKey)
	} else if startID != "" {
		if sessionID, serr := s.StartPlayDevice(ctx, nodeID, startID, target.DeviceKey); serr == nil {
			return q, sessionID, nil
		}
	}
	return q, "", nil
}

// MoveQueueItemDevice relocates one entry, clamping the destination into range.
// It is a pure reorder: the cursor follows the moved track (or the shift) so the
// currently playing entry stays current. Shuffle rows are materialised first,
// which is exactly what a console drag commit means while shuffling: the visible
// order becomes the playback order.
func (s *Server) MoveQueueItemDevice(nodeID string, from, to int, deviceKey string) (QueueState, error) {
	target, err := s.resolveTarget(nodeID, deviceKey)
	if err != nil {
		return QueueState{}, err
	}
	s.qmu.Lock()
	row, err := s.loadQueue(target.DeviceKey)
	if err != nil {
		s.qmu.Unlock()
		return QueueState{}, err
	}
	if len(row.IDs) == 0 {
		s.qmu.Unlock()
		return QueueState{}, ErrQueueEmpty
	}
	if from < 0 || from >= len(row.IDs) {
		s.qmu.Unlock()
		return QueueState{}, ErrQueueIndex
	}
	movedID := row.IDs[from]
	anchorID := ""
	anchorHint := min(max(to, 0), len(row.IDs)-1)
	anchorID = row.IDs[anchorHint]
	curID := ""
	if row.Position >= 0 && row.Position < len(row.IDs) {
		curID = row.IDs[row.Position]
	}
	if row, err = s.materialiseShuffle(target.DeviceKey, row); err != nil {
		s.qmu.Unlock()
		return QueueState{}, err
	}
	ids := row.IDs
	at := indexOf(ids, movedID)
	if at < 0 {
		at = min(max(from, 0), len(ids)-1)
	}
	toIdx := indexOf(ids, anchorID)
	if toIdx < 0 {
		toIdx = min(max(to, 0), len(ids)-1)
	}
	pos := row.Position
	if curID != "" {
		if p := indexOf(ids, curID); p >= 0 {
			pos = p
		}
	}
	if at == toIdx {
		q, err := s.queueLocked(target)
		s.qmu.Unlock()
		return q, err
	}
	rest := make([]string, 0, len(ids))
	rest = append(rest, ids[:at]...)
	rest = append(rest, ids[at+1:]...)
	moved := make([]string, 0, len(ids))
	moved = append(moved, rest[:toIdx]...)
	moved = append(moved, ids[at])
	moved = append(moved, rest[toIdx:]...)
	newPos := indexOf(moved, curID)
	if newPos < 0 {
		newPos = min(max(pos, 0), len(moved)-1)
	}
	if err := s.saveQueue(target.DeviceKey, moved, newPos); err != nil {
		s.qmu.Unlock()
		return QueueState{}, err
	}
	q, err := s.queueLocked(target)
	s.qmu.Unlock()
	return q, err
}
