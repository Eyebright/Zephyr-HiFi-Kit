// Package watch provides file system event monitoring for local and removable
// music sources. It abstracts platform-specific APIs (inotify on Linux,
// ReadDirectoryChangesW on Windows) into a unified event stream.
//
// The watch manager debounces events per source (2-second window) and triggers
// incremental scans. If the event queue overflows or the event count exceeds
// a threshold, it degrades to a full rescan for that source.
//
// Network sources (WebDAV, Baidu) are not watched; they continue to use
// scheduled incremental scans.
package watch

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// EventKind represents the type of file system event.
type EventKind int

const (
	// EventCreate indicates a file or directory was created.
	EventCreate EventKind = iota
	// EventWrite indicates a file was modified.
	EventWrite
	// EventRename indicates a file or directory was renamed.
	EventRename
	// EventRemove indicates a file or directory was removed.
	EventRemove
)

// String returns a human-readable name for the event kind.
func (k EventKind) String() string {
	switch k {
	case EventCreate:
		return "create"
	case EventWrite:
		return "write"
	case EventRename:
		return "rename"
	case EventRemove:
		return "remove"
	default:
		return "unknown"
	}
}

// Event represents a single file system change.
type Event struct {
	// Kind is the type of event (create/write/rename/remove).
	Kind EventKind
	// Path is the absolute path of the affected file or directory.
	Path string
	// IsDir indicates whether the path is a directory.
	IsDir bool
}

// Watcher is the platform-specific file system watcher interface.
// Implementations wrap fsnotify or direct system calls.
type Watcher interface {
	// Add starts watching the given directory. It recursively watches
	// subdirectories if recursive is true.
	Add(path string, recursive bool) error
	// Remove stops watching the given directory.
	Remove(path string) error
	// Events returns a channel that receives file system events.
	Events() <-chan Event
	// Errors returns a channel that receives watcher errors.
	Errors() <-chan error
	// Close stops the watcher and releases resources.
	Close() error
}

// Config holds configuration for the watch manager.
type Config struct {
	// DebounceInterval is the time to wait after the last event before
	// triggering a scan. Default is 2 seconds.
	DebounceInterval time.Duration
	// EventThreshold is the maximum number of events before degrading
	// to a full rescan. Default is 1000.
	EventThreshold int
	// MaxWatches is the maximum number of directories to watch.
	// Default is 10000.
	MaxWatches int
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		DebounceInterval: 2 * time.Second,
		EventThreshold:   1000,
		MaxWatches:       10000,
	}
}

// Scanner is the interface the watch manager uses to trigger scans.
// This is implemented by library.Service.
type Scanner interface {
	// ScanIncremental triggers an incremental scan for the given source.
	ScanIncremental(ctx context.Context, sourceID string) error
	// ScanFull triggers a full rescan for the given source.
	ScanFull(ctx context.Context, sourceID string) error
}

// Manager coordinates file system watches for multiple sources.
// It debounces events and triggers scans when appropriate.
type Manager struct {
	cfg     Config
	scanner Scanner
	watcher Watcher

	mu       sync.Mutex
	watches  map[string]*sourceWatch // sourceID -> watch
	watchCnt int
	closed   bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// sourceWatch tracks the watch state for a single source.
type sourceWatch struct {
	sourceID string
	paths    map[string]bool // watched directories
	events   []Event         // buffered events
	timer    *time.Timer     // debounce timer
}

// NewManager creates a new watch manager with a platform-specific watcher.
func NewManager(cfg Config, scanner Scanner) (*Manager, error) {
	watcher, err := NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create watcher: %w", err)
	}

	return NewManagerWithWatcher(cfg, scanner, watcher)
}

