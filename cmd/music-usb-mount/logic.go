package main

// Pure logic for the USB volume mount helper (music-usb-mount). The side
// effects — udevadm, systemd-mount, the watcher socket — live in
// mount_linux.go; everything worth a unit test sits here, touching no system
// state.

import (
	"errors"
	"strings"
)

// managedRoot is where hot-plugged volumes get mounted read-only and where
// the server's notification socket lives. It must match the constants in
// internal/volume (linux.go); the helper runs before the server, so it cannot
// import a runtime accessor.
const managedRoot = "/run/music-usb"

// validDevName accepts a bare kernel device name (sdb1, mmcblk0p1,
// nvme0n1p1) exactly as udev's %k substitution produces it. Anything
// path-like is refused: the name is also used as a state-file basename.
func validDevName(name string) bool {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, ".") {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-' || c == '.' || c == '_':
		default:
			return false
		}
	}
	return true
}

// parseUdevProps reads the KEY=VALUE list printed by
// `udevadm info --query=property`. Values containing spaces are quoted by
// udevadm; the quotes are removed here so callers see raw values.
func parseUdevProps(out string) map[string]string {
	props := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok || key == "" {
			continue
		}
		if len(val) >= 2 && strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`) {
			val = strings.ReplaceAll(val[1:len(val)-1], `\"`, `"`)
		}
		props[key] = val
	}
	return props
}

// fsSkip lists ID_FS_TYPE values that are never a music volume: container
// metadata and swap would either fail to mount or mount something useless.
// The udev rule already excludes swap; this is the second gate for manual
// invocations and for metadata the rule let through.
var fsSkip = map[string]bool{
	"swap":              true,
	"lvm2_member":       true,
	"crypto_lvm":        true,
	"iswraid":           true,
	"iswraid_member":    true,
	"linux_raid_member": true,
	"zfs_member":        true,
	"mpc":               true,
	"dos":               true, // legacy FAT without UUID, unmountable by name
}

func fsSkipMount(fsType string) bool {
	return fsSkip[strings.ToLower(strings.TrimSpace(fsType))]
}

// validateUUID keeps the mount path and the protocol line sane: the UUID
// becomes a directory name and a whitespace-separated protocol field, so no
// separators or whitespace are tolerated.
func validateUUID(uuid string) error {
	if strings.ContainsAny(uuid, "/ \t\n\r") {
		return errors.New("contains a path separator or whitespace")
	}
	return nil
}

// sanitizeLabel makes a volume label safe for the line-based watcher
// protocol: internal/volume splits notification lines on whitespace, so a
// label with a space would shift the mount-point field. Every whitespace,
// control or DEL byte becomes an underscore, and the result is capped so a
// pathological label cannot bloat the pending card.
func sanitizeLabel(label string) string {
	// udev escapes spaces in ID_FS_LABEL as \x20; decode before replacing.
	label = strings.ReplaceAll(label, `\x20`, " ")
	var b strings.Builder
	for _, r := range label {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r' || r < 0x20 || r == 0x7f:
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "_")
	if runes := []rune(out); len(runes) > 64 {
		out = string(runes[:64])
	}
	return out
}
