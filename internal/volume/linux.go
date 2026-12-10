//go:build linux

package volume

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// udevMountSocket is the path where udev sends mount/unmount notifications.
	// This is set up by the udev rule in udev/99-music-usb.rules.
	udevMountSocket = "/run/music-usb/events.sock"

	// mountBase is where USB volumes are mounted read-only.
	mountBase = "/run/music-usb"
)

// linuxWatcher monitors USB volume events on a Unix socket it owns. The udev
// rule helper (music-usb-mount) connects to this socket and writes one
// notification per mount/unmount once the systemd mount is complete.
type linuxWatcher struct {
	socketPath string
}

// NewWatcher returns a Linux watcher that listens for volume notifications on
// the managed socket. Mounting itself is done by the udev-triggered helper,
// not by this process.
func NewWatcher() (Watcher, error) {
	return &linuxWatcher{socketPath: udevMountSocket}, nil
}

// Run implements Watcher. It listens on the notification socket and yields
// volume events. The protocol is line-based; a client may open the connection,
// write one line and hang up, so every accepted connection is read to EOF:
//
//	appeared <UUID> <LABEL> <MOUNTPOINT>
//	disappeared <UUID>
func (w *linuxWatcher) Run(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		ln, err := listenUnixSocket(ctx, w.socketPath)
		if err != nil {
			// Socket not bindable (path unwritable, foreign listener): the
			// manager keeps running, discovery just stays silent until the
			// next process start. The server install ships a tmpfiles.d entry
			// granting the directory to the service user (deliberately not
			// RuntimeDirectory=: volume mounts live beside the socket); a bare
			// user install may need the same.
			slog.Warn("USB 卷事件套接字不可用，U 盘发现已停用", "path", w.socketPath, "err", err)
			return
		}
		defer ln.Close()
		// Unblock Accept when the process shuts down.
		go func() {
			<-ctx.Done()
			ln.Close()
		}()
		// Coldplug reconciliation: udev fires add events while the server is
		// still booting, so a drive that was already plugged in (or mounted
		// before a server restart) never reaches this socket. The mount table
		// knows about it, so feed those volumes through the same channel.
		if data, err := os.ReadFile("/proc/mounts"); err == nil {
			for _, ev := range managedMountEvents(data, time.Now()) {
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // listener closed (ctx done) or unrecoverable
			}
			go w.readConn(ctx, conn, ch)
		}
	}()
	return ch
}

// readConn consumes notification lines from one client until it disconnects or
// the context ends. A notification client is fire-and-forget: it dials, writes
// a line, closes.
func (w *linuxWatcher) readConn(ctx context.Context, conn net.Conn, ch chan<- Event) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}
		line := scanner.Text()
		if ev, ok := parseUdevLine(line); ok {
			enrichLinuxEvent(&ev)
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}
}

// listenUnixSocket binds the notification socket, clearing a stale socket file
// left behind by an earlier crash.
func listenUnixSocket(ctx context.Context, path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err == nil {
		return ln, nil
	}
	if !strings.Contains(err.Error(), "address already in use") {
		return nil, err
	}
	// Stale socket file from a dead process: remove once and retry. A live
	// foreign listener fails the second bind too, which is the honest answer.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	return net.Listen("unix", path)
}

// parseUdevLine parses a line from the udev notification socket.
func parseUdevLine(line string) (Event, bool) {
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return Event{}, false
	}
	switch parts[0] {
	case "appeared":
		if len(parts) < 4 {
			return Event{}, false
		}
		return Event{
			Kind:       EventAppeared,
			UUID:       parts[1],
			Label:      parts[2],
			MountPoint: parts[3],
			At:         time.Now(),
		}, true
	case "disappeared":
		return Event{
			Kind: EventDisappeared,
			UUID: parts[1],
			At:   time.Now(),
		}, true
	}
	return Event{}, false
}

// enrichLinuxEvent fills the confirmation-prompt metadata (filesystem, total
// capacity, media class) for an appeared event. Every read is best-effort: a
// volume that cannot be described is still discovered, the card just shows
// less — but a volume that is provably an internal fixed disk is marked
// non-removable and dropped by the manager instead of prompting.
func enrichLinuxEvent(ev *Event) {
	if ev.Kind != EventAppeared || ev.MountPoint == "" {
		return
	}
	if data, err := os.ReadFile("/proc/mounts"); err == nil {
		device, fs := parseMounts(data, ev.MountPoint)
		if fs != "" {
			ev.FsType = fs
		}
		if device != "" {
			ev.Removable = IsHotplugBlock(device)
		}
	}
	// Anything mounted under the managed root came from the USB udev rule by
	// construction, even when sysfs was unreadable from the service account.
	if !ev.Removable && strings.HasPrefix(ev.MountPoint, mountBase+"/") {
		ev.Removable = true
	}
	if ev.Label == "" {
		ev.Label = volumeLabelFallback(ev.MountPoint)
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(ev.MountPoint, &st); err == nil {
		ev.TotalBytes = int64(st.Blocks) * st.Bsize
	}
}

// managedMountEvents synthesises appeared events for volumes that are already
// mounted under the managed root when the watcher starts — a drive plugged in
// before power-on, or one that was mounted while the server was down. Only
// paths present in the mount table count: a stale empty directory left behind
// by a crash is not a volume. Each event goes through enrichLinuxEvent, so
// the fixed-disk guard applies exactly as it does for socket notifications.
func managedMountEvents(data []byte, now time.Time) []Event {
	seen := map[string]bool{}
	var evs []Event
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mp := strings.ReplaceAll(fields[1], `\040`, " ")
		if !strings.HasPrefix(mp, mountBase+"/") || seen[mp] {
			continue
		}
		seen[mp] = true
		ev := Event{
			Kind:       EventAppeared,
			UUID:       filepath.Base(mp),
			MountPoint: mp,
			At:         now,
		}
		enrichLinuxEvent(&ev)
		evs = append(evs, ev)
	}
	return evs
}

