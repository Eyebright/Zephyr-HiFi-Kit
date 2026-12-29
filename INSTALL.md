# Zephyr HiFi Kit · 和风HiFi音乐播放套件 — 安装与部署

**版本 1.21.22 · Git tag `v1.21.22`**

[语言入口](README.md) · [繁體中文 README](README.zh-Hant.md) · [中文 README](README.cn.md) · [English README / Windows quick start](README.en.md)

本指南区分服务端管理能力、解码能力与终端实际出声能力。Windows 服务端的本机初始化、曲库访问与本机真实播放黄金路径已实测验收；**这并不代表全部平台、音频格式、DAC 或 NAS 均已通过验收；跨终端同步播放未实现，多台设备各自独立播放同一份曲库**。

## 1. 选择发布包

下载入口：[项目 Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases)。选择 `v1.21.22`，核对文件名、架构及发布校验和；以下为 1.21.22 交付命名，不代表资产已上传。

服务端也可直接用官网一句话脚本安装：Linux 运行 `curl -fsSL https://zephyr.hk/install.sh | sudo bash`（见 4.1），Windows 运行 `powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"`（见 2.1）。两个脚本由本仓库 `docs/install.sh`、`docs/install.ps1` 托管在 `zephyr.hk`：自动定位 GitHub 最新 Release（或用 `--version` / `ZEPHYR_VERSION` 指定版本），按 OS/架构选择上表资产，下载后用同一 Release 的 `SHA256SUMS` 校验，再调用包内现有的安装入口。手动下载与离线路径仍受支持，见下文。

| 场景 | 文件名 / 镜像 |
|---|---|
| Linux amd64 + arm64 服务端管理包 | `Zephyr-HiFi-Kit-server-1.11.tar.gz` |
| Linux amd64 服务端音频包 | `Zephyr-HiFi-Kit-server-1.21.22-audio-amd64.tar.gz` |
| Linux arm64 服务端音频包 | `Zephyr-HiFi-Kit-server-1.21.22-audio-arm64.tar.gz` |
| Windows amd64 服务端 | `Zephyr-HiFi-Kit-server-1.21.22-windows-amd64.zip` |
| Windows amd64 服务端安装程序（可选，见 2.10） | `Zephyr-HiFi-Kit-server-1.21.22-windows-amd64-setup.exe` |
| Linux amd64 终端管理 deb | `Zephyr-HiFi-Kit-terminal-1.21.22-linux-amd64.deb` |
| Linux arm64 终端管理 deb | `Zephyr-HiFi-Kit-terminal-1.21.22-linux-arm64.deb` |
| Linux armhf 终端管理 deb | `Zephyr-HiFi-Kit-terminal-1.21.22-linux-armhf.deb` |
| Linux 多架构终端管理合集 | `Zephyr-HiFi-Kit-terminal-1.21.22-linux.tar.gz` |
| Linux amd64 音频终端包 | `Zephyr-HiFi-Kit-terminal-1.21.22-audio-amd64.tar.gz` |
| Linux arm64 音频终端包 | `Zephyr-HiFi-Kit-terminal-1.21.22-audio-arm64.tar.gz` |
| Linux armhf 音频终端包 | `Zephyr-HiFi-Kit-terminal-1.21.22-audio-armhf.tar.gz` |
| Android 串流端点 | `Zephyr-Connect-Endpoint-<版本>.apk`（独立版本线，见 GitHub Releases） |
| 智能体插件（Windows amd64） | `Zephyr-HiFi-Kit-mcp-plugin-1.21.22-windows-amd64.zip` |
| 智能体插件（Linux amd64） | `Zephyr-HiFi-Kit-mcp-plugin-1.21.22-linux-amd64.zip` |
| 智能体插件（Linux arm64） | `Zephyr-HiFi-Kit-mcp-plugin-1.21.22-linux-arm64.zip` |
| Linux 容器镜像 | `ghcr.io/eyebright/zephyr-hifi-kit-server:1.21.22` |

Linux 服务端管理包解压布局：

```text
Zephyr-HiFi-Kit-server-1.21.22/
├── server/
│   ├── hifihub-server-linux-amd64
│   ├── hifihub-server-linux-arm64
│   ├── install.sh
│   ├── uninstall.sh
│   ├── server.env
│   ├── hifihub-server.service
│   ├── cliairplay/
│   │   ├── cliairplay-linux-x86_64
│   │   ├── cliairplay-linux-aarch64
│   │   ├── VERSION
│   │   ├── SHA256SUMS
│   │   ├── LICENSE
│   │   └── THIRD_PARTY_NOTICES.md
│   └── dist/
│       ├── agent-install.sh
│       ├── hifihub-agent_1.21.22_amd64.deb
│       ├── hifihub-agent_1.21.22_arm64.deb
│       ├── hifihub-agent_1.21.22_armhf.deb
│       ├── hifihub-agent_1.21.22_linux_amd64.tar.gz
│       ├── hifihub-agent_1.21.22_linux_arm64.tar.gz
│       ├── hifihub-agent_1.21.22_linux_armhf.tar.gz
│       └── SHA256SUMS
├── agent/
└── SHA256SUMS
```

`agent/` 是终端分发副本。`server/cliairplay/` 是 AirPlay 输出用的上游 sidecar：`VERSION` 与 `SHA256SUMS` 记的就是本次发布固定的上游版本与逐文件校验和（与仓库 `packaging/cliairplay/` 同一份），`LICENSE` 与 `THIRD_PARTY_NOTICES.md` 是上游的许可原文与组件清单，`install.sh` 会一并装到 `/usr/share/doc/cliairplay/`。Windows 包不含该目录，该平台的 AirPlay 开关不会出现。Linux 服务端音频包按架构提供，使用相应音频构建与分发集。独立音频终端包中包含 `agent-install.sh`、对应架构的 `hifihub-agent_1.21.22_<amd64|arm64|armhf>.deb`、`hifihub-agent_1.21.22_linux_<amd64|arm64|armhf>_audio.tar.gz`，以及配套 `SHA256SUMS`；服务端管理分发集同时提供三种架构的管理 tar.gz。

**品牌名不是内部协议迁移。** Linux 安装后的二进制、systemd 服务、`/etc/hifihub`、环境变量 `HIFIHUB_*`、`/api/v1/` 和 `/dl/` 保持原名。对外终端 deb 更名，但内部 `Package: hifihub-agent`、安装服务 `hifihub-agent` 不变；不要把现有服务和目录手工改名。

## 2. Windows 服务端

Windows 房间接入本产品只有两条受支持路径，本文即按这两条口径撰写：

1. **安装整套服务端**：Windows amd64 的 `hifihub-server`（2.1 的官网一句话安装、ZIP 或 2.10 的安装程序），由这台机器承担曲库、控制台与播放管理；直接出声走服务端本机播放（见 2.6）——输出后端是 WinMM waveOut 共享模式、S16 采样容器，24-bit 输出、独占模式与 WASAPI 不在当前范围，需要转换的曲目按 `converted` 口径在播放器呈现。
2. **安装 zephyr-remote 遥控器**：随包 `remote/` 里的桌面遥控客户端（见 2.1），把 Windows 机器当作房间里的控制端，操作局域网内已接入终端的播放、队列与音量；遥控器本身不承担出声。

终端 Agent（`hifihub-agent`）**不提供 Windows 版**：终端只发布 Linux（systemd；Debian/Ubuntu 用 deb，非 Debian 系用静态 tar.gz，见第 6 节）与 Android（APK）两种形态，不要把 Windows 机器当作终端接入播放链路。下面各节展开路径 ① 的部署细节；走路径 ② 时服务端与终端已在别处就位，只需启动遥控器。

### 2.1 安装和启动

适用于 Windows amd64。无需安装 Linux、systemd 或 ALSA；这是前台服务端进程，启动脚本不负责注册 Windows Service。服务端可通过 WinMM 使用系统默认音频输出直接播放，也可继续向远程终端推流。先确认 HTTP 8080、ZAT TCP 7800 未被其他程序占用。

#### 官网一句话安装

在 PowerShell 中执行（自动定位最新 Release、下载 `setup.exe` 并用发布 `SHA256SUMS` 校验后静默安装）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

脚本（`https://zephyr.hk/install.ps1`，仓库源文件 `docs/install.ps1`）只使用现有发布资产 `Zephyr-HiFi-Kit-server-<版本>-windows-amd64-setup.exe`，行为与 2.10 的安装程序一致：按当前用户装到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，创建开始菜单入口并默认勾选登录自启，不注册 Windows 服务、不改防火墙与执行策略；装完后调用同目录 `start.ps1` 在前台启动服务端（`Ctrl+C` 停止，控制台地址 `http://localhost:8080/`）。仅支持 Windows amd64；ARM64 Windows 11 走系统自带的 x64 模拟，32 位 Windows 不支持。`irm | iex` 无法直接传参，指定版本用 `$env:ZEPHYR_VERSION='1.21.22'`；把脚本保存为文件后还可用 `-Version 1.21.22`、`-DryRun`（只打印版本、资产和地址）、`-NoStart`（只装不启动）。发布集没有 Windows 音频版服务端，`--audio` 仅由 Linux 脚本提供。

#### 手动解压 ZIP（离线和备选路径）

解压目录根应直接包含 `Zephyr-HiFi-Kit-server.exe`、`start.ps1`、`dist/`、`remote/` 和随包 README，而不是再套一层 `server/`：

```text
Zephyr-HiFi-Kit-server-1.21.22-windows-amd64/
├── Zephyr-HiFi-Kit-server.exe
├── start.ps1
├── dist/
├── remote/
└── README（随包说明）
```

`remote/` 是桌面遥控客户端：`zephyr-remote.exe` 是双击即用的图形界面（WebView2 外壳，启动后在局域网自动发现服务端），`zephyr-remote-cli.exe` 供脚本与定时任务做播放控制，`WebView2Loader.dll` 必须与图形界面 exe 同目录。

在下载目录打开 PowerShell：

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-1.21.22-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-1.21.22-windows-amd64
.\start.ps1
```

保持窗口运行，在浏览器打开 `http://localhost:8080/`。可在另一个 PowerShell 窗口检查：

```powershell
Invoke-RestMethod http://localhost:8080/api/v1/health
```

核对返回的 `status`、`version` 和 `platform`，应对应当前程序；HTTP 健康检查成功不代表管理员认证、扫描或播放已经验证。

### 2.2 启动脚本默认配置

| 环境变量 | Windows 启动默认值 | 用途 |
|---|---|---|
| `HIFIHUB_LISTEN` | `127.0.0.1:8080` | HTTP 控制台、API 与终端包下载，仅本机 |
| `HIFIHUB_ZAT_ADDR` | `0.0.0.0:7800` | ZAT TCP 监听；仍需用防火墙限制来源 |
| `HIFIHUB_DATA_DIR` | `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data` | 持久状态目录 |
| `HIFIHUB_DIST_DIR` | `$PSScriptRoot\dist` | 随包终端分发集，由 `/dl/` 提供 |
| `HIFIHUB_GPG_HOME` | 数据目录下 `gnupg` | GPG 公钥信任根 |
| `HIFIHUB_SIGNING_GPG_HOME` | 同 `HIFIHUB_GPG_HOME` | 服务端代签入库包用的密钥环；未配置签发密钥时在其中生成并复用本机实例密钥 |
| `HIFIHUB_SIGNING_KEY` | 空 | 固定的签发密钥指纹或 UID；留空则由服务端本机实例密钥代签 |
| `HIFIHUB_MOUNT_DIR` | 数据目录下 `mounts` | 挂载工作目录；Windows SMB 实际走 UNC |
| `HIFIHUB_MOUNT_CRED_DIR` | 数据目录下 `cifs` | 凭据工作目录设置；Windows 连接用 WNet API |
| `HIFIHUB_COVERS_DIR` | 数据目录下 `artwork` | 封面图片按内容哈希存放；曲库备份只记录哈希 |
| `HIFIHUB_AUTO_SCAN` | `true` | 定时增量（更新）扫描的进程级总闸与启动默认值：关掉后任何音乐源都不跑定时扫描，源级已启用的也不例外；用数据库副本跑临时实例时必须设为 `false`。每源自己的开关在设置-音乐文件夹里编辑 |
| `HIFIHUB_AUTO_SCAN_INTERVAL` | `120m` | 未填自有间隔的音乐源使用的默认定时间隔；设置页里填过间隔的源按该源的分钟数（1 至 43200）计时，存储值为 0 即用这里的默认；留空、写成 `0` 或无法解析同样回落到两小时；刚手动扫描过的源不会被重复扫 |
| `HIFIHUB_LYRICS_ONLINE` | `true` | 歌词第三级（在线歌词库 LRCLIB）的总闸：仅当音频内嵌标签与同名 `.lrc`/`.ttml`/`.elrc` 侧车都没有歌词时才发请求。置 `false` 后服务端完全不联网取歌词，内嵌与侧车照常；离线主机、不想让任何出站请求进入歌词链的场景设为 `false` |
| `HIFIHUB_LRCLIB_BASE` | 空（`https://lrclib.net`） | 歌词库地址，可指向自建镜像；镜像在内网时用它把歌词链留在本地网络里 |
| `HIFIHUB_LRCLIB_GAP` | `300ms` | 两次歌词请求之间的最小间隔，客户端会夹到 200–500ms 带内；命中与未命中都落库，同一曲目不再重复请求 |
| `HIFIHUB_COVERS_ONLINE` | `true` | 专辑封面在线级（MusicBrainz 与 Cover Art Archive）的总闸：仅当音频内嵌封面与同目录 sidecar 图都拿不出可用图片时才发请求。置 `false` 后服务端完全不联网补封面，本地两级照常，已排队的专辑只挂起不外发 |
| `HIFIHUB_COVERS_AUTO_FILL` | `true` | 扫描收尾自动把「没有封面的专辑」加入补全队列；置 `false` 后不再有自动入队，已有队列仍按其他开关处理 |
| `HIFIHUB_COVERS_DEEZER` | `false` | Deezer 兜底级。默认关闭且 P0 未实现：该站接口形状与第三方抓取条款未核实，开启也不会产生请求，留作运维的显式选择 |
| `HIFIHUB_COVERS_MB_BASE` | 空（`https://musicbrainz.org`） | MusicBrainz 地址，可指向自建镜像；内网镜像可让补全留在本地网络 |
| `HIFIHUB_COVERS_CAA_BASE` | 空（`https://coverartarchive.org`） | Cover Art Archive 地址，同上 |
| `HIFIHUB_COVERS_GAP` | `0`（用各源下限） | 出站间隔覆写，只能调慢：客户端把它夹到各服务自己的下限之上（MusicBrainz ≥1050ms、Cover Art Archive ≥150ms） |
| `HIFIHUB_COVERS_BATCH` | `200` | 单轮补全处理的专辑数上限，配合每轮 20 分钟墙上时限，避免大曲库首轮把出站点占满 |
| `HIFIHUB_COVERS_PASS_INTERVAL` | `15m` | 两轮补全之间的基础间隔，实际等待带随机抖动（MusicBrainz 明确反对整点批量查询）；积压超过单轮上限时改用更短间隔 |
| `HIFIHUB_COVERS_MIN_SCORE` | `70` | 自动写库的置信度阈值，按标题/艺人/年份/曲目数与来源权威性打分。低于阈值的只记作业状态，不写封面 |
| `HIFIHUB_NODE_AUTH` | `true` | 强制终端上报与拉命令校验 `X-Node-Secret`；仅显式 `false` 允许无 header 旧终端宽限，错误密钥仍拒绝 |
| `HIFIHUB_ENDPOINT_PUSH` | `true` | 向离线终端下发服务端地址；用数据库副本跑临时实例时必须设为 `false` |
| `HIFIHUB_UPDATE_SELF` | `false` | 不启用服务端自更新 |
| `HIFIHUB_UPDATE_AUTO` | `false` | 不自动安装服务端更新 |
| `HIFIHUB_UPDATE_FLEET` | `false` | 不自动向终端收敛版本；按需显式启用 |

