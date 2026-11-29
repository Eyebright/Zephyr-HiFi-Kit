package remotecontrol

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	evKey  uint16 = 0x01
	pollIn int16  = 0x01
)

type pollFD struct {
	FD      int32
	Events  int16
	Revents int16
}

type inputEvent struct {
	Time  syscall.Timeval
	Type  uint16
	Code  uint16
	Value int32
}

var linuxInputEventSize = int(unsafe.Sizeof(inputEvent{}))

type evdevReader struct {
	path     string
	name     string
	file     *os.File
	pollfd   pollFD
	buf      [32]byte
	once     sync.Once
	closeErr error
}

func devicePaths(override string) ([]string, error) {
	if override != "" {
		path, err := cleanEventPath(override)
		if err != nil {
			return nil, err
		}
		return []string{path}, nil
	}
	paths, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, err
	}
	out := paths[:0]
	for _, path := range paths {
		if clean, err := cleanEventPath(path); err == nil {
			out = append(out, clean)
		}
	}
	return out, nil
}

func cleanEventPath(path string) (string, error) {
	clean := filepath.Clean(path)
	suffix, ok := strings.CutPrefix(clean, "/dev/input/event")
	if !ok || suffix == "" {
		return "", fmt.Errorf("遥控器设备必须是 /dev/input/event* 路径: %q", path)
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("遥控器设备必须是 /dev/input/event* 路径: %q", path)
		}
	}
	return clean, nil
}

func openDevice(path string) (Reader, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	r := &evdevReader{path: path, file: f, pollfd: pollFD{FD: int32(fd), Events: pollIn}}
	r.name = deviceName(fd)
	return r, nil
}

func deviceName(fd int) string {
	var buf [256]byte
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(0x80ff4506), uintptr(unsafe.Pointer(&buf[0])))
	if errno != 0 {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf[:])
}

func (r *evdevReader) Path() string { return r.path }
func (r *evdevReader) Name() string { return r.name }

func (r *evdevReader) Close() error {
	r.once.Do(func() { r.closeErr = r.file.Close() })
	return r.closeErr
}

func (r *evdevReader) ReadEvent(ctx context.Context) (Event, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Event{}, err
		}
		n, err := syscall.Read(int(r.file.Fd()), r.buf[:linuxInputEventSize])
		if err == syscall.EAGAIN || errors.Is(err, syscall.EWOULDBLOCK) {
			pfd := r.pollfd
			_, _, errno := syscall.Syscall(pollSyscallNumber, uintptr(unsafe.Pointer(&pfd)), 1, 25)
			if errno == syscall.EINTR {
				continue
			}
			if errno != 0 {
				return Event{}, errno
			}
			continue
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return Event{}, err
		}
		if n == 0 {
			return Event{}, io.EOF
		}
		if n < linuxInputEventSize {
			continue
		}
		e := parseEvent(r.buf[:linuxInputEventSize])
		if e.Type == evKey {
			return e, nil
		}
	}
}

func parseEvent(b []byte) Event {
	return Event{
		Type:  binary.NativeEndian.Uint16(b[len(b)-8:]),
		Code:  binary.NativeEndian.Uint16(b[len(b)-6:]),
		Value: int32(binary.NativeEndian.Uint32(b[len(b)-4:])),
	}
}
