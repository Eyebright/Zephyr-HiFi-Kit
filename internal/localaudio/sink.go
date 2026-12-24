package localaudio

import (
	"errors"
	"fmt"

	"hifihub/zat"
)

var ErrStopped = errors.New("本地音频输出已停止")

// ErrDeviceGone marks a sink error caused by the output device itself vanishing
// (unplugged, re-enumerated away). The zatserver stream pump turns it into the
// same T13 device-gone demotion a terminal's ERROR frame triggers, so the
// server's own machine degrades identically to Linux terminals and Android.
var ErrDeviceGone = errors.New("localaudio: output device gone")

// ErrUnknownDevice rejects a stored preference that the machine no longer has.
// It is a state, not a crash: the operator picks another output.
var ErrUnknownDevice = errors.New("服务端本机没有该音频输出设备，请在终端中心重新选择")

type Sink interface {
	Write([]byte) error
	Pause() error
	Resume() error
	SetVolume(int)
	Position() (uint64, error)
	Reset()
	Close() error
}

// MetaSink is the optional half of Sink for outputs that can show what is
// playing. The TRACK_META frame already reaches every endpoint, so an output that
// can display it only needs a way to be told; a sound card stays silent here and
// the play path treats that as normal.
type MetaSink interface {
	WriteMeta(meta zat.TrackMeta) error
}

// BufferSink is the optional half of Sink for outputs that watch their own
// feed. Remote terminals report fill level and starvation through their STATUS
// frames; the server's own machine has no such frame, so the sink that can
// observe starvation exposes it here and the local endpoint projects it into
// the same status fields.
type BufferSink interface {
	// BufferMS is the milliseconds of accepted PCM not yet handed to the device.
	BufferMS() int
	// Underruns counts starvation gaps observed since the sink was opened.
	Underruns() uint64
}

// Open is one playback session's request: the format the sink will be fed and
// the local output it must reach. An empty Device means the machine's default
// output, which is what a session gets before anyone has chosen.
type Open struct {
	Format   zat.Format
	Rate     int
	Channels int
	Volume   int
	Device   string
}

type Factory func(Open) (Sink, error)

func Available() bool { return available() }

func New(o Open) (Sink, error) {
	if o.Format != zat.S16LE {
		return nil, fmt.Errorf("本地音频仅支持 S16LE PCM")
	}
	return newSink(o.Device, o.Rate, o.Channels, o.Volume)
}
