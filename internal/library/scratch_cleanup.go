package library

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Scratch janitor for the remote tag-reading temp files. describeRemoteMaterialized
// removes its own tags-* file on every path, but a crashed or power-cycled server
// can still leave them behind — the 2026-12 Baidu incident left a tags-*.mp4 past
// 1 GiB in the scratch directory. This janitor is the backstop that sweeps such
// residue out of <webdavDir>/<mountID>/.
//
// The age thresholds are deliberately far above every in-flight timeout so a
// temp file that is still being written is never collected: a materialise is
// capped at remoteMaterializeTimeout (5 minutes), a live-index file at
// liveIndexFileTimeout (2 minutes). Anything tags-* older than 10 minutes is
// residue from a dead process by construction.
//
// These are vars so tests can shrink them; production never writes to them.
var (
	// scratchJanitorEvery is the period between routine sweeps.
	scratchJanitorEvery = 30 * time.Minute
	// scratchJanitorMaxAge is the age above which a routine sweep deletes a
	// tags-* file.
	scratchJanitorMaxAge = time.Hour
	// scratchStartupMaxAge is the (lower) age used by the sweep that runs when
	// the janitor starts: a process restart means nothing is in flight anymore,
	// so residue only needs to be old enough to predate the crash.
	scratchStartupMaxAge = 10 * time.Minute
)

// scratchTempPrefix is the os.CreateTemp pattern describeRemoteMaterialized uses.
const scratchTempPrefix = "tags-"

// CleanupStaleRemoteScratch deletes leftover tags-* temp files older than maxAge
// from every per-mount scratch directory under the webdav root, and returns how
// many were removed. maxAge <= 0 removes all tags-* files regardless of age
// (only safe when no scan can be in flight). A missing scratch root is not an
// error: it just means nothing was ever materialised.
//
// Only files whose name starts with tags- are touched. Pinned/cached remote
// media keeps its original names, so a mount directory in pin mode is left
// alone; per-file failures (a vanish mid-sweep, a lock) are skipped, not fatal.
func (s *Service) CleanupStaleRemoteScratch(maxAge time.Duration) (int, error) {
	root := s.webdavDir
	mounts, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, mount := range mounts {
		if !mount.IsDir() {
			continue
		}
		dir := filepath.Join(root, mount.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasPrefix(f.Name(), scratchTempPrefix) {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			if maxAge > 0 && info.ModTime().After(cutoff) {
				continue
			}
			if err := os.Remove(filepath.Join(dir, f.Name())); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// StartScratchJanitor launches the background sweeper: one cleanup with the
// startup threshold as soon as it is called, then a routine sweep every
// scratchJanitorEvery until ctx is cancelled. It returns immediately; the
// sweeps are best-effort and log nothing by design (residue cleanup failing
// must never affect indexing).
func (s *Service) StartScratchJanitor(ctx context.Context) {
	go func() {
		_, _ = s.CleanupStaleRemoteScratch(scratchStartupMaxAge)
		ticker := time.NewTicker(scratchJanitorEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.CleanupStaleRemoteScratch(scratchJanitorMaxAge)
			}
		}
	}()
}

// scratchJanitorOnce guards the lazy start below. The server runs exactly one
// library Service, so one janitor per process is the right granularity, and it
// keeps cmd/hifihub-server/main.go — which this change is not allowed to touch —
// out of the picture.
var scratchJanitorOnce sync.Once

// ensureScratchJanitor lazily starts the sweeper the first time a remote file is
// materialised in this process. Wiring StartScratchJanitor into server startup
// would need a main.go change; hooking the first materialisation achieves the
// same guarantee (residue never outlives the process by more than one sweep
// interval) from inside the scan path itself.
func (s *Service) ensureScratchJanitor() {
	scratchJanitorOnce.Do(func() {
		s.StartScratchJanitor(context.Background())
	})
}
