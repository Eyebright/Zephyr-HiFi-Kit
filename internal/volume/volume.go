// Package volume manages removable USB music sources across platforms.
//
// A USB drive arrives as two events: appeared (the volume is mounted and
// readable) and disappeared (the user pulled it out or the kernel unmounted
// it). The manager deduplicates repeated events for the same UUID, debounces
// rapid plug-pull cycles, and hands the library a ready-to-scan local path.
//
// The library keeps tracks indexed by source id; a disappearing drive marks
// the source offline but never deletes rows, so a replug restores the index
// with an incremental scan rather than a full rebuild.
//
// A first-time volume is not registered automatically: the manager only files
// it for operator confirmation (see library.DiscoveredVolume). An operator
// approves it once, and every later replug of that same volume UUID follows
// the saved source without another prompt.
package volume

import (
	"context"
	"time"
)

// Event describes one volume state change. The manager receives these from
// platform-specific watchers (udev on Linux, device notifications on Windows)
// and turns them into library actions.
type Event struct {
	// Kind is "appeared" or "disappeared".
	Kind EventKind
	// UUID is the filesystem UUID. It is the dedup key: two events with the
	// same UUID collapse into one action.
	UUID string
	// MountPoint is the absolute path where the volume is readable. Empty for
	// disappeared events; the library uses it to add or re-enable a source.
	MountPoint string
	// Label is the human-readable volume label, if any. Used as the default
	// source name when a new source is registered.
	Label string
	// FsType is the filesystem name (exFAT, NTFS, ext4, ...). The confirmation
	// prompt shows it; empty when the platform could not read it.
	FsType string
	// TotalBytes is the volume's total capacity, shown in the confirmation
	// prompt. Zero when the platform could not read it.
	TotalBytes int64
	// Removable reports that the volume arrived through USB or is otherwise
	// removable media. The manager drops appeared events for fixed disks, so an
	// internal SATA/NVMe volume never reaches the library at all.
	Removable bool
	// At is when the platform reported the event. The manager uses it for
	// debouncing, not for storage.
	At time.Time
}

// EventKind is the two-state lifecycle a removable volume has for the library.
type EventKind string

const (
	// EventAppeared means the volume is mounted and readable.
	EventAppeared EventKind = "appeared"
	// EventDisappeared means the volume was unmounted or pulled out.
	EventDisappeared EventKind = "disappeared"
)

// Valid reports whether the kind is one of the two recognised values.
func (k EventKind) Valid() bool {
	return k == EventAppeared || k == EventDisappeared
}

// Watcher is the platform-specific half: it turns kernel events into a stream
// of Volume events. Implementations live in linux.go and windows.go.
type Watcher interface {
	// Run blocks until ctx is cancelled, sending events on the returned
	// channel. Closing the channel signals the watcher has stopped.
	Run(ctx context.Context) <-chan Event
}

// Library is the slice of *library.Service the volume manager needs. Keeping
// it as an interface lets the unit tests substitute a fake without pulling in
// SQLite.
type Library interface {
	// VolumeAppeared records a discovered volume. A volume the operator has
	// already confirmed (a source row carries its UUID) is brought online and
	// rescanned; any other volume is only filed as pending confirmation, never
	// mounted or scanned, until the operator approves it in the console. It
	// returns the source id when the volume was registered as a source, and an
	// empty id when it was filed for confirmation or ignored.
	VolumeAppeared(ctx context.Context, ev Event) (sourceID string, err error)
	// VolumeDisappeared marks the source offline. It must not delete tracks.
	VolumeDisappeared(ctx context.Context, uuid string) error
}

// Manager turns a Watcher's event stream into Library calls, with dedup and
// debouncing. One manager per process; the HTTP server starts it at boot and
// cancels it on shutdown.
type Manager struct {
	watcher Watcher
	lib     Library
	// debounce is the minimum gap between two events for the same UUID before
	// the second one is acted on. It absorbs contact bounce on a loose port.
	debounce time.Duration
}

// NewManager constructs a manager. Pass nil for watcher to disable USB
// handling entirely (the library still works, it just never sees volumes).
func NewManager(watcher Watcher, lib Library, debounce time.Duration) *Manager {
	if debounce <= 0 {
		debounce = 800 * time.Millisecond
	}
	return &Manager{watcher: watcher, lib: lib, debounce: debounce}
}

// Run consumes events until ctx is cancelled. It is safe to call from a
// goroutine; errors from the library are logged but never abort the loop,
// because a single failing volume must not strand the others.
func (m *Manager) Run(ctx context.Context) {
	if m == nil || m.watcher == nil || m.lib == nil {
		// A nil watcher is the explicit "no USB support on this build" path;
		// the process keeps running, the library just has no removable sources.
		<-ctx.Done()
		return
	}
	ch := m.watcher.Run(ctx)
	// lastSeen absorbs rapid repeats: a loose connector can fire appeared-
	// disappeared-appeared within a second, and the library must see exactly
	// one appear action, not three.
	lastSeen := map[string]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !ev.Kind.Valid() || ev.UUID == "" {
				continue
			}
			now := time.Now()
			if prev, seen := lastSeen[ev.UUID]; seen && now.Sub(prev) < m.debounce {
				continue
			}
			lastSeen[ev.UUID] = now
			switch ev.Kind {
			case EventAppeared:
				if ev.MountPoint == "" {
					continue
				}
				// Fixed disks never enter the confirm flow at all: the watcher
				// marks every appeared event with its media type, and anything
				// that is not USB/removable is dropped here rather than reaching
				// the library (the v0.95 boot-enumeration fix stopped the
				// startup case; this stops a fixed volume mounted at runtime).
				if !ev.Removable {
					continue
				}
				if _, err := m.lib.VolumeAppeared(ctx, ev); err != nil {
					// Logged inside the library; the manager's job is to keep
					// the loop alive for the next event.
					continue
				}
			case EventDisappeared:
				if err := m.lib.VolumeDisappeared(ctx, ev.UUID); err != nil {
					continue
				}
			}
		}
	}
}
