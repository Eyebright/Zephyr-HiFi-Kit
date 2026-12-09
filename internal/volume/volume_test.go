package volume

import (
	"context"
	"sync"
	"testing"
	"time"
)

// mockWatcher is a test watcher that yields pre-programmed events.
type mockWatcher struct {
	events []Event
	delay  time.Duration // delay between events
}

func (m *mockWatcher) Run(ctx context.Context) <-chan Event {
	ch := make(chan Event, len(m.events))
	go func() {
		defer close(ch)
		for i, ev := range m.events {
			if i > 0 && m.delay > 0 {
				select {
				case <-time.After(m.delay):
				case <-ctx.Done():
					return
				}
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

// mockLibrary records calls to VolumeAppeared and VolumeDisappeared.
type mockLibrary struct {
	mu          sync.Mutex
	appeared    []string
	disappeared []string
}

func (m *mockLibrary) VolumeAppeared(ctx context.Context, uuid, mountPoint, label string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appeared = append(m.appeared, uuid)
	return "src-" + uuid, nil
}

func (m *mockLibrary) VolumeDisappeared(ctx context.Context, uuid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disappeared = append(m.disappeared, uuid)
	return nil
}

func TestManagerDeduplication(t *testing.T) {
	// Test that duplicate events within the debounce window are coalesced.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	lib.mu.Lock()
	defer lib.mu.Unlock()
	if len(lib.appeared) != 1 {
		t.Errorf("expected 1 appeared event, got %d", len(lib.appeared))
	}
}

func TestManagerDebounce(t *testing.T) {
	// Test that rapid appear-disappear-appear is debounced.
	now := time.Now()
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: now},
			{Kind: EventDisappeared, UUID: "uuid-1", At: now.Add(10 * time.Millisecond)},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: now.Add(20 * time.Millisecond)},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	lib.mu.Lock()
	defer lib.mu.Unlock()
	// After debouncing, we should see one appeared event (the final state).
	if len(lib.appeared) != 1 {
		t.Errorf("expected 1 appeared event after debounce, got %d", len(lib.appeared))
	}
	if len(lib.disappeared) != 0 {
		t.Errorf("expected 0 disappeared events after debounce, got %d", len(lib.disappeared))
	}
}

func TestManagerDistinctUUIDs(t *testing.T) {
	// Test that different UUIDs are not deduplicated.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-2", MountPoint: "/mnt/usb2", Label: "USB2", At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	lib.mu.Lock()
	defer lib.mu.Unlock()
	if len(lib.appeared) != 2 {
		t.Errorf("expected 2 appeared events for different UUIDs, got %d", len(lib.appeared))
	}
}

func TestManagerDisappeared(t *testing.T) {
	// Test that disappeared events are delivered.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", At: time.Now()},
			{Kind: EventDisappeared, UUID: "uuid-1", At: time.Now()},
		},
		delay: 100 * time.Millisecond, // Space events apart beyond debounce window
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 50*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	lib.mu.Lock()
	defer lib.mu.Unlock()
	if len(lib.appeared) != 1 {
		t.Errorf("expected 1 appeared event, got %d", len(lib.appeared))
	}
	if len(lib.disappeared) != 1 {
		t.Errorf("expected 1 disappeared event, got %d", len(lib.disappeared))
	}
}