// NewManagerWithWatcher creates a new watch manager with the given watcher.
// This is primarily used for testing with a fake watcher.
func NewManagerWithWatcher(cfg Config, scanner Scanner, watcher Watcher) (*Manager, error) {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		cfg:     cfg,
		scanner: scanner,
		watcher: watcher,
		watches: make(map[string]*sourceWatch),
		ctx:     ctx,
		cancel:  cancel,
	}

	m.wg.Add(1)
	go m.eventLoop()

	return m, nil
}

// StartWatch begins watching the given source's root directory.
// It recursively watches subdirectories.
func (m *Manager) StartWatch(sourceID, rootPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return fmt.Errorf("manager is closed")
	}

	if _, exists := m.watches[sourceID]; exists {
		// Already watching this source.
		return nil
	}

	if m.watchCnt >= m.cfg.MaxWatches {
		slog.Warn("watch limit reached, degrading to scheduled scan",
			"source", sourceID,
			"limit", m.cfg.MaxWatches)
		return fmt.Errorf("watch limit reached")
	}

	if err := m.watcher.Add(rootPath, true); err != nil {
		return fmt.Errorf("add watch: %w", err)
	}

	sw := &sourceWatch{
		sourceID: sourceID,
		paths:    map[string]bool{rootPath: true},
	}
	m.watches[sourceID] = sw
	m.watchCnt++

	slog.Info("started watching source",
		"source", sourceID,
		"path", rootPath)

	return nil
}

// StopWatch stops watching the given source and releases resources.
func (m *Manager) StopWatch(sourceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	sw, exists := m.watches[sourceID]
	if !exists {
		return nil
	}

	// Remove all watched paths for this source.
	for path := range sw.paths {
		if err := m.watcher.Remove(path); err != nil {
			slog.Warn("failed to remove watch",
				"source", sourceID,
				"path", path,
				"err", err)
		}
	}

	if sw.timer != nil {
		sw.timer.Stop()
	}

	delete(m.watches, sourceID)
	m.watchCnt--

	slog.Info("stopped watching source",
		"source", sourceID)

	return nil
}

// Close stops all watches and releases resources.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true

	// Stop all watches and clean up.
	for sourceID, sw := range m.watches {
		for path := range sw.paths {
			if err := m.watcher.Remove(path); err != nil {
				slog.Warn("failed to remove watch on close",
					"source", sourceID,
					"path", path,
					"err", err)
			}
		}
		if sw.timer != nil {
			sw.timer.Stop()
		}
		delete(m.watches, sourceID)
	}
	m.watchCnt = 0

	m.mu.Unlock()

	m.cancel()
	m.wg.Wait()

	return m.watcher.Close()
}

// eventLoop processes events from the watcher.
func (m *Manager) eventLoop() {
	defer m.wg.Done()

	for {
		select {
		case <-m.ctx.Done():
			return
		case ev, ok := <-m.watcher.Events():
			if !ok {
				return
			}
			m.handleEvent(ev)
		case err, ok := <-m.watcher.Errors():
			if !ok {
				return
			}
			// fsnotify overflow: trigger full rescan for all watched sources.
			slog.Error("watcher error (possible overflow)", "err", err)
			m.handleOverflow()
		}
	}
}

// handleOverflow triggers a full rescan for all watched sources due to
// kernel queue overflow or other watcher errors.
func (m *Manager) handleOverflow() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, sw := range m.watches {
		slog.Warn("watcher overflow, triggering full rescan",
			"source", sw.sourceID)
		m.triggerFullRescan(sw)
	}
}

