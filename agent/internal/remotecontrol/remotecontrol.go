package remotecontrol

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	EVKey           uint16 = 0x01
	KeyPlayPause    uint16 = 0x7c
	KeyPlay         uint16 = 0xa4
	KeyNextSong     uint16 = 0xc0
	KeyPreviousSong uint16 = 0xc1
	KeyStop         uint16 = 0x58
	KeyStopCD       uint16 = 0xa6
	KeyMute         uint16 = 0x71 // KEY_MUTE
	KeyVolumeDown   uint16 = 0x72 // KEY_VOLUMEDOWN
	KeyVolumeUp     uint16 = 0x73 // KEY_VOLUMEUP
)

type Action string

const (
	ActionPlay        Action = "play"
	ActionTogglePause Action = "toggle_pause"
	ActionStop        Action = "stop"
	ActionNext        Action = "next"
	ActionPrev        Action = "prev"
	ActionVolumeUp    Action = "volume_up"
	ActionVolumeDown  Action = "volume_down"
	ActionMuteToggle  Action = "mute_toggle"
)

type Event struct {
	Type  uint16
	Code  uint16
	Value int32
}

type Config struct {
	Enabled  bool
	Device   string
	Handle   func(context.Context, Action) error
	Logf     func(string, ...any)
	Debounce time.Duration
	Discover time.Duration
}

type Reader interface {
	Path() string
	Name() string
	ReadEvent(context.Context) (Event, error)
	Close() error
}

type Watcher struct {
	cfg        Config
	mu         sync.Mutex
	status     Status
	readers    map[string]Reader
	paths      func(string) ([]string, error)
	open       func(string) (Reader, error)
	actionMu   sync.Mutex
	lastAction map[Action]time.Time
}

type DeviceStatus struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
	Open bool   `json:"open"`
}

type Status struct {
	Enabled     bool           `json:"enabled"`
	Supported   bool           `json:"supported"`
	Running     bool           `json:"running"`
	Device      string         `json:"device"`
	Devices     []DeviceStatus `json:"devices"`
	LastKey     string         `json:"last_key,omitempty"`
	LastAction  Action         `json:"last_action,omitempty"`
	ActionCount uint64         `json:"action_count"`
	LastError   string         `json:"last_error,omitempty"`
}

func New(cfg Config) *Watcher {
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.Debounce <= 0 {
		cfg.Debounce = 180 * time.Millisecond
	}
	if cfg.Discover <= 0 {
		cfg.Discover = 2 * time.Second
	}
	return &Watcher{
		cfg:        cfg,
		status:     Status{Enabled: cfg.Enabled, Supported: runtime.GOOS == "linux", Device: cfg.Device, Devices: []DeviceStatus{}},
		readers:    make(map[string]Reader),
		paths:      devicePaths,
		open:       openDevice,
		lastAction: make(map[Action]time.Time),
	}
}

func (w *Watcher) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.status
	s.Devices = append([]DeviceStatus(nil), w.status.Devices...)
	return s
}

func (w *Watcher) Run(ctx context.Context) {
	if !w.cfg.Enabled || !supportedPlatform() || w.cfg.Handle == nil {
		w.mu.Lock()
		w.status.Running = false
		if w.cfg.Enabled && !supportedPlatform() {
			w.status.LastError = "当前平台不支持 Linux evdev 遥控器"
		}
		w.mu.Unlock()
		return
	}
	w.mu.Lock()
	w.status.Running = true
	w.mu.Unlock()
	defer func() {
		w.closeReaders()
		w.mu.Lock()
		w.status.Running = false
		w.mu.Unlock()
	}()

	scan := time.NewTicker(w.cfg.Discover)
	defer scan.Stop()
	w.discover(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-scan.C:
			w.discover(ctx)
		}
	}
}

func (w *Watcher) discover(ctx context.Context) {
	paths, err := w.paths(w.cfg.Device)
	if err != nil {
		w.setError(err.Error())
		return
	}
	if len(paths) == 0 {
		w.closeReaders()
		w.setError("")
		return
	}
	var scanErr error
	want := make(map[string]bool, len(paths))
	for _, path := range paths {
		want[path] = true
		w.mu.Lock()
		_, exists := w.readers[path]
		w.mu.Unlock()
		if exists {
			continue
		}
		r, err := w.open(path)
		if err != nil {
			if scanErr == nil {
				scanErr = fmt.Errorf("%s: %w", path, err)
			}
			continue
		}
		w.mu.Lock()
		if ctx.Err() != nil {
			w.mu.Unlock()
			_ = r.Close()
			return
		}
		w.readers[path] = r
		w.syncStatusLocked()
		w.mu.Unlock()
		go w.readLoop(ctx, r)
	}
	w.mu.Lock()
	for path, r := range w.readers {
		if want[path] {
			continue
		}
		delete(w.readers, path)
		_ = r.Close()
	}
	if scanErr != nil {
		w.status.LastError = scanErr.Error()
	} else {
		w.status.LastError = ""
	}
	w.syncStatusLocked()
	w.mu.Unlock()
}

