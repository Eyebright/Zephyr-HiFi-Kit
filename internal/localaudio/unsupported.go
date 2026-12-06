//go:build !windows && (!linux || android)

package localaudio

import "errors"

// Linux 的本机输出在 pipe_linux.go（子进程播放器，无需 CGO）。Android 与其余平台
// 没有可依赖的命令行播放器，仍然不提供服务端本机播放。
func available() bool { return false }

func newSink(int, int, int) (Sink, error) {
	return nil, errors.New("当前平台不支持服务端本地音频播放")
}
