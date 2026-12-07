// Package hostinfo describes the machine the server process runs on. The host
// node row uses it so the console can show the same identity fields for the
// server machine as for a terminal that reported its own over ZAT.
package hostinfo

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// Host is the server machine's identity as a node row records it. A field this
// platform cannot expose stays empty, which the node row reads as "nothing new".
type Host struct {
	Arch   string
	Distro string
	Kernel string
}

// Current reads what the running machine says about itself. The two files are
// Linux-only, so a Windows or Android server reports its architecture and leaves
// the rest blank rather than guessing.
func Current() Host {
	return Host{Arch: runtime.GOARCH, Distro: osReleaseDistro(), Kernel: kernelRelease()}
}

// osReleaseDistro returns /etc/os-release PRETTY_NAME, the string a terminal
// reports as its distro.
func osReleaseDistro() string {
	for _, line := range readLines("/etc/os-release") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "PRETTY_NAME" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			return unquoted
		}
		return strings.Trim(value, `"`)
	}
	return ""
}

// kernelRelease is the `uname -r` string.
func kernelRelease() string {
	lines := readLines("/proc/sys/kernel/osrelease")
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func readLines(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}
