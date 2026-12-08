# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 0.94 · 发布标签 `v0.94`**

[语言入口](README.md) · [繁體中文](README.zh-Hant.md) · [English](README.en.md) · [安装与部署](INSTALL.md) · [版本更新](CHANGELOG.md)

Zephyr HiFi Kit 把音乐文件、曲库和本地或网络播放设备连接起来：服务端读取本地目录或 NAS 共享，通过内嵌 Web 控制台浏览音乐、管理播放队列，支持 Windows 与 Linux 的服务端本机默认输出，并经 ZAT（Zephyr Audio Transport）向终端推送音频。同时保留终端注册、软件下发、授权与维护功能。

服务端支持 Linux amd64/arm64 和 Windows amd64；Linux 播放终端使用 ALSA 音频版，Android 终端使用 AAudio。**Linux 与 Windows 服务端都能通过系统默认输出直接播放，也可推流到远程终端；Windows 侧不是自动注册的系统服务。**

## 0.94 更新要点

- 服务端本机音频设备真实枚举：「播放设备」里的服务端本机输出不再是一条凭空的 `local::default`，而是这台机器当前真实拥有的输出。Windows 读取注册表 `MMDevices\Audio\Render` 的活动端点，设备号形如 `win:<guid>`，按组合名称映射到 waveOut 索引，只有 waveOut 能打开、注册表未列出的驱动记作 `win:waveN`；Linux 合并 `aplay -l` 的 `hw:C,D` 与 `aplay -L`／PipeWire／PulseAudio 的 sink，命名出口走 `pw-play`／`paplay`。三个平台一套口径：枚举、可读名、稳定 id、热插拔重扫、打不开明确报错。
- 本机输出与终端同权管理：枚举到的输出带着系统上报的名字进入音频设备表，和终端 DAC 一样支持激活与改名；服务端本机一律解码成 PCM，因此不提供 DSD 输出列。插拔后下一次状态读取即重扫，设备消失后行与标签保留但标记为不可用，显式选择时报新错误码 `local_device_unavailable`（三语词条已补）。没有选择输出时仍走系统默认，行为与旧版一致；旧的 `local::default` 偏好不会被静默改写，按「设备不可用／需重选」处理。
- 安卓终端补上同一标准：Kotlin 用 `AudioManager.getDevices(GET_DEVICES_OUTPUTS)` 枚举输出、`AudioDeviceCallback` 上报热插拔，设备号形如 `and:<id>`；AAudio 经 `AAudioStreamBuilder_setDeviceId` 路由到所选输出，符号用 `dlsym` 取得以保持 API 26 底线，Android 9 以下回落默认输出并记日志。
- 安装链路补齐：安装入口从侧栏整体搬进一次性弹窗，长段说明删干净。首次打开页面时在播放条上方浮出一行操作路径（iPhone/iPad：「分享 → 添加到主屏幕」；安卓：「⋮ → 安装应用」；其余：「浏览器菜单 → 添加到主屏幕」），带关闭按钮、Esc 也能关，关一次写进 `localStorage`（`zephyr.pwa.installHint`）后不再自动弹；已处于 standalone、或浏览器没有 Service Worker（含以 `file:` 打开）时完全不弹。HTTPS 且浏览器给出 `beforeinstallprompt` 时，那一行本身就是安装按钮。
- 文案精简：离线提示压成一句「离线不可用，需连接服务器」，「网络可用；播放控制仍需连接服务器」整句删除，缓存准备失败压成「离线不可用，重新加载可重试」；manifest 图标补 `any maskable` 用途，`index.html` 补 `apple-mobile-web-app-title`。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 由 v29 升到 v31。
- 网络播放输出统一走「播放设备」这一道闸门：UPnP / DLNA 渲染器与 AirPlay 音箱（AirPlay 仅 Linux 服务端）由发现循环搜索到就登记进列表，但**默认未启用**；旧版的「批准」按钮和并行的批准列表取消，批准与启用原是同一决定的两次表达。服务端在每条推送入口（DLNA/AirPlay 的播放与队列、快捷播放与自动播放、旧接口兼容路径）先读 `node_devices.enabled`，未启用直接返回 `device_not_activated` 并指名设备，既不建立端点、也不启动 sidecar、更不发一帧音频。启用状态按稳定标识存库（DLNA 认 UDN，AirPlay 认设备标识/MAC），换 IP、重新发现、服务重启都不丢，不应答只标「离线」而不自动删行；播放途中关掉开关会立即停止该设备播放并释放端点（DLNA 真发一次 `Stop`，AirPlay 结束 sidecar）并记入操作日志。从旧版升级时做一次性的映射，已批准的设备变成已启用，不会升级完集体失效。播放目标选择器只列已启用且在线的设备，`GET /api/v1/devices/network` 一次给出两类设备与「已发现但不可驱动」的候选。
- AirPlay 输出（仅 Linux 服务端）：服务端新增一条与 DLNA 并列的网络输出路径——把 S16LE 裸 PCM 灌进 `cliairplay` 子进程的标准输入，播放控制走命名管道，RAOP / AirPlay 2 的握手、加密与时序由上游完成。音箱发现复用 ZAT 的 mDNS / DNS-SD 栈，同时浏览 `_raop._tcp` 与 `_airplay._tcp`，默认每 3 分钟做一次、每次 2 秒；候选音箱 9 分钟不应答才离开列表，手动「忽略」记 24 天，与 DLNA 同一套习惯。本版固定 44100／16／立体声，一台音箱一个进程、一次只推一台，多房间留后续版本。需要配对的 AirPlay 2 音箱走屏上 PIN 配对，有密码的经典 RAOP 填密码框；配对凭据与接收端密码不回传客户端、不写日志、不进错误文案。发布包与容器镜像自带固定版本的 `cliairplay`（0.5.24），构建期与安装期各按上游 SHA-256 校验一次，自备二进制用 `HIFIHUB_CLIAIRPLAY` 指定。平台限制来自上游本身：cliairplay 只发布 Linux 二进制，所以 Windows 服务端的 AirPlay 区块只显示原因、不出现可点的开关。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.94。
- 升级建议：从 0.93 换二进制即可，数据库结构与曲库索引、播放授权文件都不需要迁移；服务端本机的输出选择记在 `server_state` 的新键里，未选择时仍走系统默认。Linux 本机出声仍需要机器上有 `aplay`／`pw-play`／`paplay` 之一，且服务端运行账户能访问音频设备（部署侧可用 systemd `SupplementaryGroups=audio`）。详见 [CHANGELOG.md](CHANGELOG.md) 的「推荐与升级注意事项」。

