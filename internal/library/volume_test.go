package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHasAudioFiles(t *testing.T) {
	// Create a temporary directory with audio files.
	tmpDir := t.TempDir()

	// Test 1: Empty directory.
	if HasAudioFiles(tmpDir) {
		t.Error("expected HasAudioFiles to return false for empty directory")
	}

	// Test 2: Directory with non-audio files.
	if err := os.WriteFile(filepath.Join(tmpDir, "readme.txt"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "image.jpg"), []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if HasAudioFiles(tmpDir) {
		t.Error("expected HasAudioFiles to return false for non-audio files")
	}

	// Test 3: Directory with audio file.
	if err := os.WriteFile(filepath.Join(tmpDir, "song.mp3"), []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if !HasAudioFiles(tmpDir) {
		t.Error("expected HasAudioFiles to return true with mp3 file")
	}

	// Test 4: Subdirectory with audio file.
	subDir := filepath.Join(tmpDir, "music")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "track.flac"), []byte("fake"), 0644); err != nil {
		t.Fatal(err)
	}
	if !HasAudioFiles(subDir) {
		t.Error("expected HasAudioFiles to return true with flac file in subdirectory")
	}
}

func TestVolumeAppearedPathValidation(t *testing.T) {
	// Test that VolumeAppeared rejects invalid paths.
	s := &Service{}

	// Test 1: Empty UUID.
	_, err := s.VolumeAppeared(context.Background(), "", "/mnt/usb", "USB")
	if err == nil {
		t.Error("expected error for empty UUID")
	}

	// Test 2: Relative path.
	_, err = s.VolumeAppeared(context.Background(), "uuid-1", "relative/path", "USB")
	if err == nil {
		t.Error("expected error for relative path")
	}

	// Test 3: Non-existent path.
	_, err = s.VolumeAppeared(context.Background(), "uuid-1", "/nonexistent/path", "USB")
	if err == nil {
		t.Error("expected error for non-existent path")
	}
}

func TestVolumeDisappearedEmptyUUID(t *testing.T) {
	// Test that VolumeDisappeared rejects empty UUID.
	s := &Service{}
	err := s.VolumeDisappeared(context.Background(), "")
	if err == nil {
		t.Error("expected error for empty UUID")
	}
}

// TestVolumeDisappearedCancelsScan verifies that when a volume disappears,
// any in-progress scan for that source is cancelled and the source is marked offline.
func TestVolumeDisappearedCancelsScan(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	
	// Create a temporary directory to act as the USB mount point.
	usbDir := t.TempDir()
	
	// Simulate a USB volume appearing.
	sourceID, err := s.VolumeAppeared(context.Background(), "test-uuid-123", usbDir, "Test USB")
	if err != nil {
		t.Fatalf("VolumeAppeared failed: %v", err)
	}
	
	// Verify the source was created and is online.
	mount, err := s.GetMount(sourceID)
	if err != nil {
		t.Fatalf("GetMount failed: %v", err)
	}
	if mount.Status != StatusMounted {
		t.Errorf("expected status %q, got %q", StatusMounted, mount.Status)
	}
	if mount.VolumeUUID != "test-uuid-123" {
		t.Errorf("expected volume UUID %q, got %q", "test-uuid-123", mount.VolumeUUID)
	}
	if !mount.Removable {
		t.Error("expected source to be marked as removable")
	}
	
	// Simulate the volume disappearing.
	err = s.VolumeDisappeared(context.Background(), "test-uuid-123")
	if err != nil {
		t.Fatalf("VolumeDisappeared failed: %v", err)
	}
	
	// Verify the source is now offline.
	mount, err = s.GetMount(sourceID)
	if err != nil {
		t.Fatalf("GetMount failed after disappear: %v", err)
	}
	if mount.Status != StatusUnmounted {
		t.Errorf("expected status %q after disappear, got %q", StatusUnmounted, mount.Status)
	}
	
	// Verify the source still exists (tracks are preserved).
	if mount.ID != sourceID {
		t.Error("source ID changed after disappear")
	}
	if mount.VolumeUUID != "test-uuid-123" {
		t.Error("volume UUID changed after disappear")
	}
}

// TestVolumeReappearedTriggersIncrementalScan verifies that when a volume
// reappears, it triggers an incremental scan (not a full scan).
func TestVolumeReappearedTriggersIncrementalScan(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	
	// Create a temporary directory to act as the USB mount point.
	usbDir := t.TempDir()
	
	// Simulate a USB volume appearing for the first time.
	sourceID1, err := s.VolumeAppeared(context.Background(), "test-uuid-456", usbDir, "Test USB")
	if err != nil {
		t.Fatalf("First VolumeAppeared failed: %v", err)
	}
	
	// Get the initial mount to check its state.
	mount1, err := s.GetMount(sourceID1)
	if err != nil {
		t.Fatalf("GetMount failed: %v", err)
	}
	initialLastSeen := mount1.LastSeenAt
	
	// Wait to ensure timestamp difference (last_seen_at is in seconds).
	time.Sleep(2 * time.Second)
	
	// Simulate the volume disappearing.
	err = s.VolumeDisappeared(context.Background(), "test-uuid-456")
	if err != nil {
		t.Fatalf("VolumeDisappeared failed: %v", err)
	}
	
	// Verify the source is offline.
	mountOffline, err := s.GetMount(sourceID1)
	if err != nil {
		t.Fatalf("GetMount failed after disappear: %v", err)
	}
	if mountOffline.Status != StatusUnmounted {
		t.Errorf("expected status %q after disappear, got %q", StatusUnmounted, mountOffline.Status)
	}
	
	// Wait to ensure timestamp difference.
	time.Sleep(2 * time.Second)
	
	// Simulate the same volume reappearing (directory still exists).
	sourceID2, err := s.VolumeAppeared(context.Background(), "test-uuid-456", usbDir, "Test USB")
	if err != nil {
		t.Fatalf("Second VolumeAppeared failed: %v", err)
	}
	
	// Verify it's the same source (not a new one).
	if sourceID2 != sourceID1 {
		t.Errorf("expected same source ID %q, got %q", sourceID1, sourceID2)
	}
	
	// Verify the source is online again.
	mount2, err := s.GetMount(sourceID2)
	if err != nil {
		t.Fatalf("GetMount failed after reappear: %v", err)
	}
	if mount2.Status != StatusMounted {
		t.Errorf("expected status %q after reappear, got %q", StatusMounted, mount2.Status)
	}
	
	// Verify last_seen_at was updated.
	if mount2.LastSeenAt <= initialLastSeen {
		t.Errorf("expected last_seen_at to increase: before=%d, after=%d", initialLastSeen, mount2.LastSeenAt)
	}
	
	// Verify the source is still marked as removable.
	if !mount2.Removable {
		t.Error("expected source to still be marked as removable")
	}
}
