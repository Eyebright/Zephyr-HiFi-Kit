package watch

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeScanner tracks scan calls for testing.
type fakeScanner struct {
	mu             sync.Mutex
	incremental    []string
	full           []string
	incrementalErr error
	fullErr        error
}

func (s *fakeScanner) ScanIncremental(ctx context.Context, sourceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incremental = append(s.incremental, sourceID)
	return s.incrementalErr
}

func (s *fakeScanner) ScanFull(ctx context.Context, sourceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.full = append(s.full, sourceID)
	return s.fullErr
}

func (s *fakeScanner) IncrementalCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.incremental)
}

func (s *fakeScanner) FullCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.full)
}

func (s *fakeScanner) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incremental = nil
	s.full = nil
}

// TestEventMerging verifies that multiple events within the debounce window
// are merged into a single incremental scan.
func TestEventMerging(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Inject multiple events rapidly.
	for i := 0; i < 10; i++ {
		fw.InjectEvent(Event{
			Kind: EventCreate,
			Path: "/music/track" + string(rune('0'+i)) + ".flac",
		})
	}

	// Wait for debounce interval to expire.
	time.Sleep(300 * time.Millisecond)

	// Should have triggered exactly one incremental scan.
	if scanner.IncrementalCount() != 1 {
		t.Errorf("expected 1 incremental scan, got %d", scanner.IncrementalCount())
	}
	if scanner.FullCount() != 0 {
		t.Errorf("expected 0 full scans, got %d", scanner.FullCount())
	}
}

// TestOverflowDegradation verifies that exceeding the event threshold
// triggers a full rescan instead of incremental scans.
func TestOverflowDegradation(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   5, // Low threshold for testing
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Inject more events than the threshold.
	for i := 0; i < 10; i++ {
		fw.InjectEvent(Event{
			Kind: EventCreate,
			Path: "/music/track" + string(rune('0'+i)) + ".flac",
		})
	}

	// Wait for event processing.
	time.Sleep(100 * time.Millisecond)

	// Should have triggered a full rescan due to overflow.
	if scanner.FullCount() != 1 {
		t.Errorf("expected 1 full scan due to overflow, got %d", scanner.FullCount())
	}
	if scanner.IncrementalCount() != 0 {
		t.Errorf("expected 0 incremental scans after overflow, got %d", scanner.IncrementalCount())
	}
}

// TestUnplugStopsWatching verifies that stopping a watch removes it
// from the watcher and prevents further scans.
func TestUnplugStopsWatching(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Verify the watcher is tracking the path.
	if !fw.IsWatching("/music") {
		t.Error("expected /music to be watched")
	}

	// Inject an event and wait for scan.
	fw.InjectEvent(Event{
		Kind: EventCreate,
		Path: "/music/track.flac",
	})
	time.Sleep(300 * time.Millisecond)

	if scanner.IncrementalCount() != 1 {
		t.Errorf("expected 1 scan before unplug, got %d", scanner.IncrementalCount())
	}

	// Stop watching (simulate unplug).
	if err := m.StopWatch("src1"); err != nil {
		t.Fatal(err)
	}

	// Verify the watcher is no longer tracking the path.
	if fw.IsWatching("/music") {
		t.Error("expected /music to not be watched after stop")
	}

	// Reset scanner and inject another event.
	scanner.Reset()
	fw.InjectEvent(Event{
		Kind: EventCreate,
		Path: "/music/track2.flac",
	})
	time.Sleep(300 * time.Millisecond)

	// Should not trigger any scans after unplug.
	if scanner.IncrementalCount() != 0 {
		t.Errorf("expected 0 scans after unplug, got %d", scanner.IncrementalCount())
	}
}

// TestNetworkSourcesNotWatched verifies that the manager correctly
// identifies which sources should be watched based on their kind.
// This is a unit test for the filtering logic.
func TestNetworkSourcesNotWatched(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Test the ShouldWatch helper function.
	tests := []struct {
		kind      string
		removable bool
		want      bool
	}{
		{"local", false, true},
		{"local", true, true},
		{"smb", false, true},
		{"smb", true, true},
		{"webdav", false, false},
		{"webdav", true, false},
		{"baidu", false, false},
		{"baidu", true, false},
	}

	for _, tt := range tests {
		got := ShouldWatch(tt.kind, tt.removable)
		if got != tt.want {
			t.Errorf("ShouldWatch(%q, %v) = %v, want %v", tt.kind, tt.removable, got, tt.want)
		}
	}
}

// TestWatchLimitExceeded verifies that exceeding the watch limit
// returns an error and logs a warning.
func TestWatchLimitExceeded(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       2, // Very low limit for testing
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Add watches up to the limit.
	for i := 0; i < 2; i++ {
		if err := m.StartWatch("src"+string(rune('0'+i)), "/music"+string(rune('0'+i))); err != nil {
			t.Errorf("unexpected error adding watch %d: %v", i, err)
		}
	}

	// Try to add one more - should fail.
	err = m.StartWatch("src2", "/music2")
	if err == nil {
		t.Error("expected error when exceeding watch limit")
	}
}

