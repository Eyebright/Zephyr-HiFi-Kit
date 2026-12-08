//go:build linux && !android

package localaudio

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// 服务端本机的 ALSA 出口枚举：只列 aplay -l 报出来的真实声卡，稳定 id 是
// hw:卡,设备，可读名取声卡的长名字。default/sysdefault 只是内核给某块声卡起的别名，
// pulse/pipewire 接的是声音服务而不是某个输出口——把它们列进选择器等于同一块声卡出现
// 两遍，还多给一个打不开的名字。没被选为偏好设备时照样按机器默认出声，
// candidates 里那几条通路一条没删，只是不再作为可选设备上报。
const (
	pulseDeviceID      = "pulse"
	pipewireDeviceID   = "pipewire"
	enumerateTimeout   = 3 * time.Second
	procASoundCards    = "/proc/asound/cards"
	devSound           = "/dev/snd"
)

// deviceProbe is the cheap hotplug signature: the card table procfs keeps for
// the kernel, plus which player binaries are installed. No subprocess.
func deviceProbe() string {
	cards, err := os.ReadFile(procASoundCards)
	signature := string(cards)
	if err != nil {
		signature = "-"
	}
	for _, bin := range []string{aplayBin, pwPlayBin, paplayBin} {
		if path, err := exec.LookPath(bin); err == nil {
			signature += "|" + bin + "=" + path
		} else {
			signature += "|" + bin + "="
		}
	}
	// A network output appearing or disappearing is a hotplug event of exactly the same
	// kind, and it arrives without touching /proc: the registry's generation is the only
	// thing that says a speaker was just switched on.
	signature += "|remote=" + strconv.FormatInt(remoteGeneration(), 10)
	return signature
}

func devices() ([]Device, string) {
	list, detail := enumerateALSA()
	// Registered remote outputs are outputs of this machine, so they are enumerated with
	// the sound cards rather than in a list of their own: one picker, one device key
	// namespace, one activation gate for everything the server can play through.
	list = append(list, remoteDevices()...)
	if len(list) > 0 {
		// A device to pick beats a complaint about the list that produced it; a
		// session that cannot open one reports that where the user is looking.
		return list, ""
	}
	if detail == "" {
		detail = "服务端未发现可用的音频输出设备"
	}
	return list, detail
}

// enumerateALSA runs aplay -l. A failure is reported in words rather than as an
// empty list: on a server the usual reason is that the service account may not
// open /dev/snd, and that is fixable.
func enumerateALSA() ([]Device, string) {
	out, err := runPlayer("aplay", "-l")
	if err == nil {
		return parseAplayL(out), ""
	}
	if errors.Is(err, exec.ErrNotFound) {
		return nil, "服务端未安装 aplay（alsa-utils），无法枚举本机声卡"
	}
	if _, dirErr := os.Stat(devSound); dirErr != nil && cardsReported() {
		return nil, "服务端无法访问 " + devSound + "：" + dirErr.Error() +
			"。请让服务进程加入 audio 组（systemd 可在 drop-in 里设 SupplementaryGroups=audio）后重启。"
	}
	if !cardsReported() {
		return nil, "服务端未发现 ALSA 声卡"
	}
	return nil, "aplay -l 枚举失败：" + err.Error()
}

func cardsReported() bool {
	cards, err := os.ReadFile(procASoundCards)
	if err != nil {
		return false
	}
	// The file always lists "card N" lines once a card is bound; the no-hardware
	// case prints an empty table with a footer.
	return strings.Contains(string(cards), "card ")
}

func runPlayer(bin string, args ...string) (string, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(context.Background(), enumerateTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
	return string(out), err
}
