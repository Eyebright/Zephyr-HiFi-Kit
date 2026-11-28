//go:build !windows

package localaudio

import "errors"

func available() bool { return false }

func newSink(int, int, int) (Sink, error) {
	return nil, errors.New("当前平台不支持服务端本地音频播放")
}
