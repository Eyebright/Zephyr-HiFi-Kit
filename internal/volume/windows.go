//go:build windows

package volume

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	modkernel32 = syscall.NewLazyDLL("kernel32.dll")
	procFindFirstVolume               = modkernel32.NewProc("FindFirstVolumeW")
	procFindNextVolume                = modkernel32.NewProc("FindNextVolumeW")
	procFindVolumeClose               = modkernel32.NewProc("FindVolumeClose")
	procGetVolumePathNamesForVolumeName = modkernel32.NewProc("GetVolumePathNamesForVolumeNameW")
	procGetVolumeInformation          = modkernel32.NewProc("GetVolumeInformationW")
	procGetDriveType                  = modkernel32.NewProc("GetDriveTypeW")
	procGetDiskFreeSpaceExW           = modkernel32.NewProc("GetDiskFreeSpaceExW")
	procCreateFileW                   = modkernel32.NewProc("CreateFileW")
	procDeviceIoControl               = modkernel32.NewProc("DeviceIoControl")
	procCloseHandle                   = modkernel32.NewProc("CloseHandle")

	moduser32 = syscall.NewLazyDLL("user32.dll")
	procRegisterClassExW          = moduser32.NewProc("RegisterClassExW")
	procCreateWindowExW           = moduser32.NewProc("CreateWindowExW")
	procDestroyWindow             = moduser32.NewProc("DestroyWindow")
	procDefWindowProcW            = moduser32.NewProc("DefWindowProcW")
	procGetMessageW               = moduser32.NewProc("GetMessageW")
	procDispatchMessageW          = moduser32.NewProc("DispatchMessageW")
	procPostQuitMessage           = moduser32.NewProc("PostQuitMessage")
	procRegisterDeviceNotificationW = moduser32.NewProc("RegisterDeviceNotificationW")
	procUnregisterDeviceNotificationW = moduser32.NewProc("UnregisterDeviceNotificationW")
)

const (
	// GUID_DEVINTERFACE_VOLUME is the device interface GUID for volume devices.
	// {53F5630D-B6BF-11D0-94F2-00A0C91EFB8B}
	GUID_DEVINTERFACE_VOLUME = "{53F5630D-B6BF-11D0-94F2-00A0C91EFB8B}"

	// Windows message constants
	WM_DEVICECHANGE          = 0x0219
	DBT_DEVICEARRIVAL        = 0x8000
	DBT_DEVICEREMOVECOMPLETE = 0x8004
	DBT_DEVTYP_DEVICEINTERFACE = 0x00000005

	// Window class style
	CS_HREDRAW = 0x0002
	CS_VREDRAW = 0x0001

	// Window creation
	WS_OVERLAPPED = 0x00000000

	// Device notification
	DEVICE_NOTIFY_WINDOW_HANDLE = 0x00000000
)

// DEV_BROADCAST_DEVICEINTERFACE is the structure for device interface notifications.
type DEV_BROADCAST_DEVICEINTERFACE struct {
	Size       uint32
	DeviceType uint32
	Reserved   uint32
	ClassGUID  [16]byte // GUID
	Name       [1]uint16
}

// windowsWatcher monitors volume device notifications via a hidden window.
// It registers for GUID_DEVINTERFACE_VOLUME events and falls back to polling
// if registration fails.
type windowsWatcher struct {
	usePolling bool
}

// NewWatcher returns a Windows watcher that attempts event-driven notifications
// first, falling back to polling if registration fails.
func NewWatcher() (Watcher, error) {
	return &windowsWatcher{}, nil
}

