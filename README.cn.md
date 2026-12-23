# Zephyr HiFi Kit · 和风HiFi音乐播放套件

**版本 1.10 · 发布标签 `v1.10`**

[语言入口](README.md) · [繁體中文](README.zh-Hant.md) · [English](README.en.md) · [安装与部署](INSTALL.md) · [版本更新](CHANGELOG.md)

Zephyr HiFi Kit 把音乐文件、曲库和本地或网络播放设备连接起来：服务端读取本地目录或 NAS 共享，通过内嵌 Web 控制台浏览音乐、管理播放队列，支持 Windows 与 Linux 的服务端本机默认输出，并经 ZAT（Zephyr Audio Transport）向终端推送音频。同时保留终端注册、软件下发、授权与维护功能。

服务端支持 Linux amd64/arm64 和 Windows amd64；Linux 播放终端使用 ALSA 音频版，Android 终端使用 AAudio。**Linux 与 Windows 服务端都能通过系统默认输出直接播放，也可推流到远程终端；Windows 侧不是自动注册的系统服务。**

## 1.10 更新要点

1.10 是 1.09 之后的服务端自升级链路修复批次，并合入本批曲库计数口径与扫描排除改动：

- 加固安装下的自升级改走 **root 置换助手**：标准安装把服务端跑在非 root 的 `hifihub-server` 账户上，单元带 `ProtectSystem=strict` 与 `NoNewPrivileges=true`，`/usr` 在服务自己的命名空间里是只读挂载，而 `/usr/bin/hifihub-server` 属 root——点「升级」报的「置换二进制失败：open /usr/bin/hifihub-server.new: read-only file system」正是这一层，`systemctl restart` 同样被 polkit 挡下，此前只有 root 在 shell 里手工 `install` 才写得动。升级器不再做必然失败的写入：置换前先探测目标目录的可写性，只读时直接把已校验的发布包交给 root 侧助手。
- 交接链路：服务端把包暂存到 `<DataDir>/update` 并原子写下 `pending.upgrade`（版本、架构、包与二进制的 sha256、目标路径），`hifihub-apply-update.path` 以 systemd `PathExists=` 触发 `/usr/local/libexec/hifihub-apply-update` 以 root 运行，由它复核更新源发布的 `SHA256SUMS`、重跑包内 `sha256sum --check --strict`、原子替换二进制（旧版本留档为 `hifihub-server.prev`）并重启单元，结果经 `apply.result` 或 `pending.upgrade.rejected` 回传控制台；助手拒绝时原因原样呈现，等待超时则请求留在原地由稍后上线的助手取走。服务的沙箱、运行账户与 `/usr` 只读一概不放宽，也不新增 polkit 授权。
- 安装与卸载：`install.sh` 随服务端一并装好助手三件套（`.path` / `.service` / libexec 脚本）并启用单元，`uninstall.sh` 停用并删除；暂存目录落在 systemd 私有 `/tmp` 会被识破并要求改到数据目录，新增 `HIFIHUB_UPDATE_STAGE_DIR` 供自定义。
- 测试与门禁：`internal/update/self_hardened_test.go` 覆盖接受、拒绝、超时、无助手四条路径与请求字段、私有 `/tmp` 守卫，并加跨层门禁钉住 Go 侧与 shell 侧共享的标记文件名、请求字段名和两段版本号口径。
- 播控条与 Safari 兼容：桌面档四列网格实测要约 1262px CSS 视口才放得下（内容盒下限 960px 加侧栏偏移 276px 与右 26px），而堆叠布局原本 1020px 才生效，1021–1300px 这段（macOS Safari 窗口、横屏平板、桌面缩放超过 100%）爱心与右端簇会被 `body{overflow-x:hidden}` 裁出屏外；堆叠档现从 1300px 起，爱心与曲目摘要同行、EQ/音量簇独占一行，条高变化由 `--player-bar-height` 跟随，手机 640px 紧凑档不变。另补 Safari 缺口：4 处 `Object.hasOwn` 改 `Object.prototype.hasOwnProperty.call`、9 处 `backdrop-filter` 加 `-webkit-` 孪生行、4 处 `100dvh` 补同属性 `vh` 兜底，EQ 竖排滑杆的 `writing-mode: vertical-lr` 留待真机验证；`internal/web/safari-compat.test.cjs` 钉住堆叠档区间与前缀孪生。
- 专辑计数口径：同一张专辑在 NAS 与云端各存一份时，专辑卡片标注来源数、专辑页按来源拆行并挂来源徽标；下载器撞名后追加 `_YYYYMMDDHHMMSS` 时间戳的重复文件由新增的 `tracks.dup_of` 标记，浏览、统计、来源计数、艺术家索引、相似专辑与批量选择默认剔除，专辑页说明「另有 N 个时间戳副本未计入」并可显式展开（展开后计数与总时长仍是去重后的数字）。接口新增 `include_copies` 布尔参数（非法值 400），专辑页回 `hidden_copies`，浏览缓存键随该参数分片；盘上文件不动，清空该列即回到旧口径。
- 音乐源目录排除清单：设置页每个音乐源可填忽略目录，条目相对该源根目录，只填一个文件夹名则在任意层级生效、大小写不敏感，被排除目录的整棵子树不再建索引；绝对路径、`..`、盘符与通配符拒绝并报 `errors.ignore_dirs_invalid`。排除不等于删除——既有索引行在下次更新扫描时按「文件已消失」的同一条 `DELETE FROM tracks WHERE id=?` 清理，收藏、播放记录与歌单保留元数据快照，`track_identities` 让清空清单后重新扫描取回同一批曲目 id；清理数记在新的 `ScanResult.Ignored` 并在源卡显示「排除 N」，与 `Removed` 分列。`mounts.ignore_dirs` 走增量迁移并随库备份/还原携带。
- 测试与门禁：`internal/library/copies_test.go`、`internal/library/ignore_test.go`、`internal/library/ignore_scan_test.go`、`internal/api/library_browse_copies_test.go`、`internal/api/mount_ignore_dirs_test.go`、`internal/web/album-sources.test.cjs` 与两条跨层门禁 `internal/web/copies_contract_test.go`、`internal/web/ignore_dirs_contract_test.go` 钉住从列、扫描清理、接口字段到三语文案的完整链路。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 随升版到 v102，随 Safari 兼容与播控条改动升到 v103，再随本批专辑计数口径与目录排除清单的前端资产变化升到 v104。
- 文档与官网：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 与官网三语页面同步 1.10 要点与指针。
- 统一发布：服务端、Linux Agent、安卓核心与 APK（版本码 1010000）、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.10。

