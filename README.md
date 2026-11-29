# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.84 · Git tag: `v0.84`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.84 highlights: playback sessions and queues migrate between audio devices without losing progress while the source queue stays intact; the Add Tracks panel now includes playlists and device handoff; Linux terminals report compatibility checks and gain an armhf audio package; management-only terminals are rejected as playback targets; SSH enrollment derives a terminal-reachable server URL. 0.84 更新：播放会话与队列可跨音频设备迁移且保留源队列；添加曲目面板整合播放列表与设备迁移；Linux 终端新增兼容性检查和 armhf 音频包；管理包不再作为播放目标；SSH 入网自动推导终端可达的服务端地址。

## 选择语言 / Choose a language

- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://www.zephyr.hk) · services@zephyr.hk

MIT · [LICENSE](LICENSE)
