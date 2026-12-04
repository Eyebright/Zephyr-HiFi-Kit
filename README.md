# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.89 · Git tag: `v0.89`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.89 highlights: terminals find the server by themselves — it advertises `_zephyr-audio._tcp.local` over mDNS (new shared `zat/mdns` package, no avahi or Bonjour needed) with a subnet-sweep and signed `/api/v1/discover` fallback, ZAT streaming is now encrypted with first-byte sniffing, SPKI pinning and an `auto`/`off`/`require` policy that still admits older plaintext terminals, the playback console fills the viewport with a wide-screen queue showing real source specs, and five new Playwright specs cover the console flows a gate or language change can silently break. 0.89 更新：终端可自动发现服务端——启动即发布 `_zephyr-audio._tcp.local`（新增 `zat/mdns` 共享包，不依赖 avahi 或 Bonjour），发布失败仍回落网段扫描与签名的 `/api/v1/discover` 探测；ZAT 推流支持 TLS（首字节嗅探、SPKI 指纹 pin、`auto`/`off`/`require` 三档，旧终端可明文回退）并与控制台共用同一张平台叶证书；播放控制台铺满视口、宽屏右列队列并显示真实源规格；新增五条 Playwright 端到端用例与 CI `e2e` job。局域网默认可达、只读“服务端访问方式”区块、`hifihub-server admin` 控制套接字与 PolyForm Noncommercial 1.0.0 许可延续不变。

## 选择语言 / Choose a language

- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://www.zephyr.hk) · services@zephyr.hk

PolyForm Noncommercial 1.0.0（非商业使用） · [LICENSE](LICENSE)
