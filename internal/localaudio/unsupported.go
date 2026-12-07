//go:build !windows && (!linux || android)

package localaudio

import "errors"

// Linux 的本机输出在 pipe_linux.go（子进程播放器，无需 CGO），Windows 在
// waveout_windows.go。Android 与其余平台没有可依赖的服务端本机播放路径，
// 枚举因此也返回空——服务端的本机节点在这些平台上根本不会注册。
func available() bool { return false }

func newSink(string, int, int, int) (Sink, error) {
	return nil, errors.New("当前平台不支持服务端本地音频播放")
}

func devices() ([]Device, string) {
	return nil, "当前平台不支持服务端本地音频播放"
}

func deviceProbe() string { return "" }
