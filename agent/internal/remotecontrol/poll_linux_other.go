//go:build linux && !arm && !arm64

package remotecontrol

import "syscall"

const pollSyscallNumber uintptr = syscall.SYS_POLL
