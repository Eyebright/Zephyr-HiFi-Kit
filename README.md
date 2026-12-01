# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 / Version: 0.87 · Git tag: `v0.87`**

面向本地音乐库与网络播放终端的音乐播放及管理套件，提供内嵌 Web 控制台、音乐源管理、曲库浏览、Windows 服务端本机音频输出和 ZAT 音频推送。服务端支持 Linux 与 Windows；实际播放能力取决于解码后端、终端音频构建及设备。

A music playback and management kit for local libraries and network terminals, with an embedded web console, source management, library browsing, local Windows server audio output and ZAT streaming. Servers run on Linux and Windows; playback capabilities depend on the decoder, terminal build and audio device.

0.87 highlights: multi-artist compilations are grouped from release-level statistics instead of splitting into several albums; tag decoding gained a rewritten mojibake scorer, per-line CUE parsing and ID3v2 fixes with a forced re-parse backfill; albums now sort by newest added first (ties fall back to file modification time) with artist, play-count and seeded random options; uploaded local packages are signed by the server itself before import; the terminal wizard, queue double-click playback and Android source-vs-output reporting are improved. 0.87 更新：多艺人合辑按发行级统计分组不再被拆成多张专辑；重写反乱码评分并修正 CUE/ID3v2 解析、支持强制重解析回填；专辑默认按最新添加排序（并列改用文件修改时间），新增艺术家/播放次数/随机；本地入库由服务端自动代签后入库；精简添加终端向导、队列双击播放、安卓区分音源与实际输出规格。

## 选择语言 / Choose a language

- [简体中文 README](README.cn.md)
- [English README](README.en.md)
- [安装与部署 / Installation guide](INSTALL.md) — 含 Windows 服务端配置 / includes Windows server setup
- [版本更新记录 / Changelog](CHANGELOG.md)

[项目仓库 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官网 / Website](https://www.zephyr.hk) · services@zephyr.hk

MIT · [LICENSE](LICENSE)
