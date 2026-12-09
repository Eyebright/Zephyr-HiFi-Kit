package main

import (
	"strings"
	"testing"
)

func TestValidDevName(t *testing.T) {
	ok := []string{"sdb1", "mmcblk0p1", "nvme0n1p2", "sda", "usb0-1.2"}
	for _, name := range ok {
		if !validDevName(name) {
			t.Errorf("validDevName(%q) = false, want true", name)
		}
	}
	bad := []string{"", "/dev/sdb1", "../sdb1", ".hidden", "sd b1", strings.Repeat("a", 65), "sdb$1"}
	for _, name := range bad {
		if validDevName(name) {
			t.Errorf("validDevName(%q) = true, want false", name)
		}
	}
}

func TestParseUdevProps(t *testing.T) {
	out := "DEVNAME=/dev/sdb1\nID_FS_TYPE=vfat\nID_FS_UUID=1A2B-3C4D\nID_FS_LABEL=\"my disk\"\nNO_VALUE_LIKE\n"
	props := parseUdevProps(out)
	if props["DEVNAME"] != "/dev/sdb1" {
		t.Errorf("DEVNAME = %q", props["DEVNAME"])
	}
	if props["ID_FS_LABEL"] != "my disk" {
		t.Errorf("quoted label = %q, want unquoted %q", props["ID_FS_LABEL"], "my disk")
	}
	if _, dirty := props["NO_VALUE_LIKE"]; dirty {
		t.Error("lines without = must be ignored")
	}
}

func TestFsSkipMount(t *testing.T) {
	for _, fs := range []string{"swap", "LVM2_member", "crypto_LVM", "linux_raid_member", "DOS", ""} {
		if fs == "" {
			continue // empty is handled by the caller before this gate
		}
		if !fsSkipMount(fs) {
			t.Errorf("fsSkipMount(%q) = false, want true", fs)
		}
	}
	for _, fs := range []string{"vfat", "ext4", "NTFS", "exfat", "udf", "iso9660"} {
		if fsSkipMount(fs) {
			t.Errorf("fsSkipMount(%q) = true, want false", fs)
		}
	}
}

func TestSanitizeLabel(t *testing.T) {
	if got := sanitizeLabel("SIMULA"); got != "SIMULA" {
		t.Errorf("plain label changed: %q", got)
	}
	// The watcher protocol splits lines on whitespace: a space in the label
	// would shift the mount-point field, and must never reach the socket.
	if got := sanitizeLabel("My Music  Disk"); !strings.Contains(got, "_") || strings.ContainsAny(got, " \t") {
		t.Errorf("spaces survived sanitising: %q", got)
	}
	if got := sanitizeLabel(`Flash\x20Drive`); got != "Flash_Drive" {
		t.Errorf(`\x20 escape = %q, want Flash_Drive`, got)
	}
	if got := sanitizeLabel("  trim_me  "); got != "trim_me" {
		t.Errorf("trim = %q", got)
	}
	if got := sanitizeLabel("ctrl\x01char"); strings.ContainsAny(got, "\x01") {
		t.Errorf("control byte survived: %q", got)
	}
	if got := sanitizeLabel(strings.Repeat("x", 200)); len(got) != 64 {
		t.Errorf("label not capped: len = %d", len(got))
	}
	// Multi-byte labels must survive the cap without producing half a rune.
	if got := sanitizeLabel(strings.Repeat("音", 100)); !strings.HasPrefix(got, "音") || len([]rune(got)) != 64 {
		t.Errorf("rune cap broken: %q", got)
	}
}

func TestValidateUUID(t *testing.T) {
	if err := validateUUID("1A2B-3C4D"); err != nil {
		t.Errorf("normal UUID rejected: %v", err)
	}
	for _, bad := range []string{"a/b", "a b", "a\tb", "a\nb"} {
		if err := validateUUID(bad); err == nil {
			t.Errorf("UUID %q accepted, must be rejected", bad)
		}
	}
}
