//go:build !windows

package main

import "syscall"

// restrictSocket makes the socket inode owner-only from the moment bind creates
// it. A chmod after bind would leave a window in which another local user could
// already have opened the management channel.
func restrictSocket(string) (restore func()) {
	old := syscall.Umask(0o177)
	return func() { syscall.Umask(old) }
}
