# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.88 · Git tag: `v0.88`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.88 highlights: the local network works out of the box — HTTPS redirect and play pairing are off by default and cleartext management from private addresses is allowed, so a phone opens `http://<server>:8080` and plays without trusting a certificate or entering a pairing code; public or non-private sources still require HTTPS or a connection on the server itself and every tier stays deny-by-default. A read-only “How the server is reached” block in the settings playback-authorization card shows the three states, and the license moves from MIT to PolyForm Noncommercial 1.0.0. 0.88 更新：局域网默认可达——默认关闭 HTTPS 强制跳转与播放配对、允许私网来源的明文 HTTP 管理，手机直接打开 `http://<服务端>:8080` 即可播放，无需先信任证书或填配对码；公网与非私网来源仍要求 HTTPS 或服务端本机连接，各层保持默认拒绝；设置页播放授权卡片新增只读的“服务端访问方式”三态显示；许可证由 MIT 改为 PolyForm Noncommercial 1.0.0（仅限非商业使用）。

## 选择语言 / Choose a language

- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://www.zephyr.hk) · services@zephyr.hk

PolyForm Noncommercial 1.0.0（非商业使用） · [LICENSE](LICENSE)