二进制直接运行的通用默认值不等于上述脚本默认值。例如通用 HTTP 默认是 `0.0.0.0:8080`，分发目录默认是 Linux 路径，因此不要不带配置直接双击 EXE。

**封面补全的出站与离线口径**：补全链先读用户自己的文件（音频内嵌封面、同目录 sidecar 图），两级都落空才会联网。联网时发往 MusicBrainz 与 Cover Art Archive 的是**专辑名与艺人名**（不是文件内容、不是曲库路径），扫描后自动补全默认开启，因此一次大曲库扫描会把该曲库的专辑清单发给这两个公共站点。不希望任何专辑名离开本地网络的，设 `HIFIHUB_COVERS_ONLINE=false` 只保留本地两级；要保留在线能力但不出公网，把 `HIFIHUB_COVERS_MB_BASE` / `HIFIHUB_COVERS_CAA_BASE` 指向内网镜像。取回的封面图版权归原版权方，服务端只写入本机曲库、不做聚合导出；每张在线图在 `cover_provenance` 表里记录来源与原始 URL，便于事后核对与删除。该表**不在音乐库 JSON 备份里**：要完整保留补全来源记录，请备份整个数据目录。

数据库默认位于数据目录的 `hifihub.db`，管理员凭据文件为 `settings-admin.json`。迁移时保留整个数据目录，并在启动前指向原目录：

```powershell
# 改成已有实例实际使用的目录，不要另建空目录代替
$env:HIFIHUB_DATA_DIR = 'D:\ZephyrData'
.\start.ps1
```

如原部署还设置了 `HIFIHUB_DB_PATH`、`HIFIHUB_ARTIFACTS_DIR` 等独立路径，也要保留相应配置与数据。环境变量在当前 PowerShell 会话设置；新的会话需重新设置。不要把密码写进启动脚本。

### 2.3 PowerShell 限制脚本执行时

不要建议或执行系统范围的执行策略关闭。可以在解压目录手动设置环境变量后直接启动 EXE；这是等价的进程启动方式，不修改执行策略：

```powershell
$root = (Get-Location).Path
if (-not $env:HIFIHUB_DATA_DIR) {
    $env:HIFIHUB_DATA_DIR = Join-Path $env:LOCALAPPDATA 'Zephyr-HiFi-Kit\data'
}
$env:HIFIHUB_LISTEN = '127.0.0.1:8080'
$env:HIFIHUB_ZAT_ADDR = '0.0.0.0:7800'
$env:HIFIHUB_DIST_DIR = Join-Path $root 'dist'
$env:HIFIHUB_GPG_HOME = Join-Path $env:HIFIHUB_DATA_DIR 'gnupg'
$env:HIFIHUB_MOUNT_DIR = Join-Path $env:HIFIHUB_DATA_DIR 'mounts'
$env:HIFIHUB_MOUNT_CRED_DIR = Join-Path $env:HIFIHUB_DATA_DIR 'cifs'
$env:HIFIHUB_SIGNATURE_MODE = 'enforce'
$env:HIFIHUB_UPDATE_SELF = 'false'
$env:HIFIHUB_UPDATE_AUTO = 'false'
$env:HIFIHUB_UPDATE_FLEET = 'false'
[System.IO.Directory]::CreateDirectory($env:HIFIHUB_GPG_HOME) | Out-Null
& (Join-Path $root 'Zephyr-HiFi-Kit-server.exe')
```

既有配置若有其他自定义路径，请一并核对；不要以管理员权限或关闭系统保护代替修复目录权限和启动配置。

### 2.4 LAN 与防火墙

默认 HTTP 只允许本机。需要终端或其他可信 LAN 设备访问时，在启动前明确指定绑定地址：

```powershell
# 允许所有本机网卡监听；更收敛的做法是绑定本机实际 LAN IPv4 地址
$env:HIFIHUB_LISTEN = '0.0.0.0:8080'
.\start.ps1
```

- Windows 防火墙只向可信 LAN 地址/子网放行 TCP 8080、7800，优先仅限专用网络配置文件；不要开放到公网或关闭防火墙。
- 终端填写服务端真实 LAN 地址，不能填终端自己的 `localhost`。改变 `HIFIHUB_LISTEN` **不会**使远程 HTTP 可以登录管理员。
- HTTP 控制台/API、终端安装下载和 ZAT 是不同用途；HTTP 的 TLS 反代不自动保护 ZAT 7800。
- 远程管理应采用经过验证的 TLS/反代部署；当前认证对代理有严格限制，见第 3 节（非局域网远程访问的两条推荐路径见 3.5）。未完成该集成前保留本机管理，不要伪造请求头绕过认证。

### 2.5 外部依赖与 Windows 音频边界

外部工具按功能单独安装到可信位置，需供服务端启动账户访问；若需 PATH，在启动服务端的 PowerShell 会话中配置，安装后重启进程。Windows ZIP 不打包这些工具、私钥、密码或私人音乐库。例外是 `ffmpeg`：它已按安装期依赖处理，Linux 安装脚本与容器镜像会自动确保，Windows 侧由 `start.ps1` 与服务端启动日志检测并给出安装命令。

| 工具 / 功能 | 是否需要 |
|---|---|
| GPG（可执行文件 `gpg`） | 单纯启动控制台不要求；`enforce` 制品验签、公钥管理、签名许可证验证时需要。未安装时相关操作失败，不应改用 `dev` 绕过 |
| `ffprobe` | 可选的人工媒体参数诊断工具；当前扫描使用项目内格式探测代码，不能把系统安装了 ffprobe 当作扫描已覆盖所有格式 |
| `ffmpeg` | **安装期依赖**：Windows 本机播放需要它转换不受 WinMM 直接支持的 PCM/DSD 输入；也用于远程 DoP 被拒绝后的 PCM 回退、网盘在线播放，以及 DTS-in-WAV 环绕碟的解码与 `-ac 2` 降混（缺 ffmpeg 时服务端报 `dts_ffmpeg_missing` 而不是把环绕码流当 PCM 直推 DAC）。Linux `install.sh` 检测缺失时自动 `apt-get install -y ffmpeg`（`HIFIHUB_SKIP_FFMPEG=1` 跳过），容器镜像已内置，Windows `start.ps1` 与服务端启动日志检测缺失时给出 `winget install Gyan.FFmpeg`；自备二进制可用 `HIFIHUB_FFMPEG` 指向可执行文件。未安装或不在启动账户 PATH 时，这些转换路径明确报错而非静默失败，但原生 S16LE 本机播放不依赖它 |
| Linux `libFLAC` / ALSA | 不适用于 Windows 终端输出；服务端原生 FLAC 解码是 Linux CGO 构建能力，ALSA 是 Linux 音频终端能力 |

当前纯 Go/Windows 解码路径支持 FLAC（16/24/32-bit）与受支持的整数 PCM WAV；Linux CGO 音频版继续使用 libFLAC。Windows 本机输出仅直接支持 S16LE、既有采样率与最多双声道，其他 PCM 由 ffmpeg 转换，DSD 默认转 PCM；MQA/DoP 位完美直通只适用于支持的远程终端路径，不适用于 WinMM 本机输出。音频格式与设备是否可播放应以所用构建和终端能力为准。

Windows 的 `dist/` 默认放管理版 Linux 终端，**没有 ALSA 实际播放后端**。需要真实播放时：

1. 下载同版本、目标架构的音频终端包。
2. 校验后把其 `agent-install.sh`、`hifihub-agent_1.21.22_<arch>.deb`、`hifihub-agent_1.21.22_linux_<arch>_audio.tar.gz`、`SHA256SUMS` 作为一个完整分发集放入 `HIFIHUB_DIST_DIR` 指向的目录；脚本应烘焙版本 `1.21.22`。
3. 多架构分发时核对各架构均是预期音频/管理类型，合并目录后重新生成与实际内容匹配的校验清单；不要用单架构清单冒充完整合集。
4. 在终端安装音频包并验证输出。仅打开 `HIFIHUB_UPDATE_FLEET` 不会把管理构建变成音频构建；错误分发集还可能覆盖已有音频终端。

### 2.6 Windows 服务端本机播放

Windows 服务端启动后，在侧栏「播放设备」页的“服务端本机音频”里选择一台真实输出：列表来自注册表 `MMDevices\Audio\Render` 的当前活动端点，设备号形如 `win:<guid>`（只有 waveOut 打得开、注册表未列出的驱动记作 `win:waveN`），显示名取系统回报的设备名。这些条目只在本机 Windows 构建出现，不注册为终端、不占授权席位，也不能被远程终端管理操作删除或升级。没有选择任何一台时仍走系统默认输出；某台从系统消失后，它的行与改名保留但标记为不可用，显式选择会报“设备不可用”，重选一台即可。

- 输出后端为 WinMM，按所选端点对应的 waveOut 设备出声，未选择时用系统默认音频设备；不依赖 WASAPI 独占模式，也不保证绕过系统混音器。
- 支持既有采样率、S16LE 与最多双声道；其他 PCM 由 `ffmpeg` 转换，DSD 默认转 PCM。若需转换，把可信的 `ffmpeg` 放入启动账户可访问的 PATH 后重启服务端；`start.ps1` 启动时会检测 ffmpeg，缺失时给出 `winget install Gyan.FFmpeg` 提示（不代装、不静默失败），也可用 `HIFIHUB_FFMPEG` 指向自备的可执行文件。
- 复用播放队列、播放模式、暂停/恢复、定位、停止、音量、16 段 EQ/PEQ、定时关闭、历史统计和自动续播；软件音量在解码与服务端 DSP 之后、WinMM 输出之前生效。
- 本机路径不支持 MQA/DoP 位完美直通，不承诺原采样率/位深或时钟完美；远程 Linux/Android 终端仍按各自构建与设备能力处理。
- 播放无声时先确认系统默认输出设备与音量，再查看服务端日志中的 WinMM/ffmpeg 错误；不要通过关闭认证、放宽防火墙或更换正式数据目录来排障。

### 2.7 Linux 服务端本机播放

Linux 服务端同样在侧栏「播放设备」页列出「服务端本机音频」，内容是那台机器真实存在的输出：`aplay -l` 报出的 `hw:声卡,设备`，加上 `aplay -L` 里指向声音服务的出口（`default`、`sysdefault`、`pulse`、`pipewire`），显示名取声卡长名字或声音服务名。这些条目不注册为终端、不占授权席位，也不能被远程终端管理删除或升级。没有选择任何一台时走系统默认输出；插拔后下一次状态读取即重扫，消失的设备保留行与改名但标记为不可用，显式选择会报“设备不可用”。

- 输出后端是命令行播放器：服务端把 S16LE 裸 PCM 写进 `aplay`、`pw-play` 或 `paplay` 的标准输入，按这台机器实际装了哪套音频栈选择，二进制本身不需要 ALSA 开发库。三者都不存在时，本机设备不出现。
- 安装 `alsa-utils`（`apt-get install -y alsa-utils`）即可获得 `aplay`；PipeWire 主机上的 `pipewire-alsa`、PulseAudio 主机上的 `pulseaudio-utils` 同样可用。
- 服务端以 `hifihub-server` 系统账户运行。若 `/dev/snd/*` 属于 `audio` 组，需要 `usermod -aG audio hifihub-server && systemctl restart hifihub-server` 才能出声；不想改账户成员关系时，等价的做法是给单元加 drop-in：`systemctl edit hifihub-server` 写入 `[Service]` 段 `SupplementaryGroups=audio`，再 `systemctl daemon-reload && systemctl restart hifihub-server`（回滚 = 删掉该 drop-in 文件后同样重载并重启）。两种做法都只扩大服务账户的设备权限，安装脚本只提示、不代为执行；同时确认单元没有 `PrivateDevices=` 或 `DeviceAllow=` 限制，否则设备节点在命名空间里不可见。桌面用户会话下的 PipeWire/PulseAudio 通常不需要额外授权。
- 支持既有采样率中的 192 kHz 及以下、S16LE 与单/双声道；更高的采样率或其他格式、DSD 由 `ffmpeg` 转换后播放，与 Windows 本机播放同一条回退阶梯。软件音量在 DSP 之后、写入播放器之前生效。
- 暂停会丢弃播放器缓冲里尚未出声的几十毫秒（与 Linux 终端的 ALSA 行为一致），因此恢复播放可能有极小的跳接；不支持 MQA/DoP 位完美直通。
- 无声时依次核对：设备是否出现在控制台、`journalctl -u hifihub-server` 里的播放器报错（常见为 `Permission denied` 或 `No such device`）、系统默认输出设备与音量。不要用关闭认证、放宽防火墙或更换正式数据目录的方式排障。

### 2.8 服务端主机电源控制

服务端主机在控制台里是一台 `kind=local` 的终端节点：设备列表、播放、队列、音量与其他终端走同一套节点接口，没有“本机”特殊分支。电源按钮只出现在讲那台机器的地方——拓扑图或播放设备里点开主机节点的详情面板、终端维护里对应节点的行——都只对管理员渲染，点击需要二次确认；主页不再放电源卡片，主页是每次进入都会落地的页面，不该离重启按钮一屏之遥。拓扑聚合接口 `/topology` 的 `link.power` 已经带上实时能力，画这张图不需要为每个节点再多发一次请求。三个动词（重启、关机、挂起）来自 `caps.power`，也就是那台机器当时真实可用的能力，不写进数据库：终端离线或 agent 版本早于 `HOST_ACTION` 时列表为空，界面自然不出现按钮，无需重新配对。协议细节见 PROTOCOL.md §7.2。

