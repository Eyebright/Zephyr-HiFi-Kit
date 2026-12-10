//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hifihub/server/internal/volume"
)

// The server owns the watcher socket and may still be starting when udev
// coldplug fires, so a connect failure is retried for a bounded window. If
// the window is exhausted the mount itself has already succeeded: the unit
// fails loudly, and the server's boot-time mount-table scan (see
// internal/volume managedMountEvents) still files the volume on its next
// start.
const (
	notifyAttempts = 12
	notifyBackoff  = 500 * time.Millisecond
)

func doAdd(name string) error {
	dev := "/dev/" + name
	props, err := udevProps(name)
	if err != nil {
		return err
	}
	fsType := props["ID_FS_TYPE"]
	if fsType == "" || fsSkipMount(fsType) {
		fmt.Fprintf(os.Stderr, "music-usb-mount: %s carries %q, not a mountable music volume; skipping\n", dev, fsType)
		return nil
	}
	uuid := props["ID_FS_UUID"]
	if uuid == "" {
		fmt.Fprintf(os.Stderr, "music-usb-mount: %s (%s) has no filesystem UUID; it could not be tracked across replugs, skipping\n", dev, fsType)
		return nil
	}
	if err := validateUUID(uuid); err != nil {
		fmt.Fprintf(os.Stderr, "music-usb-mount: %s reports unusable UUID %q; skipping\n", dev, uuid)
		return nil
	}
	label := sanitizeLabel(props["ID_FS_LABEL"])
	mountPoint := filepath.Join(managedRoot, uuid)

	// Even on the "already mounted, same device" path below the managed root
	// must stay bindable by the service user.
	if err := ensureRootWritableByServiceUser(); err != nil {
		return err
	}

	// Fixed-disk guard. The rule matches sd*/nvme* partitions regardless of
	// bus, and anything mounted under the managed root is treated as removable
	// by construction (internal/volume enrichLinuxEvent) — so the place to
	// keep an internal SATA/NVMe disk out of the discovery flow is here,
	// before the mount. sysfs is authoritative and this process runs as root.
	// Loop devices are exempt: they have no physical bus, they exist only
	// because root attached an image, and they are the documented way to test
	// this chain without hardware.
	if !volume.IsHotplugBlock(dev) && !strings.HasPrefix(name, "loop") {
		fmt.Fprintf(os.Stderr, "music-usb-mount: %s is not hotplug media (internal fixed disk); skipping\n", dev)
		return nil
	}

	cur, mounted := mountedDevice(mountPoint)
	switch {
	case mounted && sameBlockNode(cur, dev):
		// udev re-add of the same partition (media change, rescan): the
		// mount is already exactly what we want.
	case mounted:
		// A different device sits at this UUID's path (a cloned UUID is
		// possible on card images). Never stack a second mount over it.
		return fmt.Errorf("%s is already mounted from %s, not %s; refusing to remount", mountPoint, cur, dev)
	default:
		if err := mountReadOnly(dev, mountPoint, strings.ToLower(fsType)); err != nil {
			return err
		}
	}

	if err := writeDevMap(name, uuid); err != nil {
		// The mount is live but removal tracking would be lost: say so and
		// fail, the operator can umount by hand.
		return fmt.Errorf("mounted %s but cannot record the device mapping: %w", mountPoint, err)
	}
	if err := notify(func() error { return volume.NotifyAppeared(uuid, label, mountPoint) }); err != nil {
		return fmt.Errorf("mounted %s but could not notify the server socket %s: %w", mountPoint, filepath.Join(managedRoot, "events.sock"), err)
	}
	fmt.Printf("music-usb-mount: mounted %s (%s) read-only at %s\n", dev, fsType, mountPoint)
	return nil
}

func doRemove(name string) error {
	uuid, err := readDevMap(name)
	if err != nil {
		return err
	}
	if uuid == "" {
		// The partition was never mounted by us (skipped fs, missing UUID,
		// or /run was cleared). Nothing to unmount and nothing to announce.
		fmt.Fprintf(os.Stderr, "music-usb-mount: no managed mount recorded for %s; nothing to remove\n", name)
		return nil
	}
	if err := volume.UnmountVolume(uuid); err != nil {
		return fmt.Errorf("unmount %s: %w", filepath.Join(managedRoot, uuid), err)
	}
	// The mapping goes first: the mount is gone, so a retried remove must be
	// a no-op even if the notification below cannot be delivered (a dead
	// server hears about the disappearance from its boot scan instead).
	_ = os.Remove(devMapPath(name))
	if err := notify(func() error { return volume.NotifyDisappeared(uuid) }); err != nil {
		fmt.Fprintf(os.Stderr, "music-usb-mount: unmounted volume %s but could not notify the server: %v\n", uuid, err)
	}
	fmt.Printf("music-usb-mount: unmounted volume %s\n", uuid)
	return nil
}