## 1.05 更新要点（历史版本）

1.05 是 1.04 之后的播放稳定性与曲库性能批次：

- DLNA 渲染器离线判定修复：存在性改按 SSDP 通告周期判定，不再沿用终端心跳口径，消除周期性误判离线与随之而来的播放失败。
- 网盘扫描首个失败透出：本轮首个音频文件读取失败的具体原因同步进入实时进度、扫描结果与服务端日志，日志每轮仅记一条，后续失败只计数不刷屏。
- 读取失败率熔断与定时退避：网盘扫描观察满 50 个读取样本且失败占比不低于 90% 即中止本轮，保留已入索引曲目、挂载保持可用；触发熔断的源定时扫描以 1 小时起指数退避、封顶 12 小时，一轮走通即清零，手动更新扫描不受影响。
- 文件夹浏览持久快照：无筛选的 folders 目录页按查询与曲库代号缓存进 browse_cache 表，冷请求不再每次全库扫描（约 2 秒），同参并发合并为一次计算；代号持久化跨重启保留，扫描、音乐源编辑与播放历史写入即整批失效。
- 播放控制台徽标精简：信息行移除终端缓冲上方的连接状态、输出码率与播放/暂停徽标，删除随之无引用的三语词条。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 随本批升到 v83。
- 文档与官网：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 与官网三语页面同步 1.05 要点与指针。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.05。

## 1.04 更新要点（历史版本）

1.04 是 1.03 之后的转换透明化、跳转状态、随机队列与播放控制台批次：

- ALSA 回落披露：终端直出（hw）打开失败回落 plug 时不再静默转换——SETUP 应答以机器可读的 `alsa_plug_fallback` 前缀上报回落设备与原因，服务端状态投影 `output_fallback`，控制台播放条与播放详情显示「回落输出」徽标，三语说明点名实际设备并讲清采样格式由 ALSA plug 层转换、非硬件位完美直通；停播或切换设备即清除。
- 软音量抖动与真实缓冲：S16 软音量在位完美播放之外叠加 TPDF 抖动，消除小音量渐弱的量化失真与细节丢失；SETUP 应答上报终端真实缓冲帧数（无上报的旧终端回落 4096），控制台剩余缓冲显示终端自身数值。
- 跳转中间态：seek 打断转码链后、首帧写入终端前，播放状态上报 `seeking`，控制台在播放中显示「正在跳转…」警示徽标，暂停态不显示，DTS 等重开耗时数秒时进度不再看似冻结。
- 安卓终端说明：位完美（MQA/DoP）播放中音量滑杆禁用时补三语提示，说明音量锁定为 100% 的原因。
- 退出随机恢复顺序队列：进入随机前保存原本的线性顺序（`sequence_order`），退出随机时按当前曲目位置恢复顺序队列；随机模式下的编辑与入队也会同步维护该顺序。
- 实时频谱背景：播放控制台频响背景改由正在播放曲目的实时频谱驱动；服务端提供 24 段对数频段数据，控制台轮询更新，空闲或暂停时回落到静态中性曲线。
- 移除重新随机按钮：播放控制台移除「重新随机」按钮、对应动作与三语词条，以及 `POST /nodes/{id}/queue/mode` 的 `reshuffle` 参数和 `reshuffle_not_supported` 错误；随机模式下入队新曲仍会自动重洗。
- 时长统一时钟格式：播放控制台队列总时长与播放进度、曲目时长统一为补零时钟格式（不足 1 小时 `mm:ss`，达到 1 小时 `hh:mm:ss`），删除 `queueDurationHours`/`queueDurationMinutes` 文案。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 随本批升到 v82。
- 文档与官网：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 与官网三语页面同步 1.04 要点与指针。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.04。

## 1.03 更新要点（历史版本）

1.03 是 1.02 之后的终端升级与播放稳定性修复批次：

- 非 Debian 终端 tar.gz 自升级：Agent 心跳上报 `upgrade_format`（有 dpkg 为 `deb`，仅有 systemd 为 `tar.gz`），服务端按格式与构建类型下发管理版或音频版 `hifihub-agent_<版本>_linux_<架构>[_audio].tar.gz`；终端校验 SHA256 后安全解压（拒绝绝对路径、`..` 与符号链接），原子替换 `/usr/local/bin/hifihub-agent` 并可更新 systemd 单元，重启失败时尝试恢复原文件。缺少 `systemctl` 时明确报错；旧版 1.02 非 Debian 终端首次需用新版安装脚本手动升级一次。
- 切歌无声修复：终端在 EOF 后复用 gapless 输出 handle 前先重新激活输出（ALSA `snd_pcm_prepare`、AAudio `requestStart`、USB 重启 pump），无法复用时完整重开；其他写入失败重建播放器并重试当前 chunk，仍失败则以非致命 underrun 上报并释放句柄，不再出现服务端显示播放中但终端无声。
- 播放延迟统计修复：`stageHist.quantile` 的 overflow 分桶索引越界 panic 修复，并补回归测试。
- 设备与播放控制台：设备列表把本机音频置顶并折叠播放设备；播放控制台新增频响背景，剩余缓冲显示改用终端自身缓冲数值。
- 随机队列：随机模式下入队新曲目时重新洗牌队列，并保持当前（或自动播放的新）曲目锚定首位、游标归零。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 升到 v78。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.03。

## 1.02 更新要点（历史版本）

1.02 是 1.01 之后的 Safari 兼容、三语文案与终端控制台收敛批次：