## 当前能力与边界

| 领域 | 已实现能力与限制 |
|---|---|
| 音乐源 | 服务端本地绝对路径、SMB/NAS；Windows 通过系统 SMB/UNC 会话连接，Linux 使用 CIFS 后端，也可添加预挂载目录 |
| 源生命周期 | 同一实际来源复用已有源；默认增量扫描，按文件大小与修改时间跳过未变化文件；可完全重新扫描；归档保留索引与来源身份，不删除原始音乐 |
| 曲库 | 艺术家、专辑、曲目、流派、年份、作曲家、文件夹浏览；搜索、排序、分页、收藏、播放列表、历史与聆听统计 |
| 播放 | ZAT 推流、服务端本机输出（Windows 经 WinMM，Linux 经 aplay/pw-play/paplay）与网络输出（UPnP / DLNA 渲染器，AirPlay 音箱仅 Linux 服务端）；每播放设备独立队列与模式（空闲设备入队即播）、暂停/恢复/停止、定位、音量、16 段 EQ/PEQ 与定时关闭；远程终端支持 DSD PCM/DoP，本机 PCM 输出不支持 MQA/DoP 位完美直通 |
| 管理员 | 单管理员、会话 Cookie 与姓名/称呼；本机 localhost 自动获得可信会话，远程管理仍需显式登录；不是多用户账号系统或角色切换，敏感接口在服务端再次校验 |
| 首次使用 | 可跳过的欢迎页与三步引导；称呼和进度持久化；跳过不会创建密码、自动安装终端或绕过权限 |
| 终端管理 | 一次性注册令牌、SSH 自动安装（主机指纹确认）、在线状态、逐终端授权、DAC 与播放保护配置、Linux 软件安装及系统维护 |
| 软件与授权 | 签名制品、BOM 期望态、任务与灰度下发、审计；应用目录区分公开应用与自备上传；服务端内置 3 个终端席位，可导入离线签名许可证扩容 |
| 智能体接入 | `hifihub-player` MCP 插件复用服务端管理 API，提供曲库检索、队列与播放控制、每设备均衡；本机自动取得管理会话，远程部署需自带会话 Cookie；不绕过席位授权与播放门控 |
| 备份与维护 | 音乐数据导出/恢复、封面容量/缺失/孤立统计与清理；曲库导出只含封面元数据，封面文件须随整个数据目录备份；导出不是包含密码、节点身份和原音频的整机备份 |