- 服务端进程不需要 root，也不需要为它单独提权。执行走 `systemctl reboot|poweroff|suspend`，能力探测走 logind 的 `CanReboot`/`CanPowerOff`/`CanSuspend` D-Bus 方法（`busctl call`），两者受同一份策略判定，所以不会出现"有按钮却失败"。systemd 并没有 `systemctl can-reboot` 这种子命令，任何主机上它都只会回答 unknown，因此这里必须直接问 logind。只有回答 `yes` 才对外声明，`challenge`（需要图形界面确认）按不可用处理。
- `install.sh` 会把 `90-hifihub-server-power.rules` 装进 `/etc/polkit-1/rules.d/`（已有文件不覆盖），随后用 `runuser -u hifihub-server -- busctl call org.freedesktop.login1 … Can*` 打印三个动词的实际判定。Arch 上没有跑安装脚本的主机，手工复制同一文件即可：`install -m 0644 -o root -g root 90-hifihub-server-power.rules /etc/polkit-1/rules.d/`；polkitd 自己监听该目录，无需重启服务。若主机根本没装 polkit（Arch 的精简镜像就是如此），logind 会拒绝非 root 调用，主机按钮不出现——要么装上 polkit 再放规则，要么把电源动作交给终端侧的 agent。
- Arch 上装了 polkit 还可能看见三个动词全不是 `yes`，两处都是发行版自己的坑：`polkit.service` 靠 D-Bus 激活，但 polkit 128 的 sysusers 片段写作 `u! polkitd 102:polkitd`，systemd 256 及更早解析不了 `u!`，用户根本没建，`systemctl start polkit` 停在 `status=217/USER`——补一份 `/etc/sysusers.d/polkit.conf`（`g polkitd 102` 与 `u polkitd 102`）再跑一次 `systemd-sysusers` 就行。另一处是系统总线用 dbus-broker 时，策略里的 `<policy user="polkitd">` 在 broker 启动时就把用户名换成了 uid，事后补建的用户它不认，polkitd 一起来就报 `Lost the name org.freedesktop.PolicyKit1` 然后退出；`systemctl reload dbus-broker` 重读一次策略即可（用 dbus-daemon 的机器不需要这一步）。
- 主机这三个动词在服务启动时读一次，随 HELLO 进内存，所以装好规则后要 `systemctl restart hifihub-server` 才会出现按钮。界面旧了只会少给按钮，不会给出假按钮：真正执行前 `hostpower.Do` 会再问一遍 logind，被拒就报"系统未授权该电源动作"。
- 规则只针对 `hifihub-server` 这个 uid 与 `login1` 的六个动作 ID，不含其他账户、其他动作，也不改变单元的 `NoNewPrivileges=true` 与 `ProtectSystem=strict`。回滚：`rm /etc/polkit-1/rules.d/90-hifihub-server-power.rules && systemctl try-restart polkit`；`uninstall.sh` 在删除二进制与单元时一并移除。判定为 `yes` 的只有这个账户，别的非特权用户仍回答 `challenge`，可以用 `runuser -u nobody -- busctl call …` 做负对照。
- 挂起与关机打断正在推送的音频：执行前服务端先 STOP/TEARDOWN 停流，否则 ALSA 管道里残留的 PCM 会在恢复后变成一串噪声。挂起本身不会丢曲库或配置，但恢复播放要重新点。
- 电源请求只记在管理员接口上（`POST /api/v1/nodes/{id}/power`，adminScope），审计里除通用的一行外还有 `node_power` 一行记录实际动词；终端侧还要满足 agent 自己的 `HIFIHUB_AGENT_ALLOW_POWER`（Linux 默认为 `true`，Android 终端固定关闭），两道都放行才会执行。

### 2.9 网络播放输出（UPnP / DLNA、AirPlay）：先启用，再推送

局域网里那些服务端自己驱动的输出——UPnP / DLNA 渲染器，以及启用 AirPlay 后的 AirPlay 音箱——都列在侧栏「播放设备」页的**网络播放设备**卡片里，与终端的 DAC 用同一个开关。**发现和启用是两件事**：搜索到就能看见行，但默认是关的；没被打开的设备不是播放目标，也不会出现在播放页的目标选择器里。旧版那个「批准」按钮已经取消，批准列表和这个开关是同一件事，控制台只剩这一处入口，别处不再有第二套放行机制。

- 服务端默认每 `HIFIHUB_DLNA_INTERVAL`（1 分钟）做一次 SSDP 搜索，`HIFIHUB_DLNA=false` 整体关闭；卡片里的「重新搜索」只触发一次即时的 M-SEARCH，用来等刚上电的音箱。AirPlay 走 mDNS 连续监听，不需要手动搜索，因此那一行只在服务端真的跑着对应发现循环时出现。
- 未启用的设备**任何推送入口都会被拒**：DLNA/AirPlay 的播放与队列接口、快捷播放与自动播放、以及旧的兼容路径，都会先查 `node_devices.enabled`，未启用直接返回错误码 `device_not_activated` 与「设备未启用」文案，同时不建立输出端点、不启动 sidecar、不发一帧音频。界面上遇到这种情况会指名那台设备，不会假装在播。
- 启用状态按**稳定标识**存库，不认 IP：DLNA 认 UDN（节点行形如 `dlna-<16 位十六进制>`），AirPlay 认设备标识/MAC。音箱换了地址、重新被发现、服务端重启，开关都照旧；设备一段时间不应答只标成「离线」，行和启用状态都留着，不会被自动删掉。想彻底移除用卡片上的「移除」（连带删除其队列、音量与 DSP 设置，播放历史保留），临时不想看见用「忽略」（24 小时内不再列出）。
- 升级到本版时服务端启动会做一次性的映射：过去已批准的 DLNA 设备变成「已启用」，批准后又被手动关掉的仍是未启用，只有批准记录却没有设备行的补建一行并置为已启用。这一步由 `server_state` 的 `dlna_device_gate_v1` 标记守着，重复启动不再改动数据，因此升级后设备不会集体失效，也不需要重新搜索一遍。
- 正在播放时把开关关掉，服务端立即停止该设备的播放并释放它的端点：DLNA 会真的向音箱发一次 `Stop`，AirPlay 结束它的 sidecar 进程；这一笔写进操作日志。重新打开即可再次推送，不必等待下一轮发现。
- DLNA 是「服务端给出一个一次性令牌地址，音箱自己来拉」，所以音箱必须能访问 `HIFIHUB_DLNA_STREAM_ADDR`（默认 `0.0.0.0:7900`）。这张卡片会把实际推流地址显示出来，方便照它在防火墙只放行可信网段的该端口；7900 只服务本进程签发的一次性播放令牌，不指向任何文件路径。多网卡或容器场景用 `HIFIHUB_DLNA_STREAM_HOST` 指定音箱应当访问的地址。
- AirPlay 由服务端 spawn 的 `cliairplay` 子进程出声（PCM 走标准输入，暂停/续播/停止走命名管道），仅 Linux 可用（Windows 与安卓没有上游构建），设备同样落在这张卡片和同一个开关之下。0.94 起 Linux 服务端发布包与容器镜像自带按版本固定的上游二进制：版本与 SHA-256 记在 `packaging/cliairplay/`，构建与安装两处都会校验，对不上就不出包、也不装机（详见 4.1）。sidecar 缺失或版本太旧时，卡片会给出可解释的不可用原因，DLNA 与终端播放照常工作，不会因为一条走不通的输出路径影响其他路径。发现默认每 `HIFIHUB_AIRPLAY_INTERVAL`（3 分钟）重跑一轮，`HIFIHUB_AIRPLAY=false` 整体关闭；多网卡主机用 `HIFIHUB_AIRPLAY_IF` / `HIFIHUB_AIRPLAY_PUBLISH_IP` 指定走哪张网卡的地址。

### 2.10 安装程序（可选）

ZIP 仍是基准产物。`Zephyr-HiFi-Kit-server-1.21.22-windows-amd64-setup.exe` 只是把同一份 bundle 放到固定位置，再给这台机器一个开机自启入口和一条真正的卸载路径：它由 `scripts/build-windows-installer.sh`（Inno Setup 6）在流水线的 Windows 作业里从已经逐文件校验过的目录编译，不是另一条构建线，里面没有第二个服务端可执行文件，也没有 ZIP 之外的内容。2.1 的官网一句话安装下载并用发布 `SHA256SUMS` 校验的正是这个 `setup.exe`，随后以静默参数（`/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /TASKS=autostart /DIR=...`）调用它，行为与手动运行安装程序一致。

| 事项 | 安装程序的做法 |
|---|---|
| 位置 | 当前用户的 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，与 `start.ps1` 已经在用的数据目录 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\data` 同一棵树；ZIP 路线与安装程序路线因此不需要解释两套目录 |
| 权限 | `PrivilegesRequired=lowest`：不要管理员、不写 HKLM、不改系统 PATH、不改执行策略、不注册 Windows Service，也不添加防火墙规则；要 LAN 访问仍按 2.4 自行放行 |
| 架构 | `x64compatible`：32 位 x86 Windows 装不上，Windows on ARM 走系统自带的 x64 模拟。发布集只有 amd64 服务端二进制，没有 windows/arm64 版本 |
| 自启 | 可选任务，默认勾上、可在向导里取消：在当前用户的「启动」文件夹放一个跑 `start.ps1` 的快捷方式（隐藏窗口）。Task Manager 的「启动」页看得见它，不碰注册表也能关掉 |
| 入口 | 开始菜单三项：「启动服务端」「打开控制台」（`http://localhost:8080/`）与「Zephyr HiFi Kit Remote」（遥控客户端）；另有一个默认不勾选的任务在桌面放遥控快捷方式 |
| 配置 | 不写注册表也不生成配置文件；换数据目录、改监听地址仍按 2.2 的表在启动前设环境变量 |

- 不做服务是有意为之：服务端按设计是前台进程，落成 Windows Service 就进了 Session 0，那里的 WinMM 打不开任何输出端点，本机播放直接没声。登录自启是这一版对「一直开着」最诚实的近似。
- 安装前若发现 `Zephyr-HiFi-Kit-server.exe` 正在运行，会先说明「将结束它，本机播放会停」再动手；选否则中止安装，不会留下半套文件假装成功。完成页默认勾选「启动服务端」（隐藏窗口），另有一个默认不勾选的「打开遥控」——还没配置音乐源时遥控打开只会面对一个空目标，留给「装在 hi-fi PC、人坐在沙发上」的场景自己点；静默安装两个都不执行，免得无人请求就出声或弹窗。
- 卸载从「安装或卸载程序」里的 `Zephyr HiFi Kit Server 1.21.22` 进入：先结束服务端进程，再删程序目录，**不动数据目录**——曲库索引、封面、设置与终端授权文件都留在 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\data`，卸载结束会打印该位置，删不删由操作者决定。同 9.5：卸载程序不等于在服务端注销终端。
- 校验口径：包内 `SHA256SUMS` 描述程序目录本身，发布页的 `SHA256SUMS` 覆盖包括安装程序在内的全部资产。要逐文件核对内容，仍可用 2.1 的解压路线。

## 3. 管理员、欢迎页与安全上下文

### 3.1 首次管理员设置

在服务端本机打开 `http://localhost:8080/`（或 `http://127.0.0.1:8080/`）；服务端不在手边时，用能访问它的浏览器打开 `http://<服务端地址>:8080/`，页面会引导到 HTTPS 入口。同一局域网里的手机建议直接打开 `https://<主机名>.local:8443/`——服务端会广播这个主机名，证书也覆盖了它（见 3.3）。从欢迎引导或“设置 → 管理员与偏好”设置：

- 管理员姓名/称呼：1–40 个 Unicode 字符，不含控制字符，用于问候与显示，不是第二个登录账号。
- 密码：至少 12 个字符；由用户自行输入并确认，没有预置密码，不会自动设密码或免登录。
- 单管理员凭据以加盐派生值持久化，不保存明文密码；会话在进程内，Cookie 为 HttpOnly、SameSite=Strict。已有管理员在本机 localhost 使用时自动获得会话，远程使用仍需登录。

当前源码的**首次创建管理员不限服务端本机：任何能打开控制台的设备都能完成，凭据一旦存在该入口即永久关闭（重启后同样拒绝），并按来源地址与总量限流（15 分钟窗口内每地址 10 次、总量 30 次，超出返回 429 与 `Retry-After`）**。登录与管理请求要求 localhost 或服务端识别的 HTTPS，以及同源校验。现有凭据文件不可读或损坏时拒绝再次初始化，不要删除它来绕过认证，应从可信备份恢复并核对权限。

无桌面 Linux 服务端可在自己的电脑通过 SSH 本地转发访问。将命令中的主机和账户替换成已配置的实际值：

```sh
ssh -N -L 18080:127.0.0.1:8080 user@server-host
```

然后浏览器打开 `http://localhost:18080/`；SSH 服务必须已正确配置。该方式的服务端连接为 loopback，不需要公开管理员密码或改写认证规则。不想用转发的无浏览器主机，用第 3.4 节的 `admin` 子命令完成同样的初始化。

### 3.2 三步引导

欢迎页提供“开始配置”和“跳过，我自己配置”，三步为：

1. **管理员与安全**：设置称呼和密码；已有管理员在本机 localhost 自动登录并确认称呼，远程使用仍需密码。
2. **添加音乐源**：直接使用“设置 → 音乐文件夹”的本地/NAS 管理，连接、检测并扫描，也可选择稍后配置。
3. **连接播放终端**：使用音频设备现有添加向导签发令牌，手动在目标设备安装；确认注册、上线、授权和 DAC 状态。

称呼和步骤保存在服务端；跳过只保存浏览器的隐藏选择，不伪造完成状态。可在“设置 → 管理员与偏好”继续。结束页显示真实源/节点/授权摘要；“开始聆听”只结束引导并进入主页，不自动播放或执行终端安装。已有管理员的旧实例不会被强制重设密码或重走新引导，可补全称呼。

### 3.3 HTTPS 入口与安全上下文

自 0.87 起服务端自带加密控制台，0.88 把默认值调整为“局域网直接可用”：

