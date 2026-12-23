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

// osRelease is the subset of /etc/os-release the console and the apt source
// matching need. A terminal reports the same fields, so a host read and an agent
// heartbeat fill one shape.
type osRelease struct {
	PrettyName      string
	ID              string
	VersionID       string
	VersionCodename string
}

// osReleaseDistro returns /etc/os-release PRETTY_NAME, the string a terminal
// reports as its distro.
func osReleaseDistro() string {
	return parseOSRelease(string(readFile("/etc/os-release"))).PrettyName
}

// parseOSRelease reads KEY=value lines, ignoring shell comments and unquoting the
// value. It is pure so a fixture can pin it on any build platform.
func parseOSRelease(content string) osRelease {
	var info osRelease
	for _, line := range strings.Split(content, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		value = unquote(strings.TrimSpace(value))
		switch key {
		case "PRETTY_NAME":
			info.PrettyName = value
		case "ID":
			info.ID = strings.ToLower(value)
		case "VERSION_ID":
			info.VersionID = value
		case "VERSION_CODENAME":
			info.VersionCodename = strings.ToLower(value)
		}
	}
	return info
}

func unquote(value string) string {
	if unquoted, err := strconv.Unquote(value); err == nil {
		return unquoted
	}
	return strings.Trim(strings.Trim(value, `"`), "'")
}

// kernelRelease is the `uname -r` string.
func kernelRelease() string {
	lines := readLines("/proc/sys/kernel/osrelease")
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func readFile(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return data
}

func readLines(path string) []string {
	data := readFile(path)
	if data == nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}
