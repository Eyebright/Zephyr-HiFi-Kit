# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.99 · Git tag: `v0.99`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.99 highlights: the topology view gains a dedicated network-playback-device layer listing online DLNA renderers and AirPlay speakers with their enabled state and failure reasons, the phone's bottom navigation swaps the cast shortcut for playlists, and the first UE/UI batch lands — agent heartbeats report process-level CPU/memory and the process holding the DAC with the console splitting whole-machine from agent-own usage, new node_offline / node_temp (≥80 °C) / node_cpu (≥90 %) alert rules reuse the 24-hour post-ack hysteresis, IR volume keys drive ±5 % steps and mute against the ZAT snapshot volume, reconnection retries aggressively for its first 30 seconds (1s,1s,2s,2s… capped at 5s), terminals holding an SPKI pin refuse the plaintext fallback and surface the reason in the snapshot detail, players show the negotiated output rate with a warning badge when it differs from the source rate, and the PWA offline cold start is fixed by inlining ZEPHYR_CONFIG into index.html and dropping server-config.js; `CACHE_VERSION` moves to v64. Everything from 0.98 carries in full: the sidebar 播放设备 sub-menu (拓扑 / 设备列表 / 软件包与源), the direct 设置 button in the topbar, in-place absolute-path repair for local folder sources, and SMB sources adopting system CIFS mounts with local→SMB in-place conversion. 0.97's shuffle materialised into `playback_queue.track_ids` with the hidden `shuffle_order` retired, the seven-card maintenance with its tags vocabulary and the incompatible `text-repair` REPAIR confirm token, the Baidu wizard ending in a server-captured token request with its own 130-second wait, and the topology host card folding its outputs behind an expander, plus 0.96's precomputed first screen, DTS-in-WAV, the gated USB ingest with its bundled udev chain and cross-device OAuth callback, all remain. 0.99 更新：拓扑视图新增「网络播放设备」层，在线 DLNA 渲染器与 AirPlay 扬声器连同启用状态与失败原因独立列出，手机底部导航的投屏快捷换成播放列表；首批 UE/UI 改进落地——agent 心跳增报进程级 CPU/内存与 DAC 占用进程名，终端卡区分整机与 agent 自身占用，告警新增终端离线、温度 ≥80 °C、CPU ≥90 % 三条规则（ack 后 24 小时静默），红外音量键映射为 ±5 % 步进与静音并以 ZAT snapshot 音量为单一真值，断线重连前 30 秒用 1s,1s,2s,2s…（封顶 5s）激进重试，已持有 SPKI pin 的终端拒绝明文回落并把原因写入快照 Detail，播放器显示协商出的真实输出率、源率≠出率时给警示徽章，PWA 离线冷启动随 ZEPHYR_CONFIG 内联进 index.html、删除 server-config.js 而修复，前端缓存 `CACHE_VERSION` 升到 v64；0.98 的侧栏「播放设备」二级菜单、右上角直达「设置」、本地目录源路径就地修正、SMB 源采纳系统 CIFS 挂载与 local→SMB 就地转换，0.97 的随机队列物化、维护卡七张整合与标签口径、百度服务端捕获回调（含 130 秒取码超时）、拓扑输出折叠列表，以及 0.96 的预计算首屏、DTS-in-WAV、U 盘待确认与随包 udev 挂载链、跨设备 OAuth 回调全部保留。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
