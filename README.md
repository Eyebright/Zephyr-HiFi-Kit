# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.94 · Git tag: `v0.94`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.94 highlights: the server's own audio outputs are enumerated instead of assumed — real endpoints on Windows, real ALSA and PipeWire/Pulse sinks on Linux, real `AudioManager` devices on the Android terminal — and they get the same activation, rename, hotplug rescan and unavailable-device handling a terminal DAC already had, while the install guidance leaves the sidebar for a one-time popup and the long copy is deleted. Network outputs share that one switch: UPnP/DLNA renderers and AirPlay speakers are listed the moment discovery finds them and stay **switched off** until an operator turns one on, and every push path refuses a device nobody enabled with `device_not_activated` — no endpoint, no sidecar, no audio. AirPlay output itself is new on Linux servers: the server feeds raw 44.1 kHz/16-bit PCM into a pinned `cliairplay` sidecar and lets upstream handle RAOP and AirPlay 2, discovers speakers through the same mDNS stack ZAT uses, and pairs with an on-screen PIN where a speaker demands one; a Windows server states the reason instead of offering a switch. 0.94 更新：服务端本机的播放设备改为真实枚举（Windows 端点、Linux ALSA 与 PipeWire/Pulse、安卓 `AudioManager` 一套口径），激活、改名、热插拔与「设备不可用」处理与终端 DAC 一致；网络播放输出（UPnP / DLNA、AirPlay）共用同一个「播放设备」开关，发现即登记但默认未启用，未启用的设备任何推送入口都直接拒绝（`device_not_activated`），既不建端点也不发流；新增 AirPlay 输出（仅 Linux 服务端），服务端把裸 PCM 灌进固定版本的 `cliairplay` 子进程、RAOP 与 AirPlay 2 的握手交给上游，音箱发现复用 ZAT 的 mDNS 栈，需要配对的音箱走屏上 PIN，Windows 服务端只说明原因、不给可点的开关；安装引导从侧栏搬进一次性弹窗，长段说明删除。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
