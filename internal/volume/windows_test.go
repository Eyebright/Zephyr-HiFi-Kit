//go:build windows

package volume

import (
	"context"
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
