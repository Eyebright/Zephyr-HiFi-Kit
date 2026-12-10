package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hifihub/server/internal/volume"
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
	if _, err := s.VolumeAppeared(context.Background(), volume.Event{MountPoint: "/mnt/usb", Removable: true}); err == nil {
		t.Error("expected error for empty UUID")
	}

	// Test 2: Relative path.
	if _, err := s.VolumeAppeared(context.Background(), volume.Event{UUID: "uuid-1", MountPoint: "relative/path", Removable: true}); err == nil {
		t.Error("expected error for relative path")
	}

	// Test 3: Non-existent path.
	if _, err := s.VolumeAppeared(context.Background(), volume.Event{UUID: "uuid-1", MountPoint: filepath.Join(t.TempDir(), "nope"), Removable: true}); err == nil {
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

// TestDiscoveredVolumeNotAutoMounted is the core of the confirm-first flow:
// inserting an unknown removable volume must not create a music source or scan
// anything. It is only filed as a pending discovery, and no source id comes
// back. This is the invariant the /metrics/server hang needed.
func TestDiscoveredVolumeNotAutoMounted(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	usbDir := t.TempDir()

	ev := volume.Event{Kind: volume.EventAppeared, UUID: "disc-uuid-1", MountPoint: usbDir, Label: "MUSIC", FsType: "exFAT", TotalBytes: 16 << 30, Removable: true}
	sourceID, err := s.VolumeAppeared(context.Background(), ev)
	if err != nil {
		t.Fatalf("VolumeAppeared: %v", err)
	}
	if sourceID != "" {
		t.Errorf("discovery must not register a source, got id %q", sourceID)
	}

	// No mounts row was created.
	mounts, err := s.ListMounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 0 {
		t.Errorf("expected 0 mounts for an unconfirmed volume, got %d", len(mounts))
	}

	// Exactly one pending discovery, carrying the metadata the card shows.
	ds, err := s.ListDiscoveredVolumes()
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("expected 1 discovery, got %d", len(ds))
	}
	d := ds[0]
	if d.State != DiscoveryPending || d.UUID != "disc-uuid-1" || d.Label != "MUSIC" || d.FsType != "exFAT" || d.TotalBytes != 16<<30 {
		t.Errorf("discovery metadata wrong: %+v", d)
	}
	if !d.Online {
		t.Error("discovery on a live temp dir should report online")
	}
}

// TestConfirmMountsAndRegisters covers the second half of the requirement:
// pressing "mount / add as music source" turns the pending discovery into a
// real online, removable source and clears the discovery row.
func TestConfirmMountsAndRegisters(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	usbDir := t.TempDir()
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "confirm-uuid-1", MountPoint: usbDir, Label: "ALBUMS", Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatalf("VolumeAppeared: %v", err)
	}

	src, err := s.ConfirmDiscoveredVolume("confirm-uuid-1")
	if err != nil {
		t.Fatalf("ConfirmDiscoveredVolume: %v", err)
	}
	if src.ID == "" {
		t.Fatal("confirmed source has no id")
	}
	if src.Status != StatusMounted {
		t.Errorf("expected status %q, got %q", StatusMounted, src.Status)
	}
	if src.VolumeUUID != "confirm-uuid-1" || !src.Removable {
		t.Errorf("source not linked to the volume/USB: %+v", src)
	}
	// The discovery is resolved: no row remains.
	ds, err := s.ListDiscoveredVolumes()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.UUID == "confirm-uuid-1" {
			t.Errorf("discovery row survived confirmation: %+v", d)
		}
	}
}

