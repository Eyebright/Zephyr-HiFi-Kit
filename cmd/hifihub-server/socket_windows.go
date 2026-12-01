//go:build windows

package main

// Windows emulates AF_UNIX and reports a fixed mode for the socket inode, so there
// is no umask to narrow. Access is left to the NTFS ACL on the data directory, and
// the guarantee reduces to "a process on this host", which is what the loopback
// console already assumes.
func restrictSocket(string) (restore func()) { return func() {} }
