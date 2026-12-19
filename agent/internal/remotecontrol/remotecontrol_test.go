package remotecontrol

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeReader struct {
	path   string
	name   string
	events chan Event
	closed chan struct{}
	once   sync.Once
}

func newFakeReader(path string) *fakeReader {
	return &fakeReader{path: path, name: "test remote", events: make(chan Event, 16), closed: make(chan struct{})}
}

func (r *fakeReader) Path() string { return r.path }
func (r *fakeReader) Name() string { return r.name }
func (r *fakeReader) Close() error {
	r.once.Do(func() { close(r.closed) })
	return nil
}
func (r *fakeReader) ReadEvent(ctx context.Context) (Event, error) {
	select {
	case <-ctx.Done():
		return Event{}, ctx.Err()
	case <-r.closed:
		return Event{}, io.EOF
	case ev := <-r.events:
		return ev, nil
	}
}

type scriptedReader struct {
	*fakeReader
	closed bool
}

func newScriptedReader(path string) *scriptedReader {
	return &scriptedReader{fakeReader: newFakeReader(path)}
}

func (r *scriptedReader) Close() error {
	r.closed = true
	return r.fakeReader.Close()
}

func TestActionMapping(t *testing.T) {
	cases := []struct {
		code uint16
		want Action
	}{
		{0x7c, ActionTogglePause},
		{0xa4, ActionPlay},
		{0xc0, ActionNext},
		{0xc1, ActionPrev},
		{0x58, ActionStop},
		{0xa6, ActionStop},
		{0x71, ActionMuteToggle},
		{0x72, ActionVolumeDown},
		{0x73, ActionVolumeUp},
	}
	for _, tc := range cases {
		got, ok := actionForCode(tc.code)
		if !ok || got != tc.want {
			t.Fatalf("code %#x: got %q, %v; want %q", tc.code, got, ok, tc.want)
		}
		if keyName(tc.code) == "" {
			t.Fatalf("code %#x has no name", tc.code)
		}
	}
	for code, want := range map[uint16]string{
		KeyMute:       "KEY_MUTE",
		KeyVolumeDown: "KEY_VOLUMEDOWN",
		KeyVolumeUp:   "KEY_VOLUMEUP",
	} {
		if got := keyName(code); got != want {
			t.Fatalf("keyName(%#x) = %q, want %q", code, got, want)
		}
	}
	if _, ok := actionForCode(0x01); ok {
		t.Fatal("unrelated key must not trigger playback")
	}
}

func TestReadLoopFiltersRepeatReleaseAndUnknown(t *testing.T) {
	r := newFakeReader("/dev/input/event9")
	handled := make(chan Action, 4)
	w := New(Config{
		Enabled: true,
		Handle: func(_ context.Context, action Action) error {
			handled <- action
			return nil
		},
		Logf: func(string, ...any) {},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		w.readLoop(ctx, r)
		close(done)
	}()
	r.events <- Event{Type: EVKey, Code: KeyPlayPause, Value: 0}
	r.events <- Event{Type: EVKey, Code: KeyPlayPause, Value: 2}
	r.events <- Event{Type: EVKey, Code: 0x01, Value: 1}
	r.events <- Event{Type: 0x03, Code: KeyNextSong, Value: 1}
	r.events <- Event{Type: EVKey, Code: KeyPlayPause, Value: 1}
	select {
	case got := <-handled:
		if got != ActionTogglePause {
			t.Fatalf("got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("press event was not handled")
	}
	select {
	case got := <-handled:
		t.Fatalf("unexpected action %q", got)
	case <-time.After(30 * time.Millisecond):
	}
	_ = r.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reader loop did not stop")
	}
	s := w.Status()
	if s.ActionCount != 1 || s.LastKey != "KEY_PLAYPAUSE" || s.LastAction != ActionTogglePause {
		t.Fatalf("unexpected status: %+v", s)
	}
	if len(s.Devices) != 0 {
		t.Fatalf("closed reader remained in status: %+v", s.Devices)
	}
}

func TestHandleDebounces(t *testing.T) {
	var calls atomic.Int32
	w := New(Config{
		Enabled:  true,
		Debounce: time.Second,
		Handle: func(context.Context, Action) error {
			calls.Add(1)
			return nil
		},
		Logf: func(string, ...any) {},
	})
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.handle(context.Background(), ActionTogglePause)
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("debounced calls = %d, want 1", calls.Load())
	}
	if got := w.Status().ActionCount; got != 1 {
		t.Fatalf("action count = %d, want 1", got)
	}
}

func TestHandleSerializesActions(t *testing.T) {
	var calls atomic.Int32
	var active atomic.Int32
	var overlapped atomic.Bool
	w := New(Config{
		Enabled:  true,
		Debounce: time.Nanosecond,
		Handle: func(context.Context, Action) error {
			if active.Add(1) != 1 {
				overlapped.Store(true)
			}
			time.Sleep(time.Millisecond)
			calls.Add(1)
			active.Add(-1)
			return nil
		},
		Logf: func(string, ...any) {},
	})
	actions := []Action{ActionPlay, ActionTogglePause, ActionStop, ActionNext, ActionPrev}
	const n = 25
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(action Action) {
			defer wg.Done()
			w.handle(context.Background(), action)
		}(actions[i%len(actions)])
	}
	wg.Wait()
	if calls.Load() != n {
		t.Fatalf("calls = %d, want %d", calls.Load(), n)
	}
	if overlapped.Load() {
		t.Fatal("playback actions overlapped")
	}
}

