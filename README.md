# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.83 · Git tag: `v0.83`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.83 highlights: Windows servers gain a no-seat local playback device using the system default WinMM output with bounded buffering and ffmpeg PCM conversion; artwork moves to content-addressed disk storage with migration and maintenance; album navigation, full track loading, queue behavior and status wording are refined; Android USB DAC support remains an experimental prototype. 0.83 更新：Windows 服务端新增不占席位的 WinMM 本机播放，采用有界缓冲与 ffmpeg PCM 转换；封面迁移为内容寻址磁盘存储并补齐维护；修复专辑导航、全量曲目加载、队列逻辑与状态文案；安卓 USB DAC 仍为实验原型。

## 选择语言 / Choose a language

- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://www.zephyr.hk) · services@zephyr.hk

MIT · [LICENSE](LICENSE)
