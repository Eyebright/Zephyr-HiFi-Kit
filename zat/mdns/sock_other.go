//go:build !unix && !windows

package mdns

import "syscall"

// reuseControl does nothing on platforms without the socket options mDNS needs
// (js/wasm, plan9). The product does not run there; the stub only keeps the package
// buildable so a stray GOOS does not break the release scripts.
func reuseControl(network, address string, c syscall.RawConn) error { return nil }
