# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.91 · Git tag: `v0.91`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.91 highlights: the playback-device page is one topology view instead of two stacked lists — server in the middle, terminals as cards, outputs underneath, with a persistent 拓扑 / 列表 switch that remembers the choice and a vertical tree with bottom sheets under 720px; the whole map now arrives in one `GET /api/v1/topology` call; pending terminals, authorized controllers and idle links are finally visible, and a terminal can announce itself for enrollment with the admin confirming its fingerprint; concurrent play requests on one terminal are serialized, so two sessions can no longer pile into the same DAC. 0.91 更新：「播放设备」页收敛为单一拓扑视图（服务端居中、终端为卡片、输出挂在卡片下，拓扑/列表切换常驻并记住选择，窄屏为纵向树 + 底部面板）；整张图改由 `GET /api/v1/topology` 一次读取；待确认终端、授权控制器与空闲链路上图，终端可自我申报入网、由管理员核对指纹后添加；同一终端的并发播放请求串行化，不再把两路 PCM 叠进同一个 DAC。0.89 引入的终端零配置发现、ZAT TLS 与 SPKI 指纹 pin、铺满视口的控制台与 `e2e/` Playwright 回归，以及局域网默认可达、只读“服务端访问方式”区块与 `hifihub-server admin` 控制套接字延续不变。许可证变更：本仓库自当前提交起采用 **GNU AGPL-3.0**，0.91 是第一个按此协议发布的版本；v0.90 及更早的产物仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。This repository now carries GNU AGPL-3.0 in place of PolyForm Noncommercial 1.0.0; 0.91 is the first release published under it, while v0.90 and earlier artifacts keep the terms they were published under.

## 选择语言 / Choose a language

- [繁體中文 README](README.zh-Hant.md)
- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE)
