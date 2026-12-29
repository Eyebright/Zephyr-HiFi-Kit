// Package player renders ZAT PCM audio to a terminal's output device. The ALSA
// backend is CGO/Linux (alsa_cgo.go); elsewhere a stub keeps non-CGO builds and
// tests green (alsa_stub.go). PumpAudio is the pure-Go receive half of the
// vertical slice: ZAT frames -> PCM -> Player. See PROTOCOL.md.
package player

import (
	"errors"

	"hifihub/zat"
)

// ErrDeviceGone wraps backend errors that mean the output device itself is
// gone (unplugged, re-enumerated away, or re-routed by the OS), as opposed to
// a recoverable starvation on a live device. The ZAT client turns it into a
// device_gone ERROR report so the source can demote the session to a fallback
// output (T13). Backends that signal removal through plain syscalls (ALSA
// ENODEV/EBADF) do not need to wrap; the caller recognizes those directly.
var ErrDeviceGone = errors.New("player: output device gone")

// Player renders interleaved little-endian PCM to an audio device.
type Player interface {
	// Open configures the device for the negotiated PCM format. device is an
	// ALSA name such as "hw:0,0", "default" or "null" (CI loopback).
	Open(format zat.Format, rate, channels int, device string) error
	// Write renders a buffer of interleaved PCM, blocking until consumed.
	Write(pcm []byte) error
	// Drain flushes pending samples to the device.
	Drain() error
	// Drop discards pending samples immediately (seek / track change).
	Drop() error
	// Close releases the device.
	Close() error
	// Underruns counts output starvation events since the last Open. Backends
	// without a hardware starvation signal report 0 rather than guessing.
	Underruns() uint64
}

// PauseReleasePlayer marks backends that must release the device while paused
// so another process can use it. The caller reopens the same setup on resume.
type PauseReleasePlayer interface {
	Player
	SupportsPauseRelease()
}

// PauseQuiescePlayer marks backends that can silence the output without
// releasing the device handle: pause stops the stream and discards what the
// hardware ring still holds, and the caller wakes it again through
// ReactivatePlayer before the next write. Backends where close/reopen is
// harmful (Android: USB DACs re-enumerate) quiesce instead of releasing.
type PauseQuiescePlayer interface {
	Player
	Quiesce() error
}

// ReactivatePlayer marks backends whose Drain stops rendering while leaving the
// device handle open (ALSA SETUP, AAudio stopped, USB pump finished). The
// gapless reuse path calls Reactivate before writing the next track.
type ReactivatePlayer interface {
	Player
	Reactivate() error
}

// DelayPlayer reports how much of what Write already accepted has not left the
// device yet, in milliseconds. It is the hardware half of the terminal's water
// level: the caller's own queue says how much is waiting to be written, this
// says how much is still queued inside the kernel/DAC after that. Backends
// without a starvation-free delay signal leave the interface out entirely
// rather than guessing, so the caller reports an unmeasured zero.
type DelayPlayer interface {
	DelayMS() int
}

// BitPerfectPlayer opens a strict hardware path for MQA passthrough. The
// implementation must reject converting plugins, resampling and gain.
type BitPerfectPlayer interface {
	OpenBitPerfect(format zat.Format, rate, channels int, device string) error
}

// DoPPlayer opens a 24-bit PCM carrier for an explicitly supported DSD-over-PCM DAC.
type DoPPlayer interface {
	OpenDoP(format zat.Format, rate, channels int, device string, dsdRate int) error
}

// SupportsBitPerfect reports whether this build can deliver a strict MQA path.
func SupportsBitPerfect() bool { return supportsBitPerfect() }

// New returns the platform player: ALSA on Linux with CGO, a stub elsewhere.
func New() Player { return newPlatform() }