- 官网旧版 Safari 兼容：修复 `AudioContext.resume` 返回 undefined 导致的 TypeError 与 `.rv` 渐进显示内容被隐藏问题；补齐三语 404 页面、语言跳转、WebAudio 渐进修复与启动 watchdog。
- 语言审计回归修复：Web 字典、i18n、预渲染页面、Android strings 与 `PlaybackMediaSession` 三语补齐，Go 错误文本改为英文（26 个文件）。
- 终端控制台收敛：Linux 终端控制台精简为只读播放并补充整页三语；Android 终端控制台补齐 zh-CN、zh-TW 与 en。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 升到 v76。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.02。

## 1.01 更新要点（历史版本）

1.01 是 1.0 之后的设置页打磨与随机队列交互批次：前四条是本版新增，其余条目为 1.0/0.99/0.98/0.97/0.96 引入、本版本全盘保留的内容。

- 设置页继续打磨：音乐源行操作收进「更多…」菜单，封面在线补全增加本轮进度条与「已处理 / 总数 / 已解决 / 待重试」摘要并在补全进行中轮询刷新；维护、备份与恢复、数据清理与歌词清理拆分为各自独立的忙碌态并显示对应处理中文案；连接信息卡并入「关于我们」，授权信息分区只保留密钥管理；三语词条与设置页测试同步更新。
- 随机队列拖动与重新随机：随机播放中的队列允许直接拖动调整顺序，单条移动与整表改写都保持 shuffle 模式并按新顺序播放；播放控制台新增「重新随机」按钮，调用 `POST /nodes/{id}/queue/mode` 带 `reshuffle:true`，当前曲锚定首位后重新 Fisher-Yates 并置 `position=0`，普通模式请求仍保持幂等；安卓控制台队列行标注「随机播放中」，Linux 终端本地控制台显示播放模式并在随机/列表循环下允许上一首/下一首边界环绕。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 升到 v74——两条分支都把缓存从 v73 升到 v74，合流后统一为 v74。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 1.01。

