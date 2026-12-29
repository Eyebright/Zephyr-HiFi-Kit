# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 1.21.22 · Git tag: `v1.21.22`**

Zephyr HiFi Kit 是一套面向本地音乐库与网络播放终端的音乐播放及管理套件：服务端读取本地目录或 SMB/NAS 共享，通过内嵌 Web 控制台浏览曲库、管理队列与播放，并可经 ZAT 向 Linux、Android 与 Windows 终端推流，同时提供终端注册、软件下发、授权与维护能力。

Zephyr HiFi Kit is a music playback and management kit for local libraries and network playback terminals. The server reads local folders or SMB/NAS shares, exposes a web console for library browsing, queue and playback control, and streams over ZAT to Linux, Android and Windows terminals alongside terminal enrollment, software delivery, licensing and maintenance.

## 核心能力 / Core capabilities

- **音乐源与曲库 / Sources and library**：服务端读取本地目录、SMB/NAS、WebDAV 与百度网盘四种来源，U 盘插入后自动只读挂载并等待采纳；增量扫描并维护艺术家、专辑、曲目、流派、年份、作曲家与文件夹索引，支持搜索、收藏、播放列表、历史与聆听统计。<br>
  Four source types are supported — local folders, SMB/NAS, WebDAV and Baidu Netdisk — while an inserted USB drive is mounted read-only and awaits adoption. Incremental scans index artists, albums, tracks, genres, years, composers and folders, with search, favorites, playlists, history and listening statistics.
- **音频格式 / Audio formats**：原生解码 FLAC 与整数 PCM WAV，DSF/DFF 经 DoP 输出（立体声、约 DSD256 以内），外挂 `.cue` 把整轨镜像切成虚拟分轨，DTS-in-WAV 经 ffmpeg 降混立体声；MQA / MQA-CD 识别后位完美直通给 DAC 展开。MP3/AAC/ALAC/OGG/OPUS 只编目不解码，DLNA 渲染器声明支持时原档直透由设备自解码。<br>
  FLAC and integer PCM WAV decode natively, DSF/DFF travel as DoP (stereo, up to roughly DSD256), an external `.cue` splits a whole-disc image into virtual tracks, DTS-in-WAV is downmixed by ffmpeg, and MQA / MQA-CD is detected then passed through bit-perfectly for the DAC to unfold. MP3/AAC/ALAC/OGG/OPUS are catalogued but not decoded server-side; a DLNA renderer that declares support receives the original file and decodes it itself.
- **播放与设备 / Playback and devices**：支持 ZAT 推流、服务端本机音频输出和网络输出；每台播放设备拥有独立队列、4 种播放模式、音量、16 段 EQ/PEQ 与定时关闭，采样率按终端能力协商、不悄悄升采样。<br>
  Supports ZAT streaming, server-local audio output and network outputs; every playback device keeps its own queue, one of four playback modes, volume, 16-band EQ/PEQ and a sleep timer, and sample rates are negotiated down to what the terminal supports instead of being silently upsampled.
- **控制台与界面 / Console and UI**：内嵌 Web 控制台与 PWA，提供三语界面、曲库浏览、播放器、队列管理、终端中心、拓扑视图与设置页。<br>
  The embedded web console and PWA provide a trilingual interface with library browsing, player, queue management, terminal center, topology view and settings.
- **终端与运维 / Terminals and operations**：一次性令牌注册、SSH 自动安装与在线状态、逐终端授权、签名制品、BOM 期望态、任务与灰度下发、审计及维护工具。<br>
  One-time enrollment tokens, SSH auto-install and online status, per-terminal grants, signed artifacts, BOM desired state, rollout jobs, audits and maintenance tools.
- **智能体接入 / Agent integration**：`hifihub-player` MCP 插件复用服务端管理 API，提供曲库检索、队列与播放控制及每设备均衡。<br>
  The `hifihub-player` MCP plugin reuses the server management API for library search, queue and playback control, and per-device equalization.
- **性能与工程 / Performance and engineering**：只读连接池、按曲库代际失效的浏览缓存与持久快照、弱 ETag + gzip、内容寻址封面存储、增量/定时/fsnotify 扫描与失败率熔断退避、播放门控把维护任务排进空闲窗口。<br>
  A read-only connection pool, browse cache invalidated by library generation with persistent snapshots, weak ETags plus gzip, content-addressed cover storage, incremental/scheduled/fsnotify-driven scans with failure-rate backoff, and a play gate that defers maintenance into idle windows.

