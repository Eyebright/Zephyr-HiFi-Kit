package watch

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
)

// fsnotifyWatcher wraps fsnotify.Watcher to implement the Watcher interface.
type fsnotifyWatcher struct {
	watcher  *fsnotify.Watcher
	events   chan Event
	errors   chan error
	closed   bool
	mu       sync.Mutex
}

// NewWatcher creates a new platform-specific file system watcher.
// On Linux it uses inotify; on Windows it uses ReadDirectoryChangesW.
func NewWatcher() (Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create fsnotify watcher: %w", err)
	}

	w := &fsnotifyWatcher{
		watcher: fw,
		events:  make(chan Event, 1024),
		errors:  make(chan error, 64),
	}

	go w.translateEvents()

	return w, nil
}

// translateEvents converts fsnotify events to our Event type.
func (w *fsnotifyWatcher) translateEvents() {
	for {
		select {
		case ev, ok := <-w.watcher.Events:
			if !ok {
				close(w.events)
				return
			}
			w.events <- translateEvent(ev)
		case err, ok := <-w.watcher.Errors:
			if !ok {
				close(w.errors)
				return
			}
			w.errors <- err
		}
	}
}

// translateEvent converts a single fsnotify event to our Event type.
func translateEvent(ev fsnotify.Event) Event {
	kind := EventWrite
	switch {
	case ev.Op&fsnotify.Create != 0:
		kind = EventCreate
	case ev.Op&fsnotify.Write != 0:
		kind = EventWrite
	case ev.Op&fsnotify.Rename != 0:
		kind = EventRename
	case ev.Op&fsnotify.Remove != 0:
		kind = EventRemove
	}

	// Detect if path is a directory using os.Stat.
	isDir := false
	if info, err := os.Stat(ev.Name); err == nil {
		isDir = info.IsDir()
	}

	return Event{
		Kind:  kind,
		Path:  ev.Name,
		IsDir: isDir,
	}
}

// Add starts watching the given directory. If recursive is true, it also
// watches all subdirectories.
func (w *fsnotifyWatcher) Add(path string, recursive bool) error {
	if !recursive {
		return w.watcher.Add(path)
	}

	// Walk the directory tree and add each subdirectory.
	return filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if err := w.watcher.Add(p); err != nil {
				return fmt.Errorf("add %s: %w", p, err)
			}
		}
		return nil
	})
}

// Remove stops watching the given directory.
func (w *fsnotifyWatcher) Remove(path string) error {
	return w.watcher.Remove(path)
}

// Events returns a channel that receives file system events.
func (w *fsnotifyWatcher) Events() <-chan Event {
	return w.events
}

// Errors returns a channel that receives watcher errors.
func (w *fsnotifyWatcher) Errors() <-chan error {
	return w.errors
}

// Close stops the watcher and releases resources.
func (w *fsnotifyWatcher) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true

	return w.watcher.Close()
}
