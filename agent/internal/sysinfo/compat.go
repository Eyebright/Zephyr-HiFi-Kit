package sysinfo

import (
	"fmt"
	"strings"
	"time"
)

const (
	CompatibilityPass = "pass"
	CompatibilityWarn = "warn"
	CompatibilityFail = "fail"
)

type OSRelease struct {
	ID              string `json:"id"`
	VersionID       string `json:"version_id"`
	VersionCodename string `json:"version_codename,omitempty"`
	PrettyName      string `json:"pretty_name"`
}

type CompatibilityCheck struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	Current  string `json:"current"`
	Expected string `json:"expected"`
	Detail   string `json:"detail,omitempty"`
}

type CompatibilityReport struct {
	Status    string               `json:"status"`
	Flavor    string               `json:"flavor"`
	CheckedAt int64                `json:"checked_at"`
	Checks    []CompatibilityCheck `json:"checks"`
}

type CompatibilityInput struct {
	Distro            OSRelease
	Arch              string
	Flavor            string
	APT               bool
	Dpkg              bool
	Systemd           bool
	ALSAUtils         bool
	ALSALibrary       bool
	ALSALibraryDetail string
	SoundAvailable    bool
	DeviceCount       int
	DeviceError       string
	DACBusy           bool
}

var supportedReleases = map[string]map[string]bool{
	"ubuntu":   {"22.04": true, "24.04": true},
	"debian":   {"12": true},
	"raspbian": {"12": true},
}

func EvaluateCompatibility(in CompatibilityInput) CompatibilityReport {
	report := CompatibilityReport{Status: CompatibilityPass, Flavor: in.Flavor, CheckedAt: time.Now().Unix(), Checks: []CompatibilityCheck{}}
	add := func(id, name, status, current, expected, detail string) {
		report.Checks = append(report.Checks, CompatibilityCheck{ID: id, Name: name, Status: status, Current: current, Expected: expected, Detail: detail})
		if status == CompatibilityFail {
			report.Status = CompatibilityFail
		} else if status == CompatibilityWarn && report.Status != CompatibilityFail {
			report.Status = CompatibilityWarn
		}
	}

	distro := in.Distro.ID + " " + in.Distro.VersionID
	versions := supportedReleases[in.Distro.ID]
	switch {
	case in.Distro.ID == "" || in.Distro.VersionID == "":
		add("os", "发行版", CompatibilityFail, distro, "Ubuntu 22.04/24.04、Debian 12 或 Raspberry Pi OS Bookworm", "无法读取 /etc/os-release")
	case versions[in.Distro.VersionID]:
		add("os", "发行版", CompatibilityPass, distro, "受支持的发行版版本", in.Distro.PrettyName)
	case versions != nil:
		add("os", "发行版", CompatibilityWarn, distro, "受支持的发行版版本", "该版本尚未列入正式支持矩阵")
	default:
		add("os", "发行版", CompatibilityFail, distro, "Ubuntu 22.04/24.04、Debian 12 或 Raspberry Pi OS Bookworm", "当前设计依赖 apt/dpkg 与 systemd")
	}

	archOK := in.Arch == "amd64" || in.Arch == "arm64" || in.Arch == "armhf"
	archStatus := CompatibilityPass
	archDetail := ""
	if !archOK {
		archStatus = CompatibilityFail
		archDetail = "没有对应的终端安装包"
	} else if in.Arch == "armhf" && in.Flavor == "audio" {
		archStatus = CompatibilityFail
		archDetail = "armhf 仅提供管理包，不支持 ZAT 音频播放"
	}
	if in.Distro.ID == "raspbian" && in.Arch == "amd64" {
		archStatus = CompatibilityFail
		archDetail = "Raspberry Pi OS 仅支持 arm64 与 armhf"
	}
	add("arch", "架构", archStatus, in.Arch, "amd64、arm64；armhf 仅管理包", archDetail)

	flavorStatus := CompatibilityPass
	if in.Flavor != "management" && in.Flavor != "audio" {
		flavorStatus = CompatibilityWarn
	}
	add("flavor", "安装包类型", flavorStatus, in.Flavor, "management 或 audio", "")

	pmOK := in.APT && in.Dpkg
	pmStatus := CompatibilityPass
	if !pmOK {
		pmStatus = CompatibilityFail
	}
	add("package_manager", "包管理", pmStatus, fmt.Sprintf("apt=%t dpkg=%t", in.APT, in.Dpkg), "apt 与 dpkg 均可用", "")

	systemdStatus := CompatibilityPass
	if !in.Systemd {
		systemdStatus = CompatibilityFail
	}
	add("systemd", "系统服务", systemdStatus, fmt.Sprintf("systemctl=%t", in.Systemd), "systemd 可用", "")

	alsaUtilsStatus := CompatibilityPass
	if !in.ALSAUtils {
		alsaUtilsStatus = CompatibilityFail
	}
	add("alsa_utils", "ALSA 工具", alsaUtilsStatus, fmt.Sprintf("aplay=%t", in.ALSAUtils), "alsa-utils 已安装", "")

	if in.Flavor == "audio" {
		libStatus := CompatibilityPass
		if !in.ALSALibrary {
			libStatus = CompatibilityFail
		}
		add("alsa_library", "ALSA 运行库", libStatus, fmt.Sprintf("libasound.so.2=%t", in.ALSALibrary), "libasound2 或 libasound2t64", in.ALSALibraryDetail)
	} else {
		add("alsa_library", "ALSA 运行库", CompatibilityPass, "管理版无需加载", "音频包需要 libasound.so.2", "")
	}

	soundStatus := CompatibilityPass
	soundDetail := ""
	switch {
	case in.DeviceError != "":
		soundDetail = in.DeviceError
		if in.Flavor == "audio" || !in.SoundAvailable {
			soundStatus = CompatibilityFail
		} else {
			soundStatus = CompatibilityWarn
		}
	case !in.SoundAvailable:
		soundStatus = CompatibilityWarn
		soundDetail = "未找到 /dev/snd；管理功能仍可使用"
		if in.Flavor == "audio" {
			soundStatus = CompatibilityFail
			soundDetail = "音频版无法访问 ALSA 设备目录"
		}
	case in.DeviceCount == 0:
		soundStatus = CompatibilityWarn
		soundDetail = "未发现输出设备；接入 DAC 后可重新检测"
	}
	add("sound_device", "声卡设备", soundStatus, fmt.Sprintf("设备数=%d", in.DeviceCount), "至少一个可访问的播放设备", soundDetail)

	dacStatus := CompatibilityPass
	dacDetail := ""
	if in.DACBusy {
		dacStatus = CompatibilityWarn
		dacDetail = "DAC 正被其他组件占用，播放保护可能阻止安装或升级"
	}
	add("dac", "DAC 占用", dacStatus, fmt.Sprintf("占用=%t", in.DACBusy), "无占用", dacDetail)
	return report
}

func SupportedRelease(id, version string) bool {
	return supportedReleases[id][version]
}

func SupportSummary() string {
	var rows []string
	for _, id := range []string{"ubuntu", "debian", "raspbian"} {
		var versions []string
		for _, version := range []string{"22.04", "24.04", "12"} {
			if supportedReleases[id][version] {
				versions = append(versions, version)
			}
		}
		rows = append(rows, id+" "+strings.Join(versions, "/"))
	}
	return strings.Join(rows, "；")
}
