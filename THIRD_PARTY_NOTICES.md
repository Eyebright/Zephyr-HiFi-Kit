# 第三方组件许可声明 / Third-Party Notices

本文件列出 Zephyr HiFi Kit 分发物涉及的第三方材料及其许可。本项目自身以 **GNU AGPL-3.0**
授权（条文见 `LICENSE`，版权与必要声明见 `NOTICE`）；本文件不改变、也不扩展下列第三方
材料各自的许可条款。

This file lists third-party material shipped with or used by Zephyr HiFi Kit. The project
itself is AGPL-3.0 (see `LICENSE` and `NOTICE`); nothing here relicenses a third party.

核实日期 / Verified: 2026-12-08。依据：仓库 `go.mod` 与各模块 `go.mod`、Go 模块缓存中的
许可原件、`third_party/` 与上游 tag 的逐文件比对、上游仓库 `LICENSE` 原文。

---

## 1. 随源码一起分发的 vendored 副本（`third_party/`）

四个上游 Go 库被复制进本仓库，并通过 `go.mod` 的 `replace` 指向本地目录，因此它们**随源码
一起分发**并**静态链接进二进制产物**。

| 本地目录 | 上游 / 版本 | SPDX | 上游许可文件名 → 本地文件名 | 本地修改 |
|---|---|---|---|---|
| `third_party/flac/` | github.com/mewkiz/flac `v1.0.14` | Unlicense | `LICENSE` → `LICENSE`（逐字节一致） | 仅删除测试与仓库元数据文件；保留的 `.go` 文件与上游逐字节一致 |
| `third_party/bitio/` | github.com/icza/bitio `v1.1.0` | Apache-2.0 | `LICENSE` → `LICENSE-APACHE`（逐字节一致） | 见下方 §1.1 |
| `third_party/mewkiz-pkg/` | github.com/mewkiz/pkg `v0.0.0-20250417130911-3f050ff8c56d` | Unlicense | `UNLICENSE` → `UNLICENSE`（逐字节一致） | 只保留 `errutil/err.go` 子集；`go.mod` 改写（`go 1.23.2`→`go 1.23`，require 仅余 `github.com/mewpkg/term`） |
| `third_party/mewpkg-term/` | github.com/mewpkg/term `v0.0.0-20241026122259-37a80af23985` | Unlicense | `UNLICENSE` → `LICENSE`（逐字节一致，仅改名） | 保留 `term.go`（与上游逐字节一致）；`go.mod` 调整 `go 1.23.2`→`go 1.23` |

比对方式：`diff -rq --strip-trailing-cr`（仓库 `core.autocrlf=true` 会把工作区文本转成
CRLF，直接比对会产生全量假差异），并对关键文件用 `git hash-object` 校验两侧 blob 是否相同
（例如 `bitio/reader.go` 两侧同为 `344f9980fe8b7c1584162a21be067600c2e7424f`）。

### 1.1 Apache-2.0 组件 `icza/bitio` 的 §4(a)/(b) 说明

- **NOTICE**：上游 `github.com/icza/bitio`（`v1.1.0` 及其仓库）**未提供 NOTICE 文件**，
  因此没有上游 NOTICE 需要随本仓库保留；本仓库亦未额外制造 NOTICE 内容。
- **许可原文**：`third_party/bitio/LICENSE-APACHE` 为上游 `LICENSE` 的 Apache-2.0 原文，
  逐字节一致，仅文件名从 `LICENSE` 改为 `LICENSE-APACHE`（避免与本仓库根 `LICENSE` 冲突）。
- **本仓库所做的修改**（依 Apache-2.0 §4(b) 标注）：
  1. `doc.go`：按 godoc 规范重写标题（`#` 小节）与示例代码块缩进；修正三处与实现不符的
     示例输出值（`1100` → `1000`、`f` → `8`）。
  2. `go.mod`：移除仅测试用的 `github.com/icza/mighty` 依赖。
  3. 未纳入上游的测试文件与 CI 配置文件。
  - `reader.go`、`writer.go`、`count_reader.go`、`count_writer.go` 与上游逐字节一致，
    未做任何功能性改动。

---

## 2. 编译进产物的 Go 依赖

以下为服务端、终端（agent，含 Android 与 debpack）与 ZAT 三个模块的实际链接依赖集合
（`go list -deps ./cmd/...`），按上游许可的许可文件原件核对：