func udevProps(name string) (map[string]string, error) {
	bin, err := exec.LookPath("udevadm")
	if err != nil {
		return nil, fmt.Errorf("udevadm not found: %w", err)
	}
	out, err := exec.Command(bin, "info", "--query=property", "--name=/dev/"+name).Output()
	if err != nil {
		return nil, fmt.Errorf("udevadm info for /dev/%s failed: %w", name, err)
	}
	return parseUdevProps(string(out)), nil
}

// mountReadOnly mounts the partition read-only under the managed root with
// systemd-mount (system-level, so the mount survives our exit and the device
// unit owns its lifetime). FAT-family and NTFS drivers synthesize every file
// mode from fmask/dmask — their defaults (ntfs-3g in particular) hide the
// music from the unprivileged service user — so those types get explicit
// world-readable masks. ext4-style filesystems carry real modes and take
// plain options.
func mountReadOnly(dev, mountPoint, fsTypeLower string) error {
	if err := ensureRootWritableByServiceUser(); err != nil {
		return err
	}
	if err := os.MkdirAll(mountPoint, 0755); err != nil {
		return fmt.Errorf("create mount point %s: %w", mountPoint, err)
	}
	opts := "ro,nosuid,nodev"
	switch fsTypeLower {
	case "vfat", "msdos", "exfat", "fuseblk", "ntfs", "ntfs3":
		opts += ",fmask=0133,dmask=0022"
	}
	// Read-only comes from the ro option: systemd-mount has no --read-only
	// flag (systemd 256 rejects it), unlike plain mount(8).
	out, err := exec.Command("systemd-mount", "--no-pager",
		"--no-ask-password", "--options="+opts, dev, mountPoint).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mount %s read-only at %s (-o %s): %w: %s",
			dev, mountPoint, opts, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// mountedDevice reports the device currently mounted at mountPoint by
// consulting /proc/mounts — the authoritative view, cheaper and race-free
// compared to probing with a statfs filesystem-id trick.
func mountedDevice(mountPoint string) (device string, mounted bool) {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if strings.ReplaceAll(fields[1], `\040`, " ") == mountPoint {
			return fields[0], true
		}
	}
	return "", false
}

// sameBlockNode compares two /dev paths by the block device they name, so
// symlinks or alternative spellings of the same partition still match.
func sameBlockNode(a, b string) bool {
	sa, ea := os.Stat(a)
	sb, eb := os.Stat(b)
	if ea != nil || eb != nil {
		return false
	}
	if sa.Mode()&os.ModeDevice == 0 || sb.Mode()&os.ModeDevice == 0 {
		return false
	}
	sda, ok1 := sa.Sys().(*syscall.Stat_t)
	sdb, ok2 := sb.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && sda.Rdev == sdb.Rdev
}

// serviceUser is the account the server unit runs as (packaging/server/
// hifihub-server.service). The helper may run during coldplug, before
// systemd-tmpfiles-setup has applied /usr/lib/tmpfiles.d/hifihub-usb.conf.
const serviceUser = "hifihub-server"

// ensureRootWritableByServiceUser creates the managed root if missing and
// hands it to the service user. This is not cosmetic: a volume mounted at
// /run/music-usb/<UUID> replaces that subdirectory's inode, so the visible
// /run/music-usb metadata is the root's own directory. If root created it in
// the boot race (owner root:root), the server cannot bind its notification
// socket there — a live read-only mount makes chown -R (RuntimeDirectory) or
// any recursive cleanup impossible — and discovery goes silent until reboot.
func ensureRootWritableByServiceUser() error {
	if err := os.MkdirAll(managedRoot, 0755); err != nil {
		return fmt.Errorf("create %s: %w", managedRoot, err)
	}
	u, err := user.Lookup(serviceUser)
	if err != nil {
		// No dedicated account (bare dev run): leave ownership alone rather
		// than fail the mount.
		return nil
	}
	uid, e1 := strconv.Atoi(u.Uid)
	gid, e2 := strconv.Atoi(u.Gid)
	if e1 != nil || e2 != nil {
		return nil
	}
	if err := os.Chown(managedRoot, uid, gid); err != nil {
		return fmt.Errorf("chown %s to %s: %w", managedRoot, serviceUser, err)
	}
	return os.Chmod(managedRoot, 0755)
}

func devMapDir() string             { return filepath.Join(managedRoot, ".devices") }
func devMapPath(name string) string { return filepath.Join(devMapDir(), name) }

// writeDevMap persists the device-name → UUID mapping. ExecStop runs after
// the kernel has already removed /dev/<name>, so the UUID cannot be re-read
// from udev at that point; it has to survive here. /run is tmpfs, which is
// exactly the lifetime wanted: stale entries must not outlive a reboot.
func writeDevMap(name, uuid string) error {
	if err := os.MkdirAll(devMapDir(), 0700); err != nil {
		return err
	}
	return os.WriteFile(devMapPath(name), []byte(uuid+"\n"), 0600)
}

func readDevMap(name string) (string, error) {
	data, err := os.ReadFile(devMapPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func notify(send func() error) error {
	var last error
	for i := 0; i < notifyAttempts; i++ {
		if last = send(); last == nil {
			return nil
		}
		if i+1 < notifyAttempts {
			time.Sleep(notifyBackoff)
		}
	}
	return last
}