- `HIFIHUB_HTTPS`（默认 `true`）打开独立 TLS 监听；`HIFIHUB_HTTPS_ADDR` 默认沿用 `HIFIHUB_LISTEN` 的绑定地址、端口换成 `8443`，所以只绑 `127.0.0.1` 的实例不会突然对所有网卡开放管理入口。
- 首次启动自动生成本机自签叶证书并复用，缓存在 `<DataDir>/tls/console.pem` 与 `console.key`（私钥 0600）；ECDSA P-256、有效期约 397 天、提前 30 天续签，SAN 含 `localhost`、`127.0.0.1`、`::1`、主机名、`<主机名>.local` 与本机 LAN 地址。用 `HIFIHUB_TLS_CERT` / `HIFIHUB_TLS_KEY` 指向自己签发的证书对可消除浏览器告警，该证书对不可用时回落到本机自签叶。
- 服务端在局域网内用 mDNS 广播自己的主机名（`_zephyr-audio._tcp` 的 SRV 目标与 A 记录都挂在这个名字下），手机不必知道服务器 IP 就能解析它。**手机上首选的入口因此是 `https://<主机名>.local:8443/`**——广播的名字与证书 SAN 出自同一个值，解析到了就不会再撞名字不匹配；首次访问仍需信任一次自签证书（`admin cert show` 核对指纹，`admin cert pem` 可导出公钥装进设备）。广播开关是 `HIFIHUB_MDNS`（默认 `true`，主机上没有可用组播接口时自动降级为日志警告）；广播名字默认取本机主机名，可用 `HIFIHUB_MDNS_HOSTNAME` 覆盖。SAN 集合增长（比如首次带上 `.local`）触发的重签复用 `<DataDir>/tls/console.key` 里的既有私钥，终端已钉扎的 SPKI 指纹不受影响。
- `HIFIHUB_HTTPS_REDIRECT`（默认 `false`）只把浏览器文档请求（`GET`/`HEAD` 且 `Accept` 首项为 `text/html`/`application/xhtml+xml`）以 `308` 跳到 HTTPS；`Location` 的主名只取本机实际可达的地址。终端的 JSON 调用与 `/dl/` 包下载、以及 loopback 请求都不跳转，机器流量不受影响。默认关闭意味着 HTTP 地址直接可用，手机不必先信任自签证书；设为 `true` 才强制跳转。界面里叫“强制跳转”，本机没有可用的 HTTPS 监听时开启会被拒绝（`settings_access_redirect_unavailable`），免得把人送向一个拒绝连接的端口。
- `HIFIHUB_PLAY_PAIRING`（默认 `false`）控制局域网浏览器是否需要配对码。关闭时，来自私网地址的未登录请求直接进入播放层（播放、队列、音量），不进入设置、日志、组件库或终端管理；开启时须由服务端本机或已解锁的管理员批准 6 位配对码，`admin pair approve` 同样可用。`HIFIHUB_LAN_ADMIN=true`（默认值）下内网来源本身就是管理员，配对门只对内网以外的设备生效。界面里叫“播放配对”。
- `HIFIHUB_ADMIN_ALLOW_HTTP`（默认 `true`）控制管理操作是否接受明文 HTTP。开启时私网来源也能登录与执行管理动作，代价是密码与会话 Cookie 在同一网络内以明文传输；关闭后管理只接受 HTTPS 或服务端本机连接。公网、非私网来源与转发头伪造在任何取值下都不被信任。界面里叫“明文管理”，关掉之后服务端本机的浏览器与 admin 套接字仍可管理，不会把自己锁在外面。
- `HIFIHUB_LAN_ADMIN`（默认 `true`）控制内网来源是否免密即为管理员。开启时，来自服务端本机或私网地址的请求直接拥有管理分层，不必再输密码：判断依据是连接真实的来源地址，只有该地址本身位于本机或内网时，反向代理写的 `X-Forwarded-For` 才会被采用——它可能把一条连接判成外部来源，绝不会替外部连接伪造出内网。公网来源、跨站请求、非同源与 CSRF 检查、非 JSON 提交一律照旧；要区分 TLS 与否仍由上面的 `HIFIHUB_ADMIN_ALLOW_HTTP` 决定。把它设为 `false` 就恢复成所有设备都要密码（服务端本机浏览器仍由会话接口自动登录，那是原有的行为）。代价要清楚：同一内网的任何设备都等于管理员，访客 Wi-Fi 或被入侵的 IoT 设备也在内，因此更稳的做法是把要管理的设备放进单独网段，再用这个开关控制是否免密。
- 播放配对、明文管理、强制跳转这三项是运行时开关：在“设置 → 关于我们 → 怎么连接 → 服务端访问方式”里直接点选，改动写进 `server_state` 的 `settings.access.v1` 行、立即生效、重启后保持，并按现有规则记入审计；环境变量只是首次启动的默认值，一旦在界面里改过，存储的那一行就优先。`HIFIHUB_LAN_ADMIN` 仍是启动环境变量，界面只显示当前取值。
- HTTPS 服务起来之前不会安装跳转，避免把浏览器送向一个拒绝连接的端口；TLS 监听启动失败只影响加密入口，明文与 ZAT 服务照常运行。

管理员安全上下文只接受请求自身的 TLS 状态或严格的 localhost 连接（回环来源 IP 且 Host 为 `localhost`/回环 IP），以及同源校验，**故意不信任 `Forwarded` / `X-Forwarded-*`**。因此“在 Nginx/Caddy 终止 TLS，再加 `X-Forwarded-Proto: https`”仍然不被视为受支持的认证路径；容器端口转发也不保证服务端看到 loopback。不要通过伪造 Origin/Host 或关闭校验来迁就部署。

管理动作会写入操作日志，但日志不记录请求体；`settings-admin.json`、证书私钥、终端密钥都不经接口输出，设置页与 CLI 只出示证书指纹等公开元数据。

#### 终端入站认证与升级宽限

`HIFIHUB_NODE_AUTH` 默认 `true`：心跳、快照、命令轮询与命令结果上报必须携带注册时签发的 `X-Node-Secret`。命令查询另外保留有效管理员会话供控制台读取；管理员或播放会话不能代替节点密钥提交上报。

推荐先升级 Linux/Android agent 到包含此改动的构建，再升级服务端；**已发布的 0.89 以及更早版本也没有这些 header，不能仅凭显示版本判断兼容**。若必须先升级服务端，临时设置 `HIFIHUB_NODE_AUTH=false` 并重启，仅在受控网络内升级旧终端，然后删除该变量或设回 `true` 并重启。宽限期间，完全不带 header 的请求仍可冒充已有节点，这是有意保留的迁移风险，不是认证成功；错误、空或重复 header 仍拒绝，不能通过降低模式掩盖密钥不一致。

所有宽限和拒绝请求均写结构化警告及 `node_auth` 审计，记录真实连接 IP、节点、路由和原因；宽限标记 `legacy_missing_secret/grace`，拒绝标记 `missing_secret` 或 `invalid_secret/denied`。日志不包含 secret。收紧前检查这些记录，不再出现旧终端无凭据访问后结束宽限；未知节点及服务端本机节点不享受宽限。密钥缺失的旧状态需重新注册或按既有恢复流程重新建立一致的凭据，切勿从浏览器暴露节点 secret。

数据库自动新增并回填 SHA-256 入站校验摘要，注册和恢复时同步生成，比较为恒定时间。因反向代理、地址推送及发现 HMAC 仍需要原始 secret，**本次同时保留原始值，尚未实现仅哈希存储**；继续保护数据库与备份的访问权限。

认证头是 bearer 凭据，不提供传输加密或防重放；通过 HTTP 会明文传输。应使用终端信任的 HTTPS 证书或隔离可信网络，不能以跳过证书校验替代正确部署。浏览器 HTTPS 跳转、ZAT TLS 和这个 HTTP 认证开关互不替代；agent 拒绝跨源（包括换端口或协议）重定向以避免泄露认证头。

#### 手机控制器与添加到主屏幕

手机与服务端在同一局域网时，首选入口是 `https://<主机名>.local:8443/`（mDNS 解析 + 证书 SAN，见 3.3）；记不住主机名或网络不跑 mDNS 时，用 `http(s)://<服务端 IP>:8080/` 也同样可用。手机竖屏底部提供主页、曲库、播放设备与投送入口。播放设备页只读取终端/输出状态并选择播放目标，不开放终端管理权限；播放条继续使用既有播放、暂停、切歌、音量、进度接口，MQA/DoP 的音量限制不变。投送入口进入曲目列表，点击曲目旁投送按钮后选择目标；断开、未连接或没有输出时不会伪造可播放状态。

启用播放配对时，手机仍通过 `/api/v1/play/pair` 申请并显示 6 位码和“等待管理员批准”。在服务端本机批准后获得播放授权；刷新后因服务端不再次返回明文码，只恢复等待状态，不把码存入本地存储。撤销后重新配对，不把管理员或节点 secret 交给手机。

支持安装的浏览器可在导航菜单中添加到主屏幕，iOS Safari 可使用分享菜单。**Service Worker 要求可信 HTTPS（开发机 localhost 除外）**：普通局域网 HTTP 保持在线网页可用，但不会注册缓存或承诺 PWA 安装；自签证书需要设备正确建立信任，不能跳过证书校验。

缓存仅包含明确列出的静态界面文件；不缓存 API、封面、曲库数据、配对/会话响应、音频或终端代理页面，不做离线播放。离线时只显示界面与重连提示，不能控制服务器；更新中的 Worker 等待旧页面关闭后激活，避免强行替换正在操作的页面。每次发布任何界面资源改动，都必须递增 `internal/web/assets/sw.js` 的 `CACHE_VERSION`，以保留完整且一致的离线快照。

#### 可配置服务地址与独立壳差异

`internal/web/assets/server-config.js` 在应用脚本之前载入，`globalThis.ZEPHYR_CONFIG.serverBase` 默认空字符串，保持同源部署。自定义构建可填写明确的 HTTP/HTTPS 服务根地址（可含反向代理路径前缀，不含用户名、密码、查询参数或片段），例如 `https://music.example:8443/kit`；重新构建嵌入式服务端，或在未来独立壳打包时注入。API、封面、备份/公钥下载、终端代理及安装向导的地址回退统一使用该配置；界面 JS/CSS/图标和 PWA 始终属于壳自身的源。配置文件不进入 Service Worker 缓存。此轮不提供运行中切服或扫码。

**可配置 URL 不等于已支持独立 App 跨源连接。** 本轮保持原有 Cookie、同源检查与后端默认拒绝策略，尚需另行设计：

- 独立壳的可信来源/CORS 预检策略、CSRF 校验与跨源 Cookie 或替代会话协议；不能用通配 CORS、伪造 Origin 或下发节点 secret 代替。
- 服务器选择/切换、按服务器隔离的配对授权与安全存储、旧请求取消和重连；继续复用已有配对语义。
- 手机证书信任、HTTPS/混合内容、局域网访问权限以及各平台 WebView 网络策略。
- 独立壳的路径前缀部署与代理页面限制、版本/API 能力协商、更新和恢复流程。
- 原生打包签名、系统媒体控制/后台生命周期、深链接与后续扫码发现；本轮均未实现。

### 3.4 无浏览器主机：`admin` 子命令

服务端二进制自带 `admin` 子命令，用于主机上没有浏览器、也无法从本机访问页面的场景。它只与同机的控制套接字通信，不经网络端口；套接字路径由 `HIFIHUB_CONTROL_SOCKET` 决定，默认 `<DataDir>/admin.sock`，POSIX 下创建即 0600，因此“能以运行服务的用户打开这个文件”本身就是凭据。

```sh
sudo -u hifihub-server hifihub-server admin status
sudo -u hifihub-server hifihub-server admin init --name 机房管理员
sudo -u hifihub-server hifihub-server admin cert show
sudo -u hifihub-server hifihub-server admin pair ls
```

- `status`：服务可达性、管理员是否已初始化、HTTPS 入口与证书指纹、待配对与已授权终端数量。
- `init [--name 称呼]`：创建唯一管理员，等价于本机 localhost 的首次设置；已有管理员时拒绝而不是覆盖。
- `passwd`：更换密码，除当前会话外的其他管理会话立即失效。这是忘记口令后的恢复路径——套接字通道免除旧密码校验，因为它只证明操作者掌握这台主机。
- `pair ls|approve <6位码>|deny <编号>|revoke <编号>`：审批终端的播放配对请求。
- `cert show|pem`：打印指纹/有效期/SAN 与实际监听的 HTTPS 地址，或导出公钥 PEM 供手机安装。核对浏览器告警里的指纹后再继续访问。

密码一律不放在命令行参数里（`argv` 会留在 shell 历史和 `/proc/<pid>/cmdline`）：`init`/`passwd` 在无终端时从标准输入整段读取，或用 `--password-file <路径>` 指定文件、`-` 表示标准输入。`cert show` 与其他管理接口一样需要先有管理员会话，`init` 之前请先完成初始化。

### 3.5 远程访问（非局域网）

本产品按局域网使用设计：mDNS 广播、终端接入与默认权限分层都以本地网络为前提。确有非局域网访问需求时，推荐下面两条路径——都落到服务端自己的 HTTPS 监听上。内嵌 relay 与官方远程访问属独立提案，当前没有时间表。

**路径一：反向代理透传 TLS，HTTPS 入口留在服务端**

- 服务端的 TLS 入口是自己：`HIFIHUB_HTTPS`（默认 `true`）在 8443 上监听（见 3.3），首次启动生成本机自签证书；把 `HIFIHUB_TLS_CERT` / `HIFIHUB_TLS_KEY` 指向自有域名证书可以消除浏览器告警。示例域名一律写作 `zephyr.local` 或占位符，落地时按实际替换，不要把本文示例当作可用地址。
- 反向代理（Nginx / Caddy / HAProxy 等）必须做 **TCP/SNI 透传**，把连接原样转到服务端 8443，TLS 仍由服务端终结。管理员认证只认服务端看到的 TLS 或严格 localhost（见 3.3），**刻意不信任 `Forwarded` / `X-Forwarded-*`**：在代理上终结 TLS 再改写请求头不被视为受信入口，也不要伪造请求头绕过。
- 原则性步骤：备好自有证书 → 配置 `HIFIHUB_TLS_CERT`/`HIFIHUB_TLS_KEY` 并重启服务端 → 代理层把 `<占位域名>:443` 流式转发到服务端 `:8443` → 防火墙只放行代理来源访问 8443。Windows 服务端还要注意先按 2.2/2.4 把 `HIFIHUB_LISTEN` 从 `127.0.0.1` 改绑到代理可达的地址；改绑本身不会打开远程管理员登录。

**路径二：Tailscale / VPN 组网**

- 把远程设备与服务端主机加入同一 VPN 网络（Tailscale、WireGuard 等），浏览器直接打开 `https://<VPN 地址>:8443/`。不需要向公网开放任何端口，也不需要反代。
- VPN 隧道地址通常不属于服务端认定“内网”的私有段（Tailscale 的 `100.64.0.0/10` 运营商级 NAT 段在列），这类请求按**外部来源**判定：`HIFIHUB_LAN_ADMIN` 免密管理不适用，`HIFIHUB_ADMIN_ALLOW_HTTP` 的明文放行也不适用，管理动作必须走 HTTPS + 密码登录；播放层是否要求配对见下。

