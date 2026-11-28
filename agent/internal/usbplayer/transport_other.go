//go:build !linux && !android

package usbplayer

import "errors"

func newTransport(int) (Transport, error) { return nil, errors.New("usbplayer: usbfs requires Linux") }
