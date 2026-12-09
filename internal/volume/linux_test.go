//go:build linux

package volume

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestParseUdevLineAppeared(t *testing.T) {
	ev, ok := parseUdevLine("appeared ABC123 MUSIC /run/music-usb/ABC123")
	if !ok {
		t.Fatal("parseUdevLine rejected a valid appeared line")
	}
	if ev.Kind != EventAppeared || ev.UUID != "ABC123" || ev.Label != "MUSIC" || ev.MountPoint != "/run/music-usb/ABC123" {
		t.Errorf("unexpected event: %+v", ev)
	}
}

func TestParseUdevLineDisappeared(t *testing.T) {
	ev, ok := parseUdevLine("disappeared ABC123")
	if !ok {
		t.Fatal("parseUdevLine rejected a valid disappeared line")
	}
	if ev.Kind != EventDisappeared || ev.UUID != "ABC123" {
		t.Errorf("unexpected event: %+v", ev)
	}
}

func TestParseUdevLineRejectsGarbage(t *testing.T) {
	for _, line := range []string{"", "changed", "appeared ABC", "appeared ABC MUSIC"} {
		if _, ok := parseUdevLine(line); ok {
			t.Errorf("parseUdevLine accepted %q", line)
		}
	}
}

func TestParseMounts(t *testing.T) {
	const data = `/dev/root / ext4 rw 0 0
/dev/sda1 /boot vfat rw 0 0
proc /proc proc rw 0 0
/dev/sdb1 /run/music-usb/1234 extfat ro,nosuid,nodev 0 0
`
	device, fs := parseMounts([]byte(data), "/run/music-usb/1234")
	if device != "/dev/sdb1" || fs != "extfat" {
		t.Errorf("parseMounts = (%q, %q), want (/dev/sdb1, extfat)", device, fs)
	}
	if device, fs := parseMounts([]byte(data), "/"); device != "/dev/root" || fs != "ext4" {
		t.Errorf("parseMounts(/) = (%q, %q)", device, fs)
	}
	if device, fs := parseMounts([]byte(data), "/missing"); device != "" || fs != "" {
		t.Errorf("parseMounts(/missing) = (%q, %q), want empty", device, fs)
	}
}

func TestParentBlockDevice(t *testing.T) {
	cases := map[string]string{
		"/dev/sdb2":      "sdb",
		"/dev/sda1":      "sda",
		"/dev/sdb":       "sdb",
		"/dev/mmcblk0p1": "mmcblk0",
		"/dev/mmcblk0":   "mmcblk0",
		"/dev/nvme0n1p2": "nvme0n1",
		"/dev/nvme0n1":   "nvme0n1",
		"/dev/vda3":      "vda",
		"overlay":        "overlay",
	}
	for device, want := range cases {
		if got := parentBlockDevice(device); got != want {
			t.Errorf("parentBlockDevice(%q) = %q, want %q", device, got, want)
		}
	}
}

func TestEnrichMarksManagedMountsRemovable(t *testing.T) {
	// A volume under the managed mount base came from the USB udev rule by
	// construction; even with no sysfs entry it must be classified removable so
	// the manager forwards it to the library for confirmation.
	ev := Event{Kind: EventAppeared, UUID: "BOOT-UUID", MountPoint: mountBase + "/BOOT-UUID"}
	enrichLinuxEvent(&ev)
	if !ev.Removable {
		t.Error("volume under the managed mount base must be treated as removable")
	}
	if ev.Label != "BOOT-UUID" {
		t.Errorf("empty label should fall back to the mount leaf, got %q", ev.Label)
	}
}

func TestEnrichIgnoresNonAppeared(t *testing.T) {
	ev := Event{Kind: EventDisappeared, UUID: "X"}
	enrichLinuxEvent(&ev)
	if ev.Removable || ev.FsType != "" {
		t.Errorf("disappeared events must not be decorated: %+v", ev)
	}
}

func TestManagedMountEvents(t *testing.T) {
	const data = `/dev/root / ext4 rw 0 0
/dev/sdb1 /run/music-usb/1234 vfat ro,nosuid,nodev 0 0
/dev/sdb1 /run/music-usb/1234 vfat ro,nosuid,nodev 0 0
/dev/sdc3 /data ext4 rw 0 0
/dev/sdd1 /run/music-usb-stale/ABCD ext4 ro 0 0
`
	evs := managedMountEvents([]byte(data), time.Now())
	if len(evs) != 1 {
		t.Fatalf("events = %+v, want exactly one for the managed mount", evs)
	}
	ev := evs[0]
	if ev.Kind != EventAppeared || ev.UUID != "1234" || ev.MountPoint != mountBase+"/1234" {
		t.Errorf("event = %+v", ev)
	}
	// The path is under the managed mount base, so the enrich pass classifies
	// it removable even though no sysfs entry exists in the test environment.
	if !ev.Removable {
		t.Error("coldplug managed mount must be reported removable")
	}
}

// TestWatcherSocketRoundTrip proves the watcher listens on its socket and the
// notify helpers (which dial as clients, like the udev script does) can push
// events through to the channel, with appeared lines enriched.
func TestWatcherSocketRoundTrip(t *testing.T) {
	dir := t.TempDir()
	w := &linuxWatcher{socketPath: filepath.Join(dir, "events.sock")}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := w.Run(ctx)
	// Wait for the listener to bind before dialing.
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.Dial("unix", w.socketPath)
		if err == nil {
			fmt.Fprintf(conn, "appeared ABC123 MUSIC %s/mnt\n", dir)
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("socket never bound: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Run also replays live managed-root mounts (coldplug reconciliation); on
	// a machine that happens to have one, it arrives first. Look for our UUID.
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("channel closed before the event arrived")
			}
			if ev.UUID != "ABC123" {
				continue
			}
			if ev.Kind != EventAppeared || ev.Label != "MUSIC" {
				t.Fatalf("event = %+v", ev)
			}
			// The mount point is not under the managed root and /proc/mounts has
			// no row for it, so classification stays conservative.
			if ev.Removable {
				t.Errorf("unmounted path reported as removable: %+v", ev)
			}
			return
		case <-time.After(3 * time.Second):
			t.Fatal("no event received")
		}
	}
}
