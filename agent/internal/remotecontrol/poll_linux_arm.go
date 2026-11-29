//go:build linux && arm

package remotecontrol

// ARM32's syscall package omits the poll wrapper and constant.
const pollSyscallNumber uintptr = 7
