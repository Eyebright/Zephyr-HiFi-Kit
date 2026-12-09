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
	appeared    []Event
	disappeared []string
}

func (m *mockLibrary) VolumeAppeared(ctx context.Context, ev Event) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.appeared = append(m.appeared, ev)
	return "src-" + ev.UUID, nil
}

func (m *mockLibrary) VolumeDisappeared(ctx context.Context, uuid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disappeared = append(m.disappeared, uuid)
	return nil
}

func (m *mockLibrary) appearedUUIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.appeared))
	for _, ev := range m.appeared {
		out = append(out, ev.UUID)
	}
	return out
}

func TestManagerDeduplication(t *testing.T) {
	// Test that duplicate events within the debounce window are coalesced.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	if got := lib.appearedUUIDs(); len(got) != 1 {
		t.Errorf("expected 1 appeared event, got %d", len(got))
	}
}

func TestManagerDebounce(t *testing.T) {
	// Test that rapid appear-disappear-appear is debounced.
	now := time.Now()
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: now},
			{Kind: EventDisappeared, UUID: "uuid-1", At: now.Add(10 * time.Millisecond)},
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: now.Add(20 * time.Millisecond)},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	// After debouncing, we should see one appeared event (the final state).
	if got := lib.appearedUUIDs(); len(got) != 1 {
		t.Errorf("expected 1 appeared event after debounce, got %d", len(got))
	}
	if len(lib.disappeared) != 0 {
		t.Errorf("expected 0 disappeared events after debounce, got %d", len(lib.disappeared))
	}
}

func TestManagerDistinctUUIDs(t *testing.T) {
	// Test that different UUIDs are not deduplicated.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
			{Kind: EventAppeared, UUID: "uuid-2", MountPoint: "/mnt/usb2", Label: "USB2", Removable: true, At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 100*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	if got := lib.appearedUUIDs(); len(got) != 2 {
		t.Errorf("expected 2 appeared events for different UUIDs, got %d", len(got))
	}
}

func TestManagerDisappeared(t *testing.T) {
	// Test that disappeared events are delivered.
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "uuid-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
			{Kind: EventDisappeared, UUID: "uuid-1", At: time.Now()},
		},
		delay: 100 * time.Millisecond, // Space events apart beyond debounce window
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 50*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	if got := lib.appearedUUIDs(); len(got) != 1 {
		t.Errorf("expected 1 appeared event, got %d", len(got))
	}
	if len(lib.disappeared) != 1 {
		t.Errorf("expected 1 disappeared event, got %d", len(lib.disappeared))
	}
}

// TestManagerIgnoresFixedVolumes locks the invariant that a fixed (non-USB)
// volume is dropped in the manager and never reaches the library at all, so it
// cannot be filed for confirmation or scanned. This is the runtime counterpart
// to the boot-enumeration baseline fix.
func TestManagerIgnoresFixedVolumes(t *testing.T) {
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "fixed-1", MountPoint: "C:\\", Label: "System", Removable: false, At: time.Now()},
			{Kind: EventAppeared, UUID: "usb-1", MountPoint: "/mnt/usb1", Label: "USB1", Removable: true, At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 50*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	got := lib.appearedUUIDs()
	if len(got) != 1 || got[0] != "usb-1" {
		t.Fatalf("expected only usb-1 to reach the library, got %v", got)
	}
}

// TestManagerPassesThroughMetadata verifies the manager forwards the volume
// label, filesystem and capacity the watcher recorded, so the confirmation
// prompt has something to show.
func TestManagerPassesThroughMetadata(t *testing.T) {
	watcher := &mockWatcher{
		events: []Event{
			{Kind: EventAppeared, UUID: "usb-1", MountPoint: "/mnt/usb1", Label: "MUSIC", FsType: "exFAT", TotalBytes: 32 << 30, Removable: true, At: time.Now()},
		},
	}
	lib := &mockLibrary{}
	mgr := NewManager(watcher, lib, 50*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	mgr.Run(ctx)

	lib.mu.Lock()
	defer lib.mu.Unlock()
	if len(lib.appeared) != 1 {
		t.Fatalf("expected 1 appeared event, got %d", len(lib.appeared))
	}
	ev := lib.appeared[0]
	if ev.Label != "MUSIC" || ev.FsType != "exFAT" || ev.TotalBytes != 32<<30 {
		t.Errorf("metadata not forwarded: label=%q fs=%q total=%d", ev.Label, ev.FsType, ev.TotalBytes)
	}
}
