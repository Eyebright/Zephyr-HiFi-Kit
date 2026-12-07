//go:build windows

package localaudio

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// Windows 服务端的本机输出枚举。出声走 winmm 的 waveOut（waveout_windows.go，纯
// syscall，发布版 CGO_ENABLED=0 也能编），而「有哪些输出」只有系统音频策略知道，
// 因此枚举读它的注册表：每个 render 端点一个子键，键名就是端点 GUID，配合
// {0.0.0.00000000} 前缀正是 IMMDevice.GetId() 会返回的串——只是这里不碰 COM，
// 免得为枚举引入 apartment 与 vtable 的坑。
//
// 稳定 id 用 `win:<端点 GUID>`，与终端侧 `hw:C,D`、`usb:...` 的写法同构；打开时再把它
// 翻译成 waveOut 的设备序号（waveOutOpen 只认序号或 WAVE_MAPPER）。
const (
	renderDevicesKey  = `SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render`
	deviceStateActive = 0x1
	// DEVPKEY_Device_DeviceDesc / DEVPKEY_DeviceInterface 的适配器描述，两者拼成
	// 设备管理器里那句「扬声器 (Synaptics HD Audio)」，也是 waveOut caps 的 szPname。
	descProperty    = "{a45c254e-df1c-4efd-8020-67d146a850e0},2"
	adapterProperty = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"
	// WAVEOUTCAPS2W 的字段偏移（结构按 1 字节对齐）：szPname@8、wChannels@76。
	waveCapsSize     = 148
	waveCapsNameOff  = 8
	waveCapsNameRunw = 32
)

// winDeviceID is the stored `hw` for one Windows audio endpoint. The braces are
// dropped: the id travels in device keys and query strings, where they add noise.
func winDeviceID(endpointGUID string) string {
	return "win:" + strings.ToLower(strings.Trim(endpointGUID, "{}"))
}

func winDeviceGUID(device string) (string, bool) {
	guid, ok := strings.CutPrefix(device, "win:")
	if !ok || guid == "" {
		return "", false
	}
	return guid, true
}

// endpoints lists the render endpoints the audio service currently considers
// present, oldest key first; the value is only used as a hotplug signature.
func endpoints() ([]string, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, renderDevicesKey, registry.READ)
	if err != nil {
		return nil, err
	}
	defer key.Close()
	names, err := key.ReadSubKeyNames(-1)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		endpoint, err := registry.OpenKey(key, name, registry.READ)
		if err != nil {
			continue
		}
		state, _, err := endpoint.GetIntegerValue("DeviceState")
		endpoint.Close()
		if err != nil || state&deviceStateActive == 0 {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

// endpointNames reads the two description properties behind the name Windows
// itself shows for the output.
func endpointNames(key registry.Key, guid string) (string, string) {
	endpoint, err := registry.OpenKey(key, guid, registry.READ)
	if err != nil {
		// The stored id drops the braces the subkey name carries, so resolving one
		// back has to put them on again.
		if endpoint, err = registry.OpenKey(key, "{"+guid+"}", registry.READ); err != nil {
			return "", ""
		}
	}
	defer endpoint.Close()
	props, err := registry.OpenKey(endpoint, "Properties", registry.READ)
	if err != nil {
		return "", ""
	}
	defer props.Close()
	desc, _, _ := props.GetStringValue(descProperty)
	adapter, _, _ := props.GetStringValue(adapterProperty)
	return strings.TrimSpace(desc), strings.TrimSpace(adapter)
}

func deviceLabelFor(desc, adapter string) string {
	switch {
	case desc == "" && adapter == "":
		return ""
	case desc == "":
		return adapter
	case adapter == "":
		return desc
	default:
		return desc + " (" + adapter + ")"
	}
}

func devices() ([]Device, string) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, renderDevicesKey, registry.READ)
	if err != nil {
		return nil, fmt.Sprintf("无法读取 Windows 音频输出列表（%v）", err)
	}
	defer key.Close()
	active, err := endpoints()
	if err != nil {
		return nil, fmt.Sprintf("无法读取 Windows 音频输出列表（%v）", err)
	}
	out := []Device{}
	for _, guid := range active {
		desc, adapter := endpointNames(key, guid)
		id := winDeviceID(guid)
		name := deviceLabelFor(desc, adapter)
		if name == "" {
			name = id
		}
		out = append(out, Device{ID: id, Name: name})
	}
	// 注册表里没有、waveOut 却打不开对应变换的设备（第三方无 WASAPI 端点的驱动）仍然
	// 列出来，否则这台机器的本机输出会变成「一个都选不了」。id 用序号，因为除了 waveOut
	// 的枚举顺序没有别的依据——热插拔后序号会变，届时重扫即覆盖。
	// 判重按序号而不是按名字：szPname 只有 32 个字符，长名字会被截断，
	// 拿截断串和端点全名相比就会把同一个扬声器列两遍。
	claimed := map[uintptr]bool{}
	for _, d := range out {
		if index, _, err := waveOutIndex(d.ID); err == nil {
			claimed[index] = true
		}
	}
	for i, name := range waveOutNames() {
		if claimed[uintptr(i)] {
			continue
		}
		id := fmt.Sprintf("win:wave%d", i)
		if name == "" {
			name = id
		}
		out = append(out, Device{ID: id, Name: name})
	}
	if len(out) == 0 {
		return out, "服务端未发现可用的 Windows 音频输出设备"
	}
	return out, ""
}

