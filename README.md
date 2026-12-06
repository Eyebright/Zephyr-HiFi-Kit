# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.92 · Git tag: `v0.92`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.92 highlights: the server re-walks mounted music sources on a timer (30 minutes by default), so a copied-in album indexes itself; the switch and interval live in settings and apply without a restart, and files mid-copy are deferred instead of failing the whole round. The catalog can delete a wrong build once no published BOM or terminal install record references it, read-only visitors see no write controls, and the APT source manager moves beside 添加组件. The boot resume now owns the scan slot, so a scheduled pass in that window skips instead of queueing a second walk. 0.92 更新：服务端按固定间隔（默认 30 分钟）自动为已挂载音乐源补扫增量，新拷入的专辑无需手动触发；设置页可开关并调整间隔、保存即生效，拷贝中的文件本轮延后而不是让整轮失败。组件库可删除错误版本（仍被已发布 BOM 或终端安装记录引用时拒绝），只读访客看不到写操作，APT 安装源移到「添加组件」旁。开机续扫占用扫描槽，定时扫描在同一窗口跳过而不是排队重扫。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE)