## 协议与兼容 / Protocols and compatibility

- **ZAT（Zephyr Audio Transport）**：服务端与 Linux、Android、Windows 终端之间的音频推流协议；支持 TLS 与 SPKI 指纹 pin、可配置明文回落、断线续播与输出设备消失降级。<br>
  Audio streaming between the server and Linux, Android and Windows terminals; supports TLS with SPKI pinning, configurable plaintext fallback, reconnect resume and output-device-loss degradation.
- **播放后端 / Playback backends**：服务端本机输出支持 Windows WinMM 与 Linux `aplay`/`pw-play`/`paplay`；Linux 音频终端使用 ALSA；Android 终端使用 AAudio；另支持 UPnP/DLNA 渲染器与 AirPlay（仅 Linux 服务端，经 `cliairplay`）。<br>
  Server-local output uses Windows WinMM or Linux `aplay`/`pw-play`/`paplay`; Linux audio terminals use ALSA, Android terminals use AAudio, and network outputs cover UPnP/DLNA renderers plus AirPlay on Linux servers through `cliairplay`.
- **发现与传输 / Discovery and transport**：mDNS `_zephyr-audio._tcp.local` 自动发现，端口被占或无组播时回落网段扫描与签名探测；支持 SMB/CIFS 音乐源、HTTPS 管理接口与容器部署。<br>
  Automatic discovery over mDNS `_zephyr-audio._tcp.local`, falling back to subnet sweep and signed probes when the port is occupied or multicast is unavailable; SMB/CIFS music sources, HTTPS management APIs and container deployment are supported.
- **平台与格式 / Platforms and formats**：服务端支持 Linux amd64/arm64 与 Windows amd64；终端覆盖 Linux 管理版/音频版与 Android APK；支持 FLAC/整数 WAV 原生解码、ffmpeg 回退、DSD 的 DoP 播放与 CUE 分轨，以及受支持终端路径上的 MQA/MQA-CD 位完美直通；原生 DSD、DST 与跨终端同步播放未实现。<br>
  Servers run on Linux amd64/arm64 and Windows amd64; terminals cover Linux management/audio builds and the Android APK. Decoding covers FLAC and integer WAV with an ffmpeg fallback, plus DoP for DSD and whole-disc CUE splitting, and bit-perfect MQA/MQA-CD passthrough on supported terminal paths. Native DSD, DST and synchronized multi-room playback are not implemented.

## 快速开始 / Quick start

### 中文

服务端一句话安装（自动定位最新 Release、按架构选包、用发布 `SHA256SUMS` 校验；版本可加 `--version 1.21.22` 或 Windows 下设置 `$env:ZEPHYR_VERSION='1.21.22'`）：

Linux（amd64/arm64，需 root 与 systemd；默认管理版，音频版加 `-s -- --audio`）：

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

Windows（amd64；ARM64 走 x64 模拟，不支持 32 位；使用现有 `setup.exe` 按当前用户安装，装完后前台启动）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

离线手动安装、全部选项与限制见 [安装与部署](INSTALL.md)。

### English

Install the server with one line (resolves the latest Release, picks the package for your architecture and verifies it against the release `SHA256SUMS`; pin a version with `--version 1.21.22` or `$env:ZEPHYR_VERSION='1.21.22'` on Windows):

Linux (amd64/arm64; requires root and systemd; management build by default, add `-s -- --audio` for the audio build):

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

Windows (amd64; ARM64 runs under x64 emulation, 32-bit is unsupported; installs the existing `setup.exe` per-user and starts it in the foreground):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

For offline/manual installs, all options and limits, see the [Installation guide](INSTALL.md).

## 文档与入口 / Documentation and links

- [简体中文详情](README.cn.md) · [English details](README.en.md) · [繁體中文詳情](README.zh-Hant.md)
- [安装与部署 / Installation guide](INSTALL.md)
- [版本更新记录 / Changelog](CHANGELOG.md)
- [MCP 播放插件 / MCP player plugin](plugins/hifihub-player/README.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
