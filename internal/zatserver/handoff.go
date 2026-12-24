package zatserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrPlaybackHandoffSameDevice    = errors.New("源和目标播放设备不能相同")
	ErrPlaybackHandoffEmpty         = errors.New("源播放队列为空")
	ErrPlaybackHandoffSession       = errors.New("源播放会话已变化，请刷新后重试")
	ErrPlaybackHandoffTargetBusy    = errors.New("目标设备已有队列或播放会话，请确认后替换")
	ErrPlaybackHandoffTargetChanged = errors.New("目标播放会话未能保持，请刷新后重试")
)

type HandoffResult struct {
	SourceDeviceKey string     `json:"source_device_key"`
	TargetDeviceKey string     `json:"target_device_key"`
	SessionID       string     `json:"session_id"`
	Queue           QueueState `json:"queue"`
	Status          PlayStatus `json:"status"`
}

type handoffSnapshot struct {
	endpoint *endpoint
	target   playbackTarget
	row      queueRow
	status   PlayStatus
}

func (s *Server) HandoffPlayback(ctx context.Context, sourceDeviceKey, targetDeviceKey, sessionID string, allowReplace bool) (HandoffResult, error) {
	if sourceDeviceKey == "" || targetDeviceKey == "" {
		return HandoffResult{}, ErrInvalidDeviceKey
	}
	if sourceDeviceKey == targetDeviceKey {
		return HandoffResult{}, ErrPlaybackHandoffSameDevice
	}
	sourceNodeID, err := s.targetNodeID(sourceDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	targetNodeID, err := s.targetNodeID(targetDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}

	s.handoffMu.Lock()
	defer s.handoffMu.Unlock()
	s.qmu.Lock()
	defer s.qmu.Unlock()

	sourceEndpoint, sourceTarget, err := s.resolveConnectedTarget(sourceNodeID, sourceDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	targetEndpoint, targetTarget, err := s.resolveConnectedTarget(targetNodeID, targetDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	sourceRow, err := s.loadQueue(sourceDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	targetRow, err := s.loadQueue(targetDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	sourceStatus, err := s.StatusDevice(sourceNodeID, sourceDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	targetStatus, err := s.StatusDevice(targetNodeID, targetDeviceKey)
	if err != nil {
		return HandoffResult{}, err
	}
	if sourceStatus.SessionID != sessionID {
		return HandoffResult{}, ErrPlaybackHandoffSession
	}
	if len(sourceRow.IDs) == 0 && sessionID == "" {
		return HandoffResult{}, ErrPlaybackHandoffEmpty
	}
	if (len(targetRow.IDs) > 0 || targetStatus.SessionID != "") && !allowReplace {
		return HandoffResult{}, ErrPlaybackHandoffTargetBusy
	}

	source := handoffSnapshot{endpoint: sourceEndpoint, target: sourceTarget, row: sourceRow, status: sourceStatus}
	target := handoffSnapshot{endpoint: targetEndpoint, target: targetTarget, row: targetRow, status: targetStatus}
	if err := s.saveQueueFull(targetDeviceKey, sourceRow.IDs, sourceRow.Position, sourceRow.Mode, sourceRow.ShuffleOrder, sourceRow.SequenceOrder); err != nil {
		_ = s.restoreQueueRow(targetDeviceKey, targetRow)
		return HandoffResult{}, err
	}

	paused := sourceStatus.State == "paused"
	newSessionID := ""
	if sessionID != "" {
		newSessionID, err = s.startPlayDeviceSync(ctx, targetNodeID, sourceStatus.TrackID, targetDeviceKey, playbackPositionMS(sourceStatus), paused)
		if err != nil {
			return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, ""))
		}
		if sourceEndpoint != targetEndpoint {
			if err := s.checkHandoffSourceSession(sourceNodeID, sourceDeviceKey, sessionID); err != nil {
				return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, newSessionID))
			}
		}
	} else if err := s.StopDevice(targetNodeID, targetDeviceKey); err != nil {
		return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, ""))
	}
	targetStatus, err = s.StatusDevice(targetNodeID, targetDeviceKey)
	if err != nil {
		return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, newSessionID))
	}
	if !targetStatus.Connected || targetStatus.SessionID != newSessionID || (newSessionID != "" && targetStatus.TrackID != sourceStatus.TrackID) {
		return HandoffResult{}, errors.Join(ErrPlaybackHandoffTargetChanged, s.rollbackHandoff(source, target, newSessionID))
	}
	targetQueue, err := s.queueLocked(targetTarget)
	if err != nil {
		return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, newSessionID))
	}
	if err := s.StopDevice(sourceNodeID, sourceDeviceKey); err != nil {
		return HandoffResult{}, errors.Join(err, s.rollbackHandoff(source, target, newSessionID))
	}
	return HandoffResult{
		SourceDeviceKey: sourceDeviceKey,
		TargetDeviceKey: targetDeviceKey,
		SessionID:       newSessionID,
		Queue:           targetQueue,
		Status:          targetStatus,
	}, nil
}