这些是源码能力说明，不是全部平台的验收结论。0.94 沿用 CI 自动验证流程（含 Windows 实机任务与音频构建测试），本机生产环境亦持续验证；仍不承诺全部音频格式、任意 DAC、所有 NAS 或多房间同步均已验证。

### 音频版本怎么选

- **管理版服务端**：纯 Go 构建可解码 FLAC（16/24/32-bit）与受支持的整数 PCM WAV；Linux CGO 音频版继续使用 libFLAC。MQA / MQA-CD 可识别并位完美直通至 DAC（不重采样、锁定软件音量），展开由 DAC 完成；DSD 默认转换为 PCM，按播放设备显式选择 DoP 后才位完美直通；不支持 DoP 时使用 ffmpeg PCM 回退；原生 DSD 传输待后续版本。
- **服务端本机音频**：枚举本机真实输出（`win:<guid>`／`hw:C,D`／PipeWire·Pulse sink），选哪台走哪台，不占终端席位；未选择时走系统默认设备。Windows 经 WinMM，Linux 把 S16LE 裸 PCM 交给 `aplay`／`pw-play`／`paplay`；两者都支持 S16LE、既有采样率与最多双声道，其他 PCM/DSD 由 ffmpeg 转换；不支持 MQA/DoP 位完美直通。Linux 侧需要机器上装有上述任一命令且运行账户在 `audio` 组里。
- **AirPlay 输出**：只有 Linux 服务端能当 AirPlay 发送端，因为上游 `cliairplay` 只发布 Linux 二进制。服务端把解码后的 S16LE PCM（44.1 kHz／立体声，DSD 与更高码率先转成 PCM）灌进 cliairplay 子进程，RAOP 与 AirPlay 2 的会话由上游建立；音箱是被推的一方，不会反向连服务端，因此不需要额外开放监听端口，前提是服务端与音箱在同一可达网段、mDNS 组播能通。一台音箱一个进程、一次只推一台，多房间留后续版本；未装或校验不过 cliairplay 时，这一条路径显示原因并停用，其他播放不受影响。
- **管理版 Linux 终端**：没有 ALSA 播放后端，用于管理与下发，不具备 ZAT 实际出声能力。真实播放须换装音频版终端。
- **音频版 Linux 终端**：CGO + ALSA；输出能否保持原采样率/位深取决于 DAC、设备选择和音量等设置，不作无条件“比特完美”保证。
- **Linux 终端支持矩阵**：首批正式支持 Ubuntu 22.04/24.04、Debian 12、Raspberry Pi OS Bookworm；`ID_LIKE` 指向 Debian/Ubuntu 的同源衍生版（如 Armbian）在警告后安装。管理包与音频包均提供 amd64、arm64、armhf；Raspberry Pi OS 不支持 amd64。有声卡的终端优先安装音频包。安装脚本与终端控制台都会给出兼容性检测结果。
- **Android**：AAudio 优先请求独占模式，失败时可回退共享模式；实际效果取决于设备和系统音频路径。
- `ffmpeg` 是安装期依赖：Linux 安装脚本检测缺失时自动安装（容器镜像已内置），Windows 启动脚本检测缺失时给出 `winget install Gyan.FFmpeg` 命令，ZIP 仍不捆绑外部工具；自备二进制可用 `HIFIHUB_FFMPEG` 指定。`ffprobe`、GPG 仍按功能自选，用途与当前解码限制见 [INSTALL.md](INSTALL.md)；不要假定安装外部工具便自动扩展所有播放能力。

## 获取 0.94

从[现有项目 Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases)选择 `v0.94`。包名与用途如下，下载后核对发布校验和；此表不表示资产已经上传。

| 用途 | 发布资产 |
|---|---|
| Linux 多架构服务端管理包 | `Zephyr-HiFi-Kit-server-0.94.tar.gz` |
| Linux 服务端音频包 | `Zephyr-HiFi-Kit-server-0.94-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.94-audio-arm64.tar.gz` |
| Windows amd64 服务端 | `Zephyr-HiFi-Kit-server-0.94-windows-amd64.zip` |
| Windows amd64 服务端安装程序（可选，按当前用户安装） | `Zephyr-HiFi-Kit-server-0.94-windows-amd64-setup.exe` |
| Linux 终端管理 deb | `Zephyr-HiFi-Kit-terminal-0.94-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.94-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.94-linux-armhf.deb` |
| Linux 终端管理合集 | `Zephyr-HiFi-Kit-terminal-0.94-linux.tar.gz` |
| Linux 音频终端包 | `Zephyr-HiFi-Kit-terminal-0.94-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.94-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.94-audio-armhf.tar.gz` |
| Android 终端 | `Zephyr-HiFi-Kit-terminal-0.94.apk` |
| 智能体插件（MCP） | `Zephyr-HiFi-Kit-mcp-plugin-0.94-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| 容器镜像 | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.94` |

