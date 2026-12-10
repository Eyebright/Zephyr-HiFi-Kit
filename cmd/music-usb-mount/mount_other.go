//go:build !linux

package main

import "errors"

// The USB mount helper is a Linux-only component: only the Linux server
// builds register a udev watcher. The stub exists so `go build ./...` keeps
// working on other platforms (the release scripts cross-compile from
// wherever they run).
func doAdd(name string) error    { return errors.New("music-usb-mount is only supported on Linux") }
func doRemove(name string) error { return errors.New("music-usb-mount is only supported on Linux") }