// TestDuplicateStartWatch verifies that starting a watch for the same
// source twice is idempotent.
func TestDuplicateStartWatch(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Try to start again - should be idempotent.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Errorf("duplicate start should be idempotent: %v", err)
	}

	// Should only have one watch.
	if fw.WatchCount() != 1 {
		t.Errorf("expected 1 watch, got %d", fw.WatchCount())
	}
}

// TestCloseStopsAllWatches verifies that closing the manager stops
// all watches and the event loop.
func TestCloseStopsAllWatches(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}

	// Start multiple watches.
	for i := 0; i < 3; i++ {
		if err := m.StartWatch("src"+string(rune('0'+i)), "/music"+string(rune('0'+i))); err != nil {
			t.Fatal(err)
		}
	}

	// Close the manager.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify all watches are stopped.
	if fw.WatchCount() != 0 {
		t.Errorf("expected 0 watches after close, got %d", fw.WatchCount())
	}

	// Verify the fake watcher is closed.
	fw.mu.Lock()
	closed := fw.closed
	fw.mu.Unlock()
	if !closed {
		t.Error("expected fake watcher to be closed")
	}
}

// TestEventRouting verifies that events are routed to the correct source
// based on path prefix matching.
func TestEventRouting(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching two sources.
	if err := m.StartWatch("src1", "/music1"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWatch("src2", "/music2"); err != nil {
		t.Fatal(err)
	}

	// Inject events for each source.
	fw.InjectEvent(Event{Kind: EventCreate, Path: "/music1/track.flac"})
	fw.InjectEvent(Event{Kind: EventCreate, Path: "/music2/track.flac"})

	// Wait for debounce.
	time.Sleep(300 * time.Millisecond)

	// Both sources should have been scanned.
	if scanner.IncrementalCount() != 2 {
		t.Errorf("expected 2 incremental scans, got %d", scanner.IncrementalCount())
	}
}

// TestNewDirectoryAutoWatch verifies that new directories are automatically
// watched and events within them are routed correctly.
func TestNewDirectoryAutoWatch(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Verify initial watch count.
	if fw.WatchCount() != 1 {
		t.Errorf("expected 1 initial watch, got %d", fw.WatchCount())
	}

	// Inject a create event for a new directory.
	fw.InjectEvent(Event{
		Kind:  EventCreate,
		Path:  "/music/newalbum",
		IsDir: true,
	})

	// Wait for event processing.
	time.Sleep(100 * time.Millisecond)

	// Verify the new directory is now being watched.
	if !fw.IsWatching("/music/newalbum") {
		t.Error("expected /music/newalbum to be watched after create event")
	}

	// Inject a file event within the new directory.
	fw.InjectEvent(Event{
		Kind: EventCreate,
		Path: "/music/newalbum/track.flac",
	})

	// Wait for debounce.
	time.Sleep(300 * time.Millisecond)

	// Should have triggered an incremental scan.
	if scanner.IncrementalCount() != 1 {
		t.Errorf("expected 1 incremental scan, got %d", scanner.IncrementalCount())
	}
}

// TestDirectoryRenameUpdatesWatch verifies that when a directory is renamed,
// the old watch is removed and events can still be routed.
func TestDirectoryRenameUpdatesWatch(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching a source.
	if err := m.StartWatch("src1", "/music"); err != nil {
		t.Fatal(err)
	}

	// Simulate a subdirectory being watched.
	fw.Add("/music/album1", true)

	// Inject a rename event for the directory.
	fw.InjectEvent(Event{
		Kind:  EventRename,
		Path:  "/music/album1",
		IsDir: true,
	})

	// Wait for event processing.
	time.Sleep(100 * time.Millisecond)

	// Verify the old directory watch is removed.
	if fw.IsWatching("/music/album1") {
		t.Error("expected /music/album1 watch to be removed after rename")
	}

	// The new location would be picked up by a create event, which is tested
	// in TestNewDirectoryAutoWatch.
}

// TestKernelOverflowTriggersFullRescan verifies that watcher errors
// (such as kernel queue overflow) trigger full rescans for all sources.
func TestKernelOverflowTriggersFullRescan(t *testing.T) {
	fw := NewFakeWatcher()
	scanner := &fakeScanner{}
	cfg := Config{
		DebounceInterval: 200 * time.Millisecond,
		EventThreshold:   100,
		MaxWatches:       1000,
	}

	m, err := NewManagerWithWatcher(cfg, scanner, fw)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	// Start watching two sources.
	if err := m.StartWatch("src1", "/music1"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartWatch("src2", "/music2"); err != nil {
		t.Fatal(err)
	}

	// Inject a watcher error (simulating kernel overflow).
	fw.InjectError(fmt.Errorf("inotify queue overflow"))

	// Wait for error processing.
	time.Sleep(100 * time.Millisecond)

	// Both sources should have been fully rescanned.
	if scanner.FullCount() != 2 {
		t.Errorf("expected 2 full scans due to overflow, got %d", scanner.FullCount())
	}
	if scanner.IncrementalCount() != 0 {
		t.Errorf("expected 0 incremental scans after overflow, got %d", scanner.IncrementalCount())
	}
}
