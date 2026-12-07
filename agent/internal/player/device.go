package player

import (
	"math"
	"strconv"
	"strings"
)

// plugDevice maps a strict hardware PCM name to ALSA's plug variant so the
// device can convert sample formats it does not accept natively.
func plugDevice(device string) (string, bool) {
	if strings.HasPrefix(device, "hw:") {
		return "plughw:" + strings.TrimPrefix(device, "hw:"), true
	}
	return "", false
}

// androidDeviceID reads the AudioManager device id out of an "and:<n>" output
// name. AAudio has no ALSA names, and the numeric id is the only handle the NDK
// offers for routing a stream to a particular output.
func androidDeviceID(device string) (int, bool) {
	id, ok := strings.CutPrefix(device, "and:")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(id)
	// AAudio takes an int32, so anything wider is not a device this build can name.
	if err != nil || n < 0 || n > math.MaxInt32 {
		return 0, false
	}
	return n, true
}