func (w *Watcher) readLoop(ctx context.Context, r Reader) {
	defer w.dropReader(r)
	for {
		ev, err := r.ReadEvent(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || strings.Contains(strings.ToLower(err.Error()), "closed") {
				return
			}
			w.setError(fmt.Sprintf("%s: %v", r.Path(), err))
			w.cfg.Logf("remote control: read %s: %v", r.Path(), err)
			return
		}
		if ev.Type != EVKey || ev.Value != 1 {
			continue
		}
		action, ok := actionForCode(ev.Code)
		if !ok {
			continue
		}
		w.mu.Lock()
		w.status.LastKey = keyName(ev.Code)
		w.status.LastAction = action
		w.status.LastError = ""
		w.mu.Unlock()
		w.handle(ctx, action)
	}
}

func (w *Watcher) dropReader(r Reader) {
	w.mu.Lock()
	current, ok := w.readers[r.Path()]
	if !ok || current != r {
		w.mu.Unlock()
		return
	}
	delete(w.readers, r.Path())
	w.syncStatusLocked()
	w.mu.Unlock()
	_ = r.Close()
}

func (w *Watcher) handle(ctx context.Context, action Action) {
	w.actionMu.Lock()
	defer w.actionMu.Unlock()
	now := time.Now()
	if last, ok := w.lastAction[action]; ok && now.Sub(last) < w.cfg.Debounce {
		return
	}
	w.lastAction[action] = now
	w.mu.Lock()
	w.status.ActionCount++
	w.mu.Unlock()
	if err := w.cfg.Handle(ctx, action); err != nil {
		w.setError(err.Error())
		w.cfg.Logf("remote control: %s: %v", action, err)
	}
}

func (w *Watcher) setError(msg string) {
	if len(msg) > 512 {
		msg = msg[:512]
	}
	w.mu.Lock()
	w.status.LastError = msg
	w.mu.Unlock()
}

func (w *Watcher) closeReaders() {
	w.mu.Lock()
	for path, r := range w.readers {
		delete(w.readers, path)
		_ = r.Close()
	}
	w.syncStatusLocked()
	w.mu.Unlock()
}

func (w *Watcher) syncStatusLocked() {
	w.status.Devices = make([]DeviceStatus, 0, len(w.readers))
	for path, r := range w.readers {
		w.status.Devices = append(w.status.Devices, DeviceStatus{Path: path, Name: r.Name(), Open: true})
	}
	sort.Slice(w.status.Devices, func(i, j int) bool { return w.status.Devices[i].Path < w.status.Devices[j].Path })
	if len(w.readers) > 0 {
		w.status.Device = w.status.Devices[0].Path
	} else if len(w.status.Devices) == 0 && w.cfg.Device == "" {
		w.status.Device = ""
	}
}

func actionForCode(code uint16) (Action, bool) {
	switch code {
	case KeyPlayPause:
		return ActionTogglePause, true
	case KeyPlay:
		return ActionPlay, true
	case KeyNextSong:
		return ActionNext, true
	case KeyPreviousSong:
		return ActionPrev, true
	case KeyStop, KeyStopCD:
		return ActionStop, true
	case KeyVolumeUp:
		return ActionVolumeUp, true
	case KeyVolumeDown:
		return ActionVolumeDown, true
	case KeyMute:
		return ActionMuteToggle, true
	default:
		return "", false
	}
}

func keyName(code uint16) string {
	switch code {
	case KeyPlayPause:
		return "KEY_PLAYPAUSE"
	case KeyPlay:
		return "KEY_PLAY"
	case KeyNextSong:
		return "KEY_NEXTSONG"
	case KeyPreviousSong:
		return "KEY_PREVIOUSSONG"
	case KeyStop:
		return "KEY_STOP"
	case KeyStopCD:
		return "KEY_STOPCD"
	case KeyMute:
		return "KEY_MUTE"
	case KeyVolumeDown:
		return "KEY_VOLUMEDOWN"
	case KeyVolumeUp:
		return "KEY_VOLUMEUP"
	default:
		return "KEY_" + strconv.Itoa(int(code))
	}
}

func supportedPlatform() bool { return runtime.GOOS == "linux" }
