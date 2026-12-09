package library

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/volume"
)

// VolumeAppeared implements volume.Library. It is called when a USB volume is
// detected and mounted. The method finds or creates a source for this volume,
// marks it online, updates last_seen_at, and triggers an incremental scan.
func (s *Service) VolumeAppeared(ctx context.Context, volumeUUID, mountPoint, label string) (sourceID string, err error) {
	if volumeUUID == "" {
		return "", fmt.Errorf("volume UUID is empty")
	}
	// Validate the mount point is a real directory, not a symlink escape.
	if !filepath.IsAbs(mountPoint) {
		return "", fmt.Errorf("mount point must be absolute: %s", mountPoint)
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(mountPoint))
	if err != nil {
		return "", fmt.Errorf("mount point not accessible: %w", err)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("mount point is not a directory: %s", mountPoint)
	}

	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()

	// Check if a source with this volume UUID already exists.
	row := s.db.QueryRow(`SELECT `+sourceCols+` FROM mounts WHERE volume_uuid=?`, volumeUUID)
	existing, err := scanSource(row)
	if err == nil {
		// Source exists: bring it online and update metadata.
		now := time.Now().Unix()
		_, err = s.db.Exec(`UPDATE mounts SET status=?,detail='',mounted_at=?,last_seen_at=?,label=?,target=?,root_path=? WHERE id=?`,
			StatusOnline, now, now, label, real, real, existing.ID)
		if err != nil {
			return "", fmt.Errorf("update source status: %w", err)
		}
		// Notify scheduler that this source is now available for scanning.
		s.NotifyMountScanChange(existing.ID, true)
		// Trigger an incremental scan in the background.
		go func() {
			scanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			if _, err := s.ScanChanges(scanCtx, existing.ID, false); err != nil {
				slog.Warn("USB 卷扫描失败", "source", existing.ID, "err", err)
			}
		}()
		// Start watching this source for file system changes.
		if s.watchStarter != nil {
			if err := s.watchStarter.StartWatch(existing.ID, real); err != nil {
				slog.Warn("启动文件监听失败", "source", existing.ID, "err", err)
			}
		}
		return existing.ID, nil
	}

	// No existing source: create a new one.
	id := "mnt-" + uuid.NewString()
	now := time.Now().Unix()
	_, err = s.db.Exec(`INSERT INTO mounts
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
	// Trigger initial scan.
	go func() {
		scanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if _, err := s.ScanChanges(scanCtx, id, false); err != nil {
			slog.Warn("USB 卷扫描失败", "source", id, "err", err)
		}
	}()
	// Start watching this source for file system changes.
	if s.watchStarter != nil {
		if err := s.watchStarter.StartWatch(id, real); err != nil {
			slog.Warn("启动文件监听失败", "source", id, "err", err)
		}
	}
	return id, nil
}

// VolumeDisappeared implements volume.Library. It is called when a USB volume
// is unplugged. The method marks the source offline, cancels any in-progress
// scan, and preserves all tracks (never deletes).
func (s *Service) VolumeDisappeared(ctx context.Context, volumeUUID string) error {
	if volumeUUID == "" {
		return fmt.Errorf("volume UUID is empty")
	}

	s.metadataMu.Lock()
	defer s.metadataMu.Unlock()
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()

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