func TestHandleRecordsError(t *testing.T) {
	w := New(Config{
		Enabled: true,
		Handle:  func(context.Context, Action) error { return errors.New("console rejected action") },
		Logf:    func(string, ...any) {},
	})
	w.handle(context.Background(), ActionNext)
	if got := w.Status().LastError; got != "console rejected action" {
		t.Fatalf("last error = %q", got)
	}
}

func TestDiscoverOpensConfiguredDevice(t *testing.T) {
	r := newFakeReader("/dev/input/event4")
	w := New(Config{Enabled: true, Device: r.path, Logf: func(string, ...any) {}})
	w.paths = func(override string) ([]string, error) {
		if override != r.path {
			t.Fatalf("override = %q", override)
		}
		return []string{override}, nil
	}
	w.open = func(path string) (Reader, error) {
		if path != r.path {
			t.Fatalf("path = %q", path)
		}
		return r, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.discover(ctx)
	s := w.Status()
	if s.Device != r.path || len(s.Devices) != 1 || s.Devices[0].Name != r.name || !s.Devices[0].Open {
		t.Fatalf("unexpected status: %+v", s)
	}
	w.closeReaders()
	select {
	case <-r.closed:
	default:
		t.Fatal("reader was not closed")
	}
}

func TestRunDisabledDoesNotDiscover(t *testing.T) {
	w := New(Config{Enabled: false, Logf: func(string, ...any) {}})
	w.paths = func(string) ([]string, error) {
		t.Fatal("disabled watcher must not inspect input devices")
		return nil, nil
	}
	w.Run(context.Background())
	if w.Status().Running {
		t.Fatal("disabled watcher is running")
	}
}

func TestDiscoverClosesRemovedDevices(t *testing.T) {
	first := newScriptedReader("/dev/input/event1")
	second := newScriptedReader("/dev/input/event2")
	readers := map[string]Reader{first.path: first, second.path: second}
	paths := []string{first.path, second.path}
	w := New(Config{Enabled: true, Logf: func(string, ...any) {}})
	w.paths = func(string) ([]string, error) { return paths, nil }
	w.open = func(path string) (Reader, error) { return readers[path], nil }
	w.discover(context.Background())
	paths = []string{second.path}
	w.discover(context.Background())
	status := w.Status()
	if !first.closed || len(status.Devices) != 1 || status.Devices[0].Path != second.path {
		t.Fatalf("removed reader was not closed: closed=%v devices=%+v", first.closed, status.Devices)
	}
	w.closeReaders()
	if !second.closed || len(w.Status().Devices) != 0 {
		t.Fatalf("remaining reader was not closed: %+v", w.Status())
	}
}

func TestDiscoverRetriesOpenFailure(t *testing.T) {
	w := New(Config{Enabled: true, Device: "/dev/input/event5", Logf: func(string, ...any) {}})
	w.paths = func(string) ([]string, error) { return []string{"/dev/input/event5"}, nil }
	attempts := 0
	w.open = func(string) (Reader, error) {
		attempts++
		if attempts == 1 {
			return nil, errors.New("permission denied")
		}
		return newFakeReader("/dev/input/event5"), nil
	}
	w.discover(context.Background())
	if w.Status().LastError == "" || len(w.Status().Devices) != 0 {
		t.Fatalf("failed open not reported: %+v", w.Status())
	}
	w.discover(context.Background())
	if len(w.Status().Devices) != 1 || w.Status().LastError != "" {
		t.Fatalf("device did not recover cleanly: %+v", w.Status())
	}
	w.closeReaders()
}
