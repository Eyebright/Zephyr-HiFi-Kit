//go:build linux || android

package usbplayer

import "hifihub/agent/internal/usbfs"

func newTransport(fd int) (Transport, error) { return usbfs.New(fd) }
