package watch

import (
	"fmt"
	"sync"
)

// FakeWatcher is a controllable watcher for testing.
// It allows tests to inject events and verify watch management.
type FakeWatcher struct {
	mu       sync.Mutex
	events   chan Event
	errors   chan error
	watches  map[string]bool // path -> watching
	closed   bool
}

// NewFakeWatcher creates a new fake watcher for testing.
func NewFakeWatcher() *FakeWatcher {
	return &FakeWatcher{
		events:  make(chan Event, 1024),
		errors:  make(chan error, 64),
		watches: make(map[string]bool),
	}
}

// Add implements Watcher.
func (w *FakeWatcher) Add(path string, recursive bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return fmt.Errorf("watcher is closed")
	}

	w.watches[path] = true
	return nil
}

// Remove implements Watcher.
func (w *FakeWatcher) Remove(path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return fmt.Errorf("watcher is closed")
	}

	delete(w.watches, path)
	return nil
}

// Events implements Watcher.
func (w *FakeWatcher) Events() <-chan Event {
	return w.events
}

// Errors implements Watcher.
func (w *FakeWatcher) Errors() <-chan error {
	return w.errors
}

// Close implements Watcher.
func (w *FakeWatcher) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	close(w.events)
	return nil
}

// InjectEvent sends an event into the watcher's event channel.
func (w *FakeWatcher) InjectEvent(ev Event) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.closed {
		w.events <- ev
	}
}

// InjectError sends an error into the watcher's error channel.
func (w *FakeWatcher) InjectError(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !w.closed {
		w.errors <- err
	}
}

// IsWatching returns true if the given path is being watched.
func (w *FakeWatcher) IsWatching(path string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.watches[path]
}

// WatchCount returns the number of paths being watched.
func (w *FakeWatcher) WatchCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watches)
}

// WatchedPaths returns a list of all watched paths.
func (w *FakeWatcher) WatchedPaths() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	paths := make([]string, 0, len(w.watches))
	for path := range w.watches {
		paths = append(paths, path)
	}
	return paths
}