// deviceProbe 是热插拔签名：只取端点 GUID 与 waveOut 数量，不读属性。
func deviceProbe() string {
	active, err := endpoints()
	if err != nil {
		return "registry-error:" + err.Error()
	}
	return strings.Join(active, ",") + "|" + fmt.Sprint(waveOutCount())
}

// waveOutIndex resolves a stored device id to the number waveOutOpen wants.
// An empty device means the machine default, which is what a session without
// any preference gets.
func waveOutIndex(device string) (uintptr, string, error) {
	switch {
	case device == "" || device == "default":
		return waveMapper, defaultDeviceName, nil
	case strings.HasPrefix(device, "win:wave"):
		var n int
		if _, err := fmt.Sscanf(device, "win:wave%d", &n); err != nil || n < 0 || n >= waveOutCount() {
			return 0, "", fmt.Errorf("%w（%s）", ErrUnknownDevice, device)
		}
		return uintptr(n), waveOutName(n), nil
	}
	guid, ok := winDeviceGUID(device)
	if !ok {
		return 0, "", fmt.Errorf("%w（%s）", ErrUnknownDevice, device)
	}
	desc, adapter := "", ""
	if key, err := registry.OpenKey(registry.LOCAL_MACHINE, renderDevicesKey, registry.READ); err == nil {
		desc, adapter = endpointNames(key, guid)
		key.Close()
	}
	name := deviceLabelFor(desc, adapter)
	if idx, ok := waveOutFindByEndpoint(desc, adapter, name); ok {
		return uintptr(idx), name, nil
	}
	if name == "" {
		name = winDeviceID(guid)
	}
	return 0, "", fmt.Errorf("%w（%s）", ErrUnknownDevice, name)
}

// waveOutFindByEndpoint maps an endpoint onto one waveOut device by the name
// Windows derives for both. The driver-supplied device-interface GUID is zero on
// plenty of machines, so the friendly name is the only signal that is always
// there; the prefix form covers drivers that omit the adapter part.
func waveOutFindByEndpoint(desc, adapter, full string) (int, bool) {
	count := waveOutCount()
	for i := 0; i < count; i++ {
		name := waveOutName(i)
		if name == "" {
			continue
		}
		if strings.EqualFold(name, full) {
			return i, true
		}
		if desc != "" && (strings.EqualFold(name, desc) ||
			strings.HasPrefix(strings.ToLower(name), strings.ToLower(desc)+" (")) {
			return i, true
		}
	}
	if adapter != "" {
		for i := 0; i < count; i++ {
			if strings.Contains(strings.ToLower(waveOutName(i)), strings.ToLower(adapter)) {
				return i, true
			}
		}
	}
	return 0, false
}

func waveOutCount() int {
	n, _, _ := waveOutGetNumDevs.Call()
	return int(n)
}

func waveOutNames() []string {
	n := waveOutCount()
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = waveOutName(i)
	}
	return out
}

func waveOutName(index int) string {
	var buf [waveCapsSize]byte
	code, _, _ := waveOutGetDevCaps.Call(uintptr(index), uintptr(unsafe.Pointer(&buf[0])), waveCapsSize)
	if code != 0 {
		return ""
	}
	name := (*[waveCapsNameRunw]uint16)(unsafe.Pointer(&buf[waveCapsNameOff]))
	return syscall.UTF16ToString(name[:])
}
