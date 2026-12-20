# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 1.02 · Git tag: `v1.02`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

1.02 highlights: Safari compatibility is hardened — old Safari `AudioContext.resume()` TypeErrors and page-reveal issues are fixed, alongside trilingual 404 pages, language routing and WebAudio behaviour; language-audit regressions across the trilingual consoles and terminal interfaces are resolved; the Linux/Windows terminal local console becomes a read-only playback console with trilingual UI and the Android terminal console is localized in zh-CN, zh-TW and en; and `CACHE_VERSION` moves to v76 while every version and download pointer is unified at 1.02. 1.02 更新：修复旧版 Safari 兼容（`AudioContext.resume()` TypeError 与页面显示）、三语 404/语言跳转/WebAudio，处理三语控制台与终端 i18n 审计回归，Linux/Windows 终端本机控制台精简为只读播放控制台并补三语、Android 终端控制台三语本地化，`CACHE_VERSION` 升到 v76，版本与下载指针统一为 1.02。 Previous release — 1.01 highlights: the settings-polish and shuffle-UX branches land together — music-source actions fold behind a more menu, cover-fill tiles gain progress counts and poll while running, maintenance and cleanup actions get independent busy states, dragged shuffled queues stay shuffled and play the new order, and the player console gains a reshuffle button; both branches moved `CACHE_VERSION` to v74 and the merged tree keeps v74, while every download and build pointer moves to 1.01. Everything from 1.0 carries in full: playback resumes automatically after brief reconnects — a terminal back online inside the 30-second window continues the interrupted track from the break point (pts converted to milliseconds), queue changes during the outage discard the resume and a release STOP frees the sound card, and non-seekable transcoding chains fall back to a full replay; EOF stops carry an advance hint so the agent reuses its held output handle for same-format tracks within a 5-second window to tighten track gaps; vanished output devices report a machine-readable `device_gone` and demote along node-default → terminal-default → remaining activated outputs with a stop-and-notify tail; the recent-listening list gains server-persisted pins with pinned-first answers and single-item queue actions; and the second UE/UI wave lands — connect-info cards, printable and scannable pairing codes, the mDNS hostname pinned into the certificate, the back stack and disconnect banner, 980px touch sizing, underrun telemetry through to an endpoint buffer water-level meter, start-of-play milestone histograms and remote `agent-logs`, the staged water-level pacing loop, endpoint hot-switch without restart, stage-classified upgrade failures, terminal sleep timers with queue jump, MediaStyle Android controls and remote playlist verbs, the S1/S3/S5 settings folds, the opt-in T19 local-console read gate and an i18n dead-key CI audit that zeroed the baseline — plus online-issue fixes (SSH probe exit 127, in-place Baidu re-authorization keeping folder/index/scan settings, shuffle re-anchored queue replacement) and `CACHE_VERSION` moving to v73. Everything from 0.99 carries in full: the topology network-playback-device layer, the playlists entry on the phone bottom bar, terminal-health heartbeats with node_offline / node_temp / node_cpu alerts, IR volume keys, the aggressive 30-second reconnect backoff, the pinned-terminal plaintext-fallback refusal, negotiated output rates, the PWA offline cold-start fix and the ACT/CHG guardrails with concurrency hardening. 0.98's sidebar 播放设备 sub-menu (拓扑 / 设备列表 / 软件包与源), direct 设置 button, in-place absolute-path repair for local folder sources and SMB sources adopting system CIFS mounts with local→SMB in-place conversion, 0.97's shuffle materialised into `playback_queue.track_ids` with the hidden `shuffle_order` retired, the seven-card maintenance with its tags vocabulary and the incompatible `text-repair` REPAIR confirm token, the Baidu wizard ending in a server-captured token request with its own 130-second wait, and the topology host card folding its outputs behind an expander, plus 0.96's precomputed first screen, DTS-in-WAV, the gated USB ingest with its bundled udev chain and cross-device OAuth callback, all remain. 1.01 更新：设置页打磨与随机队列交互合流——音乐源操作收进「更多…」菜单、封面补全带进度与轮询、维护与清理动作各有独立忙碌态，随机队列可直接拖动并新增重新随机按钮，`CACHE_VERSION` 随两条分支统一升到 v74；版本与下载指针统一为 1.01。1.0 更新：断线自动续播落地——30 秒窗口内回线的终端按断点位置（pts 换算毫秒）自动续播当前曲目，断线期间队列有跳转/重排/清空即放弃续播并向回线终端补发 STOP 释放声卡，不可回跳的转码链回落整曲重放；EOF 停播随带 advance 提示，agent 在 5 秒窗口内同设备复用已持有的输出 handle 缩短轨间空档；输出设备消失以机器可读的 `device_gone` 非致命上报并按「节点默认→终端 default→按 sort 扫其它已激活输出→全不可用则清续播标记、停播并通知」降级；最近听过支持服务端持久钉选（pin 优先返回）并新增队列单项移除/移动；UE/UI 第二波次落地——连接信息卡、配对码打印与扫码消费、mDNS 主机名钉进证书、返回栈与断线横幅、980px 触控、欠载遥测端到端接通端点缓冲水位 meter、起播里程碑直方图与 `agent-logs` 远程取日志、分级缓冲水位闭环、终端换址免重启、升级失败按阶段归类、终端睡眠定时与队列跳转、Android MediaStyle 控件、遥控器播放列表命令、S1/S3/S5 文案折叠、T19 本地控制台只读鉴权开关，以及 i18n 死键 CI 审计门禁；并修复 SSH 探测 exit 127、百度网盘就地重新授权（刷新 token 重挂载、目录/索引/扫描设置不变）与随机模式整队列替换按首曲锚定重洗，前端缓存 `CACHE_VERSION` 升到 v73；0.99 的拓扑「网络播放设备」层、手机底部播放列表、终端健康心跳与三条节点告警、红外音量键、激进重连退避、pin 拒绝明文回落、真实输出率与 PWA 离线冷启动修复，0.98 的侧栏「播放设备」二级菜单、右上角直达「设置」、本地目录源路径就地修正、SMB 源采纳系统 CIFS 挂载与 local→SMB 就地转换，0.97 的随机队列物化、维护卡七张整合与标签口径、百度服务端捕获回调（含 130 秒取码超时）、拓扑输出折叠列表，以及 0.96 的预计算首屏、DTS-in-WAV、U 盘待确认与随包 udev 挂载链、跨设备 OAuth 回调全部保留。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 快速开始 / Quick start

服务端一句话安装（自动定位最新 Release、按架构选包、用发布 `SHA256SUMS` 校验；版本可加 `--version 1.02` 或 Windows 下设置 `$env:ZEPHYR_VERSION='1.02'`）：

Linux（amd64/arm64，需 root 与 systemd；默认管理版，音频版加 `-s -- --audio`）：

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

Windows（amd64；ARM64 走 x64 模拟，不支持 32 位；使用现有 `setup.exe` 按当前用户安装，装完后前台启动）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

离线手动安装、全部选项与限制见 [安装与部署 / Installation guide](INSTALL.md)；各语言说明见下方 README。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