- 断线自动续播（T12 阶段二）：终端短暂断线（30 秒窗口内）后回线，服务端按断点位置（pts 换算毫秒）自动续播当前曲目，agent 断线期间保持 PCM 缓冲驻留；断线期间队列有任何变动（跳转/重排/清空）则放弃续播并向已回线终端补发 STOP 释放声卡；不可回跳的转码链自动回落到整曲重放。
- 轨间衔接优化（T10 阶段一）：STOP 帧携带可选 advance 提示，EOF 自动切曲随带该提示；agent 在 5 秒窗口内同设备同格式曲目复用已持有的输出 handle，缩短连续曲目间的空档，超时或格式变化回落到关闭-重开。
- 设备拔出降级链（T13）：ZAT 协议新增机器可读的 `device_gone` 错误码，Linux/Android/Windows 三平台把输出设备消失按非致命上报；服务端按「节点默认 → 终端 default → 按 sort 扫其它已激活输出 → 全不可用则清续播标记、停播并给出点名原因的提示」降级；Windows 因 waveOut 无回调走 2 秒轮询 + errno 双路径幂等检测。
- 播放历史钉选与队列单项操作（T18）：「最近听过」新增服务端持久 `recent_pins` 短路表（按 kind 键控，专辑/艺人日后可直接加入），列表 pin 优先返回，`POST /api/v1/history/pin` 暴露在 play 层；控制台历史行新增 pin 按钮、点击不重排 DOM；队列新增单项移除/移动端点，播放器面板可直接对单条操作。
- UE/UI 第二波次 · 接入链与手机基本盘：连接信息卡集中展示控制台地址；配对码可打印、扫码即消费；mDNS 主机名转正并钉进证书；文档把手机引导到 `.local` 控制台入口；抽屉与播放器模态接入浏览器历史栈、新增防抖断线横幅与队列添加重试态；触控尺寸与输入防放大扩展到 980px；壳层快照 stale-while-revalidate 与预压缩资产缓存；播放器改读队列快照与曲库分页窗口；总览页可一键续播上次播放上下文。
- UE/UI 第二波次 · 终端健康与可观测：各后端输出欠载计数随 STATUS 上报并端到端打通到控制台徽标与端点缓冲水位 meter；起播按四个里程碑逐终端打点直方图；心跳采样写入有界终端指标环表并在终端详情抽屉展示 7 天资源趋势图；`agent-logs` 一键远程取终端最近日志（密钥脱敏）并配控制台日志抽屉。
- UE/UI 第二波次 · 水位闭环、换址与升级切面：缓冲状态分级上报并按分级闭合 pacing，播放器水位由端到端投影驱动（T6）；终端对已迁移的服务端地址免重启热切换（T11）；升级失败按阶段归类并展示安卓待确认行（T23），发现扫描与 agent 回退端口可覆写，SSH 安装完成后直接指向授权门禁。
- UE/UI 第二波次 · 终端侧、远端与前端收敛：终端控制台新增本机睡眠定时与队列跳转；安卓播放通知带 MediaStyle 传输控件；zephyr-remote 获得播放列表 ls/show/play 动词与只读 DSP 面板；Linux 与安卓终端控制台新增最近历史面板（P2-4）；前端收敛为会话、许可证、/nodes、时钟的单一事实源，终端抽屉改差异重绘；队列拖拽手柄加触感并拒绝随机中的拖动，最近听过卡片长出常听列表与历史整理。
- UE/UI 第二波次 · 设置页打磨与安全：音乐源操作折进「更多」菜单，封面补全磁贴折进详情行，冗长设置文案折成一句话结论；终端本地控制台新增 `HIFIHUB_AGENT_LOCAL_READONLY_AUTH` 开关（默认关）把只读请求置于鉴权之后；文档补 Windows 房间定位与远程访问指引。
- i18n 死键审计门禁（S6）：新增零依赖脚本 `scripts/i18n-deadkeys.cjs`（锚点 + 括号配平 + `vm` 静态求值，685 文件语料），挂在 CI 前端套件之后；死键基线归零（最后一个 `topology.intro` 已删除）。
- 线上问题修复：SSH 探测不再被目标机缺 `hostname`（exit 127）打断；百度网盘音乐源行新增「重新授权」按钮——刷新 token 并重新挂载，目录、索引与扫描设置保持不变，webdav/baidu 源的「连接测试」不再被卡住；随机模式下整专辑/歌单替换队列时按请求首曲锚定重洗，不再尾部顺接。
- 前端缓存（1.0）：`sw.js` 的 `CACHE_VERSION` 从 v64 升到 v73。
- 拓扑视图新增「网络播放设备」层：设备拓扑页在 服务器→终端→终端挂载输出 之外，把在线的网络播放设备（DLNA renderer、AirPlay 扬声器等）作为独立层展示，含启用状态与失败原因。
- 手机底部导航把投屏快捷换成播放列表，控制器底栏直达播放列表。
- 终端健康白盒化：agent 心跳增报进程级 CPU/内存（`/proc/self`）与占用 DAC 的进程名，终端卡区分「整机 / agent 自身」两组占用并直接显示 DAC 占用进程；告警新增终端离线（`node_offline`）、温度 ≥80 °C（`node_temp`）、CPU ≥90 %（`node_cpu`）三条规则，复用 ack 后 24 小时静默迟滞防噪音。
- 红外遥控音量键：`KEY_VOLUMEUP`/`KEY_VOLUMEDOWN`/`KEY_MUTE` 映射为音量步进（±5 %）与静音切换，以 ZAT snapshot 音量为单一真值，与控制台滑杆同步。
- 断线重连激进退避：断线后前 30 秒用 1s,1s,2s,2s…（封顶 5s）快速重试，短闪断秒级恢复；超窗回到原倍增序列，上限不变。
- 安全收口：已持有 SPKI pin 的终端在 TLS 探测超时/握手失败时拒绝明文回落（此前唯一的安全降级路径），原因写入快照 Detail 供控制台展示。
- 播放器显示协商出的真实输出率（`output_rate`），源率与输出率不一致时给出警示徽章与解释提示；PWA 离线冷启动修复——`ZEPHYR_CONFIG` 内联进 `index.html`、删除 `server-config.js`，离线预缓存清单不再漏文件导致断网冷启动抛错。
- 前端护栏与并发补强：新增 ACT/CHG 静态一致性测试（`data-act` 生产者×注册表双向比对，动态键显式白名单），按确证清单删除死词条键、孤儿动作与零调用函数及无调用方的 album-regroup 维护路由；alerts 双写共享序号、拓扑刷新 busy 合并、AirPlay 配对轮询在标签页隐藏时跳过。
- 前端缓存：`sw.js` 的 `CACHE_VERSION` 升到 v64（0.98 为 v61，导航线 v62、拓扑线 v63、0.99 批次 v64；1.0 已再升到 v73；1.01 再升到 v74；1.02 升到 v76）。
- 「播放设备」恢复为侧栏可展开分组：入口展开后是 拓扑 / 设备列表 / 软件包与源 三个子项，分别把播放设备页切到拓扑图、清单与软件包视图；分组默认展开、展开状态记在会话内，移动端抽屉渲染同一份列表。
- 设置改为右上角一键直达：顶栏的「管理员」下拉撤除，原位换成「设置」按钮，点击即打开设置页——管理员未解锁时仍走设置页内的解锁卡片；原下拉里的称呼编辑与锁定管理员入口在设置页内照旧可达。图标、title 与 aria-label 随三语 `core.settings` 词条调整。
- 音乐文件夹的本地目录源可就地改绝对路径：设置→音乐文件夹里，普通本地源（非 U 盘卷）的「服务端绝对目录」不再只读，直接改成正确位置即可——后端只为这一种情形放行 `target`，新路径照旧过绝对路径、目录存在性与 `allowedRoots` 校验；曲目身份是「源 ID + 相对路径」，指向同一批文件时索引与播放统计原样保留，无须删源重加，U 盘卷行仍拒绝改路径。
- SMB 源采纳系统挂载点：服务端以非特权账号运行，自建 CIFS 挂载不可行，因此 SMB 源可以填写 fstab/systemd automount 已在挂载的目录——`/proc/mounts` 里该目录确为同一 host+share 的 cifs 挂载即被采纳，`Mount()` 只校验内核条目、绝不调用 `mount.cifs`，卸载/归档/删除也不释放系统挂载；目录恰为该共享系统挂载的 local 行还能就地改标成 SMB 源（索引、统计与曲目身分全留），挂载行新增只读 `external` 栏位供前端识别。
- 随机队列落到实处：队列表里那个隐藏的 `shuffle_order` 冻结排列取消了，开随机时把「当前曲锚在首位、其余 Fisher-Yates」的结果直接写进 `playback_queue.track_ids` 并清空顺序列，界面上看到的就是实际播放顺序。上一曲/下一曲与片尾环绕因此改成 `pos±1`，旧库里仍存着冻结顺序的行在第一次读取时惰性折叠，随机态下的手动编辑保留用户的新顺序，退出随机则把随机序原样留作线性顺序。控制台去掉「随机时不许拖动」的门禁，切换模式后按接口响应重绘队列，并给出「已按随机顺序锁定队列，可拖动调整」的提示（三语词条已补）。
- 备份与维护从十张卡收成七张：「音乐分类整理」「专辑重新分组」「标签编码修复」合成一张「曲库信息修复」（补齐缺失标签 / 修复乱码标签），两张危险卡合成一张「数据清理」（全部曲目索引 / 操作日志）。专辑重新分组不再有独立入口——重新读取全部文件、补齐缺失标签与修复乱码标签都会重算所触曲目的分组，`/settings/maintenance/album-regroup` 端点仍为升级回填保留。曲库语境的「元数据」在界面与错误文案里统一改称「标签」；软件包与 APT 的 metadata 是另一回事，仍写作「元数据」。
- 危险动作先给数字：清空全部曲目索引的确认框带上当前曲数，清理孤立封面先读新增的 `GET /settings/maintenance/orphan-covers-preview` 拿记录条数与占用字节再进确认框，索引清空与封面清理都过空闲门禁（播放中返回 409 `maintenance_playback_active`）。另设十五组文案精简与 88 条死词条清理。
- `POST /settings/maintenance/text-repair` 补 confirm 契约（不兼容变更）：请求体必须带 `{"confirm":"REPAIR"}`，缺失或错值返回 400 `text_repair_confirmation_required`。仍缓存旧版控制台的浏览器点「修复乱码标签」会直接吃到这个 400 并读到对应提示，直到 service worker 取到本版。
- 百度网盘授权不再卡在弹窗：控制台是 `https://zephyr.local`、回调页是 `http://zephyr.local:18931/callback`，跨源读不到 `popup.location.href`，回调页又自行关闭，旧逻辑拿到空 code 就提示「授权未完成」并退出，token 接口从未被调用。现在轮询结束后无条件调用取码接口、`code` 允许空串，弹窗被拦也走服务端捕获路径；只有取码失败才报错，`oauth_callback_timeout` 单独映射成指明该设备需能打开 `{host}` 的提示。这一处取码单独放宽到 130 秒——服务端等回调要握满两分钟才回 504，控制台的 30 秒默认值会抢先把提示成通用超时。
- 拓扑页的服务端本机音频收成折叠列表：主机卡的输出改用终端同款的行列表，默认收起，展开状态记在本地因而刷新后仍在原位；声音确实从主机播出时强制展开且不给折叠按钮，正在播的输出不会被收进看不见的地方。
- 统一发布（1.0）：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 1.0。
- 升级建议：1.0 本批仍以换二进制与内嵌控制台为主，新增的 `recent_pins` 历史钉选表与终端指标环表由程序自动建表迁移，曲库索引、播放队列与授权文件不涉及数据搬迁；续播、轨间衔接与设备拔出降级依赖终端协议增强，服务端与终端（Linux agent、安卓 APK）建议同批升级，旧终端上这些能力自动退化为原有行为。0.99 相对 0.98 只换二进制与内嵌控制台；0.97 相对 0.96 也只是换二进制，队列的 `shuffle_order` 列由程序自动清空，转码播放与 DTS 环绕碟依赖 ffmpeg，U 盘自动挂载需要的 udev 链已在 0.96 落盘（见 [INSTALL.md](INSTALL.md)）。详见 [CHANGELOG.md](CHANGELOG.md) 的「推荐与升级注意事项」。