| 模块 | 版本 | SPDX | 备注 |
|---|---|---|---|
| github.com/dustin/go-humanize | v1.1.0 | MIT | `modernc.org/sqlite` 间接依赖 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | |
| github.com/icza/bitio | v1.1.0 | Apache-2.0 | vendored，见 §1.1 |
| github.com/mattn/go-isatty | v0.0.24 | MIT | |
| github.com/mewkiz/flac | v1.0.14 | Unlicense | vendored，见 §1 |
| github.com/mewkiz/pkg | v0.0.0-20250417130911-3f050ff8c56d | Unlicense | vendored，见 §1 |
| github.com/mewpkg/term | v0.0.0-20241026122259-37a80af23985 | Unlicense | vendored，见 §1 |
| github.com/miekg/dns | v1.1.62 | BSD-3-Clause | mDNS/DNS-SD（ZAT 发现） |
| github.com/mozillazg/go-pinyin | v0.20.0 | MIT | 曲库拼音检索 |
| github.com/ncruces/go-strftime | v1.1.0 | MIT | |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | |
| github.com/simonhull/audiometa | v0.16.0 | MIT | 标签解析 |
| github.com/ulikunitz/xz | v0.5.18 | BSD-3-Clause | 解压 `.tar.bz2`/`.xz` 制品 |
| golang.org/x/crypto | v0.59.0 | BSD-3-Clause | |
| golang.org/x/image | v0.48.0 | BSD-3-Clause | 封面处理 |
| golang.org/x/net | v0.62.0 | BSD-3-Clause | |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause | |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause | |
| golang.org/x/text | v0.44.0 | BSD-3-Clause | |
| modernc.org/libc | v1.80.1 | BSD-3-Clause | 含 `LICENSE-3RD-PARTY.md`（musl 派生等） |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause | |
| modernc.org/memory | v1.12.1 | BSD-3-Clause | 另有 `LICENSE-GO`、`LICENSE-LOGO`、`LICENSE-MMAP-GO` |
| modernc.org/sqlite | v1.62.0 | BSD-3-Clause | 纯 Go 移植；`LICENSE-SQLITE` 声明 SQLite 为公有领域，`LICENSE-3RD-PARTY.md` 完整列出其传递性第三方材料 |

- 本项目自有模块：`hifihub/server`、`hifihub/agent`、`hifihub/zat` → **AGPL-3.0**（见 `NOTICE`）。
- Go 运行时与标准库以 Go 项目许可（BSD-3-Clause，见 https://go.dev/LICENSE）静态链接进产物。
- 上述模块中仅 `icza/bitio` 采用 Apache-2.0；本节其余模块均不携带 NOTICE 文件（已在模块
  缓存中逐个确认）。`modernc.org/*` 的传递性第三方材料由上游自行汇编在
  `LICENSE-3RD-PARTY.md`，分发 `modernc.org/sqlite` 源码时该文件随之提供。

## 3. 仅在模块图 / 测试或构建工具链中，不进入产物

| 模块 | 版本 | SPDX | 出现位置 |
|---|---|---|---|
| github.com/hashicorp/golang-lru/v2 | v2.0.7 | MPL-2.0 | 测试依赖图，不链接进任何二进制 |
| github.com/google/go-cmp | v0.6.0 | BSD-3-Clause | 测试 |
| github.com/google/pprof | v0.0.0-20261016150608-1facf8f91b50 | Apache-2.0 | `modernc.org` 工具链传递依赖 |
| golang.org/x/{mod,term,tools,telemetry} | v0.42.0 / v0.48.0 / v0.52.0 | BSD-3-Clause | 构建/测试工具链传递依赖 |
| github.com/yuin/goldmark | v1.4.13 | 见上游仓库 | 模块图内，本机未下载、未链接进产物 |
| modernc.org/{cc,ccgo,opt,token,sortutil,strutil,fileutil,gc,goabi0} | 各版本 | BSD-3-Clause 系 | `modernc.org/sqlite` 的 C→Go 生成期依赖，不参与运行时链接 |
| @playwright/test | ^1.65.2 | Apache-2.0 | `e2e/` 端到端测试开发依赖，不随发布物分发 |
| Inno Setup | 6.3 及以上（构建机自备，不固定版本） | 免费软件，许可与源码见上游仓库 | 只在构建期把 Windows 发布目录编译成 `...-setup.exe`（`packaging/windows/install.iss`）；编译器本身不进入任何发布包，产物也不含其运行时代码之外的分发文件 |

## 4. 随发布包分发的上游二进制（cliairplay）

服务端的 AirPlay 输出交给上游 `cliairplay` 子进程完成（PCM 走标准输入，运行命令走命名管道）。该
二进制**以上游发布件的原样字节**随 Linux 服务端发布包与容器镜像分发：本项目不编译它、不修改它、也不
与它链接，服务端代码与它之间只有进程边界。