**端口说明**

- TCP 8080 是 HTTP 控制台/API 与终端包下载，TCP 8443 是 HTTPS，TCP 7800 是 ZAT。远程访问只需要暴露 HTTPS 入口这一条；**不要把 8080 HTTP 端口直接映射到公网**。
- ZAT 连接由终端主动拨向服务端：终端仍在局域网、只有控制器在外地时，只需打通到 8443 的 HTTPS 入口，7800 不需要对公网开放。

**安全提醒（开启远程访问前逐项确认）**

- 开启 `HIFIHUB_PLAY_PAIRING` 播放配对门禁：远程浏览器须经服务端本机或已解锁管理员批准 6 位配对码才能进入播放层（见 3.3）。
- 管理员密码至少 12 个字符且仅本人知晓；建议同时把 `HIFIHUB_ADMIN_ALLOW_HTTP` 设为 `false`，关闭私网明文管理，管理只走 HTTPS 或服务端本机。
- 用 `admin cert show` 核对证书指纹后再在任何设备上建立信任；换自有证书后旧钉扎关系需要重新确认。
- 打通任何监听之前先核对防火墙与证书状态；不要以关闭认证、放宽同源校验或伪造请求头的方式“让远程能用”。

## 4. Linux 服务端

### 4.1 安装

需要 Linux amd64/arm64 + systemd。安装器使用专用非 root 用户 `hifihub-server`；不承诺特定内存、吞吐或终端数量的性能指标。

默认配置监听 `0.0.0.0:8080`，先用防火墙限制入口，或在首次安装前编辑包内 `server.env` 为 `HIFIHUB_LISTEN=127.0.0.1:8080`。已存在的 `/etc/hifihub/server.env` 会保留，须编辑实际配置而非只改模板。

#### 官网一句话安装

在服务端机器上执行（自动定位最新 Release、按架构选择安装包、用发布 `SHA256SUMS` 校验后解压并执行包内 `server/install.sh`）：

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

脚本（`https://zephyr.hk/install.sh`，仓库源文件 `docs/install.sh`）仅支持 Linux amd64/arm64，需要 root、systemd，以及 curl 或 wget、tar、sha256sum；非 systemd 系统或其它架构会明确报错退出。默认安装管理版（`Zephyr-HiFi-Kit-server-<版本>.tar.gz`），音频版追加 `--audio`（`curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --audio`，对应匹配架构的 `-audio-amd64.tar.gz` / `-audio-arm64.tar.gz`）。指定版本用 `--version 1.21.22`（或 `v1.21.22`），不指定时取 GitHub 最新 Release；`--dry-run` 只打印解析出的版本、资产与下载地址，不下载、不改系统。脚本核对发布 `SHA256SUMS` 中对应资产，缺条目、格式异常或哈希不匹配即中止，随后解压并调用包内 `server/install.sh`。离线或需要自行核对时用下面的手动步骤。

#### 手动安装（离线备选）

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-1.11.tar.gz
cd Zephyr-HiFi-Kit-server-1.21.22
sha256sum -c SHA256SUMS
cd server
sudo ./install.sh
```

安装器按架构安装 `/usr/bin/hifihub-server`，创建 `/var/lib/hifihub-server`，复制分发集到其 `dist/`，安装并启动 `hifihub-server.service`。同目录有 `trust-root.asc` 时可导入公钥；必须先独立核实来源和指纹。ffmpeg 是安装期依赖：安装脚本检测缺失时在 apt 系主机上自动 `apt-get install -y ffmpeg`（设 `HIFIHUB_SKIP_FFMPEG=1` 跳过、非 apt 主机只给出手动命令），自备二进制可在 `/etc/hifihub/server.env` 用 `HIFIHUB_FFMPEG` 指定。

Linux 发布包另自带 AirPlay 输出用的 `cliairplay` sidecar（`server/cliairplay/`）：安装脚本按包内 `SHA256SUMS` 再校验一次本机架构那一份，校验不过直接中止安装（说明解出来的文件不是发布包里的原始文件），通过后装到 `/usr/bin/cliairplay`，并把上游 `LICENSE` 与 `THIRD_PARTY_NOTICES.md` 放到 `/usr/share/doc/cliairplay/`；随后运行一次 `cliairplay --check` 把结果打在安装日志里。包内没有该目录（自行裁剪、旧包升级）时只提示不中止——DLNA 与终端播放都不依赖它，控制台的 AirPlay 卡片会给出「未找到可用的 cliairplay」这条原因。自备或自行构建的 sidecar 用 `HIFIHUB_CLIAIRPLAY` 指定路径；卸载脚本保留 `/usr/bin/cliairplay`（上游通用二进制，可能被其他程序共用），需要时自行删除。

### 4.2 配置与检查

编辑 `/etc/hifihub/server.env`。例如先采用本机管理和手动更新：

```sh
HIFIHUB_LISTEN=127.0.0.1:8080
HIFIHUB_ZAT_ADDR=0.0.0.0:7800
HIFIHUB_DATA_DIR=/var/lib/hifihub-server
HIFIHUB_DIST_DIR=/var/lib/hifihub-server/dist
HIFIHUB_GPG_HOME=/var/lib/hifihub-server/gnupg
HIFIHUB_SIGNATURE_MODE=enforce
HIFIHUB_PLAY_GATE=true
HIFIHUB_IDLE_TIMEOUT=120m
HIFIHUB_AUTO_SCAN=true
HIFIHUB_AUTO_SCAN_INTERVAL=120m
HIFIHUB_UPDATE_SELF=false
HIFIHUB_UPDATE_AUTO=false
HIFIHUB_UPDATE_FLEET=false
```

定时扫描与设置页的「更新扫描」走同一条增量流程：mtime 与大小未变的文件只被跳过，不会重新解析标签；正在拷贝的文件本轮记为「延后」并保留旧索引，下一轮（默认一分钟后）再试，不会因为一次拷贝让整轮扫描作废。它与手动扫描共用同一个扫描槽，槽被占用时本次触发只写日志、不排队，扫描结束后才重新计时。临时实例用数据库副本启动时，除 `HIFIHUB_ENDPOINT_PUSH=false` 外也要 `HIFIHUB_AUTO_SCAN=false`，否则两个实例会互相覆盖曲库。日志里出现 `定时增量扫描已启动` 表示开关生效。

设置-音乐文件夹里每个音乐源自带一行扫描设置：「自动扫描」开关与间隔（1 至 43200 分钟），仅管理员可编辑，页面不再有全局开关。新建的源默认启用，间隔存 0 表示用默认的 120 分钟；关掉某个源只是把它移出定时扫描，手动「更新扫描」照常。保存后无需重启服务端：调度器立即结束等待并按该源的新间隔计时，若关掉的是正在被扫描的那个源，本轮中止且不动已有索引。`HIFIHUB_AUTO_SCAN` 仍是进程级总闸，关掉后任何源都不跑定时扫描，`HIFIHUB_AUTO_SCAN_INTERVAL` 是给未填自有间隔的源的默认间隔，两者只能在启动时经环境变量设置。升级到本版时，服务端启动会把旧的「跟随全局」值（`auto_scan=-1`）按当时生效的全局值一次性换算成每源的 0 或 1，越界的 `scan_interval_min` 归 0，该换算幂等，重复启动不再改动数据。

管理入口相关的默认值一般无需改动：`HIFIHUB_HTTPS=true`、`HIFIHUB_HTTPS_ADDR=127.0.0.1:8443`（跟随上面的 `HIFIHUB_LISTEN` 主机）、`HIFIHUB_CONTROL_SOCKET=/var/lib/hifihub-server/admin.sock`，另有 `HIFIHUB_HTTPS_REDIRECT=false`、`HIFIHUB_PLAY_PAIRING=false`、`HIFIHUB_ADMIN_ALLOW_HTTP=true`、`HIFIHUB_LAN_ADMIN=true` 四个访问开关，其中前三项在控制台的“服务端访问方式”里可随时翻转并持久生效，环境变量只提供首次启动的默认值。要让另一台设备的浏览器访问控制台，把 `HIFIHUB_LISTEN` 改成本机 LAN 地址，另一台设备直接用 `http://<LAN 地址>:8080` 即可播放与管理——默认下这台设备处在同一内网，进控制台就是管理员，不再要求输入密码；TLS 监听随之绑到同一地址，追求加密入口时在防火墙只放行可信网段的 `8443`。把 `HIFIHUB_HTTPS_REDIRECT`、`HIFIHUB_ADMIN_ALLOW_HTTP`、`HIFIHUB_LAN_ADMIN` 收紧成 `true`/`false`/`false` 可退回强制 HTTPS、每台设备都要密码的严格模式；`HIFIHUB_HTTPS=false` 会退回只有明文入口的旧行为。防火墙仍须只放行可信网段。

上述更新值是本指南的保守配置，不是通用代码默认值（见第 9 节）。需要 LAN 终端时选择适当 LAN 绑定并配置防火墙。

```sh
sudo systemctl restart hifihub-server
systemctl status hifihub-server
journalctl -u hifihub-server -f
curl -fsS http://127.0.0.1:8080/api/v1/health
curl -fsSI http://127.0.0.1:8080/dl/agent-install.sh
```

需要原生 FLAC 解码时，使用 `Zephyr-HiFi-Kit-server-1.21.22-audio-amd64.tar.gz` 或 `Zephyr-HiFi-Kit-server-1.21.22-audio-arm64.tar.gz`（或官网一句话安装加 `--audio`），按包内同样的 `server/install.sh` 安装，并提供该构建链接的 libFLAC 运行库（例如发行版提供的 `libflac12`；以实际 ABI 为准）。管理版与音频版沿用相同内部配置和服务名。

### 4.3 USB 音乐源权限配置

Linux 服务端的 U 盘自动发现由三段组成，`server/install.sh` 会随服务端一次装好（这三步需要 root），服务本身仍以 `hifihub-server` 非 root 用户运行：

- `/etc/udev/rules.d/99-music-usb.rules` —— 分区出现时只拉起模板单元，不直接执行挂载。发布包 `server/udev/` 内是唯一的权威规则文件，只有一条触发路径，不会双触发
- `/etc/systemd/system/music-usb-mount@.service` —— `Type=oneshot` + `RemainAfterExit`，并以 `BindsTo` 绑定设备单元：拔盘时单元随之停止，`ExecStop` 自动卸载并通知服务端
- `/usr/local/libexec/music-usb-mount` —— root 运行的挂载 helper：用 `systemd-mount` 把分区只读挂到 `/run/music-usb/<UUID>`，再向服务端 socket `/run/music-usb/events.sock` 写 `appeared` / `disappeared` 事件

**install.sh 自动执行的安装**（等价的手动命令，首次部署执行一次）：

```sh
# 三段文件就位（<arch> 为 amd64 或 arm64），外加 tmpfiles 条目
sudo mkdir -p /usr/local/libexec
sudo install -m 0644 -o root -g root server/udev/99-music-usb.rules /etc/udev/rules.d/99-music-usb.rules
sudo install -m 0755 -o root -g root server/udev/music-usb-mount-linux-<arch> /usr/local/libexec/music-usb-mount
sudo install -m 0644 -o root -g root 'server/udev/music-usb-mount@.service' /etc/systemd/system/music-usb-mount@.service
sudo install -m 0644 -o root -g root server/tmpfiles-hifihub-usb.conf /usr/lib/tmpfiles.d/hifihub-usb.conf
sudo systemd-tmpfiles --create /usr/lib/tmpfiles.d/hifihub-usb.conf

# 重新加载
sudo systemctl daemon-reload
sudo udevadm control --reload-rules && sudo udevadm trigger

# 验证规则已命中（应看到 SYSTEMD_WANTS=music-usb-mount@…）
udevadm info --query=property --name=/dev/sdb1 | grep -i music
```

**权限模型**：

- **udev 规则**以 root 安装到 `/etc/udev/rules.d/`，规则本身只触发 systemd 模板单元，不直接执行挂载
- **挂载**由模板单元以 root 调用 helper 完成（systemd-mount 运行在系统级实例中）；FAT/NTFS 系文件系统会附加 `fmask=0133,dmask=0022`，保证服务端只读可访问
- **挂载目录** `/run/music-usb/`：由 tmpfiles.d（安装到 `/usr/lib/tmpfiles.d/hifihub-usb.conf`）以 `hifihub-server` 属主创建，helper 需要时也会以 root 补建并修正时序；服务端单元不使用 `RuntimeDirectory=`，因为挂载点本身就是该目录的子目录，systemd 对 runtime 目录的递归 chown/删除会撞上已挂载的只读文件系统导致服务崩溃循环
- **服务端进程**以 `hifihub-server` 用户运行，只读访问 `/run/music-usb/<UUID>` 挂载点并向 socket 收事件，不需要 root 权限
- 挂载成功只代表「被发现」：服务端登记为**待确认**，是否添加为音乐源由用户在控制台决定

**行为边界**：

- 内部固定磁盘即使被规则匹配，helper 也会经 sysfs 判定「非热插拔介质」而跳过（原因写入 journal，退出码 0），不会出现在发现卡片里
- swap、LVM 等元数据分区不挂载；无 UUID 的分区无法跨插拔追踪，同样跳过并写明原因
- 挂载失败时 helper 以非零码退出、原因入 journal：`systemctl status music-usb-mount@<dev>` 查看
- 服务端尚未启动时事件最多重试约 6 秒；仍未送达也不丢——服务端每次启动会扫描挂载表自动补录（开机前就插着的 U 盘同样能被发现）

**没有 udev 链路时的表现**（降级模式，不是错误状态）：

- 服务端不会报错；socket 正常监听，但没有任何进程向它写事件
- 控制台不会出现「发现的 U 盘」卡片；手动方式见下
- 其他功能（网络源、本地源、播放、终端管理）正常工作

**手动挂载替代方案**（不推荐，仅用于调试）：

如果不想安装 udev 链路，可以手动挂载 USB 设备并作为本地源添加：

```sh
# 手动挂载（需要 root）
sudo mkdir -p /run/music-usb/MY-USB-UUID
sudo mount -o ro,nosuid,nodev /dev/sdb1 /run/music-usb/MY-USB-UUID

# 在控制台添加本地源，路径填 /run/music-usb/MY-USB-UUID
# 但这种方式不会自动检测插拔，需要手动管理
```

**卸载**：

`uninstall.sh` 会自动移除规则、helper 与模板单元并重载 udev（已挂载的卷不受影响），不需要手动操作。手动清理等价于：