## 当前能力与边界

| 领域 | 已实现能力与限制 |
|---|---|
| 音乐源 | 四种挂载类型：服务端本地目录（`local`）、SMB/NAS（`smb`）、WebDAV（`webdav`）、百度网盘（`baidu`）。Windows 经系统 SMB/UNC 会话连接，Linux 用内核 `mount.cifs` 挂载，fstab/systemd 已挂载的目录会被采纳为外部源；WebDAV 凭据经 secretbox 密封、TLS 支持系统校验/指纹钉扎/显式跳过，入库前先做 Range 探测；百度网盘走 OAuth2 与服务端回调取令牌，只索引挂载目录范围内的内容，支持实时目录浏览与按需入库。U 盘插入由随包 udev 规则触发 systemd 只读挂载，曲库出现「待确认」卡片，可一键采纳或忽略 |
| 源生命周期 | 同一实际来源复用已有源；默认增量扫描，按文件大小与修改时间跳过未变化文件；可完全重新扫描；归档保留索引与来源身份，不删除原始音乐 |
| 曲库 | 艺术家、专辑、曲目、流派、年份、作曲家、文件夹浏览；搜索、排序、分页、收藏、播放列表、历史与聆听统计 |
| 音频格式 | 原生解码 FLAC（Linux 音频版走 libFLAC，其他构建走纯 Go 实现）与 16/24-bit 整数 PCM WAV；DSF/DFF 以 DoP 打包输出、立体声上限约 DSD256，更高自动转 PCM，原生 DSD 与 DST 未实现；DTS-in-WAV 环绕碟经 ffmpeg 降混立体声并做整数值限幅（需系统装有 ffmpeg）；外挂 `.cue`（UTF-8/UTF-16 编码识别、多 `FILE` 块、CD 帧索引）把整轨 WAV/FLAC 镜像切成虚拟分轨，原生解码与 ffmpeg 转换都带样本窗口。MP3/AAC/ALAC/OGG/OPUS 只编目与识别编码、服务端不解码播放，唯一例外是 DLNA 渲染器声明支持时原文件直透、由设备自解码；网盘来源不放行 CUE 分轨与 DSD/MQA 直通 |
| 位完美与 MQA | MQA / MQA-CD 只做识别与位完美直通，展开交给支持 MQA 的 DAC，服务端不含 MQA 解码实现；需终端上报 MQA 能力并走 `hw:` 输出，期间软件音量锁定、DSP 旁通。DSD 的 DoP 输出同样只适用于远程音频终端且需在该设备手动开启（默认转 PCM）。服务端本机出声只有 PCM 通路 |
| 播放 | ZAT 推流、服务端本机输出（Windows 经 WinMM，Linux 经 aplay/pw-play/paplay）与网络输出（UPnP / DLNA 渲染器，AirPlay 音箱仅 Linux 服务端）；每台播放设备独立队列与 4 种播放模式（顺序 / 循环全部 / 单曲循环 / 随机，空闲设备入队即播）、暂停/恢复/停止、定位、音量与定时关闭；每设备独立均衡（16 段 graphic EQ + ≤8 段 RBJ PEQ + 前级增益 + 软限幅）在服务端 PCM 通路内生效；采样率按终端能力协商，只下调到不超过源率的最高档，不悄悄升采样 |
| 播放协议 | 自研 ZAT：首 4 字节嗅探 TLS/ZAT1 与版本、TLS 1.3、明文策略 auto/off/require、注册下发 SPKI pin 且已钉扎的终端拒绝明文回落、断线 30 秒内重连续播、转移播放同步握手。DLNA：服务端作为控制点驱动局域网渲染器（M-SEARCH 发现 → GetProtocolInfo 取能力 → SetAVTransportURI 拉流），渲染器声明支持的格式原文件直透。AirPlay：经 `cliairplay` 子进程推流，RAOP 与 AirPlay 2 双识别、支持 HomeKit PIN 配对与设密码的音箱，固定 44.1 kHz/16-bit 立体声、一台一进程、一次只推一台。对外没有可直连播放的 HTTP 音频流端点 |
| 管理员 | 单管理员、会话 Cookie 与姓名/称呼；本机 localhost 自动获得可信会话，远程管理仍需显式登录；不是多用户账号系统或角色切换，敏感接口在服务端再次校验 |
| 首次使用 | 可跳过的欢迎页与三步引导；称呼和进度持久化；跳过不会创建密码、自动安装终端或绕过权限 |
| 终端管理 | 一次性注册令牌、SSH 自动安装（主机指纹确认）、在线状态、逐终端授权、DAC 与播放保护配置、Linux 软件安装及系统维护 |
| 软件与授权 | 签名制品、BOM 期望态、任务与灰度下发、审计；应用目录区分公开应用与自备上传；服务端内置 3 个终端席位，可导入离线签名许可证扩容 |
| 界面语言 | 简体中文、繁体中文与英文三语：Web 控制台、Linux 终端本地控制台、Android 终端与官网都随语言切换；服务端只回语义化错误码、由前端词条表本地化，缺译与死键由 CI 门禁校验；PWA 离线壳层带快照与回滚，并遵循 `prefers-reduced-motion` |
| 性能与工程 | 存储层只读连接池让浏览与播放热读不再排队在单一写连接之后；浏览缓存按曲库代际失效，配持久快照与同参并发合并；响应统一弱 ETag 与 gzip；封面按内容哈希存储并移出 SQLite；扫描支持增量、定时与 fsnotify 触发，读取失败率熔断后按 1 小时起指数退避、封顶 12 小时；播放请求装填即返回、握手与旧流收尾转入后台；播放门控把维护与下发任务排进空闲窗口；终端灰度发布按 ring 收敛，配 rollouts / BOM 回退与自定义 apt 源 |
| 智能体接入 | `hifihub-player` MCP 插件复用服务端管理 API，提供曲库检索、队列与播放控制、每设备均衡；本机自动取得管理会话，远程部署需自带会话 Cookie；不绕过席位授权与播放门控 |
| 备份与维护 | 音乐数据导出/恢复、封面容量/缺失/孤立统计与清理；曲库导出只含封面元数据，封面文件须随整个数据目录备份；导出不是包含密码、节点身份和原音频的整机备份 |

