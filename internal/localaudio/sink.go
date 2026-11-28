package localaudio

import (
	"errors"
	"fmt"

	"hifihub/zat"
)

var ErrStopped = errors.New("本地音频输出已停止")

type Sink interface {
	Write([]byte) error
	Pause() error
	Resume() error
	SetVolume(int)
	Position() (uint64, error)
	Reset()
	Close() error
}

type Factory func(zat.Format, int, int, int) (Sink, error)

func Available() bool { return available() }

func New(format zat.Format, rate, channels, volume int) (Sink, error) {
	if format != zat.S16LE {
		return nil, fmt.Errorf("本地音频仅支持 S16LE PCM")
	}
	return newSink(rate, channels, volume)
}
