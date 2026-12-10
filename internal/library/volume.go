package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/volume"
)

// VolumeAppeared implements volume.Library. A volume that the operator has
// already confirmed (a mounts row carries its UUID) is brought online and
// incrementally rescanned without any prompt, exactly as before. A first-time
// volume is never registered or scanned from here: it is filed in
// volume_discoveries as pending confirmation, with the label, filesystem and
// capacity the watcher collected, and the console decides. Volumes the
// operator ignored stay silent, keyed by UUID.
func (s *Service) VolumeAppeared(ctx context.Context, ev volume.Event) (sourceID string, err error) {
	if ev.UUID == "" {
		return "", fmt.Errorf("volume UUID is empty")
	}
	// Validate the mount point is a real directory, not a symlink escape.
	if !filepath.IsAbs(ev.MountPoint) {
		return "", fmt.Errorf("mount point must be absolute: %s", ev.MountPoint)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(ev.MountPoint))
	if err != nil {
		return "", fmt.Errorf("mount point not accessible: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("mount point is not a directory: %s", ev.MountPoint)
	}

	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()

	// Check if a source with this volume UUID already exists.
	row := s.db.QueryRow(`SELECT `+sourceCols+` FROM mounts WHERE volume_uuid=?`, ev.UUID)
	existing, err := scanSource(row)
	if err == nil {
		// Already confirmed: bring it online and update metadata. No discovery
		// prompt — the source row is the durable approval.
		now := time.Now().Unix()
		_, err = s.db.Exec(`UPDATE mounts SET status=?,detail='',mounted_at=?,last_seen_at=?,label=?,target=?,root_path=? WHERE id=?`,
			StatusOnline, now, now, ev.Label, real, real, existing.ID)
		if err != nil {
			return "", fmt.Errorf("update source status: %w", err)
		}
		// A stale discovery row (filed before confirmation, e.g. a reformat kept
		// the mount but the confirm raced the disappear) must not linger.
		s.db.Exec(`DELETE FROM volume_discoveries WHERE uuid=? AND state='pending'`, ev.UUID)
		// Notify scheduler that this source is now available for scanning.
		s.NotifyMountScanChange(existing.ID, true)
		// Trigger an incremental scan in the background.
		s.scheduleVolumeScan(existing.ID)
		// Start watching this source for file system changes.
		s.startVolumeWatch(existing.ID, real)
		return existing.ID, nil
	}

	// Unknown volume: file it for confirmation, nothing else. No mounts row,
	// no scan, no watch — the whole point is that inserting a drive must not
	// touch the library or the database hot path until the operator says so.
	now := time.Now().Unix()
	var state string
	err = s.db.QueryRow(`SELECT state FROM volume_discoveries WHERE uuid=?`, ev.UUID).Scan(&state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = s.db.Exec(`INSERT INTO volume_discoveries
			(uuid,mount_point,label,fs_type,total_bytes,state,first_seen,last_seen)
			VALUES(?,?,?,?,?, 'pending', ?, ?)`,
			ev.UUID, real, ev.Label, ev.FsType, ev.TotalBytes, now, now)
		if err != nil {
			return "", fmt.Errorf("record volume discovery: %w", err)
		}
		slog.Info("发现待确认的 U 盘", "uuid", ev.UUID, "label", ev.Label, "mount", real)
		return "", nil
	case err != nil:
		return "", fmt.Errorf("look up volume discovery: %w", err)
	case state == DiscoveryIgnored:
		// The operator said "ignore" for this UUID once; a replug stays silent.
		return "", nil
	default:
		// Already pending: refresh what the card shows, do not duplicate rows.
		_, err = s.db.Exec(`UPDATE volume_discoveries
			SET mount_point=?,label=?,fs_type=?,total_bytes=?,last_seen=? WHERE uuid=?`,
			real, ev.Label, ev.FsType, ev.TotalBytes, now, ev.UUID)
		if err != nil {
			return "", fmt.Errorf("refresh volume discovery: %w", err)
		}
		return "", nil
	}
}

// VolumeDisappeared implements volume.Library. It is called when a USB volume
// is unplugged. The method marks the source offline, cancels any in-progress
// scan, and preserves all tracks (never deletes). A volume that was still
// pending confirmation (nobody approved it before the pull) loses its prompt:
// the next insertion files a fresh discovery. Ignored records persist.
func (s *Service) VolumeDisappeared(ctx context.Context, volumeUUID string) error {
	if volumeUUID == "" {
		return fmt.Errorf("volume UUID is empty")
	}

	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()

	// A pending discovery for a volume that is gone has no card worth keeping.
	if _, err := s.db.Exec(`DELETE FROM volume_discoveries WHERE uuid=? AND state='pending'`, volumeUUID); err != nil {
		slog.Warn("清理待确认卷记录失败", "uuid", volumeUUID, "err", err)
	}

	// Find the source by volume UUID.
	row := s.db.QueryRow(`SELECT `+sourceCols+` FROM mounts WHERE volume_uuid=?`, volumeUUID)
	existing, err := scanSource(row)
	if err != nil {
		// Source not found is not an error: the volume may have been removed
		// before it was registered, or the source was manually deleted.
		return nil
	}

	// Cancel any in-progress scan for this source.
	s.scheduler.cancelScan(existing.ID)

	// Stop watching this source for file system changes.
	if s.watchStarter != nil {
		if err := s.watchStarter.StopWatch(existing.ID); err != nil {
			slog.Warn("停止文件监听失败", "source", existing.ID, "err", err)
		}
	}

	// Mark the source offline and update last_seen_at.
	now := time.Now().Unix()
	_, err = s.db.Exec(`UPDATE mounts SET status=?,detail='',last_seen_at=? WHERE id=?`,
		StatusOffline, now, existing.ID)
	if err != nil {
		return fmt.Errorf("update source status: %w", err)
	}

	// Notify scheduler that this source is no longer available.
	s.NotifyMountScanChange(existing.ID, false)

	return nil
}

// registerRemovableSource inserts the mounts row for a confirmed USB volume
// and starts its first scan and watch. Callers hold metadataMu+sourceMu.
func (s *Service) registerRemovableSource(volumeUUID, real, label string) (string, error) {
	id := "mnt-" + uuid.NewString()
	now := time.Now().Unix()
	_, err := s.db.Exec(`INSERT INTO mounts
		(id,host,share,target,username,password,domain,version,text_encoding,writable,status,detail,created_at,mounted_at,kind,auto_scan,scan_interval_min,base_url,remote_path,tls_mode,cert_pin,cred_cipher,root_path,volume_uuid,last_seen_at,label,removable)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, "localhost", label, real, "", "", "", "", "utf-8",
		0, // not writable (USB sources are read-only)
		StatusOnline, "", now, now, "local",
		AutoScanOff, 0, // no auto-scan for USB (event-driven)
		"", "", "", "", "",
		real,       // root_path
		volumeUUID, // volume_uuid
		now,        // last_seen_at
		label,      // label
		1,          // removable
	)
	if err != nil {
		return "", fmt.Errorf("create USB source: %w", err)
	}
	s.scheduleVolumeScan(id)
	s.startVolumeWatch(id, real)
	return id, nil
}

// scheduleVolumeScan runs the incremental scan in the background with its own
// deadline: the confirmation request must not wait on a drive-wide walk.
func (s *Service) scheduleVolumeScan(sourceID string) {
	go func() {
		scanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if _, err := s.ScanChanges(scanCtx, sourceID, false); err != nil {
			slog.Warn("USB 卷扫描失败", "source", sourceID, "err", err)
		}
	}()
}

// startVolumeWatch wires the file-system watcher for a newly online source.
func (s *Service) startVolumeWatch(sourceID, real string) {
	if s.watchStarter == nil {
		return
	}
	if err := s.watchStarter.StartWatch(sourceID, real); err != nil {
		slog.Warn("启动文件监听失败", "source", sourceID, "err", err)
	}
}

// HasAudioFiles checks if a directory contains at least one common audio file.
// This is used to skip non-audio USB volumes (e.g., phone charging drives).
func HasAudioFiles(dir string) bool {
	audioExts := map[string]bool{
		".mp3":  true,
		".flac": true,
		".wav":  true,
		".aac":  true,
		".m4a":  true,
		".ogg":  true,
		".opus": true,
		".wma":  true,
		".aiff": true,
		".aif":  true,
		".dsf":  true,
		".dff":  true,
	}

	found := false
	count := 0
	_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || found {
			return nil
		}
		count++
		if count > 100 {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(info.Name()))
		if audioExts[ext] {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// Ensure Service implements volume.Library.
var _ volume.Library = (*Service)(nil)