对外名称统一为 Zephyr HiFi Kit，**内部 `hifihub` 的服务名、目录、环境变量和 API 保持兼容**。终端 deb 的内部 `Package` 仍为 `hifihub-agent`，`/dl/` 管理包使用 `hifihub-agent_0.94_<arch>.deb`，音频包使用 `hifihub-agent_0.94_<arch>_audio.deb`，不要仅为改名迁移现有配置。

智能体插件与服务端同版本分发：解压对应平台的 `Zephyr-HiFi-Kit-mcp-plugin-0.94-<平台>.zip`，把其中的 `hifihub-player` 目录放入智能体的插件目录；包内 `.mcp.json` 已按平台指向 `bin/hifihub-mcp`。默认连接本机 `http://127.0.0.1:8080` 并自动取得管理会话，远程部署需自行设置 `HIFIHUB_BASE_URL` 与 `HIFIHUB_SESSION_COOKIE`。详见[插件说明](plugins/hifihub-player/README.md)。

## 快速开始

### Windows 服务端

解压 ZIP，在 PowerShell 中进入解压后的同名目录：

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.94-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.94-windows-amd64
.\start.ps1
```

打开 `http://localhost:8080/`。脚本默认 HTTP `127.0.0.1:8080`、ZAT `0.0.0.0:7800`，数据放在 `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data`。迁移时在启动前用 `HIFIHUB_DATA_DIR` 指回原数据目录。脚本默认关闭服务端自更新、自动安装更新与终端版本收敛。需要直接出声时，在侧栏「播放设备」页选择“服务端本机音频”，详见 [INSTALL.md](INSTALL.md) 2.6。

若 PowerShell 执行策略限制脚本，不要全局关闭执行策略；[安装指南](INSTALL.md)提供手动设置环境变量并直接运行 EXE 的等价方法。LAN 访问须明确配置 `HIFIHUB_LISTEN`、仅向可信 LAN 开放防火墙，并考虑 TLS/反代限制。

同版本另有 `Zephyr-HiFi-Kit-server-0.94-windows-amd64-setup.exe`：装的就是上面这个 ZIP 的目录内容，按当前用户放到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，给开始菜单入口和可选的登录自启，不注册 Windows 服务、不改防火墙与执行策略，卸载只删程序目录并保留数据目录。详见 [安装指南](INSTALL.md) 2.10。

### Linux 服务端

在可信网络环境安装；默认 Linux 模板监听 `0.0.0.0:8080`，应先限制网络入口。

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.94.tar.gz
cd Zephyr-HiFi-Kit-server-0.94/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

需要服务端原生 FLAC 解码时改用匹配架构的音频包，并安装匹配的 libFLAC 运行库。无桌面的 Linux 机器可使用 SSH 本地端口转发，在浏览器通过 localhost 完成首次设置；详见安装指南。

### 欢迎页与三步引导

1. **管理员与安全**：在任何能打开控制台的设备上创建管理员（远程浏览器须走 HTTPS），填写 1–40 字符的姓名/称呼及至少 12 字符的密码。称呼用于首页问候，不是新登录账号；已有管理员在本机 localhost 使用时自动登录，远程使用仍需输入密码。
2. **添加音乐源**：在“设置 → 音乐文件夹”添加本地目录或 NAS 共享，启用/挂载、检测连接并扫描；也可稍后配置。
3. **连接播放终端**：在音频设备签发一次性令牌，在目标设备上手动安装，确认上线并授权，然后选择音频输出。

欢迎页可选“跳过，我自己配置”，之后从“设置 → 管理员与偏好”继续。跳过只是隐藏引导，不代表完成配置；“开始聆听”结束引导并返回主页，不会自动播放。已有管理员的旧实例不会被强制重设密码或重走引导。