这些是源码能力说明，不是全部平台的验收结论。1.10 沿用 CI 自动验证流程（含 Windows 实机任务与音频构建测试），本机生产环境亦持续验证；仍不承诺全部音频格式、任意 DAC 与所有 NAS 均已验证。同一份曲库可在多台设备独立收听，但服务端不做跨终端时钟同步，因此不能按「同步多房间」系统验收。

### 音频版本怎么选

- **管理版服务端**：纯 Go 构建可解码 FLAC（16/24/32-bit）与受支持的整数 PCM WAV；Linux CGO 音频版继续使用 libFLAC。MQA / MQA-CD 可识别并位完美直通至 DAC（不重采样、锁定软件音量），展开由 DAC 完成；DSD 默认转换为 PCM，按播放设备显式选择 DoP 后才位完美直通，立体声上限约 DSD256、更高自动转 PCM；CUE 整轨镜像切为虚拟分轨、DTS-in-WAV 环绕碟经 ffmpeg 降混立体声；MP3/AAC/ALAC/OGG/OPUS 与 32-bit 浮点 WAV 不在服务端解码范围，仅 DLNA 直透例外；不支持 DoP 时使用 ffmpeg PCM 回退；原生 DSD 传输待后续版本。
- **服务端本机音频**：枚举本机真实输出（`win:<guid>`／`hw:C,D`／PipeWire·Pulse sink），选哪台走哪台，不占终端席位；未选择时走系统默认设备。Windows 经 WinMM，Linux 把 S16LE 裸 PCM 交给 `aplay`／`pw-play`／`paplay`；两者都支持 S16LE、既有采样率与最多双声道，其他 PCM/DSD 由 ffmpeg 转换；不支持 MQA/DoP 位完美直通。Linux 侧需要机器上装有上述任一命令且运行账户在 `audio` 组里。
- **AirPlay 输出**：只有 Linux 服务端能当 AirPlay 发送端，因为上游 `cliairplay` 只发布 Linux 二进制。服务端把解码后的 S16LE PCM（44.1 kHz／立体声，DSD 与更高码率先转成 PCM）灌进 cliairplay 子进程，RAOP 与 AirPlay 2 的会话由上游建立；音箱是被推的一方，不会反向连服务端，因此不需要额外开放监听端口，前提是服务端与音箱在同一可达网段、mDNS 组播能通。一台音箱一个进程、一次只推一台，多房间留后续版本；未装或校验不过 cliairplay 时，这一条路径显示原因并停用，其他播放不受影响。
- **管理版 Linux 终端**：没有 ALSA 播放后端，用于管理与下发，不具备 ZAT 实际出声能力。真实播放须换装音频版终端。
- **音频版 Linux 终端**：CGO + ALSA；输出能否保持原采样率/位深取决于 DAC、设备选择和音量等设置，不作无条件“比特完美”保证。
- **Linux 终端支持矩阵**：首批正式支持 Ubuntu 22.04/24.04、Debian 12、Raspberry Pi OS Bookworm；`ID_LIKE` 指向 Debian/Ubuntu 的同源衍生版（如 Armbian）在警告后安装。管理包与音频包均提供 amd64、arm64、armhf；Raspberry Pi OS 不支持 amd64。有声卡的终端优先安装音频包。安装脚本与终端控制台都会给出兼容性检测结果。
- **Android**：AAudio 优先请求独占模式，失败时可回退共享模式；实际效果取决于设备和系统音频路径。
- `ffmpeg` 是安装期依赖：Linux 安装脚本检测缺失时自动安装（容器镜像已内置），Windows 启动脚本检测缺失时给出 `winget install Gyan.FFmpeg` 命令，ZIP 仍不捆绑外部工具；自备二进制可用 `HIFIHUB_FFMPEG` 指定。`ffprobe`、GPG 仍按功能自选，用途与当前解码限制见 [INSTALL.md](INSTALL.md)；不要假定安装外部工具便自动扩展所有播放能力。

