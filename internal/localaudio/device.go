package localaudio

import (
	"regexp"
	"sync"
	"time"
)

// defaultDeviceID is what an unset preference resolves to: the machine's own
// default output. It is never offered in a picker, because it names no hardware.
const (
	defaultDeviceID   = "default"
	defaultDeviceName = "系统默认输出"
)

// Device is one audio output this machine can play through. ID is what a
// playback session selects and stays the same across restarts; Name is for the
// picker. The server's own output uses the same shape as a terminal's reported
// ALSA list so one code path handles both.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Transport names how the server reaches this output. Empty means a sound card
	// driven by a local player; a registered remote output sets it ("airplay"), which
	// is how the picker can say why one entry has a sample-rate ceiling.
	Transport string `json:"transport,omitempty"`
	// MaxRate is the ceiling the output accepts, 0 when it has none. It trims the
	// PCM ladder the play path negotiates against.
	MaxRate int `json:"max_rate,omitempty"`
}

// deviceIDPattern bounds what a device id may contain. An id reaches command lines
// and database keys, so a discovered name cannot become either of those freely; it
// also caps the length, because a picker has to show the whole thing.
var deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/=,-]{0,127}$`)

// Enumeration can be slow (Linux shells out to aplay) while callers ask on every
// status refresh, so results are cached. The cheap signature invalidates the
// cache when the hardware changed; the TTL is the backstop for a toolchain
// installed after startup.
const deviceCacheTTL = 30 * time.Second

var deviceCache struct {
	mu        sync.Mutex
	have      bool
	list      []Device
	detail    string
	signature string
	storedAt  time.Time
}

// Devices enumerates the machine's outputs. The second result explains, in
// words, why a list could not be built or why part of it may not open; it is
// empty when enumeration is healthy.
func Devices() ([]Device, string) {
	deviceCache.mu.Lock()
	defer deviceCache.mu.Unlock()
	signature := deviceProbe()
	if deviceCache.have && signature == deviceCache.signature && time.Since(deviceCache.storedAt) < deviceCacheTTL {
		return append([]Device(nil), deviceCache.list...), deviceCache.detail
	}
	list, detail := devices()
	if list == nil {
		list = []Device{}
	}
	deviceCache.have, deviceCache.list, deviceCache.detail = true, list, detail
	deviceCache.signature, deviceCache.storedAt = signature, time.Now()
	return append([]Device(nil), list...), detail
}
