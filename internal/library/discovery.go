package library

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"hifihub/server/internal/catalog"
)

// ErrVolumeIgnored answers a mount attempt on an ignored volume: the operator
// must unignore it first, so the choice recorded on the card is respected.
var ErrVolumeIgnored = errors.New("该 U 盘已被忽略，请先恢复提示再挂载")

// Discovery states for a volume the watcher found but the operator has not
// settled. pending volumes show a confirmation card; ignored volumes are
// remembered by UUID and never prompt again until unignored. A confirmed
// volume has no row here any more — its mounts row carries the approval.
const (
	DiscoveryPending = "pending"
	DiscoveryIgnored = "ignored"
)

// DiscoveredVolume is one row of volume_discoveries: what the console shows on
// the confirmation card (label, capacity, filesystem) plus the state. Online
// reports whether the mount point is still reachable, so a card cannot promise
// a mount for a drive that has already been pulled.
type DiscoveredVolume struct {
	UUID       string `json:"uuid"`
	MountPoint string `json:"mount_point"`
	Label      string `json:"label"`
	FsType     string `json:"fs_type"`
	TotalBytes int64  `json:"total_bytes"`
	State      string `json:"state"`
	FirstSeen  int64  `json:"first_seen"`
	LastSeen   int64  `json:"last_seen"`
	Online     bool   `json:"online"`
}

const discoveryCols = `uuid,mount_point,label,fs_type,total_bytes,state,first_seen,last_seen`

func scanDiscovery(row interface{ Scan(...any) error }) (DiscoveredVolume, error) {
	var d DiscoveredVolume
	err := row.Scan(&d.UUID, &d.MountPoint, &d.Label, &d.FsType, &d.TotalBytes, &d.State, &d.FirstSeen, &d.LastSeen)
	return d, err
}

// ListDiscoveredVolumes returns every recorded discovery, pending first (newest
// seen first) then ignored (newest seen first). It never queries the drives
// themselves beyond one stat per row, so a pulled volume must not hang it.
func (s *Service) ListDiscoveredVolumes() ([]DiscoveredVolume, error) {
	rows, err := s.db.Query(`SELECT ` + discoveryCols + ` FROM volume_discoveries
		ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, last_seen DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscoveredVolume{}
	for rows.Next() {
		d, err := scanDiscovery(rows)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(filepath.Clean(d.MountPoint)); err == nil && info.IsDir() {
			d.Online = true
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ConfirmDiscoveredVolume mounts the discovered volume as a music source:
// this is the only path that turns a first-time USB volume into a mounts row,
// a scan and a file watch. The discovery row is deleted, which is what makes
// every later replug follow the saved source silently.
func (s *Service) ConfirmDiscoveredVolume(volumeUUID string) (Source, error) {
	if volumeUUID == "" {
		return Source{}, fmt.Errorf("volume UUID is empty")
	}
	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()

	d, err := s.getDiscoveryNoLock(volumeUUID)
	if err != nil {
		return Source{}, err
	}
	if d.State != DiscoveryPending {
		return Source{}, ErrVolumeIgnored
	}
	// The drive may have been pulled since the card appeared; refuse rather
	// than write an instantly-offline source.
	real, err := filepath.EvalSymlinks(filepath.Clean(d.MountPoint))
	if err != nil {
		return Source{}, fmt.Errorf("volume is offline: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return Source{}, fmt.Errorf("volume is offline: %s", d.MountPoint)
	}
	// A concurrent insert may have confirmed it already; the mounts row wins.
	var existingID string
	if err := s.db.QueryRow(`SELECT id FROM mounts WHERE volume_uuid=?`, volumeUUID).Scan(&existingID); err == nil {
		s.db.Exec(`DELETE FROM volume_discoveries WHERE uuid=?`, volumeUUID)
		return s.GetMount(existingID)
	}
	id, err := s.registerRemovableSource(volumeUUID, real, d.Label)
	if err != nil {
		return Source{}, err
	}
	if _, err := s.db.Exec(`DELETE FROM volume_discoveries WHERE uuid=?`, volumeUUID); err != nil {
		return Source{}, fmt.Errorf("create USB source: ok, clear discovery: %w", err)
	}
	s.NotifyMountScanChange(id, true)
	return s.GetMount(id)
}

// IgnoreDiscoveredVolume remembers the volume by UUID. Replugs of this volume
// never prompt again until UnignoreDiscoveredVolume; ignoring does not mount,
// scan or otherwise touch the drive.
func (s *Service) IgnoreDiscoveredVolume(volumeUUID string) error {
	if volumeUUID == "" {
		return fmt.Errorf("volume UUID is empty")
	}
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	res, err := s.db.Exec(`UPDATE volume_discoveries SET state=? WHERE uuid=?`, DiscoveryIgnored, volumeUUID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return catalog.ErrNotFound
	}
	return nil
}

// UnignoreDiscoveredVolume files the volume as pending again. If the drive is
// still plugged in the next watcher pass will refresh its card; if it is gone
// the row waits until it returns. A volume whose source already exists (the
// operator confirmed it meanwhile) drops the row instead — it is no longer a
// discovery question but a source management one.
func (s *Service) UnignoreDiscoveredVolume(volumeUUID string) error {
	if volumeUUID == "" {
		return fmt.Errorf("volume UUID is empty")
	}
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	var existingID string
	if err := s.db.QueryRow(`SELECT id FROM mounts WHERE volume_uuid=?`, volumeUUID).Scan(&existingID); err == nil {
		_, err := s.db.Exec(`DELETE FROM volume_discoveries WHERE uuid=?`, volumeUUID)
		return err
	}
	res, err := s.db.Exec(`UPDATE volume_discoveries SET state=?, last_seen=? WHERE uuid=? AND state=?`,
		DiscoveryPending, time.Now().Unix(), volumeUUID, DiscoveryIgnored)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return catalog.ErrNotFound
	}
	return nil
}

func (s *Service) getDiscoveryNoLock(volumeUUID string) (DiscoveredVolume, error) {
	row := s.db.QueryRow(`SELECT `+discoveryCols+` FROM volume_discoveries WHERE uuid=?`, volumeUUID)
	d, err := scanDiscovery(row)
	if errors.Is(err, sql.ErrNoRows) {
		return d, catalog.ErrNotFound
	}
	return d, err
}