## 获取 1.10

从[现有项目 Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases)选择 `v1.10`。包名与用途如下，下载后核对发布校验和；此表不表示资产已经上传。

| 用途 | 发布资产 |
|---|---|
| Linux 多架构服务端管理包 | `Zephyr-HiFi-Kit-server-1.10.tar.gz` |
| Linux 服务端音频包 | `Zephyr-HiFi-Kit-server-1.10-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-1.10-audio-arm64.tar.gz` |
| Windows amd64 服务端 | `Zephyr-HiFi-Kit-server-1.10-windows-amd64.zip` |
| Windows amd64 服务端安装程序（可选，按当前用户安装） | `Zephyr-HiFi-Kit-server-1.10-windows-amd64-setup.exe` |
| Linux 终端管理 deb | `Zephyr-HiFi-Kit-terminal-1.10-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-1.10-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-1.10-linux-armhf.deb` |
| Linux 终端管理合集 | `Zephyr-HiFi-Kit-terminal-1.10-linux.tar.gz` |
| Linux 音频终端包 | `Zephyr-HiFi-Kit-terminal-1.10-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.10-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.10-audio-armhf.tar.gz` |
| Android 终端 | `Zephyr-HiFi-Kit-terminal-1.10.apk` |
| 智能体插件（MCP） | `Zephyr-HiFi-Kit-mcp-plugin-1.10-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| 容器镜像 | `ghcr.io/eyebright/zephyr-hifi-kit-server:1.10` |

对外名称统一为 Zephyr HiFi Kit，**内部 `hifihub` 的服务名、目录、环境变量和 API 保持兼容**。终端 deb 的内部 `Package` 仍为 `hifihub-agent`，`/dl/` 管理包使用 `hifihub-agent_1.10_<arch>.deb`，音频包使用 `hifihub-agent_1.10_<arch>_audio.deb`，不要仅为改名迁移现有配置。

智能体插件与服务端同版本分发：解压对应平台的 `Zephyr-HiFi-Kit-mcp-plugin-1.10-<平台>.zip`，把其中的 `hifihub-player` 目录放入智能体的插件目录；包内 `.mcp.json` 已按平台指向 `bin/hifihub-mcp`。默认连接本机 `http://127.0.0.1:8080` 并自动取得管理会话，远程部署需自行设置 `HIFIHUB_BASE_URL` 与 `HIFIHUB_SESSION_COOKIE`。详见[插件说明](plugins/hifihub-player/README.md)。

## 快速开始

### Windows 服务端

在 PowerShell 中执行一句话安装（自动定位最新 Release、下载 `setup.exe` 并按发布 `SHA256SUMS` 校验后静默安装）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

脚本使用现有 `Zephyr-HiFi-Kit-server-1.10-windows-amd64-setup.exe`，按当前用户安装到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，创建开始菜单入口与登录自启，不注册 Windows 服务、不改防火墙与执行策略；装完后在前台启动服务端，`Ctrl+C` 停止。仅支持 Windows amd64（ARM64 Windows 11 走 x64 模拟，不支持 32 位）；`irm | iex` 无法直接传参，指定版本用 `$env:ZEPHYR_VERSION='1.10'`，保存脚本后也可用 `-Version 1.10`、`-DryRun`、`-NoStart`。详见 [INSTALL.md](INSTALL.md) 2.1。

离线或受限环境可手动安装：解压 ZIP，在 PowerShell 中进入解压后的同名目录：

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-1.10-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-1.10-windows-amd64
.\start.ps1
```

打开 `http://localhost:8080/`。脚本默认 HTTP `127.0.0.1:8080`、ZAT `0.0.0.0:7800`，数据放在 `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data`。迁移时在启动前用 `HIFIHUB_DATA_DIR` 指回原数据目录。脚本默认关闭服务端自更新、自动安装更新与终端版本收敛。需要直接出声时，在侧栏「播放设备」页选择“服务端本机音频”，详见 [INSTALL.md](INSTALL.md) 2.6。

若 PowerShell 执行策略限制脚本，不要全局关闭执行策略；[安装指南](INSTALL.md)提供手动设置环境变量并直接运行 EXE 的等价方法。LAN 访问须明确配置 `HIFIHUB_LISTEN`、仅向可信 LAN 开放防火墙，并考虑 TLS/反代限制。

同版本另有 `Zephyr-HiFi-Kit-server-1.10-windows-amd64-setup.exe`：装的就是上面这个 ZIP 的目录内容，按当前用户放到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，给开始菜单入口和可选的登录自启，不注册 Windows 服务、不改防火墙与执行策略，卸载只删程序目录并保留数据目录。详见 [安装指南](INSTALL.md) 2.10。

### Linux 服务端

在可信网络环境安装；默认 Linux 模板监听 `0.0.0.0:8080`，应先限制网络入口。

在服务端机器上执行一句话安装（自动定位最新 Release、按架构选择安装包、用发布 `SHA256SUMS` 校验后执行包内 `server/install.sh`）：

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

仅支持 Linux amd64/arm64，需要 root 与 systemd；默认安装管理版，音频版追加 `--audio`（`curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --audio`），指定版本用 `--version 1.10`，只看解析结果用 `--dry-run`。

离线或受限环境可手动安装：

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-1.10.tar.gz
cd Zephyr-HiFi-Kit-server-1.10/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

需要服务端原生 FLAC 解码时改用匹配架构的音频包（或上面一句话命令加 `--audio`），并安装匹配的 libFLAC 运行库。无桌面的 Linux 机器可使用 SSH 本地端口转发，在浏览器通过 localhost 完成首次设置；详见安装指南。

