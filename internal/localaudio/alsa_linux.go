//go:build linux && !android

package localaudio

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"
)

// 服务端本机的 ALSA 出口枚举。口径与终端 agent 一致：稳定 id 是 hw:card,device，
// 可读名取声卡的长名字；再补上 aplay -L 里的声音服务出口（default/pulse/pipewire），
// 因为这些出口后面接的是 PipeWire/Pulse，而不是某一块声卡，不能用 -D hw 打开。
const (
	pulseDeviceID      = "pulse"
	pipewireDeviceID   = "pipewire"
	pulseDeviceName    = "PulseAudio 声音服务"
	pipewireDeviceName = "PipeWire 声音服务"
	enumerateTimeout   = 3 * time.Second
	procASoundCards    = "/proc/asound/cards"
	devSound           = "/dev/snd"
)

// alsaExitOrder lists the aplay -L names this build knows how to open. Anything
// else in that list is a plugin alias around a card that aplay -l already
// reported, so listing it twice would only make the picker noisier.
var alsaExitOrder = []string{defaultDeviceID, "sysdefault", pulseDeviceID, pipewireDeviceID}

var alsaExitNames = map[string]string{
	defaultDeviceID:  defaultDeviceName,
	"sysdefault":     defaultDeviceName,
	pulseDeviceID:    pulseDeviceName,
	pipewireDeviceID: pipewireDeviceName,
}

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
	return signature
}

func devices() ([]Device, string) {
	list, detail := enumerateALSA()
	list = append(list, enumerateSoundServers()...)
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

// enumerateSoundServers adds the exits that reach the running sound server
// instead of a card: the ALSA names aplay -L advertises, then the server's own
// client when alsa-utils is missing but the server tools are not.
func enumerateSoundServers() []Device {
	var list []Device
	add := func(id string) {
		name := alsaExitNames[id]
		if name == "" {
			name = id
		}
		for _, existing := range list {
			if existing.Name == name {
				return
			}
		}
		list = append(list, Device{ID: id, Name: name})
	}
	if out, err := runPlayer("aplay", "-L"); err == nil {
		names := parseAplayLNames(out)
		for _, want := range alsaExitOrder {
			for _, got := range names {
				if got == want {
					add(want)
					break
				}
			}
		}
	}
	if _, err := exec.LookPath(pwPlayBin); err == nil {
		add(pipewireDeviceID)
	}
	if _, err := exec.LookPath(paplayBin); err == nil {
		add(pulseDeviceID)
	}
	return list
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