// Run implements Watcher. It tries to register for device notifications first;
// if that fails, it falls back to polling.
func (w *windowsWatcher) Run(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		// Enumerate existing volumes ONLY as the baseline of "already present" so the
		// first change we report is a real plug/unplug after boot. We must NOT emit
		// EventAppeared for them: that would auto-register every fixed drive (C:, D:,
		// system/recovery partitions) as a removable music source and kick a full
		// drive-wide ScanChanges at startup, saturating the single SQLite connection
		// and hanging /metrics/server. This mirrors Linux, where udev only fires
		// ACTION=="add" on genuine insertions and never enumerates fixed disks.
		existing, err := enumerateVolumes()
		if err != nil {
			slog.Warn("枚举现有卷失败", "err", err)
		}

		// Try event-driven first, fall back to polling.
		if err := w.runEventDriven(ctx, ch, existing); err != nil {
			slog.Warn("事件驱动注册失败，降级为轮询模式", "err", err)
			w.usePolling = true
			w.runPolling(ctx, ch, existing)
		}
	}()
	return ch
}

// runEventDriven attempts to use RegisterDeviceNotification with a hidden window.
func (w *windowsWatcher) runEventDriven(ctx context.Context, ch chan<- Event, existing []volumeInfo) error {
	// Lock to OS thread: Windows message pumps must run on the same thread
	// that created the window.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Create a hidden window for device notifications.
	hwnd, err := createHiddenWindow()
	if err != nil {
		return fmt.Errorf("create hidden window: %w", err)
	}
	defer procDestroyWindow.Call(uintptr(hwnd))

	// Register for volume device notifications.
	notificationHandle, err := registerDeviceNotification(hwnd)
	if err != nil {
		return fmt.Errorf("register device notification: %w", err)
	}
	defer procUnregisterDeviceNotificationW.Call(uintptr(notificationHandle))

	slog.Info("Windows 卷监控已启动（事件驱动模式）")

	// Track known volumes.
	knownVolumes := make(map[string]bool)
	for _, vol := range existing {
		knownVolumes[vol.uuid] = true
	}

	// Message pump.
	var msg [48]byte // MSG structure size
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		ret, _, _ := procGetMessageW.Call(
			uintptr(unsafe.Pointer(&msg[0])),
			0, // all windows
			0, // min message
			0, // max message
		)
		if ret == 0 || ret == ^uintptr(0) { // WM_QUIT or error
			break
		}

		// Check if it's a device change message.
		msgType := *(*uint32)(unsafe.Pointer(&msg[8])) // msg.message offset
		if msgType == WM_DEVICECHANGE {
			wParam := *(*uintptr)(unsafe.Pointer(&msg[16])) // msg.wParam offset
			lParam := *(*uintptr)(unsafe.Pointer(&msg[24])) // msg.lParam offset

			if wParam == DBT_DEVICEARRIVAL || wParam == DBT_DEVICEREMOVECOMPLETE {
				// Parse DEV_BROADCAST_DEVICEINTERFACE.
				if lParam != 0 {
					devType := *(*uint32)(unsafe.Pointer(lParam + 4)) // dbch_devicetype offset
					if devType == DBT_DEVTYP_DEVICEINTERFACE {
						// Extract volume GUID from the structure.
						// The Name field starts at offset 20 and contains \\?\Volume{GUID}\
						namePtr := lParam + 20
						name := utf16PtrToString((*uint16)(unsafe.Pointer(namePtr)))
						if strings.HasPrefix(name, `\\?\Volume{`) && strings.HasSuffix(name, `}\`) {
							uuid := name[11 : len(name)-2]
							kind := EventDisappeared
							if wParam == DBT_DEVICEARRIVAL {
								kind = EventAppeared
							}

							// Get mount point for appeared events.
							var mountPoint, label, fsType string
							var totalBytes int64
							var removable bool
							if kind == EventAppeared {
								if mps, err := getVolumeMountPoints(name); err == nil && len(mps) > 0 {
									mountPoint = mps[0]
									label = getVolumeLabel(mountPoint)
									fsType, totalBytes = queryVolumeInfo(mountPoint)
									removable = isRemovableMedia(mountPoint)
								}
							}

							// Deduplicate.
							if kind == EventAppeared {
								if !knownVolumes[uuid] {
									knownVolumes[uuid] = true
									select {
									case ch <- Event{
										Kind:       kind,
										UUID:       uuid,
										Label:      label,
										MountPoint: mountPoint,
										FsType:     fsType,
										TotalBytes: totalBytes,
										Removable:  removable,
										At:         time.Now(),
									}:
									case <-ctx.Done():
										return nil
									}
								}
							} else {
								if knownVolumes[uuid] {
									delete(knownVolumes, uuid)
									select {
									case ch <- Event{
										Kind: kind,
										UUID: uuid,
										At:   time.Now(),
									}:
									case <-ctx.Done():
										return nil
									}
								}
							}
						}
					}
				}
			}
		}

		procDispatchMessageW.Call(
			uintptr(unsafe.Pointer(&msg[0])),
		)
	}

	return nil
}

// runPolling uses the 2-second polling fallback.
func (w *windowsWatcher) runPolling(ctx context.Context, ch chan<- Event, existing []volumeInfo) {
	slog.Info("Windows 卷监控已启动（轮询模式，2秒间隔）")

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	knownVolumes := make(map[string]bool)
	for _, vol := range existing {
		knownVolumes[vol.uuid] = true
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			current, err := enumerateVolumes()
			if err != nil {
				continue
			}
			currentMap := make(map[string]bool)
			for _, vol := range current {
				currentMap[vol.uuid] = true
				if !knownVolumes[vol.uuid] {
					select {
					case ch <- Event{
						Kind:       EventAppeared,
						UUID:       vol.uuid,
						Label:      vol.label,
						MountPoint: vol.mountPoint,
						FsType:     vol.fsType,
						TotalBytes: vol.totalBytes,
						Removable:  vol.removable,
						At:         time.Now(),
					}:
					case <-ctx.Done():
						return
					}
					knownVolumes[vol.uuid] = true
				}
			}
			for uuid := range knownVolumes {
				if !currentMap[uuid] {
					select {
					case ch <- Event{
						Kind: EventDisappeared,
						UUID: uuid,
						At:   time.Now(),
					}:
					case <-ctx.Done():
						return
					}
					delete(knownVolumes, uuid)
				}
			}
		}
	}
}

// createHiddenWindow creates a hidden window for receiving device notifications.
func createHiddenWindow() (syscall.Handle, error) {
	className := syscall.StringToUTF16Ptr("ZephyrVolumeWatcher")

	var wc [60]byte // WNDCLASSEX structure size
	*(*uint32)(unsafe.Pointer(&wc[0])) = uint32(unsafe.Sizeof(wc)) // cbSize
	*(*uint32)(unsafe.Pointer(&wc[4])) = CS_HREDRAW | CS_VREDRAW   // style
	*(*uintptr)(unsafe.Pointer(&wc[8])) = syscall.NewLazyDLL("user32.dll").NewProc("DefWindowProcW").Addr() // lpfnWndProc
	*(*uintptr)(unsafe.Pointer(&wc[40])) = uintptr(unsafe.Pointer(className))                               // lpszClassName

	classAtom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc[0])))
	if classAtom == 0 {
		return 0, fmt.Errorf("RegisterClassEx: %w", err)
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,                    // dwExStyle
		uintptr(classAtom),   // lpClassName
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("Zephyr Volume Watcher"))), // lpWindowName
		uintptr(WS_OVERLAPPED), // dwStyle
		0, 0, 0, 0,          // x, y, width, height
		0,                   // hWndParent
		0,                   // hMenu
		0,                   // hInstance
		0,                   // lpParam
	)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowEx: %w", err)
	}

	return syscall.Handle(hwnd), nil
}

// registerDeviceNotification registers for volume device notifications.
func registerDeviceNotification(hwnd syscall.Handle) (syscall.Handle, error) {
	var devBroadcast DEV_BROADCAST_DEVICEINTERFACE
	devBroadcast.Size = uint32(unsafe.Sizeof(devBroadcast))
	devBroadcast.DeviceType = DBT_DEVTYP_DEVICEINTERFACE

	// Parse GUID_DEVINTERFACE_VOLUME manually.
	// Format: {53F5630D-B6BF-11D0-94F2-00A0C91EFB8B}
	guidStr := GUID_DEVINTERFACE_VOLUME
	if len(guidStr) < 38 {
		return 0, fmt.Errorf("invalid GUID string")
	}
	
	// Remove braces and parse.
	guidStr = strings.Trim(guidStr, "{}")
	parts := strings.Split(guidStr, "-")
	if len(parts) != 5 {
		return 0, fmt.Errorf("invalid GUID format")
	}

	var guid [16]byte
	// Parse each part.
	data1, _ := strconv.ParseUint(parts[0], 16, 32)
	data2, _ := strconv.ParseUint(parts[1], 16, 16)
	data3, _ := strconv.ParseUint(parts[2], 16, 16)
	
	// Write Data1 (4 bytes, little-endian).
	guid[0] = byte(data1)
	guid[1] = byte(data1 >> 8)
	guid[2] = byte(data1 >> 16)
	guid[3] = byte(data1 >> 24)
	
	// Write Data2 (2 bytes, little-endian).
	guid[4] = byte(data2)
	guid[5] = byte(data2 >> 8)
	
	// Write Data3 (2 bytes, little-endian).
	guid[6] = byte(data3)
	guid[7] = byte(data3 >> 8)
	
	// Write Data4 (8 bytes).
	data4, _ := strconv.ParseUint(parts[3]+parts[4], 16, 64)
	for i := 0; i < 8; i++ {
		guid[8+i] = byte(data4 >> (56 - i*8))
	}
	
	copy(devBroadcast.ClassGUID[:], guid[:])

	handle, _, err := procRegisterDeviceNotificationW.Call(
		uintptr(hwnd),
		uintptr(unsafe.Pointer(&devBroadcast)),
		DEVICE_NOTIFY_WINDOW_HANDLE,
	)
	if handle == 0 {
		return 0, fmt.Errorf("RegisterDeviceNotification: %w", err)
	}

	return syscall.Handle(handle), nil
}

// utf16PtrToString converts a null-terminated UTF-16 pointer to a Go string.
func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var buf []uint16
	for i := 0; ; i++ {
		c := *(*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + uintptr(i)*2))
		if c == 0 {
			break
		}
		buf = append(buf, c)
	}
	return syscall.UTF16ToString(buf)
}

// getVolumeMountPoints returns all mount points for a volume path.
func getVolumeMountPoints(volumePath string) ([]string, error) {
	var mountPoints [syscall.MAX_PATH]uint16
	var returnLength uint32
	ret, _, _ := procGetVolumePathNamesForVolumeName.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(volumePath))),
		uintptr(unsafe.Pointer(&mountPoints[0])),
		uintptr(syscall.MAX_PATH),
		uintptr(unsafe.Pointer(&returnLength)),
	)
	if ret == 0 {
		return nil, fmt.Errorf("GetVolumePathNamesForVolumeName failed")
	}

	var result []string
	// Mount points are null-terminated strings, double-null terminated.
	start := 0
	for i := 0; i < len(mountPoints); i++ {
		if mountPoints[i] == 0 {
			if i > start {
				mp := syscall.UTF16ToString(mountPoints[start:i])
				if mp != "" {
					result = append(result, mp)
				}
			}
			start = i + 1
			if start < len(mountPoints) && mountPoints[start] == 0 {
				break // Double null terminator.
			}
		}
	}
	return result, nil
}

type volumeInfo struct {
	uuid       string
	label      string
	mountPoint string
	fsType     string
	totalBytes int64
	removable  bool
}

// Windows drive-type return codes from GetDriveTypeW.
const (
	DRIVE_NO_ROOT_DIR = 1
	DRIVE_REMOVABLE   = 2
	DRIVE_FIXED       = 3
	DRIVE_REMOTE      = 4
	DRIVE_CDROM       = 5
	DRIVE_RAMDISK     = 6
)

// STORAGE_BUS_TYPE.BusTypeUsb and the query IOCTL for USB-bus detection.
const (
	busTypeUsb             = 7
	ioctlStorageQueryProperty = 0x002D1400
	storageDeviceProperty   = 0
)

// queryVolumeInfo fills the filesystem name and total capacity for a mount
// point. A failure leaves the field empty/zero: the confirmation prompt simply
// shows less, and discovery must never be blocked on a metadata read.
func queryVolumeInfo(mountPoint string) (fsType string, totalBytes int64) {
	var volumeName [syscall.MAX_PATH]uint16
	var fsName [syscall.MAX_PATH]uint16
	var serial, maxComponent, flags uint32
	ret, _, _ := procGetVolumeInformation.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(mountPoint))),
		uintptr(unsafe.Pointer(&volumeName[0])),
		uintptr(syscall.MAX_PATH),
		uintptr(unsafe.Pointer(&serial)),
		uintptr(unsafe.Pointer(&maxComponent)),
		uintptr(unsafe.Pointer(&flags)),
		uintptr(unsafe.Pointer(&fsName[0])),
		uintptr(syscall.MAX_PATH),
	)
	if ret != 0 {
		fsType = syscall.UTF16ToString(fsName[:])
	}
	var freeAvailable, total, free uint64
	ret, _, _ = procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(mountPoint))),
		uintptr(unsafe.Pointer(&freeAvailable)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&free)),
	)
	if ret != 0 {
		totalBytes = int64(total)
	}
	return fsType, totalBytes
}

// isRemovableMedia reports whether the volume at mountPoint arrived through
// USB or is otherwise removable media. Fixed internal disks (the C:/D: drives
// that hung the v0.95 boot scan) return false, so the manager drops them before
// they can ever be filed for confirmation or scanned.
func isRemovableMedia(mountPoint string) bool {
	driveType, _, _ := procGetDriveType.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(mountPoint))),
	)
	switch driveType {
	case DRIVE_REMOVABLE:
		return true
	case DRIVE_FIXED:
		// An externally-attached disk in a USB enclosure still reports as fixed
		// media; confirm it is on the USB bus before treating it as a source.
		return busTypeIsUSB(mountPoint)
	default:
		return false
	}
}

// busTypeIsUSB opens \\.\X: and reads STORAGE_DEVICE_DESCRIPTOR.BusType. It
// returns false for any failure, so an inaccessible or non-USB disk is never
// mistaken for removable media.
func busTypeIsUSB(mountPoint string) bool {
	root := mountPoint
	if len(root) >= 2 && root[1] == ':' {
		root = `\\.\` + root[:2]
	} else {
		return false
	}
	handle, _, _ := procCreateFileW.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(root))),
		0, // query only, no read/write access needed
		uintptr(0x00000001|0x00000002), // FILE_SHARE_READ|FILE_SHARE_WRITE
		0,
		3, // OPEN_EXISTING
		0,
		0,
	)
	if handle == uintptr(^uint32(0)) || handle == 0 { // INVALID_HANDLE_VALUE
		return false
	}
	defer procCloseHandle.Call(handle)
	// STORAGE_PROPERTY_QUERY: PropertyId, QueryType (both DWORD), then bytes.
	var query [8]byte // storageDeviceProperty (0), StandardQuery (0)
	var desc [256]byte
	var returned uint32
	ret, _, _ := procDeviceIoControl.Call(
		handle,
		uintptr(ioctlStorageQueryProperty),
		uintptr(unsafe.Pointer(&query[0])),
		uintptr(len(query)),
		uintptr(unsafe.Pointer(&desc[0])),
		uintptr(len(desc)),
		uintptr(unsafe.Pointer(&returned)),
		0,
	)
	if ret == 0 || returned < 20 {
		return false
	}
	// BusType is a DWORD at offset 16 in STORAGE_DEVICE_DESCRIPTOR.
	bus := *(*uint32)(unsafe.Pointer(&desc[16]))
	return bus == busTypeUsb
}

// enumerateVolumes returns all currently mounted volumes with their UUIDs.
func enumerateVolumes() ([]volumeInfo, error) {
	var volumes []volumeInfo

	// FindFirstVolume returns a handle and the first volume path.
	var volumePath [syscall.MAX_PATH]uint16
	handle, _, err := procFindFirstVolume.Call(
		uintptr(unsafe.Pointer(&volumePath[0])),
		uintptr(syscall.MAX_PATH),
	)
	if handle == uintptr(syscall.InvalidHandle) {
		return nil, fmt.Errorf("FindFirstVolume: %w", err)
	}
	defer procFindVolumeClose.Call(handle)

	for {
		path := syscall.UTF16ToString(volumePath[:])
		// Volume path is like \\?\Volume{GUID}\
		if strings.HasPrefix(path, `\\?\Volume{`) && strings.HasSuffix(path, `}\`) {
			uuid := path[11 : len(path)-2] // Extract GUID without braces

			// Get volume mount points (drive letters).
			var mountPoints [syscall.MAX_PATH]uint16
			var returnLength uint32
			ret, _, _ := procGetVolumePathNamesForVolumeName.Call(
				uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(path))),
				uintptr(unsafe.Pointer(&mountPoints[0])),
				uintptr(syscall.MAX_PATH),
				uintptr(unsafe.Pointer(&returnLength)),
			)
			if ret != 0 {
				// Mount points are null-terminated strings, double-null terminated.
				mp := syscall.UTF16ToString(mountPoints[:])
				if mp != "" && len(mp) >= 2 && mp[1] == ':' {
					// This is a drive letter like "C:\"
					label := getVolumeLabel(mp)
					fsType, total := queryVolumeInfo(mp)
					volumes = append(volumes, volumeInfo{
						uuid:       uuid,
						label:      label,
						mountPoint: mp,
						fsType:     fsType,
						totalBytes: total,
						removable:  isRemovableMedia(mp),
					})
				}
			}
		}

		// FindNextVolume
		ret, _, _ := procFindNextVolume.Call(
			handle,
			uintptr(unsafe.Pointer(&volumePath[0])),
			uintptr(syscall.MAX_PATH),
		)
		if ret == 0 {
			break
		}
	}

	return volumes, nil
}

// getVolumeLabel returns the volume label for a mount point.
func getVolumeLabel(mountPoint string) string {
	var volumeName [syscall.MAX_PATH]uint16
	var maxComponentLength uint32
	var fileSystemFlags uint32
	var fileSystemName [syscall.MAX_PATH]uint16

	ret, _, _ := procGetVolumeInformation.Call(
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(mountPoint))),
		uintptr(unsafe.Pointer(&volumeName[0])),
		uintptr(syscall.MAX_PATH),
		0,
		uintptr(unsafe.Pointer(&maxComponentLength)),
		uintptr(unsafe.Pointer(&fileSystemFlags)),
		uintptr(unsafe.Pointer(&fileSystemName[0])),
		uintptr(syscall.MAX_PATH),
	)
	if ret == 0 {
		return ""
	}
	return syscall.UTF16ToString(volumeName[:])
}

// VolumePath returns the \\?\Volume{GUID}\ path for a volume UUID.
// This is used to access the volume directly without relying on drive letters.
func VolumePath(uuid string) string {
	return fmt.Sprintf(`\\?\Volume{%s}\`, uuid)
}