| 项目 | 内容 |
|---|---|
| 上游 | https://github.com/music-assistant/airplay-cli |
| 固定版本 | `v0.5.24`（记录在 `packaging/cliairplay/VERSION`） |
| 分发文件 | `cliairplay-linux-x86_64`、`cliairplay-linux-aarch64` |
| 校验方式 | `packaging/cliairplay/SHA256SUMS` 取自上游同名清单中这两行；`scripts/fetch-cliairplay.sh` 下载后逐文件比对 SHA-256，不符即中止构建；`packaging/server/install.sh` 安装时再校验一次 |
| 许可 | GNU GPL-3.0（原文 `packaging/cliairplay/LICENSE`）。上游逐文件声明：多数源文件带 `SPDX-License-Identifier: Apache-2.0`，`src/cliairplay.c` 派生自 libraop 的 `cliraop.c` 因而为 GPL-2.0-or-later，内置 mdnssd 为 GPL-3.0 |
| 随附材料 | 上游 `THIRD_PARTY_NOTICES.md`（逐组件的版权与许可原文）与 `LICENSE` 一并打入发布包，安装后位于 `/usr/share/doc/cliairplay/` |
| 对应源码 | 依 GPL-3.0 §6，分发二进制的一方须提供对应完整源码：上游仓库 tag `v0.5.24`（同上 URL） |

> 本项目自身为 AGPL-3.0。cliairplay 以独立进程随包分发，两侧许可各自独立、互不扩及。

## 5. 运行时安装或用户自备的组件

下列组件**不在**本仓库的发布包（deb / tar.gz / APK / Docker 镜像）内：它们由 APT 从发行版
仓库安装、由厂商官方渠道分发，或由用户自备签名本地包导入；作为**独立进程**由 systemd 管理，
本项目不复制、不修改、也不重新分发它们的源码或二进制。

| 组件 | 许可 | 交付方式 | 说明 |
|---|---|---|---|
| mpd | GPL-2.0-or-later | 发行版 APT | 播放守护进程 |
| upmpdcli | GPL-2.0-or-later | 发行版 APT | UPnP/DLNA 前端，依赖 mpd |
| nqptp | GPL-2.0 | 发行版 APT | AirPlay 2 PTP 时钟，shairport-sync 的伴生进程 |
| shairport-sync | MIT（按上游逐文件声明） | 发行版 APT | AirPlay 接收端 |
| librespot | MIT | 发行版/moode APT，纯 Debian 需自备构建 | Spotify Connect 接收端 |
| squeezelite | GPL-3.0-or-later | 发行版 APT | LMS/Squeezebox 软解端点 |
| snapclient | GPL-3.0 | 发行版 APT | Snapcast 多房间客户端 |
| gmediarender（gmrender-resurrect） | GPL-2.0 | **用户自备**预编译包或源码构建 | Debian bookworm 无现成包。GPL-2.0 的源码提供义务由**分发该二进制的一方**（用户自行构建时分派方为上游，或用户本人转交时为其本人）承担；本项目只提供安装与托管流程，不代为分发二进制，也不改变其许可条款 |
| Roon Bridge | 厂商专有许可 | 用户经官方渠道取得后以签名本地包导入 | 受 Roon Labs 许可约束，不得再分发 |
| networkaudiod（HQPlayer NAA） | 厂商专有许可 | 同上（Signalyst 官方发布） | 受 Signalyst 许可约束 |
| qbzd（Qobuz Connect） | 厂商专有许可 | 同上（Qobuz 官方发布） | 受 Qobuz 许可约束 |

> 上游 SPDX 依据：mpd 与 upmpdcli 的 `COPYING` 为 GPL-2.0（含 “or later” 条款表述）、
> nqptp 为 GPL-2.0、gmrender-resurrect 为 GPL-2.0、librespot 为 MIT、shairport-sync 逐文件
> MIT、squeezelite 的 `LICENSE.txt` 为 GPL-3.0 or later、snapcast 为 GPL-3.0。

## 6. 安装脚本按需 apt 安装的系统包

`packaging/`、`scripts/` 与各安装向导会在目标机上执行 `apt-get install`，涉及
`ffmpeg`、`gnupg`、`cifs-utils`、`alsa-utils`、`libasound2`、`avahi-daemon`、`libflac12`、
`libflac-dev`、`libsoxr0`、`libconfig11`、`curl`、`ca-certificates`、`pkg-config` 等，交叉构建
另需 `gcc-aarch64-linux-gnu` / `gcc-arm-linux-gnueabihf`。这些包**均由发行版仓库提供并直接安装**，
本项目不下载、不打包、也不重新分发它们；各自的许可以发行版包内的
`/usr/share/doc/<package>/copyright` 为准。

## 7. 名称与商标

Zephyr HiFi Kit、ZAT 及 AirPlay、RAOP、RAAT、Roon、UPnP、DLNA、Snapcast、Spotify、
Qobuz、HQPlayer、Linux、Debian、Raspberry Pi 等名称、产品名与商标归各自权利人所有；
提及它们仅用于说明兼容性与技术事实，不构成授权或背书。

## 8. 获取本项目源码

依据 AGPL-3.0 §13，通过网络向他人提供本软件（含修改版本）时，须同时提供对应的完整
源码。本项目源码位于 https://github.com/Eyebright/Zephyr-HiFi-Kit ；许可证相关问题请联系
services@zephyr.hk。
