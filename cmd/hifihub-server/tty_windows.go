//go:build windows

package main

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

const enableEchoInput = 0x0001

func isTerminal(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// readLineNoEcho clears the console echo flag for one line, which is how a password
// is taken on Windows without x/term. The original mode is restored unconditionally.
func readLineNoEcho(f *os.File) (string, error) {
	handle := windows.Handle(f.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return "", err
	}
	if err := windows.SetConsoleMode(handle, mode&^enableEchoInput); err != nil {
		return "", err
	}
	defer func() { _ = windows.SetConsoleMode(handle, mode) }()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