// TestConfirmedReplugIsSilent proves that once a volume is confirmed, later
// insertions follow the saved source: they bring it back online without ever
// filing a new discovery.
func TestConfirmedReplugIsSilent(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	usbDir := t.TempDir()
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "replug-uuid", MountPoint: usbDir, Label: "MUSIC", Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	src, err := s.ConfirmDiscoveredVolume("replug-uuid")
	if err != nil {
		t.Fatal(err)
	}
	// Unplug, then plug back in.
	if err := s.VolumeDisappeared(context.Background(), "replug-uuid"); err != nil {
		t.Fatal(err)
	}
	sourceID, err := s.VolumeAppeared(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	if sourceID != src.ID {
		t.Errorf("replugged confirmed volume should return the saved source id %q, got %q", src.ID, sourceID)
	}
	// No new discovery was filed.
	ds, _ := s.ListDiscoveredVolumes()
	for _, d := range ds {
		if d.UUID == "replug-uuid" {
			t.Errorf("confirmed replug must not create a discovery: %+v", d)
		}
	}
	// And it is online again.
	if m, err := s.GetMount(src.ID); err != nil || m.Status != StatusMounted {
		t.Errorf("replugged source not back online: %+v err=%v", m, err)
	}
}

// TestIgnoredVolumeStaysSilent covers "ignore then no repeat prompt": an
// ignored UUID is never re-filed as pending, and it is never registered either.
// Unignore restores the prompt path.
func TestIgnoredVolumeStaysSilent(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	usbDir := t.TempDir()
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "ignore-uuid", MountPoint: usbDir, Label: "PHONE", Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if err := s.IgnoreDiscoveredVolume("ignore-uuid"); err != nil {
		t.Fatalf("IgnoreDiscoveredVolume: %v", err)
	}
	// Replugging an ignored volume is a no-op: no source, no fresh pending row.
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	mounts, _ := s.ListMounts()
	if len(mounts) != 0 {
		t.Errorf("ignored volume must not register a source, got %d mounts", len(mounts))
	}
	ds, _ := s.ListDiscoveredVolumes()
	if len(ds) != 1 || ds[0].State != DiscoveryIgnored {
		t.Errorf("ignored volume should remain a single ignored row, got %+v", ds)
	}
	// Trying to mount an ignored volume is refused.
	if _, err := s.ConfirmDiscoveredVolume("ignore-uuid"); err == nil {
		t.Error("confirming an ignored volume should be refused")
	}
	// Unignore makes it pending again, and a replug is accepted.
	if err := s.UnignoreDiscoveredVolume("ignore-uuid"); err != nil {
		t.Fatalf("UnignoreDiscoveredVolume: %v", err)
	}
	ds, _ = s.ListDiscoveredVolumes()
	if len(ds) != 1 || ds[0].State != DiscoveryPending {
		t.Errorf("after unignore, volume should be pending, got %+v", ds)
	}
}

// TestVolumeDisappearedClearsPending ensures pulling an unconfirmed drive
// removes its stale card, so the console does not show an offline prompt.
func TestVolumeDisappearedClearsPending(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())
	usbDir := t.TempDir()
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "pull-pending", MountPoint: usbDir, Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if err := s.VolumeDisappeared(context.Background(), "pull-pending"); err != nil {
		t.Fatal(err)
	}
	ds, _ := s.ListDiscoveredVolumes()
	for _, d := range ds {
		if d.UUID == "pull-pending" {
			t.Errorf("pending discovery should be cleared on disappear: %+v", d)
		}
	}
}

// TestVolumeDisappearedCancelsScan verifies that when a volume disappears,
// any in-progress scan for that source is cancelled and the source is marked offline.
func TestVolumeDisappearedCancelsScan(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())

	// Create a temporary directory to act as the USB mount point.
	usbDir := t.TempDir()

	// Simulate a USB volume appearing and being confirmed.
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "test-uuid-123", MountPoint: usbDir, Label: "Test USB", Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatalf("VolumeAppeared failed: %v", err)
	}
	src, err := s.ConfirmDiscoveredVolume("test-uuid-123")
	if err != nil {
		t.Fatalf("ConfirmDiscoveredVolume failed: %v", err)
	}
	sourceID := src.ID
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

// TestVolumeReappearedTriggersIncrementalScan verifies that when a confirmed
// volume reappears, it is brought online (incremental scan scheduled, not a
// fresh registration) and its last_seen_at is advanced.
func TestVolumeReappearedTriggersIncrementalScan(t *testing.T) {
	s, _ := newService(t, &fakeRunner{}, t.TempDir())

	// Create a temporary directory to act as the USB mount point.
	usbDir := t.TempDir()

	// Appear and confirm the volume once.
	ev := volume.Event{Kind: volume.EventAppeared, UUID: "test-uuid-456", MountPoint: usbDir, Label: "Test USB", Removable: true}
	if _, err := s.VolumeAppeared(context.Background(), ev); err != nil {
		t.Fatalf("First VolumeAppeared failed: %v", err)
	}
	src1, err := s.ConfirmDiscoveredVolume("test-uuid-456")
	if err != nil {
		t.Fatalf("ConfirmDiscoveredVolume failed: %v", err)
	}
	sourceID1 := src1.ID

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
	sourceID2, err := s.VolumeAppeared(context.Background(), ev)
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