// parseMounts returns the block device and filesystem type mounted at
// mountPoint from /proc/mounts content. /proc/mounts escapes spaces in paths
// as \040; mount points from our own helper never contain spaces, so plain
// field matching is sufficient, but the comparison unescapes to be safe.
func parseMounts(data []byte, mountPoint string) (device, fsType string) {
	best := -1
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		mp := strings.ReplaceAll(fields[1], `\040`, " ")
		if mp != mountPoint {
			continue
		}
		// A more specific mount point (deeper path) wins over a generic one.
		if len(mp) > best {
			best = len(mp)
			device, fsType = fields[0], fields[2]
		}
	}
	return device, fsType
}

// parentBlockDevice maps a partition device path to its whole-disk sysfs
// name: /dev/sdb2 → sdb, /dev/mmcblk0p1 → mmcblk0, /dev/nvme0n1p2 → nvme0n1.
// An already-whole device (/dev/sdb, /dev/nvme0n1) returns itself.
func parentBlockDevice(device string) string {
	name := filepath.Base(device)
	if name == "" || name == "." || name == "/" {
		return ""
	}
	last := name[len(name)-1]
	if last < '0' || last > '9' {
		return name
	}
	// mmc/nvme disks append partitions with a "p<num>" suffix; their whole-disk
	// names may themselves end in a digit (mmcblk0, nvme0n1), so only a real
	// "p" separator counts.
	if strings.HasPrefix(name, "mmcblk") || strings.HasPrefix(name, "nvme") {
		if i := strings.LastIndexByte(name, 'p'); i > 0 {
			return name[:i]
		}
		return name
	}
	// sd*/vd*/xvd* style: trailing digits are the partition number.
	return strings.TrimRight(name, "0123456789")
}

// IsHotplugBlock reports whether the block device behind a mount is USB or
// otherwise hot-pluggable media, the same distinction Windows draws with
// GetDriveType plus the storage bus query. Fixed internal disks answer false.
// The mount helper consults it too: enrichLinuxEvent treats anything under
// the managed root as removable by construction, so the helper must not mount
// a fixed disk there in the first place.
func IsHotplugBlock(device string) bool {
	disk := parentBlockDevice(device)
	if disk == "" {
		return false
	}
	if data, err := os.ReadFile(filepath.Join("/sys/block", disk, "removable")); err == nil {
		if strings.TrimSpace(string(data)) == "1" {
			return true
		}
	}
	// An external USB enclosure reports removable=0; the parent device symlink
	// names the USB host instead.
	if link, err := os.Readlink(filepath.Join("/sys/block", disk, "device")); err == nil && strings.Contains(link, "/usb") {
		return true
	}
	if data, err := os.ReadFile(filepath.Join("/sys/block", disk, "device", "uevent")); err == nil && strings.Contains(string(data), "TYPE=usb") {
		return true
	}
	return false
}

// volumeLabelFallback gives the discovery card something to show when the udev
// helper reported no label (unformatted label field): the last path segment of
// the mount point, which is the volume UUID under our managed root.
func volumeLabelFallback(mountPoint string) string {
	return filepath.Base(strings.TrimRight(mountPoint, "/"))
}

// MountVolume mounts a USB volume read-only at /run/music-usb/<UUID>.
// This is called by the udev rule helper script, not by the watcher itself.
// The watcher only receives notifications after the mount is complete.
func MountVolume(device, uuid, label string) (mountPoint string, err error) {
	mountPoint = filepath.Join(mountBase, uuid)
	// Create mount point if it doesn't exist.
	if err := os.MkdirAll(mountPoint, 0755); err != nil {
		return "", fmt.Errorf("create mount point: %w", err)
	}
	// Mount read-only using systemd-mount (respects fstab and handles cleanup).
	// The ro bit must ride in --options: systemd-mount has no --read-only flag.
	cmd := exec.Command("systemd-mount", "--no-pager", "--no-ask-password",
		"--options=ro,nosuid,nodev", device, mountPoint)
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("systemd-mount failed: %w, output: %s", err, output)
	}
	return mountPoint, nil
}

// UnmountVolume unmounts a USB volume. Called when the device is removed.
func UnmountVolume(uuid string) error {
	mountPoint := filepath.Join(mountBase, uuid)
	cmd := exec.Command("systemd-umount", mountPoint)
	if output, err := cmd.CombinedOutput(); err != nil {
		// If the mount point doesn't exist or is already unmounted, that's fine.
		if os.IsNotExist(err) || strings.Contains(string(output), "not mounted") {
			return nil
		}
		return fmt.Errorf("systemd-umount failed: %w, output: %s", err, output)
	}
	// Clean up the mount point directory.
	_ = os.Remove(mountPoint)
	return nil
}

// NotifyAppeared writes an "appeared" event to the notification socket.
// This is called by the udev rule helper script after a successful mount.
func NotifyAppeared(uuid, label, mountPoint string) error {
	conn, err := net.Dial("unix", udevMountSocket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "appeared %s %s %s\n", uuid, label, mountPoint)
	return err
}

// NotifyDisappeared writes a "disappeared" event to the notification socket.
func NotifyDisappeared(uuid string) error {
	conn, err := net.Dial("unix", udevMountSocket)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "disappeared %s\n", uuid)
	return err
}
