# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.96 · Git tag: `v0.96`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、服务端本机音频输出（Windows 与 Linux）和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local server audio output on Windows and Linux, and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.96 highlights: the home page and the settings page are served from precomputed reads instead of a full `/tracks` dump plus four browse probes — two new read-only endpoints (`/library/new-albums`, `/library/stats`), a response cache keyed by URI and library generation with a weak ETag, one gzip layer in front of every console transport, and chunked settings loading behind a single `/nodes` read; measured on the production 21k-track library, stats is 1.6s cold and 8ms warm. DTS-in-WAV discs now play: the 14-bit-packed surround stream inside a WAV that claims to be PCM is detected by a constant sync distance plus a bounded ffmpeg confirmation, downmixed with `-ac 2` to `s24le` with the limiter inside the filter graph, and CUE segments survive the conversion (`cue_start`/`cue_end`, `openConvertedWindow`); the badge reads the probe's confirmed layout, and a server without ffmpeg says `dts_ffmpeg_missing`. A first-time USB volume is filed as a pending discovery with a bell alert until an operator confirms it, and the udev rule, mount helper, systemd template unit and tmpfiles entry now ship in the server bundle with CI asserting their contents. OAuth callbacks work from any device on the LAN. 0.96 更新：首屏与设置页改吃预计算读取（新增 new-albums / stats 两个只读端点、按 URI + 曲库代号的响应缓存与统一 gzip，设置页分块加载并共用一次 /nodes），实测 stats 冷 1.6 秒、热 8 毫秒；DTS-in-WAV 环绕碟真正能播（识别 14bit 打包码流 + ffmpeg 限期确认、`-ac 2` 降混成 s24le 并在 filter graph 内限幅、CUE 分段跨转换保留、缺 ffmpeg 报 `dts_ffmpeg_missing`）；U 盘首次插入改为待确认发现并亮一次告警，udev 规则、挂载 helper、systemd 模板单元与 tmpfiles 配置一并随服务端发布包分发并由 CI 断言；OAuth 回调跨设备可用；前端缓存 `CACHE_VERSION` 升到 v46。许可证自 0.91 起为 **GNU AGPL-3.0**；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明 / Third-party notices](THIRD_PARTY_NOTICES.md)
