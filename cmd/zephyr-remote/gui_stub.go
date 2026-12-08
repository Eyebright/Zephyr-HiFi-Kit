//go:build !windows

package main

import (
	"context"
	"errors"
)

// runGUI exists on every platform so the tree keeps cross-compiling for the
// Raspberry Pi and Android artifacts, but the window itself is Win32 GDI and is
// only built for GOOS=windows.
func runGUI(ctx context.Context, o runOpts, cfg *config) error {
	return errors.New("图形遥控器目前只支持 Windows, 其他平台请用命令行子命令")
}