**初始化与登录同级**：首次创建管理员不再要求坐在服务端机器前，任何能打开控制台的设备都能完成；凭据一旦存在，该入口即永久关闭（重启后同样拒绝），并按来源地址与总量限流（15 分钟窗口内每地址 10 次、总量 30 次，超出返回 429）。管理员登录接受安全上下文（服务端识别的 TLS 或严格的回环直连），并在 `HIFIHUB_ADMIN_ALLOW_HTTP=true`（默认值）下同时允许来自私网/局域网地址的明文 HTTP 管理请求；公网或非私网来源仍要求 HTTPS 或服务端本机连接，把该开关设为 `false` 即可关闭明文管理。明文管理、播放配对与强制跳转三项都是运行时开关，可在“播放设备 → 设备列表 → 遥控设备列表 → 服务端访问方式”里直接改，改动持久保存并即刻生效，环境变量只是首次启动的默认值（详见 INSTALL.md 3.3）。局域网本身免密：`HIFIHUB_LAN_ADMIN=true`（默认值）下，来自服务端本机或私网地址的请求直接以管理员身份进入，不再要求输入密码；设为 `false` 则每台设备都要密码（服务端本机浏览器仍会自动取得会话）。这里的依据是连接的真实来源地址——只有该地址本身位于本机或内网时，代理写的 `X-Forwarded-For` 才会被采用，公网连接伪造内网地址拿不到任何权限，它只可能把一条连接判成外部。仅添加 `X-Forwarded-Proto` 的 TLS 反代不会获得信任。同源、CSRF、JSON 与跨站检查在内网来源上一律照旧。共享网络上的明文登录会把密码与会话 Cookie 暴露在链路中，请据此选择网络范围。实际部署边界见 [INSTALL.md](INSTALL.md)。

### 连接终端

先以管理员身份打开“音频设备 → 添加终端”，获取一次性注册令牌与安装命令。使用终端能访问的服务端 LAN 地址，不能照搬 localhost。Linux 安装脚本自动选择架构；Android 安装 APK 后填写地址、6–8 位数字验证码和可选别名。注册、上线、授权是三个不同状态，内置 3 席也需要逐台授权。

音频设备会显示每台终端的当前版本、服务端目标版本和构建类型（音频版/管理版），可单台或批量直接升级 Agent。升级会校验 SHA256，播放中的终端等待空闲，服务端按构建类型选择安装包，不会把音频终端换成管理版；音频包导入方法见 INSTALL.md 6.3。

Windows 包内 `dist/` 是管理版终端分发集。要实际出声，按 [INSTALL.md](INSTALL.md)替换为同版本、匹配架构的音频分发集（脚本、deb、`SHA256SUMS` 一起更新），再安装音频终端；不应只打开自动收敛开关。

## 升级与安全

- **从 0.4.3 升到 0.94 必须手动安装一次**：旧自动更新器硬编码旧包名，不能靠新版本修复旧进程的资产选择。
- Windows 使用“停止进程 → 完整备份数据和配置 → 替换程序/分发集 → 保留原数据目录启动”的手动升级方式，不承诺自更新。容器通过更换镜像并保留数据卷升级。
- Linux 自升级与终端版本收敛受启用状态、发布资产、校验、运行权限和播放保护约束，不保证所有安装环境无操作自动升级。
- 生产保持 `HIFIHUB_SIGNATURE_MODE=enforce`；需要签名校验时安装 GPG 并导入可信公钥。私钥留在离线/受控签名端；发布包不包含私钥、密码或私人曲库。用户自备的本地包无需自行签名：缺少 detached 签名时由服务端本机密钥代签并验签后入库，可用 `HIFIHUB_SIGNING_KEY` 固定签发密钥。
- 内置管理员不是所有 API 的统一网络访问屏障；仍须限制网络入口，不能把 HTTP、ZAT 或终端本地控制台直接暴露公网。

## 开发与源码

`cmd/hifihub-server/` 为服务端入口；`internal/` 包含 API、曲库、解码、管理与内嵌控制台；`agent/` 为终端独立 Go 模块；`zat/` 为共享传输协议；`packaging/` 与 `scripts/` 提供部署和构建脚本。`prototype/` 是原型，不应作为已实现功能的依据。

使用满足 `go.mod` 的 Go 工具链（当前声明 `go 1.27.4`）。在仓库根目录运行：

```sh
VERSION=0.94 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux 音频构建另需 CGO、libFLAC、ALSA 开发库；Android 需 SDK/NDK 与 Gradle，详见 [INSTALL.md](INSTALL.md)。以上为复现命令，不代表本次文档更新已运行这些测试。

[官网](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明](THIRD_PARTY_NOTICES.md)
