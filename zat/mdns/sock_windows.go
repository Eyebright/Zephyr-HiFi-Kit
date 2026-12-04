//go:build windows

package mdns

import "syscall"

// reuseControl sets SO_REUSEADDR, which on Winsock is what lets this responder and
// Bonjour share UDP/5353. Windows has no SO_REUSEPORT, so one option is all there
// is; a bind that still fails is reported by openResponder and costs only the
// advertisement.
func reuseControl(network, address string, c syscall.RawConn) error {
	var opErr error
	if err := c.Control(func(fd uintptr) {
		opErr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	}); err != nil {
		return err
	}
	return opErr
}
