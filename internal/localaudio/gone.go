package localaudio

// Device-gone polling (T13). A sink whose output device vanishes must report
// it before the next native write happens to fail, so the host can demote the
// session while the stream is still intact. winmm gives shared-mode waveOut
// callbacks no device-change notifications at all — DBT_* and MSDEV_* messages
// are only delivered to window-proc callbacks (CALLBACK_WINDOW sinks and
// WM_DEVICECHANGE broadcasts) — so the lightest Windows-side detection is a
// cheap poll of the live device table, paired with an errno map for writes
// that get there first. The watcher below is the shared machinery: platform
// files inject a presence probe, and tests drive the state machine without
// touching any audio API.

import (
	"sync"
	"time"
)

// goneWatcher polls a presence probe on a fixed cadence and fires onGone
// exactly once, when the probe first reports the device missing.
type goneWatcher struct {
	interval time.Duration
	present  func() bool
	onGone   func()
	stopCh   chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

func startGoneWatcher(interval time.Duration, present func() bool, onGone func()) *goneWatcher {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	w := &goneWatcher{
		interval: interval, present: present, onGone: onGone,
		stopCh: make(chan struct{}), done: make(chan struct{}),
	}
	go w.run()
	return w
}

func (w *goneWatcher) run() {
	defer close(w.done)
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case <-t.C:
			if !w.present() {
				w.onGone()
				return
			}
		}
	}
}

// stop ends the poll loop (idempotent) and waits for it to leave the probe.
func (w *goneWatcher) stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() { close(w.stopCh) })
	<-w.done
}
