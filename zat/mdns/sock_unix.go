//go:build unix

package mdns

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// reuseControl marks the socket shareable before it is bound. On Linux the port
// may be held by avahi or systemd-resolved, and the kernel lets several sockets
// bind UDP/5353 only when every one of them sets SO_REUSEPORT alongside
// SO_REUSEADDR — which is what those daemons do. Without SO_REUSEPORT the
// advertisement cannot start on a stock Raspberry Pi OS, so this is the option
// that makes the feature usable at all.
//
// A failure here is not fatal: the bind below still reports the real problem, and
// a kernel without SO_REUSEPORT still shares the port on SO_REUSEADDR alone.
func reuseControl(network, address string, c syscall.RawConn) error {
	var opErr error
	if err := c.Control(func(fd uintptr) {
		if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
			opErr = err
			return
		}
		_ = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
	}); err != nil {
		return err
	}
	return opErr
}