// handleEvent processes a single file system event.
func (m *Manager) handleEvent(ev Event) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Find which source this event belongs to.
	var sw *sourceWatch
	for _, w := range m.watches {
		for path := range w.paths {
			if len(ev.Path) >= len(path) && ev.Path[:len(path)] == path {
				sw = w
				break
			}
		}
		if sw != nil {
			break
		}
	}

	if sw == nil {
		// Event for an unwatched path.
		return
	}

	// Handle directory lifecycle.
	if ev.IsDir {
		switch ev.Kind {
		case EventCreate:
			// New directory created: add watch recursively.
			if m.watchCnt < m.cfg.MaxWatches {
				if err := m.watcher.Add(ev.Path, true); err != nil {
					slog.Warn("failed to watch new directory",
						"source", sw.sourceID,
						"path", ev.Path,
						"err", err)
				} else {
					sw.paths[ev.Path] = true
					m.watchCnt++
					slog.Info("auto-watched new directory",
						"source", sw.sourceID,
						"path", ev.Path)
				}
			} else {
				slog.Warn("watch limit reached, skipping new directory",
					"source", sw.sourceID,
					"path", ev.Path,
					"limit", m.cfg.MaxWatches)
			}
		case EventRename:
			// Directory renamed: the old path is gone, but we can't know the new path
			// from the event alone. Remove the old path from our watch list.
			// The new location will be picked up by a create event if it's still under
			// a watched root.
			delete(sw.paths, ev.Path)
			if err := m.watcher.Remove(ev.Path); err != nil {
				slog.Warn("failed to remove renamed directory watch",
					"source", sw.sourceID,
					"path", ev.Path,
					"err", err)
			}
			m.watchCnt--
		case EventRemove:
			// Directory removed: cleanup watch.
			delete(sw.paths, ev.Path)
			if err := m.watcher.Remove(ev.Path); err != nil {
				slog.Warn("failed to remove deleted directory watch",
					"source", sw.sourceID,
					"path", ev.Path,
					"err", err)
			}
			m.watchCnt--
		}
	}

	// Buffer the event.
	sw.events = append(sw.events, ev)

	// Check for overflow.
	if len(sw.events) > m.cfg.EventThreshold {
		slog.Warn("event threshold exceeded, triggering full rescan",
			"source", sw.sourceID,
			"events", len(sw.events),
			"threshold", m.cfg.EventThreshold)
		m.triggerFullRescan(sw)
		return
	}

	// Reset debounce timer.
	if sw.timer != nil {
		sw.timer.Stop()
	}
	sw.timer = time.AfterFunc(m.cfg.DebounceInterval, func() {
		m.triggerIncrementalScan(sw.sourceID)
	})
}

// triggerIncrementalScan triggers an incremental scan for the given source.
func (m *Manager) triggerIncrementalScan(sourceID string) {
	m.mu.Lock()
	sw, exists := m.watches[sourceID]
	if !exists {
		m.mu.Unlock()
		return
	}
	events := sw.events
	sw.events = nil
	sw.timer = nil
	m.mu.Unlock()

	slog.Info("triggering incremental scan",
		"source", sourceID,
		"events", len(events))

	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Minute)
	defer cancel()

	if err := m.scanner.ScanIncremental(ctx, sourceID); err != nil {
		slog.Error("incremental scan failed",
			"source", sourceID,
			"err", err)
	}
}

// triggerFullRescan triggers a full rescan for the given source.
func (m *Manager) triggerFullRescan(sw *sourceWatch) {
	sw.events = nil
	if sw.timer != nil {
		sw.timer.Stop()
		sw.timer = nil
	}

	slog.Info("triggering full rescan",
		"source", sw.sourceID)

	ctx, cancel := context.WithTimeout(m.ctx, 10*time.Minute)
	defer cancel()

	if err := m.scanner.ScanFull(ctx, sw.sourceID); err != nil {
		slog.Error("full rescan failed",
			"source", sw.sourceID,
			"err", err)
	}
}

// ShouldWatch returns true if the given source kind should be watched
// for file system events. Local and removable sources are watched;
// network sources (WebDAV, Baidu) are not.
func ShouldWatch(kind string, removable bool) bool {
	// Never watch network sources, even if marked removable.
	switch kind {
	case "webdav", "baidu":
		return false
	}

	// Watch local, SMB, and removable sources.
	return kind == "local" || kind == "smb" || removable
}
