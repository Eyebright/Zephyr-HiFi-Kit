# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.93 · Git tag: `v0.93`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.93 highlights: scan settings now live on each music source instead of one global card (`PATCH /api/v1/settings/autoscan` is retired, the `GET` stays read-only), the Linux server gained its own local output next to the Windows one, the bottom control bar routes a play press to the device picker instead of failing silently, the remote controller list moved from settings to the playback-device page with the grant endpoints untouched, and 系统状态 reports the capacity of the data directory and of every mounted source. 0.93 更新：自动增量扫描的设置下放到每个音乐源（全局写接口下线、只读兼容口保留）；Linux 服务端也有了自己的本机输出，不再只有 Windows；播放栏在没有设备时把这一次按下引导到播放设备选择；手机与平板的播放授权整体搬到「播放设备 → 设备列表」，接口与权限判定原样；主页系统状态新增磁盘容量一行。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE)
