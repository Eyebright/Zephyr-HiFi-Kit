//go:build !linux

package remotecontrol

import "errors"

func devicePaths(string) ([]string, error) { return nil, nil }
func openDevice(string) (Reader, error)    { return nil, errors.New("当前平台不支持 Linux evdev") }
