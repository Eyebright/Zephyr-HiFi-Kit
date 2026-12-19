# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.98 · Git tag: `v0.98`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.98 highlights: the console puts 播放设备 back in the sidebar as an expandable sub-menu (topology / device list / packages & sources), and the topbar 管理员 dropdown is replaced by a direct 设置 button — the display-name field and lock-administrator stay inside the settings page; a plain local folder source can repair its absolute server path in place, and SMB sources adopt a directory the system already has mounted over CIFS, which lets a local row riding that mount convert to SMB without losing its index; `CACHE_VERSION` moves to v61. Everything from 0.97 carries in full: shuffle materialised into `playback_queue.track_ids` with the hidden `shuffle_order` retired and the drag gate removed, backup and maintenance collapsed from ten cards to seven behind a tags vocabulary with numbers-before-destruction previews and the incompatible `text-repair` REPAIR confirm token, the Baidu wizard ending in a server-captured token request with its own 130-second wait, and the topology host card folding its outputs behind an expander. 0.98 更新：侧栏「播放设备」恢复为可展开二级菜单（拓扑 / 设备列表 / 软件包与源），右上角「管理员」下拉换成直达「设置」按钮，称呼与锁定管理员仍在设置页内完成；本地目录源的服务端绝对路径可就地修正，SMB 源采纳系统已挂载的 CIFS 目录，挂在同一挂载点上的 local 行还能就地转成 SMB 且索引保留，前端缓存 `CACHE_VERSION` 升到 v61；0.97 的随机队列物化、维护卡七张整合与标签口径、百度服务端捕获回调（含 130 秒取码超时）、拓扑输出折叠列表，以及 0.96 的预计算首屏、DTS-in-WAV、U 盘待确认与随包 udev 挂载链、跨设备 OAuth 回调全部保留。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