### 欢迎页与三步引导

1. **管理员与安全**：在任何能打开控制台的设备上创建管理员（远程浏览器须走 HTTPS），填写 1–40 字符的姓名/称呼及至少 12 字符的密码。称呼用于首页问候，不是新登录账号；已有管理员在本机 localhost 使用时自动登录，远程使用仍需输入密码。
2. **添加音乐源**：在“设置 → 音乐文件夹”添加本地目录或 NAS 共享，启用/挂载、检测连接并扫描；也可稍后配置。
3. **连接播放终端**：在音频设备签发一次性令牌，在目标设备上手动安装，确认上线并授权，然后选择音频输出。

欢迎页可选“跳过，我自己配置”，之后从“设置 → 管理员与偏好”继续。跳过只是隐藏引导，不代表完成配置；“开始聆听”结束引导并返回主页，不会自动播放。已有管理员的旧实例不会被强制重设密码或重走引导。

**初始化与登录同级**：首次创建管理员不再要求坐在服务端机器前，任何能打开控制台的设备都能完成；凭据一旦存在，该入口即永久关闭（重启后同样拒绝），并按来源地址与总量限流（15 分钟窗口内每地址 10 次、总量 30 次，超出返回 429）。管理员登录接受安全上下文（服务端识别的 TLS 或严格的回环直连），并在 `HIFIHUB_ADMIN_ALLOW_HTTP=true`（默认值）下同时允许来自私网/局域网地址的明文 HTTP 管理请求；公网或非私网来源仍要求 HTTPS 或服务端本机连接，把该开关设为 `false` 即可关闭明文管理。明文管理、播放配对与强制跳转三项都是运行时开关，可在“播放设备 → 设备列表 → 遥控设备列表 → 服务端访问方式”里直接改，改动持久保存并即刻生效，环境变量只是首次启动的默认值（详见 INSTALL.md 3.3）。局域网本身免密：`HIFIHUB_LAN_ADMIN=true`（默认值）下，来自服务端本机或私网地址的请求直接以管理员身份进入，不再要求输入密码；设为 `false` 则每台设备都要密码（服务端本机浏览器仍会自动取得会话）。这里的依据是连接的真实来源地址——只有该地址本身位于本机或内网时，代理写的 `X-Forwarded-For` 才会被采用，公网连接伪造内网地址拿不到任何权限，它只可能把一条连接判成外部。仅添加 `X-Forwarded-Proto` 的 TLS 反代不会获得信任。同源、CSRF、JSON 与跨站检查在内网来源上一律照旧。共享网络上的明文登录会把密码与会话 Cookie 暴露在链路中，请据此选择网络范围。手机与服务端同处一个局域网时，首选入口是直接打开 `https://<主机名>.local:8443/`：服务端已用 mDNS 广播自己的主机名，SRV/A 记录与证书 SAN 出自同一个值（详见 INSTALL.md 3.3）。实际部署边界见 [INSTALL.md](INSTALL.md)。

### 连接终端

先以管理员身份打开“音频设备 → 添加终端”，获取一次性注册令牌与安装命令。使用终端能访问的服务端 LAN 地址，不能照搬 localhost。Linux 安装脚本自动选择架构；Android 安装 APK 后首次启动会自动搜索局域网内的服务端，搜不到才需要手动填写服务端地址，再填 6–8 位数字验证码和可选别名。注册、上线、授权是三个不同状态，内置 3 席也需要逐台授权。

音频设备会显示每台终端的当前版本、服务端目标版本和构建类型（音频版/管理版），可单台或批量直接升级 Agent。升级会校验 SHA256，播放中的终端等待空闲，服务端按构建类型选择安装包，不会把音频终端换成管理版；音频包导入方法见 INSTALL.md 6.3。

Windows 包内 `dist/` 是管理版终端分发集。要实际出声，按 [INSTALL.md](INSTALL.md)替换为同版本、匹配架构的音频分发集（脚本、deb、`SHA256SUMS` 一起更新），再安装音频终端；不应只打开自动收敛开关。

## 升级与安全

- **从 0.4.3 升到 1.10 必须手动安装一次**：旧自动更新器硬编码旧包名，不能靠新版本修复旧进程的资产选择。
- Windows 使用“停止进程 → 完整备份数据和配置 → 替换程序/分发集 → 保留原数据目录启动”的手动升级方式，不承诺自更新。容器通过更换镜像并保留数据卷升级。
- Linux 自升级与终端版本收敛受启用状态、发布资产、校验、运行权限和播放保护约束，不保证所有安装环境无操作自动升级。
- 生产保持 `HIFIHUB_SIGNATURE_MODE=enforce`；需要签名校验时安装 GPG 并导入可信公钥。私钥留在离线/受控签名端；发布包不包含私钥、密码或私人曲库。用户自备的本地包无需自行签名：缺少 detached 签名时由服务端本机密钥代签并验签后入库，可用 `HIFIHUB_SIGNING_KEY` 固定签发密钥。
- 内置管理员不是所有 API 的统一网络访问屏障；仍须限制网络入口，不能把 HTTP、ZAT 或终端本地控制台直接暴露公网。

## 开发与源码

`cmd/hifihub-server/` 为服务端入口；`internal/` 包含 API、曲库、解码、管理与内嵌控制台；`agent/` 为终端独立 Go 模块；`zat/` 为共享传输协议；`packaging/` 与 `scripts/` 提供部署和构建脚本。`prototype/` 是原型，不应作为已实现功能的依据。

使用满足 `go.mod` 的 Go 工具链（当前声明 `go 1.27.4`）。在仓库根目录运行：

```sh
VERSION=1.10 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux 音频构建另需 CGO、libFLAC、ALSA 开发库；Android 需 SDK/NDK 与 Gradle，详见 [INSTALL.md](INSTALL.md)。以上为复现命令，不代表本次文档更新已运行这些测试。

[官网](https://zephyr.hk) · services@zephyr.hk · GNU AGPL-3.0 [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方许可声明](THIRD_PARTY_NOTICES.md)
