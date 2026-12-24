package library

import (
	"context"
	"sync"
)

// scanScheduler manages per-source locks and concurrent scan tracking.
// The old design used a single metadataMu for all scans, which serialized
// everything. The new design allows multiple sources to scan in parallel,
// each with its own lock, while still preventing the same source from
// being scanned twice concurrently.
type scanScheduler struct {
	mu        sync.Mutex
	locks     map[string]*sync.Mutex
	running   map[string]context.CancelFunc
	progress  map[string]*ScanProgress
	removed   map[string]bool
}

func newScanScheduler() *scanScheduler {
	return &scanScheduler{
		locks:    make(map[string]*sync.Mutex),
		running:  make(map[string]context.CancelFunc),
		progress: make(map[string]*ScanProgress),
		removed:  make(map[string]bool),
	}
}

// lockSource acquires the per-source scan lock, creating it if needed.
// Returns false if a scan is already running for this source.
func (s *scanScheduler) lockSource(id string) bool {
	s.mu.Lock()
	if s.removed[id] {
		s.mu.Unlock()
		return false
	}
	if _, ok := s.running[id]; ok {
		s.mu.Unlock()
		return false
	}
	lock, ok := s.locks[id]
	if !ok {
		lock = &sync.Mutex{}
		s.locks[id] = lock
	}
	s.running[id] = nil // placeholder, cancel set later
	s.mu.Unlock()
	lock.Lock()
	return true
}

// setCancel records the cancel function for a running scan.
func (s *scanScheduler) setCancel(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.running[id] = cancel
	s.mu.Unlock()
}

// unlockSource releases the per-source scan lock.
func (s *scanScheduler) unlockSource(id string) {
	s.mu.Lock()
	delete(s.running, id)
	s.mu.Unlock()
	if lock, ok := s.locks[id]; ok {
		lock.Unlock()
	}
}

// cancelScan aborts a running scan for the given source.
func (s *scanScheduler) cancelScan(id string) bool {
	s.mu.Lock()
	cancel, ok := s.running[id]
	s.mu.Unlock()
	if ok && cancel != nil {
		cancel()
		return true
	}
	return false
}

// isRunning reports whether a scan is in progress for the source.
func (s *scanScheduler) isRunning(id string) bool {
	s.mu.Lock()
	_, ok := s.running[id]
	s.mu.Unlock()
	return ok
}

// setProgress updates the progress for one source. A source that was deleted
// stays forgotten: the walk it left behind reports back through this method when
// it finally notices the cancellation, and resurrecting the card would put a
// traversal for a vanished source back on the console banner.
func (s *scanScheduler) setProgress(id string, p *ScanProgress) {
	s.mu.Lock()
	if s.removed[id] {
		s.mu.Unlock()
		return
	}
	s.progress[id] = p
	s.mu.Unlock()
}

// getProgress returns a copy of the progress for one source.
func (s *scanScheduler) getProgress(id string) ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removed[id] {
		return ScanProgress{}
	}
	p, ok := s.progress[id]
	if !ok || p == nil {
		return ScanProgress{}
	}
	return *p
}

// allProgress returns a snapshot of all scan progress.
func (s *scanScheduler) allProgress() map[string]ScanProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]ScanProgress, len(s.progress))
	for id, p := range s.progress {
		if p != nil && !s.removed[id] {
			out[id] = *p
		}
	}
	return out
}

// cleanupSource forgets every bit of scheduler state for a source that is going
// away, and aborts the scan still walking it. The walk only checks its context
// between entries, so without this cancel the goroutine keeps indexing a source
// whose row is deleted, and the in-memory progress card keyed by that id keeps
// saying Running=true for a source the console can no longer name: the scan
// banner then shows a traversal that never ends, and the cancel control cannot
// reach it because the lookup is by source id. Reports whether a scan was live.
func (s *scanScheduler) cleanupSource(id string) bool {
	s.mu.Lock()
	cancel := s.running[id]
	s.removed[id] = true
	delete(s.running, id)
	delete(s.locks, id)
	delete(s.progress, id)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return cancel != nil
}