```sh
sudo rm -f /etc/udev/rules.d/99-music-usb.rules /usr/local/libexec/music-usb-mount /etc/systemd/system/music-usb-mount@.service /usr/lib/tmpfiles.d/hifihub-usb.conf
sudo systemctl daemon-reload
sudo udevadm control --reload-rules

# 停止仍在运行的模板单元实例会顺带卸载仍挂着的卷（ExecStop）；
# /run 是 tmpfs，重启后必然清空
sudo systemctl stop 'music-usb-mount@*' 2>/dev/null || true
```

## 5. 音乐源与扫描

在管理员解锁后进入“设置 → 音乐文件夹”。这是**服务端读取**源目录，不是从浏览器上传整个音乐库。

### 5.1 本地目录与 NAS

- **本地目录**：填写服务端已有且可读的绝对路径，例如 Windows 的 `D:\Music`，Linux 的 `/srv/music`。本地“启用/停用”改变源状态，不会挂载或删除物理目录。
- **Windows SMB**：填写主机、共享名及必要凭据；后端通过 WNet 建立当前登录会话的 UNC 连接，不调用 Linux `mount.cifs`。实际访问权由共享/系统账户控制，“只读”选项不能替代 NAS ACL。凭据冲突可能影响同账户到同 NAS 的其他连接，应先核实会话，勿批量断开系统共享。
- **Linux SMB**：CIFS 后端依赖 `cifs-utils` 和挂载权限。默认加固 systemd 服务是非 root，不能假定安装 `cifs-utils` 后即可在控制台挂载。推荐由系统管理员在宿主机预挂载、授予服务账户只读权限，再作为本地源加入；不要为方便挂载而全局关闭沙箱。
- **容器**：宿主机先挂载 NAS，再只读 bind 到容器内路径；不要只把宿主机路径填到容器里，也不要默认使用 privileged。

添加后启用/挂载，检查连接状态，再扫描。检测连接本身不挂载、不卸载；SMB 检测前应已挂载。扫描失败或网络暂时不可用时先排查连接，不要直接删除来源。

### 5.2 复用、增量、归档和删除

- **复用来源**：同一本地实际目录或同一 SMB 主机/共享再次添加时复用源身份，不生成另一份源记录。复用活跃源不表示覆盖原凭据；修改配置请使用编辑功能。
- **增量扫描**：默认按大小与纳秒修改时间跳过未变化曲目，返回新增、更新、未变、移除等计数。移除指索引中不再存在的文件，不删除原文件；同源相对路径使用稳定曲目身份。
- **完全重新扫描**：重新读取文件元数据；不是清空源再重建。更换同大小同时间的内容或需刷新标签时可使用此模式。
- **失败保护**：遍历、连接校验或扫描期间文件检查失败时，不提交这次索引更新；不是以空目录覆盖旧曲库。
- **归档**：保留来源和曲目索引，停止该源播放，已挂载的 SMB 会先卸载，并清除保存的 SMB 用户名/密码/域。重新添加相同来源可复用原身份，需重新连接并扫描；必要时重新填写凭据。
- **删除来源**：删除源及曲目索引，与归档不同；并不删除源磁盘上的音乐。误删会影响曲库引用，应先备份。

格式探测与实际解码分离。WAV、FLAC 等可被识别和编目，并不代表所有构建都能播放它们；MP3/AAC/DSD 等也不能仅因显示在曲库中就宣称可解码。

## 6. Linux / Android 终端

终端 Agent 只有 Linux（amd64/arm64/armhf，systemd；Debian/Ubuntu 使用 deb，非 Debian 系使用静态 tar.gz）与 Android（APK）两种发布形态，没有 Windows 版；Windows 机器的接入方式见第 2 节的两条受支持路径。

### 6.1 注册与在线安装

先在服务端以管理员身份打开“音频设备 → 添加终端”，签发一次性令牌。**不要使用旧文档中不带会话的 `POST /nodes/token` 示例。** 令牌有有效期且只能使用一次；注册、上线和授权分别确认。

使用向导给出的命令，在所选终端执行。也可先下载、检查脚本再运行（以下地址与令牌需按实际替换）：

```sh
curl -fsS 'http://<服务端LAN地址>:8080/dl/agent-install.sh' -o agent-install.sh
# 检查文件来源与内容后执行；真实播放前确认服务端 dist 已换成音频分发集
sudo bash ./agent-install.sh --server 'http://<服务端LAN地址>:8080' --token '<一次性令牌>'
```

Linux 终端首批支持矩阵如下。管理包与音频包必须使用本机架构；armhf 同样提供 CGO + ALSA 音频包。

| 系统 | 正式支持版本 | 管理包架构 | 音频包架构 |
|---|---|---|---|
| Ubuntu | 22.04、24.04 | amd64、arm64、armhf | amd64、arm64、armhf |
| Debian | 12 | amd64、arm64、armhf | amd64、arm64、armhf |
| Raspberry Pi OS | Bookworm（12） | arm64、armhf | arm64、armhf |
| 同源衍生版（Armbian 等 `ID_LIKE=debian`/`ubuntu`） | 警告后安装 | amd64、arm64、armhf | amd64、arm64、armhf |
| 非 Debian 系 systemd 发行版（如 Arch Linux） | 兼容路径（静态 tar.gz） | amd64、arm64、armhf（tar.gz） | amd64、arm64、armhf（`_audio.tar.gz`） |

安装脚本先检测 `dpkg`、`dpkg-deb`、`apt-get` 与 systemd：四者齐全时走原有 Debian/Ubuntu 路径，在写入系统和安装 deb 前检查发行版、版本、架构、dpkg/apt 与 systemd；音频包还会核对 ALSA 运行库、`/dev/snd` 和输出设备，`aplay` 只作为可选排障工具检查。非 Debian/Ubuntu 同源的发行版或不支持的包架构会终止；`ID_LIKE=debian`/`ubuntu` 的同源衍生版（如 Armbian）与已认识但未列入矩阵的版本会警告后继续。检测到 `/dev/snd` 时优先下载 `hifihub-agent_<版本>_<架构>_audio.deb`，服务端未提供音频包则回退管理包并警告。预检不会代替依赖安装，也不会自动升级系统或重启终端。

未检测到完整 dpkg/apt 时走非 Debian systemd 路径：架构按 `x86_64→amd64`、`aarch64→arm64`、`armv7l→armhf` 映射，要求 systemd 与 `tar`，使用 `curl`（缺失时回退 `wget`）；`--deb` 在该路径明确拒绝。脚本下载 `hifihub-agent_<版本>_linux_<架构>.tar.gz`，检测到 `/dev/snd` 时优先尝试 `hifihub-agent_<版本>_linux_<架构>_audio.tar.gz` 并在服务端未提供时回退管理 tar.gz；服务端提供 `SHA256SUMS` 时按其中对应条目校验，缺条目或未提供时警告，校验不匹配则终止。包内 `hifihub-agent` 安装到 `/usr/local/bin/hifihub-agent`（0755），写入 `/etc/systemd/system/hifihub-agent.service`（`ExecStart=/usr/local/bin/hifihub-agent`、`EnvironmentFile=-/etc/hifihub/agent.env`、`SupplementaryGroups=audio`），并沿用既有逻辑写入 `/etc/hifihub/agent.env`（0600，保留无关键），随后执行 `systemctl daemon-reload`、`enable --now` 与 `restart`。没有可用的 systemd 时脚本报错说明暂不支持其他服务管理器；安装末尾按实际二进制路径与服务名输出提示，缺少 `hostname` 时用 `uname -n`，缺少 `journalctl` 时给出替代日志提示。非 Debian 路径不安装系统包依赖，也不自动升级系统；目录应用安装不可用，Agent 自升级改走 tar.gz（由 Agent 心跳上报 `upgrade_format=tar.gz`，服务端据此下发对应 tar.gz），心跳、注册、本地控制台、`systemctl`/`journalctl` 操作与音频播放仍可用（音频包需系统已有 `libasound.so.2`）。

安装后打开终端本地控制台，在「系统信息 → 兼容性检测」查看逐项 `通过 / 警告 / 不通过` 结果，并可重新检测；ALSA 输出设备与 DAC 占用也集中在该页。非 Debian 终端会在发行版与包管理项显示警告，但不会据此阻断安装或运行。兼容性通过只表示环境检查通过，实际格式、采样率、位深和出声仍须用 DAC 验证。

明文 HTTP 安装只适用于可信隔离 LAN；生产应使用已验证的安全传输或通过可信渠道离线传送并核对校验和。不要将不可信网络下载的脚本直接以 root 执行。

安装脚本自动识别 amd64/arm64/armhf：Debian/Ubuntu 路径下载 `/dl/hifihub-agent_1.21.22_<arch>.deb`（有声卡优先 `_audio.deb`），通过 dpkg/apt 安装依赖并启动服务，二进制位于 `/usr/bin/hifihub-agent`；非 Debian 路径下载 `/dl/hifihub-agent_1.21.22_linux_<arch>.tar.gz`（有声卡优先 `_audio.tar.gz`），安装到 `/usr/local/bin/hifihub-agent` 并注册同名 systemd 服务。两条路径都写入 `/etc/hifihub/agent.env` 并启动 `hifihub-agent`。`--bind` 控制本地控制台绑定（默认 `0.0.0.0`、端口 8080）；`--deb` 仅用于 Debian/Ubuntu 路径指定本地 deb。

新终端默认未授权。在控制台授权后再进行播放/软件下发。内置 3 席不需要另行购买许可证，但不会替你逐台授权。

### 6.2 离线包与音频终端

Debian/Ubuntu/Raspberry Pi OS 终端安装仍需 apt/dpkg + systemd，完全离线时必须预备依赖包；“离线 deb”不代表可以离线联系不到服务端仍完成注册。非 Debian systemd 终端使用静态 tar.gz（音频包仍需系统已有 `libasound.so.2`），不依赖 dpkg/apt；使用前需确保服务端分发目录含对应架构的 `hifihub-agent_1.21.22_linux_<arch>.tar.gz`（音频版为 `_audio.tar.gz`）与匹配的 `SHA256SUMS`，终端仍须能访问该服务端完成注册与心跳。

独立管理 deb 的安装示例（仅 Debian/Ubuntu；直接 `dpkg -i` 会跳过脚本预检，建议先按 6.1 完成环境检查）：

```sh
sudo dpkg -i ./Zephyr-HiFi-Kit-terminal-1.21.22-linux-arm64.deb
sudo apt-get -f install
```

服务与包查询仍用内部名：

```sh
# Debian/Ubuntu
dpkg -s hifihub-agent
# 两条安装路径通用；非 Debian 二进制位于 /usr/local/bin/hifihub-agent
systemctl status hifihub-agent
journalctl -u hifihub-agent -f
```

使用独立音频终端包时解压，进入包含以下文件的目录，核对校验；Debian/Ubuntu 使用本地 deb：

```sh
sha256sum -c SHA256SUMS
sudo bash ./agent-install.sh \
  --server 'http://<服务端LAN地址>:8080' --token '<一次性令牌>' \
  --deb ./hifihub-agent_1.21.22_arm64.deb
```

amd64 改用 `hifihub-agent_1.21.22_amd64.deb`，armhf 改用 `hifihub-agent_1.21.22_armhf.deb`。真实播放需要音频版的 ALSA 后端及其运行库（deb 声明依赖），管理版没有该后端。非 Debian systemd 终端需先将同包内的 `hifihub-agent_1.21.22_linux_<arch>_audio.tar.gz` 放入服务端 `dist/`（或通过导入脚本导入），再运行安装脚本下载该 tar.gz；`--deb` 不适用于该路径。选择 DAC 后先用短曲验证格式、采样率、音量与实际出声，不能把“在线”当成“播放通过”。

手动安装后需在 `/etc/hifihub/agent.env` 配置服务端 URL、一次性令牌和可选别名，再重启服务。该文件含注册信息，应限制为 root 可读。终端本地控制台以及 root 动作应仅限可信网络，按需要收紧 `HIFIHUB_AGENT_ALLOW_LOCAL`、`HIFIHUB_AGENT_ALLOW_POWER`；如还需限制局域网只读浏览播放内容/设备清单/指标，设 `HIFIHUB_AGENT_LOCAL_READONLY_AUTH=true`（默认 false）——此后非回环来源读取本地控制台开放 GET 需携带节点密钥（`X-Node-Secret`），本机回环与服务端反代（自动注入密钥）不受影响；优先通过服务端受管理员保护的终端管理入口操作。

### 6.3 Agent 版本检测与直接升级

Agent 每次心跳都会上报版本、架构、构建类型（`audio` 或 `management`）与可用的自升级包格式（`upgrade_format`：有 dpkg 为 `deb`，仅有 systemd 为 `tar.gz`）。音频设备列表与详情会显示“当前版本 → 服务端目标版本”和构建类型；版本不一致时可直接点击“升级 Agent”或选择多台后批量升级。

- 服务端按节点自升级格式与构建类型选择安装包：Debian/Ubuntu 管理版为 `/dl/hifihub-agent_<版本>_<架构>.deb`，音频版为 `/dl/hifihub-agent_<版本>_<架构>_audio.deb`；非 Debian systemd 终端管理版为 `/dl/hifihub-agent_<版本>_linux_<架构>.tar.gz`，音频版为 `/dl/hifihub-agent_<版本>_linux_<架构>_audio.tar.gz`。不会把音频终端静默换成管理版；未上报格式的旧 Agent 仍按 deb 处理。
- 升级命令携带 SHA256，终端下载并校验后再安装：Debian/Ubuntu 通过 dpkg 安装并由 deb postinst 重启；非 Debian systemd 终端解压 tar.gz（拒绝绝对路径、`..`、符号链接等异常条目），将 `hifihub-agent` 原子替换到 `/usr/local/bin/hifihub-agent`（0755）并可选更新 `/etc/systemd/system/hifihub-agent.service`（0644），随后 `systemctl daemon-reload` 并通过 `systemd-run --scope`（缺失时退回直接 `systemctl`）重启服务。播放中的终端会等待空闲，播放保护不被绕过。
- 升级保留 `/etc/hifihub/agent.env` 与注册信息；tar.gz 安装失败（含 daemon-reload、服务单元写入或重启失败）会尝试恢复原二进制与单元文件并在结果日志中说明，服务端可显示失败原因并重试；Debian 失败可继续用 `dpkg -i` 手动安装。若新版本二进制本身无法启动，旧进程可能已被 stop 而无法进程内回滚，需按日志用旧包手动恢复。
- 非 Debian 终端缺少 `systemctl` 时，tar.gz 自升级会返回明确错误且不下载或执行任何替换；缺少 `dpkg` 的旧版 1.02 Arch Agent 不会上报 `upgrade_format` 也不支持 tar.gz，首次需用新版 `agent-install.sh` 手动更新（保留 `/etc/hifihub/agent.env` 与注册信息），之后即可由服务端自动下发 tar.gz 升级。
- 自动收敛策略仍位于“音频设备 → 高级维护”，手动升级不依赖该策略。
- 若终端已经是目标版本但当前构建类型为 `management`，直接升级会按“已收敛”跳过，且仍按旧类型选择安装包，不能完成“同版本管理包换音频包”。需先停止占用 DAC 的播放组件，在目标终端用同版本、对应架构的 `_audio.deb` 手动覆盖安装（Debian/Ubuntu：`sudo dpkg -i --force-confold`，依赖缺失时再执行 `sudo apt-get -f install`；非 Debian：先导入同版本 `_audio.tar.gz` 再重跑官方安装脚本）；保留 `/etc/hifihub/agent.env`，待服务重启且心跳上报 `audio` 后，再从服务端验证播放。不要仅修改显示状态或重复点击升级。