func playbackPositionMS(st PlayStatus) uint64 {
	if st.Rate <= 0 {
		return 0
	}
	return st.PTS * 1000 / uint64(st.Rate)
}

func (s *Server) checkHandoffSourceSession(nodeID, deviceKey, sessionID string) error {
	st, err := s.StatusDevice(nodeID, deviceKey)
	if err != nil {
		return err
	}
	if st.SessionID != sessionID {
		return ErrPlaybackHandoffSession
	}
	return nil
}

func (s *Server) rollbackHandoff(source, target handoffSnapshot, newSessionID string) error {
	var rollbackErr error
	if newSessionID != "" {
		if err := s.StopDevice(target.target.NodeID, target.target.DeviceKey); err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("停止迁移目标失败：%w", err))
		}
	}
	if err := s.restoreQueueRow(target.target.DeviceKey, target.row); err != nil {
		rollbackErr = errors.Join(rollbackErr, fmt.Errorf("恢复目标队列失败：%w", err))
	}
	if err := s.restoreQueueRow(source.target.DeviceKey, source.row); err != nil {
		rollbackErr = errors.Join(rollbackErr, fmt.Errorf("恢复源队列失败：%w", err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if source.status.SessionID != "" {
		if err := s.restoreHandoffSession(ctx, source); err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("恢复源播放失败：%w", err))
		}
	}
	if target.status.SessionID != "" {
		if err := s.restoreHandoffSession(ctx, target); err != nil {
			rollbackErr = errors.Join(rollbackErr, fmt.Errorf("恢复目标原播放失败：%w", err))
		}
	}
	return rollbackErr
}

func (s *Server) restoreQueueRow(deviceKey string, row queueRow) error {
	ids, err := json.Marshal(row.IDs)
	if err != nil {
		return err
	}
	order, err := json.Marshal(row.ShuffleOrder)
	if err != nil {
		return err
	}
	sequence, err := json.Marshal(row.SequenceOrder)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO playback_queue(device_key,track_ids,position,updated_at,mode,shuffle_order,sequence_order) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(device_key) DO UPDATE SET track_ids=excluded.track_ids,position=excluded.position,
		updated_at=excluded.updated_at,mode=excluded.mode,shuffle_order=excluded.shuffle_order,sequence_order=excluded.sequence_order`,
		deviceKey, string(ids), row.Position, row.UpdatedAt, row.Mode, string(order), string(sequence))
	return err
}

func (s *Server) restoreHandoffSession(ctx context.Context, snapshot handoffSnapshot) error {
	if s.endpoint(snapshot.target.NodeID) != snapshot.endpoint {
		return ErrNotConnected
	}
	e := snapshot.endpoint
	e.mu.Lock()
	current := ""
	if e.play != nil {
		current = e.play.sessionID
	}
	e.mu.Unlock()
	if current == snapshot.status.SessionID {
		return nil
	}
	_, err := s.startPlayDeviceSync(ctx, snapshot.target.NodeID, snapshot.status.TrackID, snapshot.target.DeviceKey,
		playbackPositionMS(snapshot.status), snapshot.status.State == "paused")
	return err
}
