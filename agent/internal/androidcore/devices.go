package androidcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"hifihub/zat"
)

// androidDevicePrefix marks an output the Android shell enumerated, as opposed to
// the "usb:" exclusive DACs and the "default" fallback. The number is Android's
// AudioManager device id, which the shell re-reports whenever the routing changes.
const androidDevicePrefix = "and:"

var androidDevicePattern = regexp.MustCompile(`^and:[0-9]{1,9}$`)

// audioOutputs holds the outputs reported by the Java layer. Playback keeps
// working before the first report arrives: an empty list reads as the machine
// default, which is what every Android build routed to before enumeration existed.
type audioOutputs struct {
	mu      sync.RWMutex
	devices []zat.ALSADevice
}

func (a *audioOutputs) set(devs []zat.ALSADevice) {
	a.mu.Lock()
	a.devices = cleanAndroidDevices(devs)
	a.mu.Unlock()
}

// list is the callback zatclient asks for on every caps and status report.
func (a *audioOutputs) list() []zat.ALSADevice {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.devices) == 0 {
		return []zat.ALSADevice{{HW: "default"}}
	}
	return append([]zat.ALSADevice(nil), a.devices...)
}

// applyAudioDeviceReport parses the shell's JSON report. It is a separate step so
// the rules below are covered without a device or a JNI bridge.
func applyAudioDeviceReport(in []byte) error {
	if len(in) == 0 {
		return errEmptyAudioReport
	}
	var devs []zat.ALSADevice
	if err := json.Unmarshal(in, &devs); err != nil {
		return fmt.Errorf("androidcore: audio devices: %w", err)
	}
	androidAudio.set(devs)
	return nil
}

var errEmptyAudioReport = errors.New("androidcore: empty audio device report")

// cleanAndroidDevices drops anything that cannot name a real output and caps the
// labels, so a hostile or broken report cannot poison the device registry.
func cleanAndroidDevices(devs []zat.ALSADevice) []zat.ALSADevice {
	out := make([]zat.ALSADevice, 0, len(devs))
	seen := map[string]bool{}
	for _, d := range devs {
		hw := strings.TrimSpace(d.HW)
		if !androidDevicePattern.MatchString(hw) || seen[hw] {
			continue
		}
		seen[hw] = true
		out = append(out, zat.ALSADevice{HW: hw, Name: deviceLabel(d.Name)})
	}
	return out
}

func deviceLabel(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	for len([]rune(name)) > 80 {
		name = strings.TrimSpace(string([]rune(name)[:80]))
	}
	return name
}

var androidAudio = &audioOutputs{}