要让服务端同时支持音频终端，需要把音频终端包导入分发目录（管理版文件名保持不变，音频版 deb 与 tar.gz 追加 `_audio`）：

```sh
# Linux 服务端
scripts/import-audio-dist.sh /var/lib/hifihub-server/dist \
  Zephyr-HiFi-Kit-terminal-1.21.22-audio-arm64.tar.gz
```

```powershell
# Windows 服务端
.\import-audio-dist.ps1 -DistDir C:\path\to\dist `
  -Bundle C:\path\to\Zephyr-HiFi-Kit-terminal-1.21.22-audio-arm64.tar.gz
```

导入脚本会校验包内 SHA256SUMS，复制音频 deb 与 `hifihub-agent_*_linux_*_audio.tar.gz`（若包内有），并重建分发目录的 SHA256SUMS。若终端提示“服务端分发缺少音频包”，先导入对应架构的音频终端包，再重试升级。不要为了省事把管理版 deb 推给需要 ALSA 播放的终端。

### 6.4 Android（串流端点）

旧版安卓终端 App（`hk.zephyr.terminal`）与其构建线已退役，Android 侧现在的接入形态是串流端点 `Zephyr-Connect-Endpoint-<version>.apk`（`hk.zephyr.connect`），独立版本线发布。安装后无需填写服务端地址或配对码：应用以 mDNS 在局域网广播自身，控制台的播放设备页发现后经双握手核验一键认领登记，你仍需亲自授权席位。

端点输出使用 AAudio，优先独占、不可用时回退共享；设备及系统可能改变实际音频路径，不能无条件保证比特完美。Android 不使用 ALSA 设备名，也不通过 Linux deb 自动收敛升级。APK 更新需保留兼容签名，不能假定任意重签 APK 可覆盖原应用。

服务端为端点保留独立的更新清单通道：`GET /api/v1/android/endpoint/update` 只读分发目录里的 `android-endpoint-update.json`，逐字段校验包名、版本、versionCode、产物名（`Zephyr-Connect-Endpoint-<version>.apk`）、大小、SHA-256 与签名指纹后给出同源下载地址；`internal/update` 的终端收敛表据此向控制台展示「已发布 x.y 待用户确认」。清单只包含公开更新信息，不得写入节点 secret、密钥或其他凭据；未部署清单时该通道返回暂不可用。构建与本地签名见第 10 节端点构建说明。

安卓接收端（包名 `hk.zephyr.connect`，显示名同为 Zephyr Connect）走独立通道：读取 `/api/v1/android/endpoint/update`，清单文件 `android-endpoint-update.json`，产物名固定为 `Zephyr-Connect-Endpoint-<version>.apk`，由 `scripts/build-android-endpoint.ps1` 与 APK 一同生成在 `release/`。两条通道各读自己的清单与同名 APK，缺一份只会让对应 App 提示更新暂不可用，不会退回另一条通道——两个包名互不兼容，跨通道下发等于让接收端安装异己应用，服务端按通道拒绝非本通道前缀的产物名。校验项与部署口径与终端相同：清单与 APK 一起覆盖分发目录，只换 APK 或改名都会被拒。接收端的自动检查在取得配对身份后进行一次，菜单里的“检查更新”可随时手动触发。

## 7. 公钥、授权与软件下发

生产使用 `HIFIHUB_SIGNATURE_MODE=enforce`。GPG 缺失、公钥不可信、制品缺签名或签名不匹配时，应修正依赖/签名，而不是关闭校验。

用户自备包入库不需要手工准备签名：未附 detached 签名时，服务端用本机密钥（`HIFIHUB_SIGNING_GPG_HOME`，或固定的 `HIFIHUB_SIGNING_KEY`）代签再验签入库，enforce 的“每个入库构件都可验签”约束保持不变；厂商已提供签名时仍按原签名验证，不会被替换。

- 主密钥保存在离线环境，签名子密钥留在受控签名主机；服务端只导入用于验证的公钥。
- 在“设置 → 授权信息”导入并核对公钥信任根；厂商提供 detached 签名时一并上传，未提供时由服务端本机密钥代签。
- 离线许可证由签发方交付，服务端验证后扩容。默认内置 3 席，超过该数量才需要更大席位授权；管理员登录与许可证授权互不替代。
- 软件交付需匹配终端操作系统与架构，不能只看 amd64/arm64。不要把 Windows 或 macOS 文件作为 Linux 可安装包。
- 签名制品/BOM 下发与 APT 源安装是不同路径。APT 源需按实际发行版和来源配置，不能把 APT 安装说成所有包都已在本地仓库做过 detached GPG 验签。
- 软件安装、系统更新与版本收敛有播放保护/任务门控；实际失败仍应检查状态、日志和回滚结果，不承诺永远不会中断。

常规管理操作建议从已登录控制台完成。调用受保护 REST 时还需会话 Cookie、同源 `Origin` 和合适的 Content-Type；仅复制旧版匿名 curl 请求不再等价于管理操作。

## 8. NAS / 容器

镜像入口：

```sh
docker pull ghcr.io/eyebright/zephyr-hifi-kit-server:1.21.22
```

最小 `docker run` 示例（`/srv/zephyr/data` 与 `/srv/music` 换成本机实际目录；宿主先挂载 NAS）：

```sh
docker run -d --name zephyr-hifi-kit \
  --restart unless-stopped \
  -p 8080:8080 -p 7800:7800 \
  -v /srv/zephyr/data:/data \
  -v /srv/music:/mnt/zephyr:ro \
  ghcr.io/eyebright/zephyr-hifi-kit-server:1.21.22
```

可参考仓库 `packaging/docker/compose.yml`，核对镜像标签为 `1.21.22`。关键部署要点：

- 持久数据挂到 `/data`，分发集挂到 `/data/dist`；镜像中的服务用户为 `hifihub-server`（UID/GID 1000），宿主目录须授予必要权限，勿对整个宿主目录放宽权限。
- 真实播放使用音频版终端分发集。服务端镜像包含 Linux libFLAC 解码能力，不意味着挂入的管理版终端 deb 有 ALSA。镜像已内置 ffmpeg（安装期依赖：DSD→PCM 转换与网盘在线播放），换自建基础镜像部署时须自行保证 ffmpeg 可用。
- AirPlay 输出同样开箱可用：镜像构建时按 `packaging/cliairplay/` 的版本与 SHA-256 拉取上游 `cliairplay` 装到 `/usr/bin/cliairplay`，取不到或对不上哈希时镜像构建直接失败，不会产出一个「有 AirPlay 菜单但没有 sidecar」的镜像；自建镜像省略这一步也可以，服务端只会把 AirPlay 标为不可用并说明原因，其余输出路径不受影响。音箱由服务端向外连接，不需要为它额外暴露容器端口；但要确认容器所在的网络能收 mDNS（`224.0.0.251:5353`）——bridge 网络下这通常意味着把容器挂到宿主网络，或用 `HIFIHUB_AIRPLAY_IF` / `HIFIHUB_AIRPLAY_PUBLISH_IP` 指明出口与对外公布的地址。
- 宿主预挂载 NAS，再以只读 bind 暴露给容器；在控制台添加容器内本地路径。
- HTTP 8080 与 ZAT TCP 7800 分别限制到可信网络；不需要公网直连，也不建议 privileged。
- 容器通过更换镜像并保留 `/data` 升级，`HIFIHUB_UPDATE_SELF=false`、`HIFIHUB_UPDATE_AUTO=false`。终端收敛可单独启用，但先确认分发集与镜像版本、音频能力一致。

**新管理员初始化边界仍适用。** 将容器端口发布到宿主的 `127.0.0.1`，不必然使容器内收到的连接为 loopback；普通 TLS 反代也不自动满足认证要求。在验证容器内部 loopback 初始化与后续安全登录路径之前，不应把镜像健康检查或端口映射成功算作容器管理完整验收。

## 9. 备份、升级与卸载

### 9.1 音乐数据备份不是整机备份

“设置 → 备份与维护”的音乐数据导出包括源配置的非凭据部分、曲目/稳定身份、封面哈希与元数据、播放列表、播放历史与统计。0.84 起封面图片不再嵌入导出文件，而是位于数据目录的 `artwork` 内容寻址目录；要完整保留封面，必须连同整个数据目录备份，或在恢复后重新扫描以从原音频提取。导出不包含原始音乐文件、SMB 密码、管理员凭据、终端密钥、运行队列及完整服务端配置，也不能当作包含所有用户状态的迁移镜像。

恢复/清理需管理员确认。恢复前停止所有播放（包括暂停会话）、结束扫描、卸载 SMB，并先备份当前数据；恢复后重新确认路径、凭据和连接，不自动挂载共享。

完整迁移应在停止服务端后备份整个数据目录、独立配置、外置数据路径以及要保留的分发集；音乐文件单独备份。完整数据库可能含 SMB 凭据与节点密钥，备份须按敏感数据保管，不能上传到 Release 或公开仓库。

### 9.2 从 0.4.3 升到 1.21.22

**必须手动安装一次。** 0.4.3 的自动更新器硬编码旧发布包名，不会因为 0.84 改了资产命名就自动找到新包。

- **Windows**：先停止播放，在前台窗口按 Ctrl+C 并确认服务端进程退出；完整备份后，将新 ZIP 解压到独立目录，替换程序和正确的分发集，保留原数据目录并重新设置 `HIFIHUB_DATA_DIR`。启动后核对版本、登录、源、索引和终端状态。不要让两个进程同时使用同一数据库，也不要用新的空 data 覆盖原 data。
- **Linux**：`sudo systemctl stop hifihub-server` 后完整备份，解压 1.21.22 匹配类型的包，运行 `server/install.sh`。安装器保留既有 env，但会复制程序与分发集，须核对自定义路径和音频终端文件。启动后检查日志与管理员登录。
- **容器**：停止容器并备份数据卷，换用 `ghcr.io/eyebright/zephyr-hifi-kit-server:1.21.22` 重建，保留原卷与路径，并刷新相应分发集。
- **终端**：包内部名不变，可用新 deb 手动升级；确认服务端分发集后再使用终端收敛。Android 通过兼容签名 APK 更新。

有问题需回退时保留升级后的数据，优先恢复升级前完整备份和匹配程序，不能假定新数据库可安全配旧二进制。

### 9.3 更新开关

| 环境变量 | 通用代码默认 | Windows 启动脚本 | 说明 |
|---|---|---|---|
| `HIFIHUB_UPDATE_SELF` | `true` | `false` | 发布检查/服务端自升级开关 |
| `HIFIHUB_UPDATE_AUTO` | `true` | `false` | 检测更新后自动安装 |
| `HIFIHUB_UPDATE_FLEET` | `true` | `false` | Linux 终端向当前服务端版本收敛 |
| `HIFIHUB_UPDATE_INTERVAL` | `10m` | 同通用值 | 轮询间隔 |
| `HIFIHUB_UPDATE_MAX_PARALLEL` | `2` | 同通用值 | 并行升级上限 |
| `HIFIHUB_UPDATE_MAX_ATTEMPTS` | `3` | 同通用值 | 失败挂起阈值 |
| `HIFIHUB_UPDATE_RING_PERCENT` | `20` | 同通用值 | 每轮灰度比例 |
| `HIFIHUB_UPDATE_STAGE_DIR` | `<DataDir>/update` | 同通用值 | 自升级暂存目录；必须位于服务可写的数据目录下，root 置换助手才看得到 |

`HIFIHUB_UPDATE_FEED` 可指定发布源；默认使用现有项目 Releases。Linux 自升级涉及资产选择、摘要/包内校验、可选发布签名验证、文件替换和重启权限。默认非 root 加固服务并不自动拥有覆盖 `/usr/bin` 和重启服务的权限，因此 `install.sh` 会一并装上 **root 置换助手**：服务端把校验过的发布包暂存到 `<DataDir>/update` 并写下 `pending.upgrade`，`hifihub-apply-update.path`（systemd `PathExists=`）看到请求即以 root 运行 `/usr/local/libexec/hifihub-apply-update`，由它核对更新源发布的 `SHA256SUMS`、重跑包内校验、原子替换 `/usr/bin/hifihub-server`（旧二进制备份为 `hifihub-server.prev`）并重启单元。服务的沙箱与 `/usr` 只读不变，也不新增 polkit 授权；换不到就明确拒绝并把原因回给控制台，不会静默安装。装了这一套，控制台「升级」在加固安装上才真正可用；没装时服务端直接报「只读安装 + root 手工命令」，而不是含糊的 `read-only file system`。容器与 Windows 仍按镜像/安装包升级，不走这条链路。

收敛策略也可能已持久化在数据库中，迁移后应在控制台核对实际策略与分发文件。Windows 不承诺自更新；按需启用 fleet 时，仍须先检查授权、平台支持、音频包类型、版本和校验清单。播放中、离线、缺包或连续失败的节点不应视作已升级；以回连心跳版本为准。

### 9.4 签名频道清单与更新源

1.15 起，服务端的更新判定优先读取**签名频道清单**：`update/v1/<channel>.json` 与同名 `.sig` 边车，由发布流水线用 Ed25519 私钥签名，公钥内置在服务端二进制里。不设置任何变量即生效——实例默认跟随官方 `stable` 频道。

一份清单同时给出三类信息：

- **服务端版本序列**：`server.recommended`、`server.min_supported`，以及每个版本的制品（`os`/`arch`/`format`/`url`/`sha256`/`size`）。`versions[].min_from` 声明允许直接升到该版本的最低旧版本。
- **终端兼容矩阵**：`terminals[]` 按 `platform`/`arch`/`flavor`/`format` 匹配，再用 `min_server`/`max_server` 区间筛选。终端收敛到「当前服务端能驱动的最新 agent」，而不是盲从服务端版本号；Android 沿用 `android-endpoint-update.json` 的 `version_code`、`signing_cert_sha256`、`abis` 字段。
- **服务地址**：`services[]` 带 `role`（manifest/releases/mirror/docs），控制台与安装器从同一份可信文档取清单、镜像和文档地址。

校验顺序固定：**先验签，再解析，下载后再核 `sha256` 与 `size`**。`sequence` 回退、`not_after` 过期、验签不通过或文档结构不合规都会拒绝本次更新，保留当前版本与上一次的有效清单，并在控制台「软件更新」面板标为「验签失败」。只有清单取不到（网络故障、404）时才回退到旧版 GitHub Releases 源，此时面板标为「已回退旧源」；回退路径不带签名，只服务旧实例与过渡期。

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `HIFIHUB_UPDATE_CHANNEL` | `stable` | 频道名；`beta`/`canary` 需该频道已发布清单 |
| `HIFIHUB_UPDATE_MANIFEST` | `https://zephyr.hk/update/v1/<channel>.json` | 直接指定 `.json` 清单 URL，内网镜像改这一项 |
| `HIFIHUB_UPDATE_FEED` | 官方 Releases | 旧版回退源；指向 `.json` 时按清单处理，指向非 `.json` 时只用旧逻辑 |
| `HIFIHUB_RELEASE_KEYS` | 空 | 追加公钥文件（每行 `key_id base64`，或 JSON 映射）；只能新增 id，不能覆盖内置密钥 |
| `HIFIHUB_ARTIFACT_HOSTS` | 空 | 追加允许下载制品的域名 |

