//go:build linux

package volume

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// udevMountSocket is the path where udev sends mount/unmount notifications.
	// This is set up by the udev rule in udev/99-music-usb.rules.
	udevMountSocket = "/run/music-usb/events.sock"

	// mountBase is where USB volumes are mounted read-only.
	mountBase = "/run/music-usb"
)

// linuxWatcher monitors USB volume events via a Unix socket that receives
// notifications from udev rules. The actual mounting is handled by systemd-mount
// triggered by the udev rule, not by this watcher.
type linuxWatcher struct {
	socketPath string
}

// NewWatcher returns a Linux watcher that reads volume events from a Unix socket.
// The socket is written by the udev rule when volumes are mounted/unmounted.
func NewWatcher() (Watcher, error) {
	return &linuxWatcher{socketPath: udevMountSocket}, nil
}

// Run implements Watcher. It connects to the udev notification socket and
// yields volume events. The socket protocol is line-based:
//
//	appeared <UUID> <LABEL> <MOUNTPOINT>
//	disappeared <UUID>
func (w *linuxWatcher) Run(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		// Retry connection with backoff: the socket may not exist yet if the
		// udev rule hasn't been triggered.
		var conn net.Conn
		var err error
		for i := 0; i < 5; i++ {
			conn, err = net.Dial("unix", w.socketPath)
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(i+1) * time.Second):
			}
		}
		if err != nil {
			// Socket not available: log and return. The watcher will be restarted
			// by the manager if needed.
			return
		}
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
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch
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
	cmd := exec.Command("systemd-mount", "--no-pager", "--read-only", "--no-ask-password",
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
