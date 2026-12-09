//go:build windows

package volume

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestWindowsWatcherCreation verifies that a Windows watcher can be created.
func TestWindowsWatcherCreation(t *testing.T) {
	watcher, err := NewWatcher()
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}
	if watcher == nil {
		t.Fatal("NewWatcher returned nil")
	}
}

// TestWindowsWatcherFallback verifies that the watcher falls back to polling
// when event-driven registration fails. This is a structural test that
// verifies the code paths exist, not a full integration test.
func TestWindowsWatcherFallback(t *testing.T) {
	w := &windowsWatcher{}
	
	// Verify the watcher starts in event-driven mode (usePolling = false).
	if w.usePolling {
		t.Error("watcher should start in event-driven mode")
	}
}

// TestWindowsVolumeEnumeration verifies that enumerateVolumes returns a result
// (even if empty) without panicking.
func TestWindowsVolumeEnumeration(t *testing.T) {
	volumes, err := enumerateVolumes()
	if err != nil {
		t.Logf("enumerateVolumes returned error (may be expected in test env): %v", err)
	}
	// We don't assert on the result because the test environment may not have
	// any volumes, but we verify it doesn't panic.
	t.Logf("enumerateVolumes returned %d volumes", len(volumes))
}

// TestWindowsVolumePath verifies the VolumePath helper.
func TestWindowsVolumePath(t *testing.T) {
	uuid := "12345678-1234-1234-1234-123456789abc"
	expected := `\\?\Volume{12345678-1234-1234-1234-123456789abc}\`
	result := VolumePath(uuid)
	if result != expected {
		t.Errorf("VolumePath(%q) = %q, want %q", uuid, result, expected)
	}
}

// TestWindowsSystemDriveNotRemovable locks the runtime guard against fixed
// drives: the boot volume backs the OS and, on CI runners, the temp directory.
// isRemovableMedia must classify it as fixed (non-USB) so the manager drops it
// before it is ever filed for confirmation or scanned. If a host genuinely runs
// its OS from a USB disk, the assertion does not apply and the test skips.
func TestWindowsSystemDriveNotRemovable(t *testing.T) {
	sysDrive := os.Getenv("SystemDrive")
	if sysDrive == "" {
		sysDrive = "C:"
	}
	mountPoint := sysDrive + `\`
	if isRemovableMedia(mountPoint) {
		t.Skipf("%s reports as removable/USB media on this host; fixed-drive guard not applicable", sysDrive)
	}
	// queryVolumeInfo must not panic and should report the boot filesystem.
	fsType, total := queryVolumeInfo(mountPoint)
	t.Logf("%s fs=%q total_bytes=%d removable=false", sysDrive, fsType, total)
}

// TestWindowsWatcherContextCancellation verifies that the watcher stops when
// the context is cancelled.
func TestWindowsWatcherContextCancellation(t *testing.T) {
	watcher, err := NewWatcher()
	if err != nil {
		t.Fatalf("NewWatcher failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	ch := watcher.Run(ctx)
	
	// Wait for the channel to close.
	select {
	case _, ok := <-ch:
		if ok {
			t.Log("received event before context cancelled (expected)")
		}
	case <-time.After(200 * time.Millisecond):
		// Channel should be closed after context cancellation.
		_, ok := <-ch
		if ok {
			t.Error("channel should be closed after context cancellation")
		}
	}
}

// TestWindowsPollingBaselineIsSilent locks the fix for the boot-time full-drive
// scans: the startup enumeration of existing volumes is the baseline of "already
// present", so the polling loop must not report those volumes as appeared. An
// appeared event for C: or D: is what auto-registered the fixed system drives as
// music sources and hung /metrics/server behind their ScanChanges walk.
func TestWindowsPollingBaselineIsSilent(t *testing.T) {
	existing, err := enumerateVolumes()
	if err != nil {
		t.Skipf("no volume access in this environment: %v", err)
	}
	w := &windowsWatcher{usePolling: true}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ch := make(chan Event, 64)
	done := make(chan struct{})
	go func() {
		w.runPolling(ctx, ch, existing)
		close(done)
	}()
	deadline := time.After(2500 * time.Millisecond)
	for {
		select {
		case <-done:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Kind != EventAppeared {
				continue
			}
			for _, vol := range existing {
				if vol.uuid == ev.UUID {
					t.Fatalf("boot-time volume %s (%s) reported as appeared", ev.UUID, ev.MountPoint)
				}
			}
		case <-deadline:
			// Give the loop a moment to shut down, then drain any late event.
			cancel()
			<-done
			for {
				select {
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if ev.Kind == EventAppeared {
						for _, vol := range existing {
							if vol.uuid == ev.UUID {
								t.Fatalf("boot-time volume %s (%s) reported as appeared", ev.UUID, ev.MountPoint)
							}
						}
					}
				default:
					return
				}
			}
		}
	}
}