**内网 / 大陆镜像。** 把清单目录与 Release 制品一起同步到内网可达位置即可，不需要改代码：

```sh
# 1) 清单与签名（保持 update/v1/ 目录结构）
wget -r -np -nH --cut-dirs=1 -R 'index.html*' https://zephyr.hk/update/v1/
# 2) 制品与校验和
gh release download v1.21.22 --dir /srv/mirror/hifihub/update/v1
```

实例侧只需 `HIFIHUB_UPDATE_MANIFEST=https://mirror.internal/update/v1/stable.json`。清单里的下载 URL 是原发布站的绝对地址，`.sig` 只证明文档内容未被改动、不限制下载位置；制品与清单同域时下载域名校验自动通过，把制品另放一处才需要 `HIFIHUB_ARTIFACT_HOSTS` 补上那个域名。想让终端走内网带宽，把 `.deb`/`.tar.gz` 同时放进服务端 `/dl/` 分发集：命中且校验通过的本地包会优先于清单 URL。

**旧版本服务端读不到新清单。** 1.10 及更早的实例不认识清单格式，仍按旧 Releases 源工作：它们能跟到 1.21.22，却看不见清单里的 `min_from` 与终端兼容矩阵；其中 1.09 及更早的标准加固安装因为缺 root 置换助手，升级仍只有按 §9.2 手动安装这一条路。清单的 `min_from` 也会把低于门槛的实例从「立即应用」改为「需手动升级」，自动跟随不会跳级。`min_from`、`min_supported` 与终端的 `min_server`/`max_server` 一律写成本项目实际发布的形式（`1.10`，不是 `1.10.0`）：比较把缺省的末段当作更小值，写成 `1.10.0` 会让所有 `1.10` 实例误判为低于门槛而停掉自动升级。1.17 的频道清单即以 `min_supported=1.10`、`min_from=1.10` 签发。

**发布侧。** 私钥是 `cmd/release-keygen` 生成的 32 字节种子，存放在仓库 secret `HIFIHUB_RELEASE_ED25519_PRIVATE`；`.github/workflows/release-manifest.yml` 在 Release 发布后用 `cmd/release-manifest` 生成 `<channel>.json(.sig)` 与 `index.json`，提交到默认分支的 `docs/update/v1/`——站点本身就是 Pages 发布 `docs/` 树（见 `docs/CNAME`），因此不另开 pages 分支，推送前还会用二进制内置的公钥回读校验一次（`-verify`）。签名前可用 `-pubkey <私钥文件>` 只打印公钥，确认它与内置信任根一致；轮换密钥时先在一版服务端里同时内置新旧两个公钥，再切换签名私钥，重叠期内网实例用 `HIFIHUB_RELEASE_KEYS` 追加新公钥。

### 9.5 卸载

Linux 服务端使用 1.21.22 包内 `server/uninstall.sh`，保留配置和数据；它同时删除 `/etc/polkit-1/rules.d/90-hifihub-server-power.rules`，服务不在了就不留电源授权，也停用并删除自升级 root 置换助手（`hifihub-apply-update.path` / `.service` / `/usr/local/libexec/hifihub-apply-update`）；终端包仍使用内部名。Debian/Ubuntu 终端：

```sh
sudo apt-get remove hifihub-agent
```

非 Debian systemd 终端：

```sh
sudo systemctl disable --now hifihub-agent.service
sudo rm -f /usr/local/bin/hifihub-agent /etc/systemd/system/hifihub-agent.service
sudo systemctl daemon-reload
```

上述卸载命令不删除 `/etc/hifihub/agent.env` 与 `/var/lib/hifihub`；确认不再需要注册信息后再按需清理。

Windows 停止进程后可移除程序目录，数据目录按需要保留并先备份；用 2.10 的安装程序装的，从「安装或卸载程序」卸载即可——它只删程序目录，数据目录留着并告知位置。卸载程序不等于服务端注销终端；如不再使用该设备，应在控制台处理注销和席位释放。

## 10. 排障与逐步验证

| 现象 | 核查 |
|---|---|
| HTTP 无响应 | 进程日志、端口占用、`HIFIHUB_LISTEN`；Windows 用 `Invoke-RestMethod`，Linux 查 systemd/journal |
| 远程无法初始化/登录 | 首次设置与登录都需要安全上下文：HTTPS 或服务端本机，或默认开启的私网明文 `HIFIHUB_ADMIN_ALLOW_HTTP`；普通 HTTP 拒绝管理；检查第 3 节 TLS/反代与 Origin 限制，不伪造头 |
| 管理操作 401/403 | 会话失效、未登录、访问不是安全上下文或同源；重启后重新登录 |
| 登录 429 | 命中登录退避，等待后检查密码，不循环重试 |
| 启动后像新实例 | 检查 `HIFIHUB_DATA_DIR`、`HIFIHUB_DB_PATH` 是否仍指向原目录，不要重新初始化覆盖旧数据 |
| `/dl/agent-install.sh` 404 | `HIFIHUB_DIST_DIR` 路径或文件缺失，Windows 应指包内 dist 或明确配置的音频分发集；非 Debian 终端还需 `hifihub-agent_<版本>_linux_<架构>.tar.gz`（或 `_audio.tar.gz`） |
| 非 Debian 安装失败 | 检查 systemd 是否可用、`/dl/` 是否含对应架构 tar.gz 与 `SHA256SUMS`；`--deb` 仅适用于 Debian/Ubuntu；无 systemd 暂不支持 |
| FLAC 已入库但无法播放 | 区分格式识别和解码；核查所用构建是否有 Linux libFLAC 后端；外部 ffmpeg 不代表自动回退已实现 |
| 终端在线但无声 | 管理终端没有 ALSA 后端；核对音频包、授权、ZAT 7800、DAC、格式与音量 |
| Windows NAS 失败 | 同一登录账户的网络会话、共享权限、用户名/域、凭据冲突；不要批量清除所有共享 |
| Linux NAS 失败 | cifs-utils、挂载权限和 systemd 沙箱；可改用宿主预挂载目录作为本地源 |
| 扫描失败 | 查看返回错误，先恢复连接/读权限；失败扫描保留旧索引，不要为“刷新”删除源 |
| `artifact_rejected` / `license_rejected` | GPG 可执行程序、可信公钥、签名与文件对应关系；保持 enforce |
| 终端未授权 / 席位不足 | 逐台授权；内置 3 席无需激活额外许可证，超过可用席位才需扩容或释放 |
| 升级等待/失败 | 播放门控、在途任务、签名/校验、架构、运行权限、dist 类型；非 Debian 终端自升级走 tar.gz（需 systemd，旧版 1.02 首次需手动升级）；0.4.3 跨到 1.21.22 手动安装 |

建议在真实部署上分别记录：健康检查、管理员初始化与锁定/重登录、源复用、增量与完整扫描、归档/恢复、终端注册授权、WAV/FLAC 适用路径、实际出声及备份恢复。一次健康检查或单元测试不能代替这组端到端验证。

## 11. 智能体插件（MCP）

`plugins/hifihub-player` 把服务端管理能力封装为 MCP 服务，供 Qoder 等智能体检索曲库、管理队列和控制播放，共 21 个工具。它只调用既有管理 API，不新增权限，也不绕过终端席位授权与播放门控。

- **分发**：完整发布附带 `Zephyr-HiFi-Kit-mcp-plugin-1.21.22-<平台>.zip`，平台为 `windows-amd64` / `linux-amd64` / `linux-arm64`。包内顶层目录为 `hifihub-player/`，含 `.qoder-plugin/plugin.json`、`.mcp.json`、`skills/hifihub-player/SKILL.md`、`bin/hifihub-mcp`（Windows 为 `.exe`）、`README.md`、`LICENSE` 与 `SHA256SUMS`。
- **安装**：核对 `SHA256SUMS` 后解压，把 `hifihub-player` 目录放入智能体的插件目录并重建会话。包内 `.mcp.json` 已按平台指向对应可执行文件，无需改命令。
- **连接**：默认使用 `http://127.0.0.1:8080`，本机自动取得管理会话。远程部署需自行设置 `HIFIHUB_BASE_URL` 与 `HIFIHUB_SESSION_COOKIE`；服务端不会下发管理员凭据。
- **版本**：插件自身维护 0.1.x 版本，与服务端两段号版本线独立；MCP `initialize` 报告的版本即包内清单版本。
- **构建**：`VERSION=1.21.22 sh scripts/build-plugin.sh` 交叉编译并打包到 `release/`，可用 `TARGETS="linux-amd64"` 限定平台。

## 12. 源码构建与测试

使用满足各 `go.mod` 的 Go 工具链（当前声明 `go 1.27.4`）。管理构建使用纯 Go；音频构建需相应 C 工具链。所有示例明确固定 `1.21.22`：

```sh
# 在仓库根目录：管理发布构建
VERSION=1.21.22 sh scripts/build-release.sh

# 单元与前端测试
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux 原生音频构建（发布构建会调用音频构建；以下两种方式二选一，不要在同一输出目录连续重复构建）：

```sh
sudo apt-get install -y pkg-config libflac-dev libasound2-dev flac
VERSION=1.21.22 AUDIO=1 TEST=1 sh scripts/build-release.sh
# 或仅构建音频产物和音频终端包并测试：
# VERSION=1.21.22 TEST=1 sh scripts/build-audio.sh
```

Windows 安装程序只能在 Windows 主机上编译，需要 Inno Setup 6.3 或更新（`x64compatible` 这个架构标识从 6.3 起才有），输入是 `build-release.sh` 已经生成的那个 bundle 目录：

```sh
# Git Bash / MSYS，仓库根目录：
VERSION=1.21.22 sh scripts/build-windows-installer.sh
# ISCC.exe 不在默认位置时：
HIFIHUB_ISCC='C:\Program Files (x86)\Inno Setup 6\ISCC.exe' VERSION=1.21.22 sh scripts/build-windows-installer.sh
```

脚本先核对 bundle 里的必需文件、拒绝混进 `cliairplay` 的目录，再调用 ISCC 产出 `release/Zephyr-HiFi-Kit-server-1.21.22-windows-amd64-setup.exe` 并打印它的 SHA-256；产物缺失或明显过小就报错退出。找不到 ISCC 或版本太旧时直接停下并给出 `winget install JRSoftware.InnoSetup`，不会留下半成品。CI 的 `windows` 作业做同一件事，并把该 exe 列为发布必需资产，缺了就发不出 release（见 2.10）。

构建脚本拒绝覆盖已有的非空版本输出目录；重建前请先保留并移走旧输出，不要直接删除可能需要的发布产物。前端测试还需安装支持 `node --test` 的 Node.js。

`build-audio-cross.sh` 提供 arm64 与 armhf CGO 音频终端交叉构建，并生成对应的音频发布包。CI 的 `audio-armhf` 任务会安装 `gcc-arm-linux-gnueabihf` 与 `libasound2-dev:armhf` 后执行：

```sh
sudo dpkg --add-architecture armhf
sudo apt-get update
sudo apt-get install -y pkg-config gcc-arm-linux-gnueabihf libasound2-dev:armhf
TARGETS=armhf VERSION=1.21.22 sh scripts/build-audio-cross.sh
```

`debpack -audio` 在打包前读取 Go build info，要求 `GOOS=linux`、`CGO_ENABLED=1`、`GOARCH` 与 deb 架构一致；armhf 还必须是 `GOARCH=arm`、`GOARM=7`，防止把纯 Go stub 误标为音频包。

Android 端点构建脚本面向 Windows 主机，需 Android SDK、NDK（脚本指定版本）、JDK 和 Gradle；在仓库根目录执行：

```powershell
$env:VERSION = "1.21.22"; powershell -ExecutionPolicy Bypass -File scripts\build-android-endpoint.ps1
```

脚本用 NDK clang 交叉编译两 ABI 的 Go c-shared 内核（`libzatagent.so`）与 JNI 桩，放入 `android-endpoint/app/src/main/jniLibs/` 后由 Gradle `assembleRelease` 产出 APK，并用 `apksigner` 复核签名、`aapt2` 打印包信息，产物落在 `D:\tmp\Zephyr-Connect-<version>.apk`。签名材料由构建环境安全提供（`KEYSTORE_FILE` / `KEYSTORE_PASSWORD` / `KEY_ALIAS` / `KEY_PASSWORD` 环境变量，或本机 `android-endpoint/keystore.properties`——该文件已被 gitignore，绝不可入库）。发布端点升级时在 release 目录附上 APK 与手工编写、字段口径与 `internal/api/android_update.go` 校验一致的 `android-endpoint-update.json`；versionCode 公式由 `scripts/versioncode-audit.cjs` 门禁钉住（CI 阻断）。

仓库包含管理员/源生命周期/前端引导测试、ALSA/FLAC 音频测试及冒烟脚本；测试存在不代表本次已执行，更不代表新认证下 Windows 黄金路径已实测。本次文档以 `internal/api/settings_admin.go`、`internal/api/api.go`、`internal/library/`、`internal/decode/`、`internal/mount/`、`internal/web/assets/experience.js`、`agent/internal/player/`、`packaging/server/start.ps1`、`scripts/build-release.sh` 及相关部署脚本中的实际实现为依据。

官网：https://www.zephyr.hk · 联系：services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明](THIRD_PARTY_NOTICES.md)
