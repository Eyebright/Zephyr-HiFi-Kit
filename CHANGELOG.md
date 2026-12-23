# Zephyr HiFi Kit · 版本更新记录 / Changelog

和风HiFi音乐播放套件。最新版本在前，版本号与 Git 标签、GitHub Releases 一致。
Newest first; version numbers match Git tags and GitHub Releases.

发布线约定：

- 两段号标签（`v0.87`）= 完整发布：服务端、Linux 终端、音频包、容器镜像、安卓 APK 与智能体插件安装包全部重建。
- 三段号标签（`v0.87.1`、`v0.87.2` …）= 安卓热修：只重建并发布 `Zephyr-HiFi-Kit-terminal-<版本>.apk`，服务端与终端沿用上一完整版；打标签前须把该版本同时写入 `agent/internal/androidcore/core.go` 与 `android/app/build.gradle.kts`，CI 会校验；发布后把 `docs/index.html`、`docs/zh.html` 的 APK 下载行改到新补丁号。安卓条目以 `## 0.87.1 — 安卓 …` 形式追加在本文件顶部。
- 智能体播放插件（`plugins/hifihub-player`）随完整发布分发：`Zephyr-HiFi-Kit-mcp-plugin-<版本>-{windows-amd64,linux-amd64,linux-arm64}.zip`，插件自身保持独立 0.1.x 版本。

## 1.10 — 2026-12-23

**中文**

- **加固安装下的服务端自升级修复（`d045e21`、`d405b0b`、`3d21e74`）**：控制台点「升级」在 zephyr.local 这类标准加固安装上报「置换二进制失败：open /usr/bin/hifihub-server.new: read-only file system」。根因不是磁盘只读，而是单元本身：服务端以 `hifihub-server` 非 root 账户运行，带 `NoNewPrivileges=true` 与 `ProtectSystem=strict`，`/usr` 在服务命名空间里是只读挂载，而 `/usr/bin/hifihub-server` 属 root——copy-then-rename 的置换需要先在同目录建 `.new`，这一步不可能成功；`systemctl restart` 同样会被 polkit 挡下。此前只有 root 在 shell 里手工 `install` 才写得动，所以升级器永远失败且错误含糊。现在不再做无谓写入：置换前先探测目标目录可写性，只读时把已校验的发布包交给 **root 置换助手**——服务在 `<DataDir>/update` 原子写入 `pending.upgrade`，`hifihub-apply-update.path`（systemd `PathExists=`）以 root 启动 `/usr/local/libexec/hifihub-apply-update`，由它复核更新源发布的 `SHA256SUMS`、重跑包内校验、原子替换二进制（旧版本留档为 `hifihub-server.prev`）并重启单元，结果通过 `apply.result` / `pending.upgrade.rejected` 回传控制台。服务的沙箱、账户与 `/usr` 只读一概不放宽，也不新增 polkit 授权；助手没装时报的是「只读安装 + 可直接执行的 root 手工命令」，助手拒绝时把拒绝原因原样呈现，暂存目录落在私有 `/tmp` 也会被识破并说明。新增 `internal/update/self_hardened_test.go` 覆盖请求字段、接受/拒绝/超时/无助手四条路径与私有 `/tmp` 守卫，并加跨层门禁钉住 Go 侧与 shell 侧的标记文件名和字段名；`install.sh` / `uninstall.sh` / `build-release.sh` 与 `INSTALL.md` 同步这套链路。
- **Safari 兼容与窄视口播控条（`c83da03`）**：macOS Safari 窗口、横屏平板或桌面缩放超过 100% 时，播放控制条右端的收藏爱心被裁在屏幕外，看着像缩放问题、其实是几何问题——桌面档网格 `minmax(200px, 1fr) minmax(300px, 1.6fr) auto auto` 的四列挤不下去（`.pb-aux` 固有宽 335px 且 `.pop{flex:none}`、`.pb-fav` 53px），实测内容盒下限 960px 加上 `left: calc(250px + 26px)` 与 `right: 26px` 需要约 1262px CSS 视口，而堆叠布局原本 1020px 才生效，中间这段宽度的轨道一律溢出并被 `body{overflow-x:hidden}` 静默吃掉。堆叠档现从 1300px 起：爱心与曲目摘要同处一行（`grid-template-areas: "meta fav" / "transport transport" / "aux aux"`，`.pb-left` 保留 `min-width:0` 因此挤压而非推挤），EQ 与音量簇独占一行再不会被裁；条高由 `app.js` 的 ResizeObserver 写回 `--player-bar-height`，页面底部留白自动跟随变高；手机 ≤640px 的两列紧凑档顺序不变、仍后置覆盖。同时补齐三类 Safari 缺口：`Object.hasOwn`（Safari 16+，`i18n.js` 的 `t()` 里一旦抛错整套译文失效）4 处改 `Object.prototype.hasOwnProperty.call`；9 处 `backdrop-filter`（Safari 18 才去前缀）补 `-webkit-` 孪生行，`backdrop-filter: none` 无需孪生；4 处 `100dvh` 声明全部具备同属性 `vh` 兜底（本轮补 `controller.css` 与 `experience.css`，播放台全屏弹层此前已有）。EQ 竖排滑杆的 `writing-mode: vertical-lr` 本轮不动，WebKit 的轴向差异留待真机验证再处理。新增 `internal/web/safari-compat.test.cjs` 四条静态断言钉住堆叠档落在 1300–1360px、孪生行齐备与 `hasOwn` 归零，并以还原旧值的负向验证证明断言真的会失败。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.10 要点与指针，含 `HIFIHUB_UPDATE_STAGE_DIR` 与 root 置换助手这条链路的说明；官网三语页面的版本描述、更新要点、下载指针与结构化数据同步 1.10。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.10；安卓版本码按 1000 宽槽位取 1010000；本批 `app.js` 的 APK 指针随版本变化，`sw.js` 的 `CACHE_VERSION` 自 1.09 的 v101 随升版到 v102，再因 Safari 兼容与播控条这批前端资产变化升到 v103。

**English**

- **Self-update on a hardened install (`d045e21`, `d405b0b`, `3d21e74`)**: pressing Upgrade in the console on a standard hardened install failed with "置换二进制失败：open /usr/bin/hifihub-server.new: read-only file system". The disk was not read-only — the unit is: the server runs as the unprivileged `hifihub-server` account with `NoNewPrivileges=true` and `ProtectSystem=strict`, so `/usr` is a read-only mount inside its namespace while `/usr/bin/hifihub-server` is root-owned, and the copy-then-rename swap needs a writable sibling in that directory. `systemctl restart` is refused by polkit for the same account, which is why a manual root `install` worked while the updater never could. The updater no longer attempts the doomed write: it probes whether the target directory is writable and, when it is not, hands the verified bundle to a **root swap helper** — the server publishes `pending.upgrade` atomically under `<DataDir>/update`, the `hifihub-apply-update.path` unit (`PathExists=`) starts `/usr/local/libexec/hifihub-apply-update` as root, and that script re-checks the tarball against the published release `SHA256SUMS`, re-runs the bundle's own checksum gate, swaps the binary atomically (keeping `hifihub-server.prev`) and restarts the unit, reporting back through `apply.result` or `pending.upgrade.rejected`. Nothing about the service sandbox is relaxed and no polkit grant is added; with no helper installed the console now gets an actionable "read-only install + the exact root command" message, a rejection surfaces the helper's own reason, and a stage directory sitting in the private `/tmp` is detected and explained. New `internal/update/self_hardened_test.go` covers the request fields, the accepted / rejected / timed-out / no-helper paths and the private-`/tmp` guard, plus a cross-layer gate pinning the marker file names and field keys shared between Go and the shell helper; `install.sh`, `uninstall.sh`, `build-release.sh` and `INSTALL.md` carry the chain.
- **Safari compatibility and the player bar on narrow viewports (`c83da03`)**: in a typical macOS Safari window, a landscape tablet, or any desktop page zoomed past 100%, the favourite heart at the right end of the player bar was cut off past the screen edge — a geometry problem rather than a zoom one. The desktop grid `minmax(200px, 1fr) minmax(300px, 1.6fr) auto auto` cannot shrink further (the aux cluster is 335px intrinsic with `.pop{flex:none}`, the heart 53px), and the measured 960px content-box floor plus `left: calc(250px + 26px)` and `right: 26px` needs about 1262px of CSS viewport, while the stacked layout only started at 1020px — so every width in between spilled out of the bar and `body{overflow-x:hidden}` silently ate the right-hand column. The stacked layout now starts at 1300px: the heart shares the track-summary row (`grid-template-areas: "meta fav" / "transport transport" / "aux aux"`, with `.pb-left` keeping `min-width:0` so it shrinks instead of pushing) and the EQ and volume cluster gets a row of its own; the bar height is published back to `--player-bar-height` by the ResizeObserver in `app.js`, so bottom clearance follows the taller bar automatically, and the ≤640px phone layout keeps its order and still wins the cascade. Three Safari gaps are closed alongside: 4 `Object.hasOwn` calls (Safari 16+, and one throw inside `t()` in `i18n.js` would take every translated string down) become `Object.prototype.hasOwnProperty.call`; 9 `backdrop-filter` declarations (unprefixed only from Safari 18) gain `-webkit-` twins, except the `backdrop-filter: none` that needs none; and all 4 `100dvh` declarations now sit behind a same-property `vh` fallback (`controller.css` and `experience.css` this round, the fullscreen playback modal already had one). The EQ faders' `writing-mode: vertical-lr` is deliberately left alone pending real-device checks of WebKit's axis handling. New `internal/web/safari-compat.test.cjs` pins the stacked range at 1300–1360px, the twins and the absence of `hasOwn`, and was verified to fail against the pre-fix values.
- **Docs**: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md` and `INSTALL.md` carry the 1.10 highlights and pointers, including the `HIFIHUB_UPDATE_STAGE_DIR` variable and the root swap-helper chain; the trilingual website pages sync their version narrative, release highlights, download pointers and structured data for 1.10.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.10, with the Android version code at 1010000 in the 1000-wide slot formula; the APK pointer inside `app.js` changes with this release, so `CACHE_VERSION` in `sw.js` rises from v101 at 1.09 to v102 with the version bump and on to v103 with the Safari-compatibility and player-bar batch.

## 1.09 — 2026-12-23

**中文**

- **播放控制台背景改为可选项（`59a971d`、`b07c67b`）**：控制台背景此前是一律重画当前帧的实时频响曲线，视觉记忆只到当前这一帧，250 毫秒轮询节拍在缓慢段落里仍看得出来。现改为一维滚动瀑布：离屏画布保留 180 列约 45 秒的历史，每次轮询整条左移一列并在右缘写入新样本，随时间横向滚动、左缘渐隐、上下羽化，暂停仍是真正的静态帧。设置页新增「播放控制台背景」卡片，三选一——瀑布频谱（默认）、简约细柱、镜面柔光曲线，切换即时生效并写入 localStorage 的 `zephyr-player-backdrop`，只影响当前浏览器、不产生任何服务端请求，切走时释放条带与查找表、切回时重建全新历史，未知存储值回落瀑布并给出提示。三种效果共用同一份 48 段频谱与 `PLY_FX_*` 节拍、30 fps 与 DPR 上限、页面隐藏停帧和 `prefers-reduced-motion` 单帧静态；数据链路不动，仍是服务端频谱接口加 250 毫秒轮询。
- **瀑布频谱不可见的两处根因（`9787e27`）**：上线后瀑布「没有任何效果」，在真实浏览器里以终端实播、服务端实数据与像素级回读取证定位到两处。其一是离屏条带自绘滚动用的是默认 `source-over`，把整张位图往左挪一列时搬过去的副本叠加在原有像素上，透明度逐列累积，几十分钟后整条带饱和成一片糊，现改为把滚动包在 `globalCompositeOperation = "copy"` 里（移动而非合并），写回头列前先 `clearRect` 复位。其二是 `destination-out` 擦除渐变方向写反，左侧 12% 之外全部被擦掉，所以只剩左边一小条，遮罩现按「要消失的地方不透明、要保留的地方透明」构造，并统一取 `PLY_FX_BAND_TOP` / `_BAND_H` / `_FADE_X` 常量，绘制位置与遮罩不可能再对不上。频谱分辨率同时由 24 段提到 48 段（服务端 `SpectrumBandCount` 与前端 `PLY_FX_BANDS` 同步），调色查找表上限 0.78→0.9、gamma 1.35→1.15，背景整体压到 0.62 透明度，可见但不压过队列文字。假画布只能记操作序列，这两个 bug 在它面前都是「正常」的，因此测试改为软件光栅回读：断言每次滚动都被 `copy` 包住、任意列 alpha 不超过查找表上限、200 次轮询后填满 180 列而不是堆在角落、擦除遮罩内部透明边缘不透明。
- **控制台专辑封面铺满（`9787e27`）**：播放台大封面从 `object-fit: contain` 改为 `cover` 并去掉内嵌渐变，非正方形封面不再在框内留上下黑边（1.08 已把主页总览卡与专辑瓦片改成全出血，本轮补齐控制台这一处）。
- **随机模式队列播完即结束（`dfcbabb`）**：随机播放此前在自然播完最后一曲后按 `(pos+1)%len` 环绕回起点，等于把「随机」当成了隐式列表循环。现在随机与顺序一致：物化后的播放序走完即停，末曲的文件结束不再改写队列、也不再拉起下一首，删除正在播放的末曲同样收尾而不是跳回第一首。显式的列表循环与单曲循环不受影响，手动上一首/下一首仍按物化顺序环绕，停在末尾的控制台可以手动重播。`queue_test.go` 新增用例覆盖单曲队列、末曲重复与过期文件结束、删除末曲收尾，以及切回全部循环后恢复环绕。
- **自动增量扫描默认间隔 30→120 分钟（`5d8f3ba`）**：未填自有间隔的音乐源此前每 30 分钟被走一遍，对以 NAS 与网盘为主的曲库偏密——一轮 SMB 全量漂移探测本身就要占掉可观的扫描槽，30 分钟的节拍让定时扫描几乎在连续排队，而新拷入的专辑晚 90 分钟入库并无实际影响。默认值现取两小时，口径在五处同步：调度器回落常量 `library.defaultAutoScanInterval`、`HIFIHUB_AUTO_SCAN_INTERVAL` 未设/写成 0/无法解析时的回落、设置页 `AUTO_SCAN_DEFAULT_MINUTES`（三语「默认为 {default} 分钟」提示与新建源的间隔输入框都由它插值）、`INSTALL.md` 的变量表与示例、以及相关测试断言，并新增跨层门禁 `TestAutoScanDefaultIntervalAgreesAcrossLayers` 钉住这四处副本一致。每源已显式填写的间隔不受影响，`auto_scan`/`scan_interval_min` 的存储语义与 `MigrateAutoScanDefaults` 的换算（越界归 0＝跟随启动默认）保持不变。运维提示：主机上 `/etc/hifihub/server.env` 若显式写了 `HIFIHUB_AUTO_SCAN_INTERVAL`，仍以该值为准，改代码默认不会覆盖它。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.09 要点与指针；官网三语页面的版本描述、更新要点、下载指针与结构化数据同步 1.09。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.09；安卓版本码按 1000 宽槽位取 1009000；因本批前端资产（背景三选一、封面、APK 指针）有变，`sw.js` 的 `CACHE_VERSION` 自 1.08 的 v96 随批升到 v101。

**English**

- **The player console backdrop becomes a choice (`59a971d`, `b07c67b`)**: the backdrop used to be a live frequency-response curve that repaints the current frame, so nothing survived past that frame and the 250 ms polling beat stayed visible in slow passages. It is now a one-dimensional scrolling waterfall: an offscreen canvas keeps 180 columns (about 45 seconds) of history, each poll shifts the strip one column left and writes the new sample at the right edge, fading out on the left and feathering top and bottom, and pausing still holds a genuinely static frame. A new "Player console backdrop" card in Settings offers three styles — waterfall spectrum (default), slim bars, mirrored soft curve. The choice applies immediately and is stored in `localStorage` under `zephyr-player-backdrop`; it affects only this browser and issues no server request, switching releases the strip and lookup tables and rebuilding fresh history on the way back, and an unknown stored value falls back to the waterfall with a notice. All three share the same 48-band spectrum and `PLY_FX_*` cadence, the 30 fps and DPR caps, hidden-tab frame stop and `prefers-reduced-motion` single frame; the data path is unchanged (server spectrum plus 250 ms polling).
- **Two root causes behind an invisible waterfall (`9787e27`)**: the effect shipped looking like nothing at all, and pixel-level capture against a real terminal and real server data found both faults. First, the offscreen strip scrolled with the default `source-over`, so each left-shift composited the copied bitmap onto itself and alpha accumulated column by column until the whole strip saturated into a smear — scrolling is now wrapped in `globalCompositeOperation = "copy"` (move, do not merge) with a `clearRect` before the new column is written. Second, the `destination-out` fade gradient was reversed and erased everything right of the leftmost 12 %, leaving a thin sliver — the mask is now built so the area to disappear is opaque and the area to keep is transparent, drawn from the `PLY_FX_BAND_TOP` / `_BAND_H` / `_FADE_X` constants so the paint and the mask cannot drift apart again. Spectrum resolution rose from 24 to 48 bands (`SpectrumBandCount` on the server, `PLY_FX_BANDS` on the front end), the colour lookup ceiling went 0.78→0.9 with gamma 1.35→1.15, and the backdrop sits at 0.62 opacity so it stays visible without competing with the queue text. A fake canvas records only call sequences, so both bugs looked normal to it; the tests now rasterise in software and assert every scroll is wrapped in `copy`, no column exceeds the lookup ceiling, 200 polls fill all 180 columns rather than piling into a corner, and the erase mask is transparent inside and opaque at the edge.
- **Console album art fills its frame (`9787e27`)**: the large cover moved from `object-fit: contain` to `cover` and dropped its inner gradient, so non-square art no longer leaves letterbox bands (1.08 did this for the home overview card and album tiles; the console was the remaining spot).
- **Shuffle stops when the queue ends (`dfcbabb`)**: shuffle used to wrap with `(pos+1)%len` after the last track finished naturally, which made it an implicit repeat-all list. Shuffle now behaves like sequential order: once the materialised order is walked the queue stops — the end-of-file on the last track neither rewrites the queue nor starts another track, and deleting the currently playing last track also ends the queue instead of jumping back to the first. Explicit repeat-all and repeat-one are untouched, manual next/previous still wrap through the materialised order, and a console parked at the end can be replayed by hand. New `queue_test.go` cases cover a single-item queue, repeated and stale end-of-file signals, deleting the last track, and regaining wrap-around after switching back to repeat-all.
- **Automatic incremental scan defaults to 120 minutes (`5d8f3ba`)**: sources without their own interval were walked every 30 minutes, which is too dense for libraries that live on NAS mounts and cloud drives — one full SMB drift probe already occupies a sizeable slice of the scan slot, so a 30-minute cadence kept the timer queue almost permanently backlogged while a freshly copied album losing 90 minutes of indexing has no practical impact. The default is now two hours, restated in step across five places: the scheduler fallback `library.defaultAutoScanInterval`, the `HIFIHUB_AUTO_SCAN_INTERVAL` fallback for unset/zero/unparseable values, `AUTO_SCAN_DEFAULT_MINUTES` on the settings page (which interpolates the trilingual "default is {default} minutes" hint and the interval field for a new source), the variable table and examples in `INSTALL.md`, and the related test assertions. The new `TestAutoScanDefaultIntervalAgreesAcrossLayers` gate pins those four copies together. Intervals explicitly set per source are untouched, and the `auto_scan` / `scan_interval_min` storage semantics plus the `MigrateAutoScanDefaults` conversion (out-of-range clamps to 0 = follow the startup default) stay as they were. Operations note: an explicit `HIFIHUB_AUTO_SCAN_INTERVAL` in `/etc/hifihub/server.env` still wins over the code default.
- **Docs**: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md` and `INSTALL.md` carry the 1.09 highlights and pointers; the trilingual website pages sync their version narrative, release notes, download pointers and structured data to 1.09.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.09, with the Android version code at 1009000 under the 1000-wide slot formula; because this batch changed front-end assets (backdrop choice, cover fill, APK pointer), `CACHE_VERSION` in `sw.js` rises from v96 at 1.08 to v101.

## 1.08 — 2026-12-23

**中文**

- **百度网盘扫描只遍历挂载目录（`c3ef237`）**：扫描此前从账号根下钻，把挂载目录之外、与该源无关的文件一并入库；现按 `mount.remote_path` 定根（与实时浏览同一归一化口径，无法解析的值退化为账号根而不是让挂载失效），`List`/`Open`/`Stat` 与账号绝对路径口径保持不变以免换掉曲目 ID、收藏与播放历史，`remote_path` 为空的源仍可整账号遍历。越界的历史条目由扫描自身的删除路径在本轮清理：目录列不全（Incomplete）、本轮零命中（`ErrEmptySource`）或触发熔断时一律保留索引，不会因为网盘抖动误删挂载目录内曲目。新增 `baidu_scan_scope_test.go` 钉住遍历范围与路径口径。
- **百度网盘远程读取挂死根治（`032c563`、`7aeaf6e`、`7376ebe`、`f52a569`、`4218f05`、`fe656b0`）**：`baiduObject.Read` 原是永不推进偏移、永不返回 `io.EOF` 的 `ReadAt(p, 0)`，任何 `io.Copy` 都会无限循环（生产事故：scratch 临时文件涨到 1 GB 以上、协程卡死、该源的扫描锁被永久占用），现改为受互斥锁保护的顺序游标；Range 请求绑定打开时的上下文并叠加 60 秒超时，取消与超时能真正中断在途请求。标签物化下载由裸 `io.Copy` 改为有界拷贝（每轮检查取消与字节上限、512 KiB 按显式偏移 `ReadAt` 拉取、零进度即终止、写完校验字节数，全部退出路径统一清理临时文件）；MP4 家族与 Ogg 新增容器级 Range 直读（64 KiB 窗口、8 MiB 总预算，`moov` 在尾时跳过 `mdat`），命中即完全跳过物化下载；新增远程暂存清道夫（启动即清一次 10 分钟以上的 `tags-*` 残留，之后每 30 分钟清 1 小时以上的残留）并改由服务器启动处显式接线，`sync.Once` 落到 Service 字段；按需入库为每个候选文件加独立 2 分钟超时，单文件挂死只记该条目的失败、不再拖垮整批，批次结束即释放源锁。
- **扫描提交不再阻塞整站（`6c493dc`、`60a3cd8`）**：SMB 增量扫描的 CIFS 逐文件 `lstat` 漂移探测、挂载校验与根目录校验全部移出写事务（此前约 3 万个文件的探测在 `BeginTx` 之后进行，单写连接被整程占用，全站请求排队近一分钟），事务内只保留纯数据库语句；`GetSettingsLanguage` 与节点列表、授权计数、令牌状态等热点只读查询改走 WAL 只读连接池，写路径一律仍走主库以保留读己之写。附两项并发回归测试。
- **增量扫描进度全站可见（`868d316`、`23a5c40`）**：新增播放级 `GET /api/v1/library/scans`，汇总正在运行的扫描与 60 秒内刚失败的扫描（源显示名、阶段、已处理/预估总数、新增/更新/封面回填/延后计数与失败原因，响应 `no-store` 且不走曲库页面缓存）；控制台在所有页面经共享轮询每 5 秒读取并渲染置顶扫描横幅——单源带源名、多源逐行、按 `walked/total_estimate` 画进度条、预估为 0 时走不确定态动画、失败阶段红字显示原因，阶段文案与设置页对齐，三语词条补齐（含复用 `mScanFailed`）。
- **播放模式切换只作用于未播放队列（`c835864`、`1313fb3`、`83420fb`）**：进入或退出随机只洗游标之后的后缀（`shuffleUnplayed`/`restoreUnplayed`），已播放前缀与当前正在播放的行保持原位原序、游标不再归零，遗留的冻结 `shuffle_order` 折叠同口径；加曲在随机模式下只重洗未播放后缀并返回真实游标位置，整队替换路径仍用锚定洗牌；控制台文案与队列徽标同步收口——「已随机待播」只标注在游标之后的未播放行上，并按精简后的口径裁掉冗长标签。
- **播放设备与拓扑口径收敛（`d04d183`、`229da52`、`a030dcb`、`58a4d8b`）**：本机节点的 `GET /nodes/{id}/devices` 与 `/topology` 只列节点自己的声卡，AirPlay 扬声器与 DLNA 渲染器行仍保留在存储里并由 `GET /api/v1/devices/network` 呈现（投送、开关与按硬件寻址的接口不受影响）；激活设备列表按注册表在线窗口与渲染器节点在线状态剔除已离线的网络播放设备，并新增每 15 秒的在线静默到期巡检仅在真正掉线时发布一次 `devices` 事件；主机节点默认别名改为「本机音频」，仍沿用两代默认值的行按词条表显示繁中/英文（本机音訊 / Local audio），运维自取的名字原样保留，拓扑主机卡、详情头与终端表格统一走这一处；主机输出列表恢复默认折叠（播放中同样折叠但正在出声的那一行仍可见可断开），折叠本机输出后拓扑连线即时重排。
- **曲库浏览与云源可用性（`7253727`、`2a4cf1d`、`7f3f124`、`7ed140d`）**：百度网盘实时目录支持按需单曲、多选与按文件夹递归入库（`POST /api/v1/library/live/index`），入库后直接复用既有队列、播放列表与推播链路，WebDAV 保持惰性；专辑「打开文件夹」不再依赖已移除的 `mount_id`，统一按 `source_id` 定位音乐源、多碟取同源曲目的公共目录、面包屑逐级展开、云源直接进入实时目录，定位失败改用语义正确的三语提示；`/library/browse` 的收藏标识扩展到曲目行（含文件夹递归列表），专辑详情与钻取页改用带状态的收藏心形按钮；主页总览卡与专辑列表瓦片的封面改全出血裁切填充，去掉四周留白与非方形封面的上下黑边（播放台大图仍保持完整显示）。
- **安卓 OTA 版本码口径统一（`a7a276c`）**：APK 内烘焙的 `versionCode` 自 0.100 起按每段 1000 宽槽位计算（已安装的 1.07 为 1007000），而 `scripts/build-android.sh` 写出的 `android-update.json`、终端 `AppUpdater.kt` 的自算校验与服务端 `internal/api/android_update.go` 的清单校验都还留着旧的 100 宽公式（1.07 清单写的是 1700）。终端把清单号与已装包的 `longVersionCode` 比较，于是自 1.0 起每一份清单都低于它描述的 APK，安卓终端实际收不到升级提示，安装后的复核也不可能通过。三处现统一到与 gradle 相同的 1000 宽槽位、版本段上限 0..999；新增零依赖审计 `scripts/versioncode-audit.cjs`（含单测）在 CI 里作为阻断门禁钉住这四处副本，任何一处改公式立刻报错。升级注意：1.08 服务端会拒收旧口径清单，若 dist 目录残留上一版的 `android-update.json`，`/api/v1/android/update` 会返回暂不可用，需用本版本构建产物覆盖。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.08 要点与指针；官网三语页面描述、下载指针与结构化数据同步 1.08。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.08；前端缓存在本批终端与封面改动后由 `sw.js` 的 `CACHE_VERSION` v95 升到 v96。发布打包另修正 `scripts/build-release.sh`：`VERSION=1.08` 拆出的 `08` 交给 goversioninfo 的数值参数时按八进制解析并报非法值，现只对 `-ver-*` 传去零后的数值，点号串仍写作 1.08.0.0（`d67958e`）。容器推送也加固了：GHCR 对 docker 的 arm64 推送会回一句 `unknown blob`（客户端以为某层已挂载/已存在，写清单时才发现仓库里没有），v1.08 的 tag 在 `ubuntu-24.04-arm` 上连撞三次而 amd64 一侧照常，`nas-image` 现改为推送重试三次、失败回落 `skopeo copy docker-daemon:`，并要求该 tag 能从 ghcr.io 读回才算成功，免得一次丢层把 `nas-manifest` 与整份 Release 一起卡住。

**English**

- **Baidu scans walk only the mounted folder (`c3ef237`)**: scanning used to descend from the account root and indexed files that have nothing to do with the mount; it now roots at `mount.remote_path` (same normalisation as live browsing, unparseable values degrade to the account root instead of breaking the mount) while `List`/`Open`/`Stat` and the account-absolute paths stay untouched so track ids, favourites and history survive. Out-of-scope rows are retired by the scan's own deletion path: an incomplete listing, a zero-hit walk or a tripped breaker keeps the whole index, so cloud flapping cannot delete music inside the mount. `baidu_scan_scope_test.go` pins the scope and path semantics.
- **Baidu remote-read hangs cured (`032c563`, `7aeaf6e`, `7376ebe`, `f52a569`, `4218f05`, `fe656b0`)**: `baiduObject.Read` was a never-advancing `ReadAt(p, 0)` that never returned `io.EOF`, so any `io.Copy` looped forever (production incident: a scratch file past 1 GB, a stuck goroutine, the per-source scan lock held indefinitely) and is now a mutex-guarded sequential cursor; range requests bind to the opening context plus a 60 s timeout so cancellation actually interrupts a transfer. Tag materialisation replaced the bare `io.Copy` with a bounded copy (per-chunk cancellation and byte cap, 512 KiB positioned reads, zero-progress abort, size verification, one defer that cleans the temp file on every exit path); MP4-family and Ogg tags are now parsed straight from ranges (64 KiB windows, 8 MiB budget, `mdat` skipped when `moov` sits at the end), which skips materialisation entirely on success. A scratch janitor sweeps leftover `tags-*` files (once at start with a 10-minute threshold, then hourly-threshold sweeps every 30 minutes) and is wired at server start with the `sync.Once` on the service, and per-file indexing gets its own 2-minute timeout so one dead link no longer stalls the batch or holds the source lock.
- **Scans no longer stall the whole server (`6c493dc`, `60a3cd8`)**: the CIFS `lstat` drift probe, mount check and root verification for roughly 30 000 files moved out of the write transaction (they used to run after `BeginTx` on the single-writer connection, queueing every request for about a minute), leaving only plain database statements inside it; the locale callback and hot node-list reads now ride the WAL read-only pool while writes stay on the main connection to keep read-your-own-writes. Two concurrency regression tests cover it.
- **Incremental scans visible everywhere (`868d316`, `23a5c40`)**: a playback-scoped `GET /library/scans` summarises running scans plus failures from the last 60 seconds (source label, phase, processed/estimated totals, added/updated/cover/deferred counts, failure reason; `no-store`, never the page cache), and the console polls it every 5 seconds through the shared poller to render a sticky banner on every page — per-source rows, a percentage bar from `walked/total_estimate`, an indeterminate animation when the estimate is zero, a red failure line, phase labels matching the settings page and new trilingual copy.
- **Playback modes only touch the unplayed queue (`c835864`, `1313fb3`, `83420fb`)**: entering or leaving shuffle only reshuffles the suffix after the cursor (`shuffleUnplayed`/`restoreUnplayed`), so the played prefix and the current row keep their place and the cursor is no longer reset; the legacy frozen `shuffle_order` collapse follows the same rule, adding tracks under shuffle re-walks only the unplayed suffix and returns the real position, and anchored shuffling stays reserved for whole-queue replacement. Console copy and the queue badge match the new semantics — “shuffled upcoming” is marked only on unplayed rows and the labels were trimmed.
- **Tighter playback-device and topology views (`d04d183`, `229da52`, `a030dcb`, `58a4d8b`)**: `GET /nodes/{id}/devices` and `/topology` list only a node's own sound cards while AirPlay and DLNA rows stay in storage and are served by `GET /api/v1/devices/network` (routing, toggles and hardware-addressed endpoints are untouched); the active-device list drops network players whose online window or renderer node has lapsed, with a 15-second presence sweep publishing one `devices` event only on a silent lapse; the host node's default alias becomes “Local audio”, shown through the phrase table in all three languages while operator-chosen names are preserved, and the host output list is collapsed by default again (still collapsed while playing, with the sounding row visible so it can be disconnected) followed by an immediate link re-layout when it folds.
- **Library browsing and cloud sources (`7253727`, `2a4cf1d`, `7f3f124`, `7ed140d`)**: Baidu live folders support on-demand indexing of a single file, a selection or a folder tree (`POST /library/live/index`) and then reuse the existing queue, playlist and push paths, while WebDAV stays lazy; album “open folder” resolves by `source_id` instead of the removed `mount_id`, takes the common directory of same-source tracks for multi-disc albums, expands the breadcrumb step by step, lands cloud sources straight in the live directory and reports failures with the correct trilingual copy; the favourite marker extends to track rows (including recursive folder listings) and album details gain a stateful favourite heart; home overview cards and album tiles now bleed their cover art edge to edge with crop-fill instead of letterboxed gaps.
- **Android OTA version codes realigned (`a7a276c`)**: the APK has baked `versionCode` with a 1000-wide slot per version part since 0.100 (an installed 1.07 reports 1007000), while `scripts/build-android.sh`, the terminal's own check in `AppUpdater.kt` and the server-side validation in `internal/api/android_update.go` all kept the old 100-wide arithmetic (the shipped 1.07 manifest said 1700). The terminal compares the manifest code with the installed package's `longVersionCode`, so every manifest from v1.0 onward looked older than the APK it described: Android terminals were never offered the update and the post-install verification could not have passed either. All three copies now match gradle's 1000-wide slots and accept parts up to 999, and the new zero-dependency `scripts/versioncode-audit.cjs` (with unit tests) runs as a blocking CI gate over all four copies, because this kind of drift fails silently. Upgrade note: a 1.08 server rejects a manifest on the old formula, so a leftover `dist/android-update.json` from the previous release makes `/api/v1/android/update` report unavailable until this build's artifact replaces it.
- **Docs**: the four READMEs and `INSTALL.md` carry the 1.08 highlights and pointers; the trilingual website pages sync their descriptions, download pointers and structured data to 1.08.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.08, and `CACHE_VERSION` in `sw.js` climbs from v95 to v96 after this batch's terminal and cover changes. The release bundler also stops handing the zero-padded `08` of `1.08` to goversioninfo's numeric flags, which read it as an invalid octal literal; only the `-ver-*` flags are de-padded now The container push got the same treatment: GHCR answered docker's arm64 push with a bare `unknown blob` — the client assumes a layer mounted or already exists and only the manifest write reveals the registry never stored it — three times in a row on `ubuntu-24.04-arm` for the v1.08 tag while the amd64 side pushed normally, so `nas-image` now retries the push three times, falls back to `skopeo copy docker-daemon:` and only succeeds once the tag reads back from ghcr.io, because one lost layer used to stall `nas-manifest` and the whole release with it.

## 1.07 — 2026-12-22

**中文**

- **播放与浏览热路径解耦提速（`4847328`、`69902a2`、`7f7ed03`）**：存储层启用只读连接池，浏览与播放热读不再排队在单一写连接之后；播放次数改由 `tracks.play_count` 维护列聚合，浏览页不再全表分组播放历史；浏览缓存改按曲库代际失效，播放历史写入不再整批清空缓存，实时列目录联查也走只读池。
- **播放请求异步化与失败提示收敛（`92f36e0`、`04d1ad8`、`bc0f529`）**：播放 POST 装填会话即返回，握手与旧流收尾转入后台，切换设备不再被前一路流的拆除拖慢；转移播放保留同步握手语义（错误与回滚口径不变）；装填后的握手失败（终端拒绝 SETUP、声卡消失等）经状态轮询收敛为每设备一次的 toast 与播控条闲置提示，下一曲装填即静默清除，三语新增对应词条。
- **百度网盘实时目录浏览直达挂载目录（`e19785f`）**：live 浏览以 `mount.remote_path` 为根，点击云源直接落在所选集合；带路径穿越校验（越界返回 400 配置错误且不发上游请求），返回条目的目录与值剥成挂载相对路径，已索引曲目仍按完整相对路径联查保持可播；WebDAV 行为不变。
- **控制台按设备隐藏配对/密码入口（`72ab921`）**：非 AirPlay 2 且未设密码（RAOP `pw`≠true）的 AirPlay 音箱不再展示配对与密码按钮，「需要密码」徽标同口径；移除配对入口保留，可播放例同步。
- **播放控制台频响背景连续缓动（`4c917a1`）**：帧间追踪的目标由离散采样改为轮询间隔内的滑行参考（约 1.2 个轮询周期余弦缓动），时间常数改为快起（≈140ms）慢落（≈380ms）并按频段加确定性散布，高度映射加 γ=1.35 与缓慢异相微扰，消除跟随 250ms 轮询节拍的机械感；reduced-motion 静态帧、隐藏页暂停与换曲瞬时重绘语义保持不变；前端缓存 `CACHE_VERSION` 随本批升到 v86。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.07 要点与指针；官网三语页面描述、下载指针与结构化数据同步 1.07。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.07。

**English**

- **Playback/browse hot paths decoupled (`4847328`, `69902a2`, `7f7ed03`)**: the store opens a read-only connection pool so hot browse and playback reads no longer queue behind the single writer; play counts aggregate through a maintained `tracks.play_count` column instead of grouping the whole play-history table; and the browse cache expires by library generation, so playback-history writes no longer flush it wholesale — the live listing's track join rides the pool too.
- **Async play requests with surfaced failures (`92f36e0`, `04d1ad8`, `bc0f529`)**: the play POST answers once the session is installed while the handshake and old-stream teardown finish in the background, so switching devices no longer waits on the previous stream; handoff keeps synchronous handshake semantics (errors and rollback unchanged); post-install handshake failures (a terminal refusing SETUP, a vanished sound card) surface through status polling as a one-shot toast per device and an idle player-bar hint, cleared silently at the next install, with new trilingual copy.
- **Baidu live browsing roots at the mount (`e19785f`)**: live browse now resolves from `mount.remote_path`, so opening a cloud source lands inside the picked collection; traversal outside the mount answers a 400 config error without an upstream call, entries carry mount-relative directories and values, and indexed tracks still join by their full relative path and stay playable; WebDAV behaviour is unchanged.
- **Per-device AirPlay console actions (`72ab921`)**: pairing and passcode buttons only appear on speakers that require them (AirPlay 2 or RAOP devices advertising a password); the remove action stays as the cleanup path, and the row test covers all three shapes.
- **Continuously eased console backdrop (`4c917a1`)**: between polls the curves chase a gliding reference (cosine ease over ~1.2 poll periods) instead of a teleported step; the chase becomes asymmetric (≈140 ms attack, ≈380 ms release) with a deterministic per-band spread, the height map gains a γ=1.35 curve and a slow out-of-phase wobble — the 250 ms poll heartbeat no longer reads as mechanical motion; reduced-motion static frames, hidden-tab pause and the snap on track change are unchanged; `CACHE_VERSION` climbs to v86.
- **Docs**: the four READMEs and `INSTALL.md` carry the 1.07 highlights and pointers; the trilingual website pages sync their descriptions, download pointers and structured data to 1.07.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.07.

## 1.06 — 2026-12-22

**中文**

- **按音箱的 RAOP 兼容模式（`7a62842`）**：部分第三方老接收器（如飞傲 SR11）会拒绝不带 Apple-Challenge 头的 RTSP ANNOUNCE 握手。播放设备管理为音箱开启「兼容模式」后，侧车按 `--encrypt` 加 `--am AirPort` 的形态发起加密 AirPlay 1 握手并在 .50 实机验证 ANNOUNCE/SETUP/RECORD 与持续播放全链路走通；开关只作用于 legacy RAOP 路线，原生 AirPlay 2 音箱不受影响且界面禁用并说明。`airplay_speakers` 新增 `compat` 列（增量迁移、不被发现扫描回写），新增 `POST /api/v1/airplay/devices/{id}/compat`，设备列表回显 compat/airplay2；翻转开关即重建或还原输出注册，从下一次播放生效且不打断当前曲目。
- **挂载管理非阻塞取锁（`50464c6`）**：扫描提交阶段长时间持锁，挂载的增删改、归档、挂载/卸载与连接检测此前阻塞排队（v1.05 当晚「服务端卡死」误报的根因）；六处生命周期入口与连接检测改为 TryLock，拿不到锁立即返回 409 + `library_busy`，三语词条与前端忙碌态、错误提示链路复用既有口径。
- **封面在线补全单进度条（`86ce7b8`、`0517cd2`）**：设置页封面补全卡片只保留累计进度条与说明行（补全进行中/补全完成/无缺封面专辑三态），移除统计宫格、详情折叠与参数标识行；立即补全与回滚保留；清理 17 条无引用词条、新增 5 条进度条词条（三语同步），`CACHE_VERSION` 升到 v84。
- **百度网盘源取链止血（`08cfdc0`）**：Open 取链不再走字符串路径的 metas 接口（494GB 级大文件报 errno 31296 的源头），改用列表条目自带的数字 fs_id 调 `filemetas` 批量接口（单次最多 100 个 id）；dlink 缓存 50 分钟、下载中途 404/403 作废重取一次，分页对齐 1000 并对 429/5xx 翻倍退避重试，上游 errno/show_msg/request_id 原样透出；RemoteClient 对外接口不变。
- **云源文件夹浏览与扫描解耦（`e2dda9a`）**：新增 `GET /library/browse/live`，百度/WebDAV 源按需单层实时列目录（游标分页、已索引曲目联查回整行保持可播），服务层 45 秒 TTL 缓存与同参并发合并；不支持实时列举的源返回 400 `live_browse_unsupported`；前端「文件夹」视图对云源改懒加载实时模式，加载中/空目录重试/失败重试三态齐备。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.06 要点与指针；官网三语页面同步 1.06 描述与下载指针。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.06；前端缓存 `CACHE_VERSION` 随本批升到 v84。

**English**

- **Per-speaker RAOP compatibility (`7a62842`)**: legacy RAOP receivers such as the FiiO SR11 reject RTSP ANNOUNCE handshakes that lack the Apple-Challenge header. Switching a speaker to compatibility mode in playback device management makes the sidecar negotiate the encrypted AirPlay 1 handshake (`--encrypt` plus `--am AirPort`), verified end to end on the SR11 through ANNOUNCE/SETUP/RECORD with sustained audio. The switch only affects the legacy RAOP path — native AirPlay 2 speakers are untouched and disabled with an explanation in the UI. `airplay_speakers` gains a scan-immune `compat` column, `POST /api/v1/airplay/devices/{id}/compat` lands, the merged device list echoes compat/airplay2, and toggling rebuilds or restores the output registration from the next playback without interrupting the current track.
- **Non-blocking mount management (`50464c6`)**: mount add/edit/delete/archive/mount/unmount and the connectivity probe used to queue behind the long lock held during scan commits (the root cause of the "frozen server" false alarm on the 1.05 night); all six lifecycle entries now TryLock and answer 409 + `library_busy` immediately, reusing the existing trilingual copy, busy states and error surfaces.
- **Single cover-fill progress bar (`86ce7b8`, `0517cd2`)**: the settings cover-fill card keeps only the cumulative progress bar and a three-state caption line (running / done / nothing missing), dropping the stat grid, details collapse and parameter line while fill-now and rollback stay; 17 unreferenced trilingual keys removed, 5 added; `CACHE_VERSION` moves to v84.
- **Baidu Netdisk link fix (`08cfdc0`)**: Open resolves stream links through the numeric fs_id batch `filemetas` API (up to 100 ids per call) instead of string-path metas, which failed with errno 31296 on 494GB-class files; dlinks cache for 50 minutes and are re-resolved once on mid-download 404/403, listing pages align to 1000 with doubling backoff on 429/5xx, and upstream errno/show_msg/request_id surface verbatim; the RemoteClient interface is unchanged.
- **Live cloud-source browsing (`e2dda9a`)**: `GET /library/browse/live` lists Baidu/WebDAV directories on demand, one level per call with cursor paging, joining indexed tracks back so they stay playable, behind a 45-second TTL cache with request coalescing; sources without live listing answer 400 `live_browse_unsupported`; the folders view lazy-loads cloud sources in live mode with loading/empty/retry and failed/retry states.
- **Docs**: the four READMEs and `INSTALL.md` carry the 1.06 highlights and pointers; the trilingual website pages sync their 1.06 descriptions and download pointers.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.06; the front-end `CACHE_VERSION` climbs to v84.

## 1.05 — 2026-12-22

**中文**

- **DLNA 渲染器离线判定修复（`036bdf2`）**：渲染器在线判定改按 SSDP 通告的存在周期，不再沿用终端心跳口径，修复播放控制台与拓扑把在网渲染器周期性误标离线、选中后播放失败的问题。
- **网盘扫描首个失败透出（`7c1bda0`）**：本轮首个音频文件读取失败的具体原因（路径＋原始错误）同步进入实时进度、扫描返回错误与服务端日志；日志每轮仅记一条，后续失败只累加计数。
- **读取失败率熔断与定时退避（`801bd4b`）**：网盘扫描观察满 50 个读取样本且失败占比不低于 90% 即中止本轮并返回 `ErrScanFailureRate`，中止前已读曲目照常入库、未见行全部保留、挂载保持挂载态以便随时手动更新扫描；触发熔断的源定时扫描以 1 小时起倍增退避、封顶 12 小时，窗口到期重开调度，一轮完整走通清零。
- **文件夹浏览持久快照与并发合并（`986f554`）**：新增 `browse_cache` 表，无筛选的 folders 目录页按规范化查询＋曲库代号持久缓存，冷请求不再每次全库扫描（约 2 秒），同参同代并发请求合并为一次计算；曲库代号持久化进 `server_state` 跨重启保留，扫描（含熔断中止路径）、音乐源编辑与播放历史写入触发整批失效；快照表随写入裁剪旧代号行并保留最新 512 条。
- **播放控制台信息行精简（`d06c7e3`）**：播放条不再渲染终端缓冲上方的连接状态、输出采样率与播放中/已暂停徽标，仅保留格式与异常披露类标记；删除随之无引用的 `m817`/`m877`/`outputRate`/`mixerOutputRate` 三语词条与 `outputRateTip` 辅助函数；`CACHE_VERSION` 升到 v83。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.05 要点与指针；官网三语页面同步 1.05 描述与下载指针。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.05；前端缓存 `CACHE_VERSION` 随本批升到 v83。

**English**

- **DLNA renderer offline judgement (`036bdf2`)**: renderer liveness now follows SSDP advertisement intervals instead of terminal heartbeats, fixing the periodic false-offline marks in the console and topology and the playback failures behind them.
- **Cloud-drive scan first-failure surfacing (`7c1bda0`)**: the concrete cause (path plus raw error) of the round’s first unreadable audio file rides in the live progress, the scan error and the server log — exactly one log line per round, later failures only increment the counter.
- **Read-failure-rate breaker and auto backoff (`801bd4b`)**: past 50 sampled describe attempts with a 90%+ failure share a cloud walk aborts with `ErrScanFailureRate`, committing what was already described, keeping unseen rows and leaving the mount mounted for a manual rescan; scheduled scans of a tripped source back off exponentially from one hour, doubling up to twelve, reopen when the window expires and clear after one full round.
- **Durable folder-browsing snapshots (`986f554`)**: a new `browse_cache` table stores unfiltered folders pages keyed by normalized query plus library generation, so cold clicks no longer pay the ~2-second full-library walk, and identical concurrent requests coalesce into one computation; the generation persists in `server_state` across restarts, scans (including the breaker path), source edits and play-history writes invalidate it, and the table prunes stale generations down to the newest 512 rows per write.
- **Console info-row badge trim (`d06c7e3`)**: the player bar drops the connection-state, output-rate and playing/paused badges above the terminal buffer readout, keeping only format and disclosure markers; the now-unreferenced `m817`/`m877`/`outputRate`/`mixerOutputRate` trilingual copy and the `outputRateTip` helper are removed; `CACHE_VERSION` moves to v83.
- **Docs**: the four READMEs and `INSTALL.md` carry the 1.05 highlights and pointers; the trilingual website pages sync their 1.05 descriptions and download pointers.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.05; the front-end `CACHE_VERSION` climbs to v83.

## 1.04 — 2026-12-21

**中文**

- **转换透明化（`02ef973`、`5d72442`）**：ALSA 直出（hw）打开失败回落 plug 时不再静默转换——终端以机器可读的 `alsa_plug_fallback` 前缀在 SETUP 应答中披露回落设备与原因，服务端状态投影为 `output_fallback`，控制台播放条与播放详情显示「回落输出」徽标，三语说明点名实际设备并说明采样格式由 ALSA plug 层转换、非硬件位完美直通，停播或切换设备即清除；SETUP 应答同时上报终端真实缓冲帧数（无上报的旧终端回落 4096），控制台剩余缓冲显示终端自身数值；S16 软音量在位完美之外叠加 TPDF 抖动，消除小音量渐弱的量化失真与细节丢失。
- **跳转中间态（`5954c12`）**：seek 打断转码链后、首帧写终端前，播放状态上报 `seeking`，控制台在播放中显示「正在跳转…」警示徽标，暂停态不显示，避免 DTS 等重开耗时数秒时进度看似不动。
- **安卓终端音量锁定说明（`ca229ae`）**：位完美（MQA/DoP）播放时音量滑杆禁用并在三语提示中说明原因（音量锁定为 100%）。
- **退出随机恢复顺序队列（`a168d3d`）**：`playback_queue` 新增持久化 `sequence_order`，进入随机时保存进入前的线性顺序；退出随机时恢复该顺序并把游标放回当前曲目（无保存顺序的旧行保持原顺序），随机模式下的编辑、入队与整队列替换同步维护 `sequence_order`。
- **实时曲目频谱背景（`354af49`、`c6c3be1`）**：服务端对正在推流的 PCM 做频谱分析（2048 点 FFT、12 Hz 更新、24 个对数频段），新增节点频谱查询接口 `/nodes/{id}/spectrum`；播放控制台每 250 ms 轮询并以平滑插值驱动频响背景，空闲或暂停时回落到中性曲线，仍遵守配色、DPR/帧率上限、隐藏标签页暂停与减弱动效静态帧；`CACHE_VERSION` 升到 v79。
- **移除重新随机按钮（`a81d023`）**：删除播放控制台「重新随机」按钮、`ply-reshuffle` 动作与三语词条，删除 `POST /nodes/{id}/queue/mode` 的 `reshuffle` 参数、`ReshuffleQueue`/`ReshuffleQueueDevice` 及 `reshuffle_not_supported` 错误；随机模式下入队自动重洗保留；`CACHE_VERSION` 升到 v80。
- **队列时长统一时钟格式（`1d6a746`）**：播放控制台队列总时长复用 `fmtDur`，与播放进度、曲目时长统一为补零时钟格式（不足 1 小时 `mm:ss`，达到 1 小时 `hh:mm:ss`），删除 `queueDurationHours`/`queueDurationMinutes` 文案，播放条与进度初始占位改为 `00:00`；`CACHE_VERSION` 升到 v81。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.04 版本要点与指针；官网三语页面同步 1.04 描述与下载指针；转换透明化主题包（P2-7 于 1.01 落地）在本批文档性收口。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.04；前端缓存 `CACHE_VERSION` 随本批升到 v82。

**English**

- **Conversion transparency (`02ef973`, `5d72442`)**: an ALSA hw-open failure that falls back to plug is no longer silent — the terminal discloses the fallback device and reason in the SETUP ack behind the machine-readable `alsa_plug_fallback` prefix, the server projects it as `output_fallback`, and the console's player bar and now-playing details show a "Plug fallback" badge whose trilingual tooltip names the actual device and explains that the sample format is converted by the ALSA plug layer rather than a bit-perfect hardware path; stopping or switching devices clears it. The SETUP ack now also carries the terminal's real buffer frames (older players fall back to 4096) so the remaining-buffer readout reflects the device, and S16 soft volume adds TPDF dithering whenever playback is not bit-perfect, removing quantisation crackle and detail loss in quiet fades.
- **Seeking transient state (`5954c12`)**: after a seek interrupts the transcode chain and before the first frame reaches the terminal, playback status reports `seeking` and the console shows a "Seeking…" warning badge while playing (suppressed when paused), so slow restarts such as DTS no longer look frozen.
- **Android volume-lock explanation (`ca229ae`)**: during bit-perfect (MQA/DoP) playback the Android console's volume slider is disabled with a trilingual tooltip stating why (volume locked at 100%).
- **Restore sequence order when leaving shuffle (`a168d3d`)**: `playback_queue` gains a persisted `sequence_order`; entering shuffle saves the pre-shuffle linear order, leaving shuffle restores it with the cursor placed on the current track (legacy rows without one keep their current order), and shuffle edits, enqueues and whole-queue replacements keep `sequence_order` in sync.
- **Live track-spectrum backdrop (`354af49`, `c6c3be1`)**: the server analyses the PCM being streamed (2048-point FFT, 12 Hz updates, 24 log-spaced bands) and adds a node spectrum endpoint `/nodes/{id}/spectrum`; the playback console polls it every 250 ms and drives the frequency-response backdrop with smooth interpolation, falling back to neutral curves when idle or paused while keeping palette, DPR/frame-rate caps, hidden-tab pausing and reduced-motion static frames; `CACHE_VERSION` moves to v79.
- **Remove the reshuffle button (`a81d023`)**: removes the console's Reshuffle button, `ply-reshuffle` action and trilingual copy plus the `reshuffle` parameter on `POST /nodes/{id}/queue/mode`, `ReshuffleQueue`/`ReshuffleQueueDevice` and the `reshuffle_not_supported` error; automatic re-shuffling on enqueue in shuffle mode stays; `CACHE_VERSION` moves to v80.
- **Unify queue durations to clock style (`1d6a746`)**: the console queue total reuses `fmtDur` and matches player progress and track durations in zero-padded clock style (`mm:ss` under an hour, `hh:mm:ss` from an hour); the `queueDurationHours`/`queueDurationMinutes` copy is removed and initial player/seek placeholders become `00:00`; `CACHE_VERSION` moves to v81.
- **Docs**: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md` and `INSTALL.md` carry the 1.04 highlights and pointers; the trilingual website pages sync their 1.04 descriptions and download pointers; the conversion-transparency wave (with P2-7 already landed in 1.01) closes here.
- **Unified release**: version pointers for the server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.04; the front-end `CACHE_VERSION` climbs to v82.

## 1.03 — 2026-12-21

**中文**

- **非 Debian 终端 tar.gz 自升级（`4f2e46f`）**：Agent 心跳上报 `upgrade_format`（有 dpkg 为 `deb`，仅 systemd 为 `tar.gz`），服务端按格式与构建类型下发 `hifihub-agent_<版本>_linux_<架构>[_audio].tar.gz`；终端校验 SHA256 后安全解压（拒绝绝对路径、`..` 与符号链接），原子替换 `/usr/local/bin/hifihub-agent` 并可选更新 systemd 单元，重启失败时尝试恢复；缺少 `systemctl` 明确报错，旧版 1.02 非 Debian 终端首次需用新版安装脚本手动升级。
- **切歌无声修复（`1ae85a9`）**：终端在 EOF 后复用 gapless 输出 handle 前先重新激活输出（ALSA `snd_pcm_prepare`、AAudio `requestStart`、USB 重启 pump），无法复用时完整重开；其他写失败重建播放器并重试当前 chunk，仍失败则以非致命 underrun 上报并释放句柄。
- **播放延迟直方图 panic 修复（`1628b2b`）**：`stageHist.quantile` 为 overflow 分桶索引钳制上界，避免 rank 落在 `+Inf` 桶时越界 panic，并补回归测试。
- **设备列表与播放控制台（`77163cb`、`df6226b`）**：设备列表把本机音频置顶并折叠播放设备；播放控制台新增频响背景，剩余缓冲改用终端自身缓冲数值（STATUS 投影字段不变），前端缓存 `CACHE_VERSION` 随之升到 v77 与 v78。
- **随机模式入队重洗（`8a919a0`）**：随机模式下入队新曲目时重新洗牌队列，当前（或自动播放的新）曲目锚定首位、游标归零。
- **文档**：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md` 与 `INSTALL.md` 同步 1.03 版本要点与指针；官网三语页面同步 1.03 描述与下载指针。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器镜像、MCP 插件、官网下载入口与安装脚本示例统一为 1.03。

**English**

- **tar.gz self-upgrade for non-Debian terminals (`4f2e46f`)**: the agent heartbeat reports `upgrade_format` (`deb` with dpkg, `tar.gz` with systemd only) and the server selects `hifihub-agent_<version>_linux_<arch>[_audio].tar.gz` by format and build flavour; the terminal verifies SHA256, unpacks safely (rejecting absolute paths, `..` and symlinks), atomically replaces `/usr/local/bin/hifihub-agent` with an optional systemd unit update, and restores the previous files when restart fails; missing `systemctl` returns a clear error, and 1.02 non-Debian terminals need one manual upgrade with the new installer first.
- **Silent track-switch fix (`1ae85a9`)**: the terminal reactivates the output before reusing a gapless handle after EOF (ALSA `snd_pcm_prepare`, AAudio `requestStart`, USB pump restart) and falls back to a full reopen when reuse fails; other write failures rebuild the player and retry the current chunk, then report one non-fatal underrun and release the handle.
- **Playback-latency histogram panic fix (`1628b2b`)**: `stageHist.quantile` clamps the overflow bucket index's upper edge so a rank landing in the `+Inf` bucket no longer panics, with a regression test.
- **Device list and playback console (`77163cb`, `df6226b`)**: the device list pins local audio first and folds playback devices; the playback console gains a frequency-response backdrop and shows the terminal's own buffer figure as the remaining buffer (STATUS projection fields unchanged), moving `CACHE_VERSION` to v77 and v78.
- **Reshuffle on enqueue in shuffle mode (`8a919a0`)**: enqueuing tracks in shuffle mode re-rolls the queue with the current (or autoplaying) track anchored first and the cursor reset to zero.
- **Docs**: `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md` and `INSTALL.md` carry the 1.03 highlights and pointers; the trilingual website pages sync their 1.03 descriptions and download pointers.
- **Unified release**: version pointers for the server, Linux agent, Android core and APK, build scripts, CI defaults, container images, MCP plugin, website downloads and installer examples all move to 1.03.

## 1.02 — 2026-12-20

**中文**

- **Safari 兼容与三语收口（`8766fb7`）**：修复旧版 Safari 上 `AudioContext.resume()` 回传 Promise 引发的 TypeError 及页面内容显示问题，补齐三语 404 页面、语言跳转与 WebAudio 行为，并完成三语文案收口。
- **语言审计回归修复（`86532cc`）**：修正三语控制台与终端界面在 i18n 语言审计中暴露的回归。
- **终端控制台精简与三语**：Linux/Windows 终端本机控制台精简为只读播放控制台并补齐繁中、简中、英文三语（`f836288`）；Android 终端控制台本地化为 zh-CN、zh-TW、en（`057c5cc`）。
- **前端缓存**：`sw.js` 的 `CACHE_VERSION` 升到 v76（`3907f0a`）。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器标签、MCP 插件与官网下载入口的版本指针统一升到 1.02。
- **「怎么连接」卡移到「关于我们」顶部**：设置页的连接信息卡从「管理员与偏好」移出，改为「关于我们」分区的第一张卡，并同步调整分区 shell、`SETTINGS_SECTION_LOADERS` 加载器注册与语言切换时的节点保留/重画逻辑（切换语言后 `#connect-card` 与 `#upd-body` 仍在「关于我们」内按缓存状态重绘）；首次引导完成页对 `settingsConnectShell()` 的复用保持不变。`cmd/zephyr-remote`（含 Windows 启动器三语文案）与 Linux 安装脚本中的旧路径提示同步改为「设置 → 关于我们 → 怎么连接」。
- **非 Debian 终端 SSH 自动安装**：`agent/packaging/install.sh` 全局仅依赖 `id`/`uname`/`mktemp`；检测到 `dpkg`、`dpkg-deb`、`apt-get` 与 systemd 时保留原 Debian/Ubuntu 流程，否则走静态 tar 安装分支：架构映射 `x86_64→amd64`、`aarch64→arm64`、`armv7l→armhf`，下载 `hifihub-agent_1.02_linux_<arch>.tar.gz`（`/dev/snd` 存在时先试 `_audio.tar.gz`，失败回退管理包），按 `SHA256SUMS` 尽力校验，安装二进制到 `/usr/local/bin/hifihub-agent`（0755），写入 `/etc/hifihub/agent.env` 与 `/etc/systemd/system/hifihub-agent.service`（`ExecStart=/usr/local/bin/hifihub-agent`、`EnvironmentFile`、`SupplementaryGroups=audio`），执行 `daemon-reload`/`enable --now`/`restart`；无 systemd 时明确报错，末尾提示不依赖 `hostname`/`journalctl`。
- **发布包与下载分发**：构建与音频脚本（含 Windows 导入）新增管理包与 `_audio.tar.gz`，进入 Agent 输出目录、服务端 `dist` 与 `SHA256SUMS`；`/dl/` 白名单与 Content-Type 支持 `.tar.gz`，CI 与 smoke-test 增加对应产物与下载断言；`INSTALL.md` 补齐非 Debian 安装、音频优先与回退、路径、服务单元、卸载与排障说明。
- **Agent 非 Debian 兼容**：`sysinfo.EvaluateCompatibility` 将非 Debian 发行版及缺少 apt/dpkg 降级为 warning 与能力标记，systemd 仍为必需；无 dpkg/apt-get 时目录应用安装、移除、系统依赖安装与 Agent deb 自升级返回明确错误而不崩溃；`remote` 探测/安装兼容 `/usr/local/bin/hifihub-agent`；补单测。
- **官网一句话安装脚本**：新增 `docs/install.sh`（Linux 服务端 bootstrap）与 `docs/install.ps1`（Windows 服务端 bootstrap），由 GitHub Pages 托管为 `https://zephyr.hk/install.sh` 与 `https://zephyr.hk/install.ps1`。Linux 命令 `curl -fsSL https://zephyr.hk/install.sh | sudo bash` 自动定位最新 Release（`--version 1.02` 指定版本），按架构选择管理包或 `--audio` 音频包（仅 amd64/arm64），用同一 Release 的 `SHA256SUMS` 校验后解压并执行包内现有 `server/install.sh`；需要 root、systemd、curl/wget、tar、sha256sum，`--dry-run` 只打印解析结果。Windows 命令 `powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"` 自动定位最新 Release（`$env:ZEPHYR_VERSION='1.02'` 指定版本），下载现有 `setup.exe` 并用 `SHA256SUMS` 校验后静默安装到既有安装目录与任务，再调用 `start.ps1` 前台启动；仅支持 Windows amd64（ARM64 走 x64 模拟，不支持 32 位），无 Windows 音频版，保存为文件后可用 `-Version`/`-DryRun`/`-NoStart`。`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 与官网 `docs/index.html`、`docs/zh.html`、`docs/en.html` 安装区同步为一句话命令，保留手动/离线路径，官网补容器 `docker run` 卡片；同时修正 README 中「连接信息卡并入管理员与偏好」为「关于我们」。

**English**

- **Safari compatibility and trilingual polish (`8766fb7`)**: fixes older Safari's `AudioContext.resume()` Promise TypeError and page-reveal issues, completes the trilingual 404 pages, language routing and WebAudio behaviour, and finishes the trilingual copy pass.
- **Language audit regressions (`86532cc`)**: resolves the regressions surfaced by the i18n language audit across the trilingual consoles and terminal interfaces.
- **Terminal console slimming and localisation**: the Linux/Windows terminal local console becomes a read-only playback console with zh-Hant/zh-Hans/en UI (`f836288`); the Android terminal console is localized in zh-CN, zh-TW and en (`057c5cc`).
- **Front-end cache**: `CACHE_VERSION` in `sw.js` reaches v76 (`3907f0a`).
- **Unified release**: version pointers for the server, Linux agent, Android core and APK, build scripts, CI, container tags, MCP plugin and website downloads all move to 1.02.
- **The connect card moves to the top of About**: the settings connect-info card leaves Administrator & preferences and becomes the first card of the About section; the section shell, `SETTINGS_SECTION_LOADERS` registration and the language-switch retention/repaint logic move with it (after a language repaint, `#connect-card` and `#upd-body` both stay in About and repaint from cached state), while the onboarding completion card keeps reusing `settingsConnectShell()` unchanged. Old path hints in `cmd/zephyr-remote` (including the Windows launcher's three-language copy) and the Linux install script now read Settings → About → How to connect.
- **SSH auto-install for non-Debian terminals**: `agent/packaging/install.sh` now checks only `id`/`uname`/`mktemp` globally; when `dpkg`, `dpkg-deb`, `apt-get` and systemd are present it keeps the existing Debian/Ubuntu flow, otherwise it takes the static-tar path: architecture mapping `x86_64→amd64`, `aarch64→arm64`, `armv7l→armhf`, downloads `hifihub-agent_1.02_linux_<arch>.tar.gz` (trying `_audio.tar.gz` first when `/dev/snd` exists and falling back to the management package), verifies best-effort against `SHA256SUMS`, installs the binary at `/usr/local/bin/hifihub-agent` (0755), writes `/etc/hifihub/agent.env` and `/etc/systemd/system/hifihub-agent.service` (`ExecStart=/usr/local/bin/hifihub-agent`, `EnvironmentFile`, `SupplementaryGroups=audio`), and runs `daemon-reload`/`enable --now`/`restart`; it fails clearly when systemd is absent, and its closing hints no longer depend on `hostname`/`journalctl`.
- **Release bundles and download serving**: the build and audio scripts (including the Windows importer) now produce the management and `_audio.tar.gz` bundles into agent output, server `dist` and `SHA256SUMS`; the `/dl/` allowlist and Content-Type accept `.tar.gz`, CI and the smoke test assert the new artifacts and downloads, and `INSTALL.md` documents non-Debian install, audio-first fallback, paths, the service unit, uninstall and troubleshooting.
- **Non-Debian agent compatibility**: `sysinfo.EvaluateCompatibility` downgrades non-Debian distributions and missing apt/dpkg to warnings plus capability flags while systemd stays required; without dpkg/apt-get, directory-app install/remove, system dependency install and agent deb self-upgrade return clear errors instead of crashing; `remote` probe/install accept `/usr/local/bin/hifihub-agent`; unit tests added.
- **Official one-line installers**: `docs/install.sh` (Linux server bootstrap) and `docs/install.ps1` (Windows server bootstrap) are added and served by GitHub Pages as `https://zephyr.hk/install.sh` and `https://zephyr.hk/install.ps1`. The Linux command `curl -fsSL https://zephyr.hk/install.sh | sudo bash` resolves the latest Release (or `--version 1.02`), picks the management or `--audio` bundle by architecture (amd64/arm64 only), verifies it against the same Release's `SHA256SUMS`, then unpacks and runs the existing `server/install.sh`; it requires root, systemd, curl/wget, tar and sha256sum, and `--dry-run` only prints the resolved version, asset and URL. The Windows command `powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"` resolves the latest Release (or `$env:ZEPHYR_VERSION='1.02'`), downloads and verifies the existing `setup.exe` against `SHA256SUMS`, installs it silently into the existing install directory and tasks, then runs `start.ps1` in the foreground; Windows amd64 only (ARM64 runs via x64 emulation, no 32-bit), no Windows audio server edition, and a saved script accepts `-Version`/`-DryRun`/`-NoStart`. `README.md`, `README.cn.md`, `README.en.md`, `README.zh-Hant.md`, `INSTALL.md` and the website install sections in `docs/index.html`, `docs/zh.html` and `docs/en.html` now lead with the one-line commands while keeping the manual/offline paths, and the website gains a container `docker run` card; the README line about the connect card is corrected from administrator and preferences to About.

## 1.01 — 2026-12-20

**中文**

- **合流发布**：`feat/settings-polish` 与 `feat/shuffle-ux` 合入 `main`；两条分支都把 `sw.js` 的 `CACHE_VERSION` 从 v73 升到 v74，合并后统一为 v74。服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器标签与官网下载入口的版本指针统一升到 1.01。
- **设置页继续打磨**：音乐源行操作收进「更多…」菜单，封面在线补全增加本轮进度条与「已处理 / 总数 / 已解决 / 待重试」摘要并在补全进行中轮询刷新；维护、备份与恢复、数据清理与歌词清理拆分为各自独立的忙碌态，按钮显示对应处理中文案；连接信息卡并入「管理员与偏好」，授权信息分区只保留密钥管理；同步三语词条与设置页测试。
- **随机队列拖动与重新随机**：随机播放中的队列允许直接拖动调整顺序，单条移动与整表改写都保持 shuffle 模式并按新顺序播放；播放控制台新增「重新随机」按钮，调用 `POST /nodes/{id}/queue/mode` 带 `reshuffle:true`，当前曲锚定首位后重新 Fisher-Yates 并置 `position=0`，普通模式请求仍保持幂等；安卓控制台队列行标注「随机播放中」，Linux 终端本地控制台显示播放模式并在随机/列表循环下允许上一首/下一首边界环绕；补队列与媒体 API 测试。
- **验证**：`CGO_ENABLED=0 go test ./...`（根模块与 agent）及前端 `node --test` 全绿（agent 的 `internal/enrollment` 目录权限用例需以非 root 用户运行；root 下仅该环境敏感用例失败，切换 nobody 后通过）。

**English**

- **Merged release**: `feat/settings-polish` and `feat/shuffle-ux` land on `main`; both branches had moved `CACHE_VERSION` in `sw.js` from v73 to v74, and the merged tree keeps v74. Version pointers for the server, Linux agent, Android core and APK, build scripts, CI defaults, container tags and website download links all move to 1.01.
- **Settings polish**: music-source row actions fold behind a more menu; online cover fill gains a per-pass progress bar with processed / total / resolved / pending counts and polls while a fill is running; maintenance actions, backup and restore, cleanup and lyric-cache cleanup each get their own busy state and in-progress label; the connect card moves into administrator and preferences, leaving the authorization section to key management; three-language copy and settings tests follow.
- **Draggable shuffled queues and reshuffle**: a shuffled queue can now be drag-reordered, with both single-item moves and whole-table edits staying in shuffle mode and playing the new order; the player console gains a reshuffle button that calls `POST /nodes/{id}/queue/mode` with `reshuffle:true`, anchoring the current track first, re-running Fisher-Yates and setting `position=0`, while plain mode requests stay idempotent; the Android console marks shuffled rows and the Linux terminal local console shows the playback mode and wraps prev/next at queue edges in shuffle/loop-all; queue and media API tests follow.
- **Verification**: `CGO_ENABLED=0 go test ./...` (root module and agent) and the front-end `node --test` suite are green (the agent's `internal/enrollment` directory-permission case needs a non-root user; under root only that environment-sensitive case fails and it passes as nobody).

## 1.0 — 2026-12-20

**中文**

- **断线自动续播（T12 阶段二）**：终端短暂断线（30 秒窗口内）后回线，服务端按断点位置（pts 换算毫秒）自动续播当前曲目，断线期间 agent 保持 PCM 缓冲驻留；若断线期间队列有任何变动（跳转/重排/清空）则放弃续播，并向已回线的终端补发一条 STOP 释放声卡；不可回跳的转码链自动回落到整曲重放。
- **轨间衔接优化（T10 阶段一）**：STOP 帧支持可选的 advance 提示，EOF 自动切曲随带该提示（用户手动停止则不带）；agent 在 5 秒窗口内同设备同格式曲目复用已持有的输出 handle，缩短连续曲目间的空档；窗口超时或格式变化回落到既有关闭-重开路径。
- **设备拔出降级链（T13 · device_gone）**：ZAT 协议新增机器可读的 `device_gone` 错误码，Linux ALSA / Android AAudio / Windows waveOut 三平台在输出设备消失时按非致命错误上报；服务端按「节点默认输出 → 终端 default → 按 sort 扫描其它已激活输出 → 全不可用则清续播标记、停播并向控制台给出点名原因的提示」逐级降级，Windows 侧因 waveOut 无设备变更回调采用 2 秒热插拔轮询 + errno 探测的双路径幂等检测，未激活会话的降级同样受激活门禁约束。
- **播放历史钉选与队列单项操作（T18）**：「最近听过」新增服务端持久化的 `recent_pins` 短路表（按 kind 键控，专辑/艺人日后可直接加入），列表 pin 条目优先返回，`POST /api/v1/history/pin` 暴露在 play 层；控制台历史行新增 pin 按钮，点击不重排 DOM；队列新增单项移除/移动端点，播放器面板可直接对单条操作。
- **UE/UI 第二波次 · 接入链与手机基本盘**：连接信息卡集中展示控制台地址；配对码可打印、扫码即消费；mDNS 主机名转正并钉进证书；文档把手机引导到 `.local` 控制台入口并对齐 APK 流程；抽屉与播放器模态接入浏览器历史栈（返回键先关层再退页）；新增防抖断线横幅、队列添加失败重试态与导出报错可见化；触控尺寸与输入防放大扩展到 980px 断点；壳层快照 stale-while-revalidate、预压缩资产缓存并钉死 gzip ETag 契约；播放器改读队列快照与曲库分页窗口；总览页可一键续播上次播放上下文。
- **UE/UI 第二波次 · 终端健康与播放链路可观测**：各后端的输出欠载计数随 STATUS 上报、服务端把本机 sink 供流投影为端点状态，前端徽标与端点缓冲水位 meter 端到端打通；起播按四个里程碑逐终端打点直方图；心跳采样写入有界终端指标环表，终端详情抽屉展示 7 天资源趋势图；`agent-logs` 一键远程取终端最近日志（密钥脱敏）并配控制台日志抽屉。
- **UE/UI 第二波次 · 水位闭环、换址与升级切面**：缓冲状态分级上报并按分级闭合 pacing，播放器水位由端到端投影驱动（T6）；终端对已迁移的服务端地址免重启热切换（T11）；升级失败按阶段归类并在前端展示安卓待确认行（T23），发现扫描与 agent 回退端口可覆写，SSH 安装完成后直接指向授权门禁。
- **UE/UI 第二波次 · 终端侧、远端与前端收敛**：终端控制台新增本机睡眠定时与队列跳转；安卓播放通知带 MediaStyle 传输控件；zephyr-remote 获得播放列表 ls/show/play 动词与只读 DSP 面板；Linux 与安卓终端控制台新增最近历史面板（P2-4）；前端「同一事实多路读取」收敛——会话鉴权单一读取器、许可证管理只留设置页、/nodes 共享读取、时钟与注册包装归一、终端抽屉改差异重绘；队列拖拽手柄加触感反馈，随机态也可拖动调整顺序，最近听过卡片长出常听列表与历史整理。
- **UE/UI 第二波次 · 设置页打磨与安全（S1/S3/S5 · T19 · T2/P2-5 文档）**：音乐源操作折进「更多」菜单，封面补全磁贴折进详情行，冗长设置文案折成一句话结论；终端本地控制台新增 `HIFIHUB_AGENT_LOCAL_READONLY_AUTH` 开关（默认关）把只读请求也置于鉴权之后；文档补 Windows 房间定位（T2）与远程访问指引（P2-5）。
- **i18n 死键审计门禁（S6）**：新增零依赖脚本 `scripts/i18n-deadkeys.cjs`（锚点 + 括号配平 + `vm` 静态求值，685 文件语料），挂在 CI 前端套件之后作为报告门禁；死键基线归零，最后一个 `topology.intro` 已删除。
- **线上问题修复**：SSH 探测修复——目标机缺 `hostname` 命令（exit 127）不再打断探测，改读 `/proc` 并以 `uname -n` 兜底，信息性探测失败被容忍，共享命令输出串行化；百度网盘源就地重新授权——音乐源行新增重新授权按钮，刷新 token 并重新挂载，目录、索引与扫描设置全部保持不变，旧 token 无 `expires_at` 也可信任、鉴权失败自动刷新并持久轮换结果，webdav/baidu 源的「连接测试」不再被卡住；随机模式下整专辑/歌单替换队列时按请求首曲锚定重洗，不再尾部顺接，入队/插入/跳转前先物化遗留的随机行；随机态队列允许直接拖动调整顺序（单条移动与整表改写均保持 shuffle 模式并按新顺序播放），播放控制台新增「重新随机」（`POST /nodes/{id}/queue/mode` 带 `reshuffle:true`，当前曲锚定首位后重新 Fisher-Yates，`position=0`，不带参数仍幂等），安卓控制台队列行标注「随机播放中」，Linux 终端本地控制台显示播放模式并在随机/列表循环下允许边界切歌继续环绕。
- **前端缓存**：`sw.js` 的 `CACHE_VERSION` 从 v64 升到 v74（i18n 审计批次 v72、线上修复批次 v73、随机队列交互批次 v74）。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器标签、MCP 插件及官网下载入口的版本指针统一升到 1.0（commit 4e34343）。

**English**

- **Resume after brief disconnects (T12 phase two)**: when a terminal that dropped for less than the 30-second window reconnects, the server auto-resumes the interrupted track from the break point (pts converted to milliseconds) while the agent parks its PCM buffer across the outage; any queue change during the outage (jump, reorder, clear) abandons the resume and a release STOP is filed to the reconnected terminal so the sound card frees; transcoding chains that cannot seek back fall back to replaying the track from the top.
- **Tighter track transitions (T10 phase one)**: STOP frames carry an optional advance hint, which EOF-driven auto-advance now attaches (a user stop does not); within a 5-second window the agent reuses the output handle it already holds on the same device for a same-format track, shrinking the gap between consecutive tracks, and falls back to the existing close-and-reopen path on timeout or format change.
- **Device-removal demotion chain (T13 · device_gone)**: the ZAT protocol gains a machine-readable `device_gone` error code and all three platforms (Linux ALSA, Android AAudio, Windows waveOut) report a vanished output device as non-fatal; the server demotes along node-default → terminal-default → other activated outputs in sort order →, with none left, clearing the resume mark, stopping and surfacing a reason-naming notice to the console. Windows detects removal through an idempotent poll-plus-errno pair (a 2-second hotplug cadence) because waveOut delivers no device-change callback, and demotion honours the activation gate.
- **Pinned history and single-item queue actions (T18)**: the recent-listening drill gains a persisted server-side `recent_pins` shortlist (kind-keyed so albums/artists can join later without a migration), pinned entries lead the list, and `POST /api/v1/history/pin` is exposed on the play tier; console history rows grow a pin button that repaints without reordering the DOM, and new queue item remove/move endpoints power single-item actions in the player panel.
- **UE/UI second wave · access chain and phone basics**: a connect-info card surfaces the console addresses; pairing codes print and are consumed on scan; the mDNS hostname is formalised and pinned into the certificate; docs route phones to the `.local` console entry; drawers and the player modal join the browser history stack; a debounced disconnect banner, queue-add retry state and visible export failures arrive; touch sizing and the input zoom guard extend to 980px; the shell snapshot goes stale-while-revalidate with precompressed asset caching on a pinned gzip ETag contract; the player reads queue snapshots and paged library windows; and the overview resumes the last playback context in one tap.
- **UE/UI second wave · terminal health and playback observability**: per-backend output underrun counts ride STATUS up through the server's local-sink feed projection to the front-end badge and an endpoint buffer water-level meter; start-of-play is histogrammed across four milestones per terminal; heartbeats sample into a bounded terminal-metrics ring table shown as a 7-day resource trend chart in the detail drawer; and `agent-logs` fetches the most recent terminal journal remotely with secret redaction, surfaced in a console log drawer.
- **UE/UI second wave · water-level loop, endpoint hot-switch and upgrade facets**: buffer state is reported in stages and the pacing loop closes on them, driving the player water level from the end-to-end projection (T6); a moved server endpoint is hot-switched without restarting the terminal (T11); upgrade failures are classified by stage with android awaits surfaced (T23), discovery sweep and agent fallback ports become overridable, and a finished SSH install points straight at the authorization gate.
- **UE/UI second wave · terminal side, remote control and front-end convergence**: the terminal console gains local sleep timers and queue jump; the Android playback notification carries MediaStyle transport controls; zephyr-remote grows playlist ls/show/play verbs plus a read-only DSP panel; Linux and Android console panels show recent history (P2-4); multi-reader convergence lands — one session reader for auth, settings as the only license surface, a shared reader for /nodes, one clock and one register wrapper, and terminal drawers repaint by diff; the queue drag handle arms with haptics and works in shuffle mode too, and the recent-listening card grows frequent views and history tidy-up.
- **UE/UI second wave · settings polish and security (S1/S3/S5 · T19 · T2/P2-5 docs)**: music-source actions fold behind a more menu, cover-fill tiles rebalance behind a details row, and long setting texts collapse into one-line conclusions; terminals gain the `HIFIHUB_AGENT_LOCAL_READONLY_AUTH` switch (default off) gating local console reads behind auth; docs spell out the Windows room options (T2) and add remote-access guidance (P2-5).
- **i18n dead-key audit gate (S6)**: a new zero-dependency script `scripts/i18n-deadkeys.cjs` (anchor plus brace balancing plus `vm` static evaluation over a 685-file corpus) runs as a report gate after the front-end suite in CI; the dead-key baseline is now zero, with the last one (`topology.intro`) deleted.
- **Online-issue fixes**: the SSH probe survives a target without `hostname` (exit 127) by reading `/proc` with a `uname -n` fallback, tolerating informational probe failures and serialising shared command output; Baidu Netdisk sources re-authorize in place — a re-authorize button on the source row refreshes the token and remounts while the folder, index and scan settings stay untouched, legacy tokens without `expires_at` are trusted, auth errors refresh and persist rotated tokens, and the connection test no longer blocks for webdav/baidu sources; and in shuffle mode an album/playlist replacing the whole queue re-shuffles anchored on the requested first track instead of tail-appending, with legacy shuffle rows materialised before enqueue/insert/jump edits; shuffled queues can also be drag-reordered (both single-item moves and whole-table edits keep shuffle mode and play the new order), the console gains a reshuffle action (`POST /nodes/{id}/queue/mode` with `reshuffle:true` anchors the current track first and re-runs Fisher-Yates at `position=0`; plain mode requests stay idempotent), the Android console marks shuffled rows with 「随机播放中」, and the Linux terminal local console shows the playback mode and lets prev/next wrap at the queue edges in shuffle/loop-all.
- **Front-end cache**: `CACHE_VERSION` in `sw.js` steps from v64 to v74 (v72 with the i18n audit batch, v73 with the online-issue fixes, v74 with the shuffle UX batch).
- **Unified release**: the version pointers for the server, Linux agent, Android core and APK, build scripts, CI defaults, container tags, the MCP plugin and website download links all move to 1.0 (commit 4e34343).

## 0.99 — 2026-12-20

**中文**

- **拓扑视图新增「网络播放设备」层**：设备拓扑页在 服务器→终端→终端挂载输出 链路之外，把在线的网络播放设备（DLNA renderer、AirPlay 扬声器等）作为独立一层展示，逐台给出启用状态与失败原因，网络输出不再只藏在设备列表里。
- **手机底部导航：投屏快捷换成播放列表**：控制器模式的底部导航撤掉投屏快捷入口，原位换成播放列表直达。
- **终端健康白盒化**：agent 心跳增报进程级 CPU/内存（读 `/proc/self`）与占用 DAC 的进程名；控制台终端卡把「整机 / agent 自身」两组占用分开显示，并直接列出占用 DAC 的进程名；告警规则新增终端离线（`node_offline`）、温度 ≥80 °C（`node_temp`）、CPU ≥90 %（`node_cpu`）三条，复用 ack 后 24 小时静默迟滞防止告警噪音。
- **红外遥控音量键落地**：`KEY_VOLUMEUP`/`KEY_VOLUMEDOWN`/`KEY_MUTE` 映射为音量步进（±5 %）与静音切换，以 ZAT snapshot 音量为单一真值，与控制台滑杆保持同步。
- **断线重连激进退避**：断线后前 30 秒改用 1s,1s,2s,2s…（封顶 5s）的快速重试序列，短闪断秒级恢复；超出窗口回到原倍增序列，重试上限不变。
- **安全收口：pinned 终端拒绝明文回落**：已持有 SPKI pin 的终端在 TLS 探测超时或握手失败时不再回落明文——这是此前唯一的安全降级路径；拒绝原因写入快照 Detail 供控制台展示。
- **播放器显示真实输出率**：展示协商出的 `output_rate`，源率与输出率不一致时给出警示徽章与解释提示。
- **PWA 离线冷启动修复**：`ZEPHYR_CONFIG` 内联进 `index.html` 并删除 `server-config.js`——离线预缓存清单此前唯独漏掉该文件，断网冷启动会直接抛错。
- **前端护栏与清理**：新增 ACT/CHG 静态一致性测试（`data-act` 生产者×注册表双向比对，动态键走显式白名单）；按确证清单删除死词条键、孤儿动作与零调用函数；删除无调用方的 album-regroup 维护 API 两条路由。
- **并发补强**：alerts 数据双写路径共享序号，旧响应不再落地；拓扑刷新做 busy 合并；AirPlay 配对轮询在标签页隐藏时跳过。OAuth 弹窗探测 interval 有意不加 hidden 守卫——切到弹窗时控制台必然处于 hidden。
- **前端缓存**：`sw.js` 的 `CACHE_VERSION` 递增到 v64（0.98 为 v61，导航线 v62、拓扑线 v63、本批 v64）。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认值、容器标签、MCP 插件及官网下载入口统一为 0.99。
- **收口状态**：合并发布线已收口。main 依次并入 `feat/controller-nav-playlists`（合并提交 54d8f63）、`feat/topology-net-playback-devices`（1ba8ca8，唯一冲突是 `sw.js` 的 `CACHE_VERSION` v62/v63，取 v63）与 `feat/first-batch-099`（1af15e6），版本指针提交 f9688e0 统一升到 0.99。消息中心线的迁移顺序疑虑已排查：`KindRebootRequired` 与 `migration_delete_node_offline_alerts_v1` 守卫的一次性 DELETE 在 0.98 基底（8a03724）内已存在且线上已消费该键，与本批新增的 `node_offline` 告警规则不存在顺序冲突。测试：根模块 41 ok、agent 23 ok、zat 3 ok 全绿；前端 723 例通过 722，1 例失败为 `site-landing.test.cjs` 既有 CRLF 基线。产物先以本机构建（`vcs.revision` f9688e0，22,470,816 字节，sha256 前 16 位 `4418097a7ca154d3`）部署到 zephyr.local（192.168.0.42）验证通过；tag 线 CI 发布后二次换装，线上改用 GitHub Release 资产 `Zephyr-HiFi-Kit-server-0.99.tar.gz` 内的 `hifihub-server-linux-amd64`（22,458,528 字节，sha256 前 16 位 `551f46c4af919204`，两端一致，内嵌 `vcs.revision` 正是标签提交 `f9688e0`），因此线上二进制与 Release 资产就是同一份。两次换装备份依次是 `/var/backups/hifihub-server.prev-f9688e0-20261220-074355` 与 `/var/backups/hifihub-server.prev-4418097a-20261220-080428`，均用 `cat | ssh` 上传（dropbear 无 scp）、`install -m 0755` + `mv` 原子改名 + `systemctl restart`，`is-active` 回 active，`/api/v1/health` 回 `version: 0.99`、`play_gate:true`、`signature_mode:enforce`，日志显示 music 源 `restored=1`、终端 n-30ce27ec 以 tls1.3 回连。线上 `sw.js` 为 v64，静态资产下发 ETag（`app.js` `cc90137102eb91bd`、`style.css` `0c59468c4ceed742`、`settings.js` `894c0078b2a44429`、`sw.js` `10cee85c2f143b2c`、`topology.js` `620c45ff77b5a698`、`terminal-center.js` `1d557fb97df3ef59`）与 `f9688e0` 树内对应 blob 的 sha256 前 16 位逐一相符（仓库 blob 本身即 LF）。
- **推送与发布**：main 推送到 `origin`（顶端 f9688e0）后在该顶端打标签 `v0.99`。tag 线 run 50555965504 的 meta/build/windows/android/android-aaudio/audio×3/audio-armhf/nas-image×2/nas-manifest/e2e 全部作业绿，`publish-release` 成功：Release「Zephyr HiFi Kit v0.99」由草稿转正式并带 21 项资产，SHA256SUMS 20 行与 GitHub API 资产 digest 逐项一致；main push 线 run 50555944679 同样全绿，`publish-release` 与 `nas-manifest` 按非标签事件预期 skipped。本收口提交随后推送 main（仅文档，不改代码）。

**English**

- **The topology view gains a network playback device layer**: beyond the server → terminal → terminal-attached-outputs chain, the devices topology page now lists online network playback devices (DLNA renderers, AirPlay speakers and the like) as their own layer, each with its enabled state and failure reason, so network outputs no longer live only in the device list.
- **Phone bottom navigation: the cast shortcut becomes playlists**: the controller's bottom bar drops the cast shortcut and puts a direct playlists entry in its place.
- **Terminal health goes white-box**: the agent heartbeat now reports process-level CPU and memory (read from `/proc/self`) and the name of the process holding the DAC; console terminal cards split whole-machine from agent-own usage and name the DAC-holding process directly; alerting gains node_offline, node_temp (≥80 °C) and node_cpu (≥90 %) rules that reuse the 24-hour post-acknowledgement silence hysteresis to keep noise down.
- **IR remote volume keys**: KEY_VOLUMEUP/VOLUMEDOWN/MUTE map to ±5 % volume steps and mute toggle, with the ZAT snapshot volume as the single source of truth, staying in sync with the console slider.
- **Aggressive reconnect backoff**: for the first 30 seconds after a drop, reconnects retry on a 1s,1s,2s,2s… schedule capped at 5s so brief flickers recover within seconds; past the window the original doubling sequence resumes with the same ceiling.
- **Security close-out: pinned terminals refuse the plaintext fallback**: a terminal that already holds an SPKI pin no longer falls back to plaintext when a TLS probe times out or the handshake fails — previously the only security downgrade path; the refusal reason is written into the snapshot Detail for the console to show.
- **Players show the real negotiated output rate**: the negotiated `output_rate` is displayed, with a warning badge and an explanatory hint when the source rate differs from the output rate.
- **PWA offline cold start fixed**: `ZEPHYR_CONFIG` is inlined into `index.html` and `server-config.js` is deleted — the offline precache manifest was missing exactly that file, so a cold start without network threw.
- **Front-end guardrails and cleanup**: a new ACT/CHG static consistency test compares `data-act` producers against the registry in both directions with dynamic keys behind an explicit allowlist; dead catalogue keys, orphan actions and zero-call functions are deleted per the confirmed list; the two callerless album-regroup maintenance API routes are removed.
- **Concurrency hardening**: the alerts dual-write paths share a sequence number so stale responses can no longer land, topology refreshes coalesce while busy, and AirPlay pairing polling skips hidden tabs. The OAuth popup probe interval deliberately gets no hidden guard — switching to the popup necessarily hides the console.
- **Front-end cache**: `CACHE_VERSION` in `sw.js` steps to v64 (v61 in 0.98; v62 on the navigation line, v63 on the topology line, v64 for this batch).
- **Unified release**: the server, Linux agent, Android core and APK, build scripts, CI defaults, container tags, MCP plugin and website download links all move to 0.99.
- **Closing state**: the merged release line is closed. main took `feat/controller-nav-playlists` (merge 54d8f63), `feat/topology-net-playback-devices` (1ba8ca8; the only conflict was `CACHE_VERSION` v62 vs v63 in `sw.js`, resolved to v63) and `feat/first-batch-099` (1af15e6), and version-pointer commit f9688e0 raised everything to 0.99. The message-center migration-order concern was checked and cleared: `KindRebootRequired` and the `migration_delete_node_offline_alerts_v1`-guarded one-shot DELETE already live in the 0.98 base (8a03724) and the key is consumed on the production box, so the new `node_offline` alert rule cannot collide with it. Tests: root module 41 ok, agent 23 ok, zat 3 ok, all green; 722 of 723 front-end cases pass, the single failure being the known site-landing CRLF baseline. The first generation came from the local build (`vcs.revision` f9688e0, 22,470,816 bytes, sha256 starting `4418097a7ca154d3`) and was deployed to zephyr.local (192.168.0.42); after the tagged CI pipeline published, the box was swapped a second time to `hifihub-server-linux-amd64` taken out of the GitHub Release asset `Zephyr-HiFi-Kit-server-0.99.tar.gz` (22,458,528 bytes, sha256 starting `551f46c4af919204`, identical on both ends, embedded `vcs.revision` exactly the tag commit `f9688e0`), so the live binary and the released asset are the same build. Backups: `/var/backups/hifihub-server.prev-f9688e0-20261220-074355` then `/var/backups/hifihub-server.prev-4418097a-20261220-080428`; each swap went over `cat | ssh` (dropbear has no scp) with `install -m 0755`, an atomic `mv` and `systemctl restart`, leaving the unit active with `/api/v1/health` reporting `version: 0.99`, `play_gate:true`, `signature_mode:enforce`, and the log showing the music source `restored=1` plus terminal n-30ce27ec reconnecting over tls1.3. Live `sw.js` is v64 and the served asset ETags (`app.js` `cc90137102eb91bd`, `style.css` `0c59468c4ceed742`, `settings.js` `894c0078b2a44429`, `sw.js` `10cee85c2f143b2c`, `topology.js` `620c45ff77b5a698`, `terminal-center.js` `1d557fb97df3ef59`) equal the first 16 hex of the sha256 of the corresponding blobs under tag commit `f9688e0` (the repository blobs are LF-native).
- **Push & release**: main was pushed to `origin` at f9688e0 and the tag `v0.99` was set on that tip. Tag-line run 50555965504 came back green on every job — meta, build, windows, android, android-aaudio, audio×3, audio-armhf, nas-image×2, nas-manifest and e2e — and `publish-release` turned the draft into the formal Release “Zephyr HiFi Kit v0.99” with 21 assets; all 20 SHA256SUMS lines match the GitHub API asset digests one by one. Main push-line run 50555944679 is green as well, with `publish-release` and `nas-manifest` skipped as expected for a non-tag event. This closing commit follows to main afterwards (documentation only, no code changes).

## 0.98 — 2026-12-20

**中文**

- **播放设备回到侧栏，恢复可展开分组**：0.97 收成单入口的「播放设备」重新展开为「拓扑 / 设备列表 / 软件包与源」三个子项。展开态记在 `XP.devicesOpen`，默认展开、按会话保留不持久化，与 `libraryOpen`/`playlistsOpen` 同一做法；`openDevicesTab` 驱动拓扑页的 `tpSetMode` 与软件包的 `setView`，路由镜像当前子项因而软件包视图下父项同样点亮；`xp-devices-toggle` / `xp-devices-tab` 两个动作恢复，移动端抽屉渲染同一份分组。设置仍不在侧栏单列——它已不属于导航。
- **右上角直达设置**：`#xp-account` 账号弹层撤除，原位换成 `#xp-settings` 按钮（`data-act="settings-open"`、`data-section="profile"`），点击即打开设置页；管理员未解锁时照旧走设置页内的解锁卡片。原下拉承载的称呼编辑（设置页称呼卡）与锁定管理员（会话页脚）在设置页内全部可达，`experiencePaintAccount()` 及其调用点随之删除。
- **词条**：`i18n.js` 的 core 目录新增三语 `settings`；`i18n-app.js` 恢复 `navDevicesTopology` / `navDevicesList` / `navDevicesPackages`，移除界面上已无引用的 `adminPreferences`；引导提示改为「可随时从设置页继续使用引导。」（三语同步）。
- **本地目录源允许就地改路径**：设置→音乐文件夹里，普通本地目录源（非 U 盘卷）的编辑表单不再把「服务端绝对目录」锁成只读，可直接改成正确位置（例如把指向失效挂载点的源修正到 NAS 的本机挂载目录）。后端 `UpdateMount` 为此开了一条窄口子：仅 `kind=local` 且非 `volume_uuid` 的行允许换 `target`，新路径照旧过绝对路径、目录存在性与 `allowedRoots` 白名单校验；保存成功后行内 `target` 与（原本非空时的）`root_path` 一并改写，挂载状态重置为未挂载，等下一次挂载/扫描按新位置核对。曲目身份是「源 ID + 相对路径」，指向同一批文件时索引原样保留，无需删源重加；U 盘卷行的路径仍由挂载守护进程决定，改路径照旧拒绝，其余类型也仍提示「添加新音乐源」。SMB 的 host/share、WebDAV 的地址与远端目录依旧不可就地更换。
- **前端与词条**：`settings.js` 编辑表单的本地源分支移除对 `#settings-edit-path` 的只读封锁、聚焦改到路径框，说明文字换成「可就地修正绝对目录；换到新位置后请重新挂载并扫描，指向同一批文件时曲目记录保留。」；`i18n-settings.js` 删除失效键「服务端绝对目录（位置不可修改）」、补入该句三语。
- **SMB 源采纳系统挂载**：服务端以非 root 账号运行时（`mount`/`umount` 虽 setuid，util-linux 仍拒绝非 root 挂 fstab 之外的条目），自建 CIFS 挂载不可行，因此新增 `sources_smb.go`：添加/编辑 SMB 源可填写服务端挂载点（fstab/systemd automount 的目录），`/proc/mounts` 中该目录确为此 host+share 的 cifs 挂载即被采纳——`Mount()` 只校验内核挂载、绝不调用 `mount.cifs`，卸载/归档/删除只翻转状态、绝不释放系统挂载；内核条目消失时源转为 error 并提示恢复 fstab/automount。已采纳行的挂载点同样可就地修正（新目录须仍是同一 host+share 的现行挂载）。`UpdateMount` 另开一条转换口子：local 行的目录恰为所提交 host+share 的系统 CIFS 挂载时，同一行就地改标为 SMB 源（`kind`/`target`/状态一并更新），曲目身份、播放统计与索引原样保留，无需删源重扫；Windows 上此路径明确拒绝（SMB 直接走 UNC）。挂载行 JSON 新增只读布尔 `external` 供前端识别系统挂载源。
- **SMB 前端与词条**：`external=true` 的行编辑表单新增「本机挂载点（系统挂载）」可编辑框，说明文字换成「该源沿用系统挂载点：挂载与卸载由 fstab/systemd 管理…」，保存 PATCH 携带修正后的挂载目录，host/share 仍只读；补三语词条。
- **前端缓存**：两条线各自都把 `sw.js` 的 `CACHE_VERSION` 从 v59 升到 v60，合流后本批同时带上了侧栏分组与音乐源编辑两套前端资产，因此合并版再递增一次到 v61。
- **测试连锁**：`experience.test.cjs` 恢复侧栏分组三条用例（导航顺序、子项路由且软件包视图父项点亮、折叠后从别处进入自动展开），顶栏断言从账号下拉改为 `#xp-settings` 按钮与 `XP.profile` 称呼状态，语言联动断言读 `#xp-settings-label`；e2e 侧 `openSettings` 收成一次单击，`openDeviceTable` / `openRemoteAuth` 与 `navigation` / `i18n` 规格改用子项选择器。前端 714 项中 711 通过，3 项失败为 site-landing 既有的 CRLF 基线；`go test ./...` 全绿。
- **测试**：`sources_test.go` 原有「物理位置不可改」断言翻转为就地修正断言（校验新 `target` 经符号链接解析、状态回到未挂载），新增 `TestLocalSourcePathRepairKeepsIndexAndGuards` 覆盖移走再移回曲目身份不变、`root_path` 镜像、U 盘卷行拒绝改路径但允许改名、不存在的路径与越界路径拒绝、全程不触碰 SMB 也不删文件；`settings.test.cjs` 新增一条用例断言路径框不再只读、PATCH 体带修正后的绝对路径、相对路径在发出请求前即被拦下。
- **SMB 测试**：新增 `sources_smb_test.go`，覆盖系统挂载采纳全生命周期（添加/挂载/扫描/卸载/删除零后端命令）、内核条目缺失时的 error 呈现、挂载点就地修正与非法回退拒绝、local→SMB 就地转换保留曲目身份、host+share 不符的目录拒绝转换、Windows 拒绝显式挂载点、`\040` 转义挂载路径解析；归档用例改在 mountRoot 下模拟应用自管挂载。`settings.test.cjs` 新增 `external` SMB 编辑用例（挂载框存在且可写、PATCH 带 path、相对路径前端拦截）。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.98。
- **收口状态**：合并发布线已收口。`release/0.98` 先并入 `release/0.97`（合并提交 a69d28e，带回 `6e83478` 的 smoke 修复与 `96d897b` 的 CHANGELOG 更正），再并入 SMB 源线（合并提交 1253083，唯一冲突是本文件的 0.98 段，合并为单段不重复）。合流版把 `sw.js` 的 `CACHE_VERSION` 由两条线各自的 v60 递增到 v61。测试：前端 716 项通过 713，3 项失败是 `site-landing.test.cjs` 既有的 CRLF 基线；根模块、agent、zat 三个 `go test ./...` 全绿。产物由 `VERSION=0.98 sh scripts/build-release.sh` 生成（本机发布构建需 `GOPROXY=https://goproxy.cn,direct GOSUMDB=off`）。初代产物（服务端二进制 22,479,008 字节，sha256 前 16 位 `b863ff182432bc9c`）换装到 zephyr.local（192.168.0.42）后，本机音频修复合入 main 并重新构建、二次换装为修复版（同尺寸，sha256 前 16 位 `0d111ffc0e5a9ac7`）；`v0.98` 标签的 CI 产物发布后再三次换装，线上改用 GitHub Release 资产 `Zephyr-HiFi-Kit-server-0.98.tar.gz` 内的 `hifihub-server-linux-amd64`（22,462,624 字节，sha256 前 16 位 `9215f20142ba13a5`，两端一致、内嵌 `vcs.revision` 正是标签提交 `98e6521`），因此线上二进制与 Release 资产就是同一份。本机交叉构建的修复版与 CI 版只差 16KB 的段对齐与内嵌 revision 字符串：两提交之间的改动仅 `CHANGELOG.md` 与一个 `pipe_linux_test.go`，都没有编译进产物（CHANGELOG 未被 embed）。`release/Zephyr-HiFi-Kit-server-0.98/SHA256SUMS` 34 项逐条校验通过；三次换装的旧版备份依次是 `/var/backups/hifihub-server.prev-1253083-20261220-030715`、`/var/backups/hifihub-server.prev-93bcf13-20261220-043203` 与 `/var/backups/hifihub-server.prev-0d111ff-20261220-052604`，均用 `cat | ssh` 上传（dropbear 无 scp）、两端 sha256 一致后 `install -m 0755` + `mv` 原子改名 + `systemctl restart`，`is-active` 回 active 且只剩一个进程，`/api/v1/health` 回 `version: 0.98`、`play_gate:true`、`signature_mode:enforce`，日志显示音源 `restored=1`。线上 `sw.js` 仍是 v61，换装后静态资产的下发 ETag（`app.js` `4980497390386cf5`、`style.css` `378334864856fe55`、`settings.js` `a15e3129d2cf35cf`、`sw.js` `b9773c5e4863a856`）与标签提交 `98e6521` 树内对应 blob 的 sha256 前 16 位逐一相符；本机 CRLF checkout 下同一批文件的 sha256 是另一组（`adee1f4eff36ca38`/`eb7ad711da00d91f`/`725bbbfd0d6b68de`/`1a32f487abf5202e`），差别只有行尾、内容一致。生产 music 源按已实测方案 `PATCH /api/v1/mounts/{id}` 为 `{kind:"smb",host:"192.168.0.138",share:"music"}` 回 200：该行 `kind=smb`、`external=true`、`status=mounted`、`target` 与 `root_path` 仍是 `/mnt/zephyr/music`，`/proc/mounts` 的 autofs 与 cifs 两条挂载未被释放；随后 `POST /mounts/{id}/scan` 的收尾进度为 walked 31,676 / added 0 / updated 29 / unchanged 32,282 / removed 0 / deferred 0，与转换前的 `scan_result` 完全一致；`tracks` 仍 32,311 行、排序后的 `rel_path` 集合 sha256 前后同为 `4198679ca74588df…`，`track_identities` 32,630、艺人 2,827 未变；`/api/v1/library/stats` 出专辑 6,102、艺人 2,112，`/api/v1/library/browse` 仍读到 32,311 首并带目录路径，服务端本机节点以 `agent_version: 0.98` 在线。
- **本机音频门禁修复**：合并版首次推 main 后 `build` 作业连续两次在同一处 Linux 单测上超时，查 CI 日志定位为 `internal/localaudio/pipe_linux.go` 的两处真实缺陷，不是跑测机器抖动。其一是播放器自行退出时，写端与收割协程同抢 `s.mu`，先抢到的一方把裸 `write |1: broken pipe` 写成结论，播放器自己那句 ALSA 原因被丢弃；其二是 `Write` 在缓冲超上限时的等待循环只在出料之前看 `s.err`，判决若在 `drainLocked` 内部落下，`killLocked` 收走最后一个读端之后再没人唤醒条件变量，解码泵带着已经成立的原因一直睡到超时。修复走 `fix/localaudio-write-verdict` 分支与 PR #2（提交 `a4cf20c`、`8c7a26a`、`18550e0`）：写入失败改由 `failAfterWriteLocked` 在末档候选上先给收割协程 250ms 交出真因、非末档仍照常走阶梯、出料之后回看 `s.err`/`s.closed` 并立即返回；新增 `TestSinkStillFailsWhenThePlayerOutlivesThePipe` 覆盖「播放器不起来也不退出」的有界定论（首跑就抓到第二处挂死），脚本改用 `exec sleep 30` 的直接子进程，否则孙进程攥着标准错误写端会让 `cmd.Wait` 收不回来。候选阶梯走完与不超发的既有断言同时转绿，PR 运行 `50535161293` 的 meta/build/windows/audio×2/audio-armhf/android/android-aaudio/e2e/nas-image×2 全绿；PR #2 以合并提交 `93bcf13` 进 main，随后据此重建 0.98 产物并二次换装。本机限制：Windows 上只能 `GOOS=linux CGO_ENABLED=0` 编译与 vet，缺 gcc 跑不了 `-race`、WSL 与 Docker 均不可用，Linux 专测只能靠 CI 的 ubuntu 跑测验证。播放器分叉出常驻侧车时 `killLocked` 仍要等孙子进程退出，这一处本轮刻意未改。
- **推送与发布**：修复以合并提交 `93bcf13` 进入 main，本收口提交随后推送到 `origin`，push 线走完整门禁（非标签事件下 publish 作业 skipped）；门禁全绿后在该顶端打轻量标签 `v0.98`，由 tag 线 `publish-release` 产出 GitHub Release，Release 资产与 SHA256SUMS 的逐条校验及线上二进制同源结论见发布回报。
- **推送与发布**：main 快进到 `release/0.98` 顶端后推送到 `origin`，并在该顶端提交上打轻量标签 `v0.98`，CI 门禁（audio-armhf、android、android-aaudio、windows、e2e、nas-image）与 tag 线的 `publish-release` 结果、Release 资产与 SHA256SUMS 校验见下。

**English**

- **Playback devices return to the sidebar as an expandable group**: the single entry 0.97 had collapsed it into is again 拓扑 / 设备列表 / 软件包与源 — topology, device list, packages & sources. The open state lives in `XP.devicesOpen`, defaulting to open and remembered per session without persistence, exactly like `libraryOpen`/`playlistsOpen`; `openDevicesTab` drives `tpSetMode` on the devices page and `setView` for the package page, the route mirrors the active sub-tab so the parent stays lit on packages, and the `xp-devices-toggle` / `xp-devices-tab` actions are restored. The mobile drawer renders the same group. Settings deliberately stays out of the sidebar — it is no longer navigation.
- **Settings is one click from the topbar**: the `#xp-account` popover is gone and a `#xp-settings` button (`data-act="settings-open"`, `data-section="profile"`) takes its place, opening the settings page directly; an administrator who has not unlocked still meets the unlock card inside that page. Both functions the dropdown carried — the display-name field on the profile card and the lock-administrator action in the session footer — remain reachable inside settings, and `experiencePaintAccount()` with its call sites is deleted.
- **Catalogues**: the core section of `i18n.js` gains the three-language `settings` key, `i18n-app.js` restores `navDevicesTopology`/`navDevicesList`/`navDevicesPackages` and drops the now unreferenced `adminPreferences`, and the onboarding hint reads 可随时从设置页继续使用引导。 in all three languages.
- **Local folder sources can now fix their absolute path in place**: in Settings → music folders, the edit form of a plain local source (not a USB volume) leaves *absolute server folder path* editable, so a source left pointing at a stale mountpoint can be corrected to the right directory (for example the local mount of a NAS share) without deleting and re-adding it. `UpdateMount` opens a narrow door for exactly this: only `kind=local` rows without a `volume_uuid` may change `target`, and the new path still passes the absolute-path, directory-existence and `allowedRoots` checks. On save, `target` (and `root_path`, when the row had one) is rewritten and the mount verdict resets to unmounted for the next mount/scan to validate. Since a track's identity is source ID plus relative path, the existing index survives when the corrected path leads to the same files. USB volume rows stay owned by the mount daemon and are still refused, and SMB host/share, WebDAV address and remote folder remain add-a-new-source territory.
- **Front end and vocabulary**: the local branch of the editor drops the read-only sweep on `#settings-edit-path`, focuses the path field instead, and the hint now explains in-place repair; `i18n-settings.js` removes the dead key and adds the new sentence in three languages
- **SMB sources can adopt system-managed mounts**: when the service runs unprivileged (`mount`/`umount` are setuid but util-linux still refuses non-root mounts outside fstab), a self-managed CIFS mount is impossible, so `sources_smb.go` lets an SMB source name a server-side mount point instead — accepted when `/proc/mounts` shows that directory as a cifs mount of exactly this host+share. `Mount()` then only verifies the kernel entry and never runs `mount.cifs`; unmount, archive and delete flip status without ever releasing the system mount; a vanished kernel entry moves the source to error with advice to restore the fstab/automount unit. Rows already riding a system mount may have the mount point corrected in place (the new directory must again be the live mount of the same host+share). `UpdateMount` also accepts one kind change: a local row whose own directory is a system CIFS mount of the submitted host+share is relabeled as an SMB source on the same row (`kind`, `target` and status updated together), so track identities, play statistics and the index survive without a re-ingest; on Windows this route is refused explicitly (SMB goes over UNC there). Mount rows now expose a read-only `external` boolean for the front end.
- **SMB front end and vocabulary**: rows with `external:true` gain an editable *Local mount point (system mount)* field in the editor, the hint explains that fstab/systemd own the mount, saving PATCHes the corrected mount path, and host/share stay read-only; three-language entries added.
- **Front-end cache**: each line had moved `CACHE_VERSION` in `sw.js` from v59 to v60, and the merged build ships both the sidebar group and the source-editor assets, so the cache version steps once more to v61.
- **Tests follow**: `experience.test.cjs` regains the three group cases (nav order, sub-tab routing with the parent lit on packages, expanding when navigation arrives from elsewhere), the topbar assertions move from the account dropdown to the `#xp-settings` button and `XP.profile` name state, and the language-delegation case reads `#xp-settings-label`; in e2e, `openSettings` becomes a single click while `openDeviceTable`/`openRemoteAuth` and the navigation/i18n specs use the sub-entry selectors. On the merged line 713 of 716 front-end tests pass — the three failures are the known site-landing CRLF baseline — and `go test ./...` is green.
- **Tests**: the old “physical location is immutable” assertion in `sources_test.go` flips to assert the accepted repair (resolved target, status back to unmounted), and a new test covers move-away-and-back identity preservation, the `root_path` mirror, volume-backed rows rejecting path changes while still renaming, rejection of nonexistent paths, and that no SMB call or file deletion ever happens. A new `settings.test.cjs` case asserts the field is no longer read-only, the PATCH carries the corrected absolute path, and a relative path is caught before any request.
- **SMB tests**: `sources_smb_test.go` covers the adopted-mount lifecycle (add/mount/scan/unmount/delete with zero backend commands), the error verdict when the kernel entry disappears, in-place mount-point edits and their rejection, local→SMB conversion keeping track identity, refusal to convert a directory that is not this share's mount, the Windows explicit-path rejection, and `\040`-escaped mount paths; the archive case now models an app-managed mount under the mount root. A new `settings.test.cjs` case asserts the external editor shows a writable mount field, PATCHes it, and catches relative paths client-side.
- **Unified release**: the server, Linux agent, Android core and APK, build scripts, CI default, container tags, MCP plugin and website download links all move to 0.98.
- **Closing state**: the merged release line is closed. `release/0.98` first took `release/0.97` (merge a69d28e, bringing back the smoke-test fix `6e83478` and the CHANGELOG correction `96d897b`), then the SMB line (merge 1253083; the only conflict was this file's 0.98 section, resolved into a single non-duplicated section). Because both lines had independently claimed v60, the merged build steps `CACHE_VERSION` to v61. Tests: 713 of 716 front-end cases pass — the three failures are the known site-landing CRLF baseline — and `go test ./...` is green for the root module, the agent and zat. Artifacts came from `VERSION=0.98 sh scripts/build-release.sh` (the local release build needs `GOPROXY=https://goproxy.cn,direct GOSUMDB=off`). The first generation (server binary 22,479,008 bytes, sha256 starting `b863ff182432bc9c`) was deployed to zephyr.local (192.168.0.42), then replaced a second time with the rebuilt local-audio fix (same size, sha256 starting `0d111ffc0e5a9ac7`), and a third time after the tagged CI pipeline published its artifacts: the box now runs `hifihub-server-linux-amd64` taken out of the GitHub Release asset `Zephyr-HiFi-Kit-server-0.98.tar.gz` (22,462,624 bytes, sha256 starting `9215f20142ba13a5`, identical on both ends, with `vcs.revision` stamped to the tag commit `98e6521`), so the live binary and the released asset really are the same build. The locally cross-built fix and the CI build differ only by 16KB of section alignment and the embedded revision string — between the two commits only `CHANGELOG.md` and one `pipe_linux_test.go` changed, and neither is compiled into the binary (the CHANGELOG is not embedded). All 34 entries of the locally generated `release/Zephyr-HiFi-Kit-server-0.98/SHA256SUMS` verify. Each swap kept the previous binary (`/var/backups/hifihub-server.prev-1253083-20261220-030715`, then `/var/backups/hifihub-server.prev-93bcf13-20261220-043203`, then `/var/backups/hifihub-server.prev-0d111ff-20261220-052604`), uploaded via `cat | ssh` because dropbear has no scp, and used `install -m 0755` plus an atomic `mv` and `systemctl restart`, leaving one active process with `/api/v1/health` reporting `version: 0.98`, `play_gate:true` and `signature_mode:enforce`, and the log showing the music source `restored=1`. Live `sw.js` is still v61 and the served asset ETags (`app.js` `4980497390386cf5`, `style.css` `378334864856fe55`, `settings.js` `a15e3129d2cf35cf`, `sw.js` `b9773c5e4863a856`) equal the first 16 hex of the corresponding blobs under tag commit `98e6521`; the same files checked out with local CRLF hash to another set (`adee1f4eff36ca38`/`eb7ad711da00d91f`/`725bbbfd0d6b68de`/`1a32f487abf5202e`), the only difference being line endings. The production music row was converted with the already-proven `PATCH /api/v1/mounts/{id}` body `{kind:"smb",host:"192.168.0.138",share:"music"}` (HTTP 200): the row is `kind=smb` with `external=true` and `status=mounted`, `target` and `root_path` stay `/mnt/zephyr/music`, and both `/proc/mounts` entries (autofs plus the read-only cifs mount) are untouched. The following `POST /mounts/{id}/scan` finished at walked 31,676 / added 0 / updated 29 / unchanged 32,282 / removed 0 / deferred 0 — identical to the pre-conversion `scan_result`; `tracks` is still 32,311 rows whose sorted `rel_path` set hashes to the same `4198679ca74588df…` as before, `track_identities` stays 32,630 and distinct artists 2,827, `/api/v1/library/stats` reports 6,102 albums and 2,112 artists, `/api/v1/library/browse` still lists 32,311 tracks with their directory paths, and the server's own node is online at `agent_version: 0.98`.
- **Local-audio gate fix**: after the first push of the merged line, the `build` job timed out twice on the same Linux-only test, and the CI logs showed two real defects in `internal/localaudio/pipe_linux.go` rather than runner timing. First, when the player exits on its own, the write side and the reaper goroutine race for `s.mu`, and whoever wins commits the bare `write |1: broken pipe` while the player's own ALSA reason is thrown away. Second, `Write`'s overflow loop only re-checked `s.err` *before* draining, so a verdict dropped inside `drainLocked` left nobody to signal the condition variable and the decode pump slept on it until timeout. The fix went through the `fix/localaudio-write-verdict` branch and PR #2 (commits `a4cf20c`, `8c7a26a`, `18550e0`): write failures now route through `failAfterWriteLocked`, which on the last rung gives the reaper 250 ms to hand over the real reason, keeps advancing the ladder on earlier rungs, and returns immediately once the drain step has closed the session; a new `TestSinkStillFailsWhenThePlayerOutlivesThePipe` covers the "player neither starts nor exits" bounded failure (its first run caught the second hang), driven by a direct `exec sleep 30` child so a grandchild cannot hold the stderr write end open and stall `cmd.Wait`. The existing ladder assertions went green with it and PR run `50535161293` came back all green across meta/build/windows/audio×2/audio-armhf/android/android-aaudio/e2e/nas-image×2; PR #2 merged into main as `93bcf13`, and the 0.98 artifacts were rebuilt from that tip. Local limits: on Windows only `GOOS=linux CGO_ENABLED=0` build and vet are possible — no gcc for `-race`, WSL and Docker unavailable — so Linux-tagged tests can only be validated by CI's ubuntu runner. A player that forks a long-lived sidecar still makes `killLocked` wait for the grandchild; that hazard was deliberately left alone this round.
- **Push and release**: the fix reached main through merge commit `93bcf13`, this closing commit is pushed to `origin` afterwards, and the push-line pipeline runs the full gate (publish jobs skipped outside a tag event); once it is green the lightweight tag `v0.98` is cut on that tip and the tag-line `publish-release` job produces the GitHub Release. Release assets, SHA256SUMS verification and the "same build as the live binary" conclusion are reported with the release itself.

## 0.97 — 2026-12-12

**中文**

- **随机播放的顺序就是队列本身**：`playback_queue` 里那个隐藏的 `shuffle_order` 冻结排列取消了——开随机时把「当前曲锚在首位、其余 Fisher-Yates」的结果直接写进 `track_ids` 并清空顺序列，界面上看到的顺序即实际播放顺序。上一曲/下一曲与片尾环绕因此改成 `pos±1`；库里仍存着冻结顺序的旧行在第一次读取时惰性折叠（`materialiseShuffle`，幂等）；随机态下的整表编辑若与折叠后的顺序不一致就丢弃过期顺序而不是续用；退出随机把随机序原样留作线性顺序，再开随机则重新洗一次。`newShuffleOrder`、`ensureShuffleOrder` 与按 `shuffle_order` 跳步的 `shuffleStep` 一并删除。
- **控制台跟随物化后的队列**：随机态不再禁止拖动（门禁撤除，拖动即提交新顺序），模式切换后按接口响应重绘队列而不是本地推演，并给出「已按随机顺序排好队列，可拖动调整顺序」的提示（三语词条已补）。`sw.js` 的 `CACHE_VERSION` 随本批前端改动递增，收口时到 v59。
- **备份与维护从十张卡收成七张**：「音乐分类整理」「专辑重新分组」「标签编码修复」合成一张「曲库信息修复」，两条动作分别是「补齐缺失标签」与「修复乱码标签」；两张危险卡合成一张「数据清理」，含「全部曲目索引」与「操作日志」两行。专辑重新分组不再有独立入口——重新读取全部文件、补齐缺失标签与修复乱码标签都会重算所触曲目的分组，因此 `/settings/maintenance/album-regroup` 端点仍为升级回填保留，界面上没有按钮不等于路由无人调用。
- **术语统一**：曲库语境的「元数据」在界面与词条里一律改称「标签」（全部标签、补齐缺失标签、修复乱码标签，以及 `metadata_confirmation_required` 等错误码文案）。软件包、制品与 APT 的 metadata 是另一回事，仍写作「元数据」，本批不改。
- **危险动作先给数字**：清空全部曲目索引的确认框带上当前曲数；清理孤立封面先读 `GET /settings/maintenance/orphan-covers-preview` 拿记录条数与占用字节再进确认框；索引清空与封面清理都过空闲门禁，播放中返回 409 `maintenance_playback_active`。
- **`POST /settings/maintenance/text-repair` 补 confirm 契约（不兼容变更）**：现在必须带 `{"confirm":"REPAIR"}`，缺失或错值返回 400 `text_repair_confirmation_required`，随后仍受维护态包装与空闲门禁约束。仍缓存 v53 及更早控制台页面的浏览器点「修复乱码标签」会直接吃到这个 400 并读到「需要 REPAIR 确认才能修复乱码标签」，直到 service worker 取到本版（`CACHE_VERSION` v59）。前端同步改为：预览 → 确认框 → 空闲检查 → 提交。
- **文案精简十五组**：含「全量重扫…」→「重新读取全部文件…」、「彻底删除索引…」→「删除该源及其索引…」、删除重复出现的「先预览，确认后才会修改曲库」与清空索引的三套解释、备份/恢复/封面/歌词说明各收成一句。
- **词条清理**：`i18n-settings.js` 移除 88 条界面上已无引用的键，补入本批合并卡、预览与确认文案；`i18n-features.js` 的 `libAllMetadata` 改「全部标签」；`i18n-errors.js` 补 `text_repair_confirmation_required`。
- **百度网盘授权不再卡在弹窗**：控制台是 `https://zephyr.local`，回调页是 `http://zephyr.local:18931/callback`，跨源读不到 `popup.location.href`，回调页又自行 `window.close()`，旧逻辑因此拿到空 code 就直接提示「授权未完成」并退出，`POST /mounts/baidu/token` 从未被调用（审计里 11 次 auth / 0 次 token）。现在轮询结束后无条件调用 token 接口、`code` 允许空串，弹窗被拦（`window.open` 返回 null）同样走服务端捕获路径；只有 token 接口失败才报错，且 `oauth_callback_timeout` 单独映射成「未收到百度网盘的授权回调，请确认这台设备能打开 {host} 后重试」，{host} 取服务端回传的 `redirect_uri`。
- **导航改版**：侧栏底部固定「播放设备」单入口（拓扑图、设备清单、软件包与源在这页内部切换，不再是侧栏的三行子项），「设置」从侧栏底部移进右上角账号菜单——`#xp-account` 由按钮改成 `<details>` 弹出层，`xp-devices-toggle` 与 `xp-devices-tab` 两个动作合成 `xp-devices-open`，`i18n-app.js` 去掉 `navDevicesTopology`/`navDevicesList`/`navDevicesPackages` 三键，移动端抽屉渲染同一份列表。
- **拓扑的服务端本机音频改成折叠列表**：主机卡的输出不再是 chip，改用终端同款的行列表，默认收起，按钮文案「展开输出/收起输出」，选择记在 `localStorage` 的 `zephyr-topology-server-outputs` 因而刷新后仍在原位；声音确实从主机出去时该列表强制展开且不出现折叠按钮，免得把正在播的输出收进看不见的地方。`tpServerChip` 随之删除，`topology` 词条补 `devsShow`/`devsHide` 三语。
- **token 交换等得起服务端的两分钟**：`POST /mounts/baidu/token` 这一处单独传 `{ timeout: 130000 }`。服务端等回调要握满 `baiduAuthTimeout = 2 * time.Minute` 才回 504，而控制台 `req()` 默认 30 秒就掐断——0.97 首次部署实测正撞在这上面，用户看到的是通用「请求超时（30 秒无响应），请重试」，点名监听地址的那句到不了眼前。服务端等待保持不变，只放宽这一次调用。
- **测试连锁**：`queue_test.go` 把固定排列的进出随机用例改写成物化用例（锚定洗牌、遗留行折叠、片尾按位置环绕），`media_test.go` 断言模式切换与 `GET /queue` 的响应不再暴露 `shuffle_order` 且当前曲锚在首位；`settings_maintenance_test.go` 补 confirm 令牌与孤立封面预览的契约用例；`settings.test.cjs` 的卡序与文案断言随改版更新，并新增两条 text-repair 契约测试（未确认不写入、播放中不写入）与一条「一张修复卡、无 regroup 入口」的结构测试；百度网盘授权三条用例覆盖弹窗被拦、回调页跨源读不到、能读到 code 时照旧带上，其中超时那条改成虚拟时钟驱动的真实链路——轮询按 500 毫秒跳、`req()` 的 abort 计时器真的挂上、服务端两分钟后才回 504，因此 30 秒默认值会让该用例直接失败（已用去掉 timeout 的临时改动反向验证），而不是靠桩件抛一个 `oauth_callback_timeout` 就算过；`player-bar.test.cjs` 的拖动与交接用例跟随物化队列改写（交接桩件不再伪造 `shuffle_order`）；`experience.test.cjs` 随导航改版重写（侧栏钉住播放设备、设置进账号菜单、子标签入口消失），`topology.test.cjs` 新增两条（折叠列表的记忆与流播强制展开）。前端 713 项、`go test ./...` 全绿。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.97。
- **收口状态**：已构建发布产物并部署到 192.168.0.6（旧版备份 `/var/backups/hifihub-server.prev-b79a025-20261211-203710`，重启后 `/api/v1/health` 回 `version: 0.97`，线上 `sw.js` 为 `CACHE_VERSION` v59，`settings.js`/`experience.js`/`topology.js`/`index.html`/`app.js` 五处下发 ETag 与构建树内文件的 sha256 前 16 位逐一相符）。真机浏览器复核过：侧栏底部只剩「播放设备」单入口、侧栏已无设置项、设置改由右上角账号弹层进入；拓扑页的服务端本机音频默认收起（10 个输出、按钮「展开输出」），展开后写入 `zephyr-topology-server-outputs` 并在重新载入后保持，把主机置为正在出声道时折叠按钮消失且列表强制展开；音乐库「文件目录」从挂载根下钻到 83 个目录、再进「100首极品外语无损单曲音乐」读到 99 项 · 114 首；设置页维护区七张卡（锚点顺序以「授权信息」收尾、管理员已解锁时 `#settings-admin` 不再出现口令框、无 EQ 卡，概况与封面/歌词卡出数：曲目 32,311、专辑 6,102、操作日志 65,014、封面记录 3,934／封面文件 4,132、歌词缓存 7，清理类确认框只读到数字而未提交执行）与精简文案、重新分组已收进全量重扫继续成立；随机队列另以脚本走管理套接字做 14 项断言（锚定首位、置换、随机态拖动提交、退出随机保留顺序、再开重新洗），全部通过后还原基线队列；百度网盘授权在弹窗被拦截下确认 `POST /mounts/baidu/auth`（+23 毫秒回 200）与 +722 毫秒发出的 `POST /mounts/baidu/token` 都被发出，后者挂了 120.0 秒（+120,738 毫秒）拿到 504 而没被 30 秒默认值掐断，界面因此显示「未收到百度网盘的授权回调，请确认这台设备能打开 zephyr.local:18931 后重试。」而不是通用的「请求超时（30 秒无响应）」，失败后 `/api/v1/mounts` 仍只有原本那一条本地源。真实百度授权点击、推送到远端、打标签与建 Release 均未执行，等用户确认。
- **服务端入口改用 zephyr.local**：这台 Arch 主机的地址现为 192.168.0.12，上一条按 192.168.0.6 记录的部署是同一台机器（SSH 主机密钥指纹与自签证书都没变，只是换址）。今后访问与线上核验一律走 `https://zephyr.local`；证书 SAN 仍只列 `192.168.0.6`，因此按 IP 直连必须跳过证书校验，按名字访问则严格校验通过（health 回 `version: 0.97`）。本机 Windows 的 hosts 已补一行 `192.168.0.12 zephyr.local`——系统 mDNS 只被部分程序采纳，curl 与 Go 侧此前按名字访问仍解析超时；遥控器的失效入口同时改名为 `https://zephyr.local`（原文件备份 `config.json.bak-ip-migration`）。服务端侧的证书 SAN、`packaging/server/server.env` 的 AirPlay 注释示例与终端 `server_url` 尚未跟进。SSH 通道本轮已修好：公钥其实一直被采纳，失效原因是 `~/.ssh/config` 的主机段只匹配 `192.168.0.6`，改按名字访问时那条 `IdentityFile` 不生效，客户端转而递交了带口令且无 agent 的 `id_ed25519`；主机段补上 `zephyr.local` 与 `192.168.0.12` 后免参数登录恢复，known_hosts 也按已核对的同一 ED25519 指纹补了 `.12`，`id_ed25519` 公钥同时追加进 `/root/.ssh/authorized_keys`（原文件备份 `authorized_keys.bak-20261212-104014`）。

**English**

- **Shuffle now is the queue**: the hidden `shuffle_order` permutation is retired. Switching shuffle on writes the anchored Fisher-Yates result — current track first — straight into `playback_queue.track_ids` and clears the order column, so the visible list names the order that plays. Next, previous and the end-of-queue wrap step `pos±1`; legacy rows fold their stored order lazily on the first read (`materialiseShuffle`, idempotent); a whole-list edit that disagrees with the folded order drops the stale order instead of resurrecting it; leaving shuffle keeps the shuffled list as the linear order and switching it back on reshuffles. `newShuffleOrder`, `ensureShuffleOrder` and the order-driven `shuffleStep` are deleted.
- **The console follows the materialised queue**: the no-dragging gate while shuffled is gone, a drag commits the listener's order, the queue repaints from the mode-switch response instead of being replayed locally, and the new hint reads "queue shuffled — drag to adjust the order" in all three languages. `CACHE_VERSION` in `sw.js` rises with each front-end change in this batch and sits at v59.
- **Backup and maintenance collapses from ten cards to seven**: the metadata organiser, the album regroup and the tag-encoding repair merge into one library-info repair card offering *fill missing tags* and *repair damaged tags*, and the two danger cards become a single data-cleanup card with an all-track-indexes row and an audit-log row. Album regrouping loses its own button because the re-scan, the fill and the damaged-tag repair each regroup the rows they touch; `/settings/maintenance/album-regroup` stays for upgrade backfill, and an absent control is not an unused route.
- **Terminology**: every library sense of metadata now reads tags across the three languages, including the related error strings. Package, artifact and APT metadata is a different concept and deliberately keeps its wording.
- **Numbers before destruction**: clearing all track indexes quotes the current track count, and the orphan-cover cleanup first reads `GET /settings/maintenance/orphan-covers-preview` for the row count and byte total before the dialog opens. Both, plus the cover cleanup, sit behind the idle gate and answer 409 `maintenance_playback_active` while anything is playing.
- **`POST /settings/maintenance/text-repair` gains a confirm token (breaking)**: the body must carry `{"confirm":"REPAIR"}` or the server answers 400 `text_repair_confirmation_required`, after which the maintenance wrapper and idle gate still apply. A console cached at v53 or earlier hits that 400 and shows the confirmation message until the service worker reaches v59. The front end now previews, confirms, checks idle and only then posts.
- **Fifteen copy compressions**, including 全量重扫… → 重新读取全部文件… (reread all files), 彻底删除索引… → 删除该源及其索引… (delete this source and its index), the removal of the duplicated preview-then-write sentence and the three competing explanations of the index reset.
- **Catalogues**: 88 unreferenced keys leave `i18n-settings.js`, the new merged-card and dialog strings arrive, `libAllMetadata` becomes 全部标签 and `text_repair_confirmation_required` joins `i18n-errors.js`.
- **The Baidu authorization flow stops dead-ending on the popup**: the console runs on `https://zephyr.local` while the callback page is `http://zephyr.local:18931/callback`, so `popup.location.href` is unreadable across origins and the callback page closes itself. The old code got an empty code, printed a vague authorization-not-completed message and returned, so `POST /mounts/baidu/token` was never reached (the audit log showed 11 auth calls and 0 token calls). Polling now always ends in a token request with `code` allowed to be empty, a blocked popup (`window.open` returning null) takes the same server-captured path, and only a failing token response reports an error. `oauth_callback_timeout` maps to its own message naming the listener address taken from the server-provided `redirect_uri`.
- **Navigation restructured**: 播放设备 is pinned as a single entry at the foot of the sidebar — the topology map, the device list and the package page are chosen inside that page instead of as three sidebar rows — and 设置 moves out of the sidebar into the topbar account menu. `#xp-account` becomes a `<details>` popover rather than a button, `xp-devices-toggle` and `xp-devices-tab` collapse into one `xp-devices-open` action, the three `navDevices*` keys leave `i18n-app.js`, and the mobile drawer renders the same list.
- **The host card on the topology page folds its outputs**: the server node lists its outputs with the same rows a terminal card uses instead of a chip row, closed by default behind 展开输出/收起输出, with the choice remembered under `zephyr-topology-server-outputs` in `localStorage`. While the sound actually runs through the host the list stays open and the toggle disappears, so a live output can never be folded out of reach. `tpServerChip` is deleted and `devsShow`/`devsHide` join the three-language topology strings.
- **The token exchange now outlives the server's wait**: that one `POST /mounts/baidu/token` call carries `{ timeout: 130000 }`. The server holds the request for the full `baiduAuthTimeout = 2 * time.Minute` before answering 504, while the console's `req()` hangs up after 30 seconds by default — the first 0.97 deployment hit exactly that, so the operator saw the generic "request timed out" instead of the message naming the listener address. The server-side wait is untouched; only this call is given a longer budget.
- **Tests follow**: `queue_test.go` rewrites the fixed-order round trip as a materialised one (anchored shuffle, lazy fold of a legacy row, positional wrap), `media_test.go` asserts that the mode switch and `GET /queue` no longer expose `shuffle_order` and that the current track stays first, and `settings_maintenance_test.go` gains the confirm-token and orphan-cover preview contracts. Card-order and copy assertions in `settings.test.cjs` are rewritten with the new shell, plus two text-repair contract tests (no write without confirmation, no write while playing), one structure test asserting a single repair card with no regroup entry, and three Baidu authorization tests covering a blocked popup, an unreadable cross-origin callback page and a popup that does expose the code — the timeout case now runs on a virtual clock through the real chain (500 ms poll ticks, a genuinely armed abort timer, and the server answering 504 only after two minutes), which makes the old 30-second default fail the test rather than passing on a stub that merely throws `oauth_callback_timeout`; the behaviour was confirmed by temporarily dropping the option. `player-bar.test.cjs` follows the materialised queue and its handoff fixtures drop `shuffle_order`, `experience.test.cjs` is rewritten for the new navigation (pinned devices entry, settings inside the account menu, no sub-tab affordance) and `topology.test.cjs` gains the fold-memory and streaming-host cases. 713 front-end tests and `go test ./...` pass.
- **Unified release**: the server, Linux agent, Android core and APK version constants, the build and release scripts, the CI default version, the container image tags, the install documents and the website and APK download links all move to 0.97.
- **Closing state**: the release artefacts were rebuilt and deployed to 192.168.0.6 — previous binary backed up as `/var/backups/hifihub-server.prev-b79a025-20261211-203710`, `/api/v1/health` reporting `version: 0.97` after the restart, the live `sw.js` at `CACHE_VERSION` v59, and the ETags served for `settings.js`, `experience.js`, `topology.js`, `index.html` and `app.js` matching the first 16 hex digits of those files in the tree that was compiled. A real browser re-check covered the new navigation (a single pinned 播放设备 entry, no settings item left in the sidebar, settings opening from the topbar account popover) and the topology fold (the host card closed by default over its ten outputs, the opened state written to `zephyr-topology-server-outputs` and surviving a reload, and with the host marked as carrying the sound the toggle disappears and the list stays open). The library's file-directory view drilled from the mount root into its 83 folders and then into 100首极品外语无损单曲音乐 (99 items · 114 tracks). The seven maintenance cards still hold: the anchor bar ends with the authorization section, an unlocked admin session leaves `#settings-admin` without a password field, there is no EQ card, and the overview and cover/lyric cards quote live numbers (32,311 tracks, 6,102 albums, 65,014 audit rows, 3,934 cover records against 4,132 files, 7 cached lyrics), while the destructive dialogs were read for their counts but never committed; the trimmed copy and the absence of a standalone regroup entry — regrouping happens inside the full re-scan — also still hold. Shuffle was asserted through the admin socket with 14 checks — current track anchored first, the list permuted, a drag committed while shuffled, leaving shuffle keeping that order, switching back reshuffling — and the baseline queue was restored. The Baidu wizard, with its popup blocked, issued `POST /mounts/baidu/auth` (200 at +23 ms) followed by `POST /mounts/baidu/token` at +722 ms, and that second request stayed open for the full 120.0 s (ending at +120,738 ms) instead of being cut by the former 30-second default, so the card explained the failure by naming the listener — 未收到百度网盘的授权回调，请确认这台设备能打开 zephyr.local:18931 后重试。 — instead of the generic timeout, and `/api/v1/mounts` came back holding only the original local source. The real Baidu click, the push, the tag and the GitHub Release were left to the user.
- **The server is reached by name now**: that Arch host answers on 192.168.0.12, and the deployment recorded above under 192.168.0.6 is the same machine — the SSH host key fingerprint and the self-signed certificate are unchanged, only the address moved. From here on, live checks go through `https://zephyr.local`; the certificate SAN still lists only `192.168.0.6`, so an IP connection has to skip verification while the name passes it strictly (health returns `version: 0.97`). The Windows hosts file gained `192.168.0.12 zephyr.local` because system mDNS is honoured unevenly — curl and the Go client both timed out resolving the name beforehand — and the remote's dead saved entry was renamed to `https://zephyr.local` (original kept as `config.json.bak-ip-migration`). The certificate SAN on the host, the AirPlay examples commented in `packaging/server/server.env` and the terminals' `server_url` are still outstanding. SSH access was repaired this round: the public key had been accepted all along — `~/.ssh/config` scoped the `IdentityFile` to `Host 192.168.0.6`, so addressing the box by name never offered the deploy key and the client fell back to a passphrase-protected `id_ed25519` with no agent. Adding `zephyr.local` and `192.168.0.12` to that host block restores key-less sign-in, known_hosts gained `.12` under the ED25519 fingerprint already verified as the same machine, and the `id_ed25519` public key was appended to `/root/.ssh/authorized_keys` (previous file kept as `authorized_keys.bak-20261212-104014`).

## 0.96 — 2026-12-10

**中文**

- **控制台首屏与设置页改为预计算读取**：首页不再拉全量 `/tracks`，也不再对每块卡片做 `page_size=1` 的 browse 探测；新增两个只读端点——`/api/v1/library/new-albums` 分页返回预先算好的最新专辑序列，`/api/v1/library/stats` 直接读 `rebuildTrackKeys` 顺带写好的统计行（每源计数存成 `source_tracks:<id>`，挂载卡因此完全不需要 browse 扫描）。首页卡片推送改走 `/library/select`，因为内存里已不再持有整个分组。设置页把各分区改成按需分块加载，整页共用一次 `/nodes` 读取，不再每卡一次。生产实例的 21k 真实曲库实测：stats 冷启动 1.6 秒、热 8 毫秒，new-albums 稳定约 0.37 秒。
- **只读响应缓存与统一 gzip**：干净的重复读取共用一层按「请求 URI + 曲库代号」寻址的缓存（30 秒 TTL、4 MiB FIFO），带弱 ETag 因而支持 304；任何改动曲库数据的路径都会推进代号——索引重建、收藏、封面回填提交、换库类维护操作。控制台所有传输前面统一挂一层 `web.Gzip`，SSE、range 读取与 `/dl/` 产物直通。
- **DTS-in-WAV 环绕碟真正能播**：DTS 抓取盘是一个 WAV，头写着 44.1kHz/16bit 立体声 PCM，data 段却是环绕码流；此前服务端按 PCM 直推 DAC，放出来是噪音且日志无任何异常。码流还按每 16 位字取高 14 位打包，按字节搜索同步码必然找不到。识别先按可能的位打包重建码流，要求 1MB 窗口内同步距离恒定（实测同步码 `0x7FFE8001` 落在比特偏移 2，每 28672 比特一次，正好是 44.1kHz 的一个 1024 采样 DTS 帧）且帧头与首帧自洽；仍有约四分之一的普通 PCM 抓取会留下候选，于是交给真正要播它的解码器定夺——ffmpeg 对碟片报 `Audio: dts`、对真 PCM 报 `pcm_s16le`，全库验证干净。本地候选确认限时 3 秒并失败放行：环绕碟被误判成 PCM 放出噪音，反向只多花一次转码。
- **播放链路与防削波**：ffmpeg 解 dca → `-ac 2` 降混 → 采样率与位深都按设备能力（默认 `s24le`；终端只接受 16-bit 时同一条链改瞄准 `s16le`），限幅写在 filter graph 内部。顺序与采样格式都关键：限幅放在布局转换之前只看到七路各自未满幅、管不到相加的总能量；只声明 layout 会让协商挑到 float，而 ffmpeg 6.1 的降混矩阵带 +3dB 相干增益。同一窗口实测：float 链有数百个顶满采样、电平高约 9dB；整数域限幅几乎完全透明（带限幅 rms −24.84dBFS，不带 −24.85）且仍能拦住过热的和（+6dB 压力测试：顶满采样 0 个，不加限幅则 10,739 个）。
- **CUE 分段跨转换保留**：转换路径原先完全不理解 CUE 段落，现新增 `openConvertedWindow`——输入 seek 落在目标前一帧，`atrim` 按源时钟裁掉这段余量，结尾用 `end_sample` 而不是取整的 `-t`；曲目表持久化 `cue_start`/`cue_end` 并配套帧算术。库行只能写 PCM（头就是假的），所以界面徽章改读 probe 确认后的布局显示 DTS 并附一行说明；没装 ffmpeg 的服务端报新错误码 `dts_ffmpeg_missing`（三语词条已补）而不是笼统的解码失败。
- **终端只要 16-bit 时仍然留在碟片链上**：本机声卡上报的 caps 只允许 `pcm_s16le`，能力降级于是每次都会触发；旧逻辑把这一步交给通用转换，ffmpeg 照碟片自己那个假头输出，DAC 收到的依旧是打包环绕码流——听感就是噪音，日志里只有 `codec=pcm_s16le` 这种无从对质的字样。现在降级先问码流解码器能不能重新瞄准目标格式（`Reaim`：可以换位深，不可以换采样率与声道数，CUE 窗口随包装一起保留），瞄准失败就直接报错而不绕回通用转换；seek 后按会话记下的目标契约（`playState.bitstream`）重建同一条链。`decode.Open` 每次播放都重新探测文件，所以这条路由与库行里写着什么无关。
- **U 盘首次插入改为待确认**：不再自动注册成源、也不自动扫描，而是登记为待确认发现并亮一次铃铛告警；确认一次即成为已保存的可移动源，之后每次热插拔静默沿用。忽略/重新载入、未确认行的消失清理、固定盘的开机防护在两套 watcher 上口径一致，设置页新增「发现的 U 盘」卡片。顺带修掉封面回填的死锁：`mountRoots` 现在先把查询行排空再进 `localDirectory`，避免与单连接 SQLite 池下的 `Mount` 互等。
- **udev 挂载链随服务端发布包分发**：`99-music-usb.rules`、`music-usb-mount@.service`、tmpfiles.d 配置与 `music-usb-mount` helper（amd64/arm64）都打进 bundle，安装与卸载对称，CI 断言包内内容。helper 以 root 按 UUID 只读挂载到 `/run/music-usb`，遇固定盘或不合法 UUID 明确拒绝，规则只设 `SYSTEMD_WANTS` 因而不会双触发，拔出靠 `BindsTo` 的 `dev-%i` 与 `ExecStop` 收尾。运行目录属主从 `RuntimeDirectory=` 改为 tmpfiles.d 条目——递归 chown 会撞上活动的只读挂载并以 EROFS 崩溃循环；`/run/music-usb` 同时列入 `ProtectSystem=strict` 下的 `ReadWritePaths`。
- **OAuth 回调跨设备可用**：回调监听绑到 `:port`（取不到具体地址时回落 `0.0.0.0`），重定向统一为 `http://zephyr.local:18931/callback`，授权不再只能在服务端本机完成。
- **设置页改版**：授权信息（许可证与验签公钥）移到「关于我们」之后成为最后的一块，并且只有管理员解锁后才读取；管理员卡折叠进「怎么称呼你」称呼卡，解锁后不再单占一块；均衡器卡从设置页整张撤下；封面与歌词拆成两张独立维护卡，歌词统计按音源拆分，歌词卡还能预览并清理自己那一份缓存。
- **播放控制台的均衡器随身份变化**：管理员解锁前只读（滑杆、开关、重置、PEQ 行全部禁用并出一条只读提示），解锁后可编辑并管理预设——命名保存、列表摘要、删除一次到位。
- **音乐库「文件目录」可以下钻了**：目录视图此前把 `mount_id` 发给只解析 `source_id` 的 browse 接口，点源卡片仍渲染源列表、递归勾选框永不出现；现在两种行都映射进 `source_id`，专辑页跳转也构造 `source_id` 查询。
- **前端缓存**：`sw.js` 的 `CACHE_VERSION` 随本批每次前端改动递增，收口时到 v53。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.96。

**English**

- **Home page and settings served from precomputed reads**: the overview no longer pulls the whole `/tracks` dump or probes a browse per card. Two read-only endpoints replace that — `/api/v1/library/new-albums` pages a precomputed newest-first album list and `/api/v1/library/stats` reads the statistic rows `rebuildTrackKeys` already writes (per-source counts land in `source_tracks:<id>`, so the mount cards need no browse walk at all). An album pushed from a home card now resolves through `/library/select` because the group is no longer held in memory. The settings page loads its sections in chunks behind a single shared `/nodes` read instead of one per card. Measured on the production instance over the real 21k-track library: stats 1.6s cold and 8ms warm, new-albums steady at about 0.37s.
- **Read-only response cache and one gzip layer**: those pure, repeated reads share a cache keyed by request URI and library generation (30s TTL, 4 MiB FIFO) served with a weak ETag for 304s, and every path that changes catalog data bumps the generation: index rebuild, favorites, cover-fill commits and the library-swap maintenance operations. One `web.Gzip` layer now sits in front of every console transport, with SSE, range reads and `/dl/` artifacts passing through.
- **DTS-in-WAV discs actually play**: a DTS CD rips as a plain WAV whose fmt chunk promises 44.1kHz/16-bit stereo PCM while the data chunk carries a surround bitstream, so probe reported PCM, every layer above believed it, and the DAC played hiss with nothing in the log. The stream is also packed 14 bits per 16-bit word, so a byte-aligned sync search finds nothing. Detection reconstructs each plausible bit packing and demands one constant sync distance across a megabyte plus frame headers that agree with the first frame (measured on a real disc: `0x7FFE8001` at bit offset 2, recurring every 28,672 bits — exactly one 1024-block DTS frame at 44.1kHz). That still leaves about a quarter of ordinary PCM rips as candidates, so the decoder that has to play the file settles them: ffmpeg reports `Audio: dts` for the disc and `pcm_s16le` for the rip, which measured clean over the whole library. A local confirmation is bounded to 3 seconds and fails open, because a surround disc mislabelled as PCM plays as noise while the opposite only costs a transcode.
- **Playback chain and clipping guard**: ffmpeg decodes dca, downmixes with `-ac 2`, takes both the rate and the sample format from device capability (`s24le` by default, with a 16-bit-only terminal served by the same chain re-aimed at `s16le`), and names the limiter inside the filter graph. Both the order and the sample format are load bearing — a limiter ahead of the layout conversion guards seven channels that are each below full scale and ignores their sum, and a layout-only `aformat` lets negotiation pick float, where ffmpeg 6.1's matrix carries +3dB of coherent gain. Measured on the same window: the float chain arrives with hundreds of pegged samples about 9dB hotter than the integer one, while the integer limiter is provably transparent (-24.84dBFS rms with it, -24.85 without) and still catches a hot sum (+6dB stress: 0 pegged against 10,739 without it).
- **CUE segments survive the conversion**: the conversion path had no notion of a CUE segment, so it gains `openConvertedWindow` — the input seek lands one frame behind the target, `atrim` cuts that margin in the source clock, and the tail is cut by `end_sample` rather than a rounded `-t`; the track table now persists `cue_start`/`cue_end` with the matching frame arithmetic. The library row says PCM stereo because the header lies, so the badge reads the probe's confirmed layout and shows DTS with a one-line explanation, and a server without ffmpeg reports the new `dts_ffmpeg_missing` code (three-language strings added) rather than a generic decode failure.
- **A 16-bit-only terminal still gets the disc chain**: the built-in sound card advertises caps that allow `pcm_s16le` alone, so the capability downgrade fired on every play, and the old code handed that step to the generic converter. ffmpeg obeyed the disc's own fake header and the DAC received the packed surround stream — noise, with nothing in the log but a `codec=pcm_s16le` line that proves nothing on its own. The downgrade now asks the bitstream decoder to re-aim at the target contract first (`Reaim`: sample format may change, rate and channel count may not, and the cue window survives the wrapper); a refusal is reported instead of routed around, and a seek rebuilds the same chain from the contract the session stored (`playState.bitstream`). `decode.Open` probes the file on every play, so this routing does not depend on what the library row says.
- **A first-time USB volume waits for an operator**: it is filed as a pending discovery with a bell alert instead of being registered and scanned automatically; confirming it once turns it into a saved removable source and every later replug follows it silently. Ignore/re-inject, disappearance cleanup for unconfirmed rows and the fixed-disk boot guard are covered on both watchers, and the settings console gains the discovered-USB card. The cover-fill deadlock goes with it: `mountRoots` now drains its rows before `localDirectory` takes `sourceMu`, which circularized against `Mount` under the single-connection SQLite pool.
- **The udev mount chain ships in the server release**: `99-music-usb.rules`, `music-usb-mount@.service`, the tmpfiles.d entry and the `music-usb-mount` helper (amd64 and arm64) are in the bundle, install and uninstall are symmetric, and CI asserts the contents. The helper runs as root, mounts read-only under `/run/music-usb` by UUID, refuses fixed disks and unusable UUIDs loudly, and the rule only sets `SYSTEMD_WANTS` so there is no double-fire — removal rides the `BindsTo` `dev-%i` and `ExecStop`. Runtime directory ownership moved from `RuntimeDirectory=` (its recursive chown crash-loops with EROFS against a live read-only mount) to a tmpfiles.d entry, with `/run/music-usb` listed in `ReadWritePaths` under `ProtectSystem=strict`.
- **OAuth callbacks work from another device**: the listener binds `:port` (falling back to `0.0.0.0`) and the redirect is `http://zephyr.local:18931/callback`, so authorization no longer has to happen on the server machine itself.
- **The settings console is restructured**: licensing (the licence card and the signing keys) moves behind the About block and becomes the last thing on the page, and its readers only run once an administrator has unlocked; the admin card collapses into the name card instead of standing on its own when unlocked; the equalizer card leaves the settings page entirely; covers and lyrics get their own maintenance cards, the lyric statistics split per music source, and the lyric card can preview and clear its own cache.
- **The console equalizer follows the session**: read-only until an administrator unlocks — sliders, the enable switch, reset and every PEQ row are disabled behind a notice — and once unlocked it is editable and manages presets, with named saves, a curve summary per saved row, and deletion.
- **The library folders view drills down**: the view was sending `mount_id` to a browse endpoint that only parses `source_id`, so clicking a source card re-rendered the source list and the recursive checkbox never appeared. Both row kinds now map into `source_id`, and the album jump builds a `source_id` query.
- **Front-end cache**: `CACHE_VERSION` in `sw.js` steps forward with every front-end change in this batch and lands on v53.
- **Unified release**: the server, Linux agent, Android core and APK version constants, the CI default version, the container image tags, the install documents and the website and APK download links all move to 0.96.

### 推荐与升级注意事项 / Upgrade notes

- **从 0.95 升级到 0.96 只需替换二进制**：数据库结构与曲库索引都不变，曲目表新增的 `cue_start`/`cue_end` 与统计行 `source_tracks:<id>` 都由既有路径补齐。回滚 = 把 0.95 的可执行文件放回原位并重启。
- **DTS 播放以 ffmpeg 为前提**：没有 ffmpeg 的主机不会把环绕碟当 PCM 直推，而是回报 `dts_ffmpeg_missing`；服务端进程的 PATH 必须真的能找到它（systemd 环境的 PATH 常常不含 `/usr/local/bin`，部署时要核对，必要时给单元加 `Environment=PATH=` 或把二进制放进标准目录）。
- **旧库行仍写着 PCM，但只影响界面**：识别之前入库的抓取盘在库里保留 `codec=pcm_s16le`，重探/重扫后徽章才会显示 DTS；播放链路每次 `decode.Open` 都重新探测文件，因此旧行不会让碟片退回噪音路径。降级到旧版会把已改写为 `dts` 的行重新探回 PCM。
- **udev 挂载链要重装才生效**：`/dl/` 之外的老部署不会自动获得规则、helper、单元与 tmpfiles 条目，需重跑安装脚本；即便落盘，U 盘首次插入也要人工确认才入库。运行目录属主改用 tmpfiles.d 后，`RuntimeDirectory=` 的递归 chown 不再与活动只读挂载互等。
- **16-bit 声卡回落的实测证据**：生产实例换装本次二进制后，在服务器本机声卡实放两张环绕碟。《试音古璇》轨 1 的子进程是 `… -af aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false -f s16le -acodec pcm_s16le -ac 2 -ar 44100 pipe:1`；《东山飘雨西山晴》seek 到 60 秒后变成 `-ss 59.976780045 … atrim=start_sample=1024,aformat=…,alimiter=…`，仍在碟片链上，停止后无残留 ffmpeg 子进程。采样域复核 seek 路径的 8 秒窗口：overall peak −9.22dBFS、rms −29.34dBFS、顶满采样 2 个——把打包码流当 PCM 直推时峰位贴近 0dBFS 且 rms 高出约 25dB。
- **本批未完成的验证**：环绕碟的人耳复听没有做完（外接终端当时离线，以上都是服务端日志与采样域测量）；全库 ffmpeg ground-truth 跑了一半（10,617 / 21,423 行）即中止，部分结果留存未纳入发布。首页性能的耗时数字取自替换后的生产实例：stats 1.0 毫秒、new-albums 0.35 秒（本机 socket），TLS 侧命中缓存后 7.9 毫秒；`app.js` 的 ETag 与 `sw.js` 的 `CACHE_VERSION` 都要核对确实来自本分支——上一版没固化，是因为 v0.95 标签的树里根本没有这批性能提交。
- **Binary swap from 0.95**: nothing in the schema or the library index changes; the new `cue_start`/`cue_end` columns and the `source_tracks:<id>` statistic rows are filled by paths that already run. Rolling back is putting the 0.95 binary back and restarting.
- **ffmpeg is a precondition for DTS**: a host without it no longer pushes surround bits to the DAC as PCM — it reports `dts_ffmpeg_missing`, and the server process must genuinely find the binary on its PATH (systemd PATHs often omit `/usr/local/bin`).
- **Old rows still say PCM, and that only affects the UI**: discs ingested before detection keep `codec=pcm_s16le` until a re-probe or rescan turns the badge to DTS, but playback probes the file on every `decode.Open`, so a stale row cannot push a disc back onto the noise path. Rolling back to an older binary does probe those rows back to PCM.
- **The udev chain requires a re-install**: an existing deployment does not pick up the rule, helper, unit and tmpfiles entry on its own; run the installer again, and a volume still needs one confirmation before it enters the library.
- **Measured proof of the 16-bit fix**: after the binary swap on the production instance, both surround discs played through the server's own sound card. Track 1 of 试音古璇 ran as `… -af aformat=sample_fmts=s32:channel_layouts=stereo,alimiter=limit=0.95:level=false -f s16le -acodec pcm_s16le -ac 2 -ar 44100 pipe:1`, and seeking 东山飘雨西山晴 to 60s produced `-ss 59.976780045 … atrim=start_sample=1024,aformat=…,alimiter=…` — still the disc chain, with no ffmpeg left behind after stop. The 8-second window taken through the seek path measures -9.22dBFS peak, -29.34dBFS rms and 2 pegged samples; streaming the packed bitstream as PCM instead peaks at full scale with roughly 25dB more rms.
- **What this release did not verify**: the listening re-check is unfinished (the external terminals were offline, so the evidence above is server logs plus sample-domain measurement); the whole-library ffmpeg ground truth stopped at 10,617 of 21,423 rows and that partial result is not part of the release. The first-screen timings come from the replaced production instance: stats 1.0ms and new-albums 0.35s over the local socket, 7.9ms over TLS once cached — and deploying must confirm the `app.js` ETag and `CACHE_VERSION` really came from this branch, since the previous release did not contain these performance commits in its tag tree.

## 0.95 — 2026-12-09

**中文**

- **Source 模型与迁移**：`mounts` 表的 `mount_id` 列统一更名为 `source_id`，全库引用同步迁移；新增 `cover/preset` 表与外键关联。迁移脚本为 additive，旧库升级无需重建。
- **本地文件夹与白名单**：新增本地文件夹源类型，支持 `allowed_roots` 白名单限制可添加的根目录，防止误挂系统目录。
- **扫描器按源并行**：扫描调度器改为每源独立锁，多源可并行扫描；同源仍串行，避免重复入库。
- **Watch 增量监听**：新增 `internal/watch` 包，基于 fsnotify 实现跨平台文件事件监听（Linux inotify / Windows ReadDirectoryChangesW）。本地源与可移动源上线时自动注册监听，2 秒防抖合并事件后触发增量扫描；新目录自动纳入监听，目录删除/rename 清理 watch；事件缓冲超阈值或内核队列溢出时降级为全量重扫。网络源（WebDAV/百度网盘）不注册 watch，继续走定时增量扫。
- **Linux/Windows U 盘热插拔**：Linux 通过 udev 规则自动挂载 U 盘到 `/run/music-usb/<UUID>`（只读），Windows 通过事件驱动监听卷设备接口。U 盘插入后自动创建 removable 源并触发扫描，拔出后源标 offline 但保留曲目记录，重插后走增量扫恢复。

**English**

- **Source model and migration**: the `mount_id` column in `mounts` is renamed to `source_id` with a full-database reference migration; new `cover/preset` tables with foreign-key associations. The migration is additive; upgrading an existing database does not require a rebuild.
- **Local folders and whitelist**: a new local-folder source type with an `allowed_roots` whitelist that restricts which root directories may be added, preventing accidental mounting of system directories.
- **Per-source parallel scanner**: the scan scheduler now uses per-source locks so multiple sources can scan in parallel; the same source still scans serially to avoid duplicate ingestion.
- **Watch-based incremental monitoring**: a new `internal/watch` package built on fsnotify provides cross-platform file-event monitoring (inotify on Linux, ReadDirectoryChangesW on Windows). Local and removable sources automatically register watches when they come online; events are debounced for 2 seconds and then trigger an incremental scan. New directories are auto-watched, directory removal/rename cleans up watches; when the event buffer exceeds the threshold or the kernel queue overflows, the manager degrades to a full rescan. Network sources (WebDAV, Baidu) do not register watches and continue to use scheduled incremental scans.
- **Linux/Windows USB hotplug**: on Linux, udev rules auto-mount USB drives to `/run/music-usb/<UUID>` (read-only); on Windows, an event-driven watcher monitors the volume device interface. Plugging in a USB drive automatically creates a removable source and triggers a scan; unplugging marks the source offline but preserves track records; replugging resumes with an incremental scan.

## 0.94 — 2026-12-07

**中文**

- **安装链路补齐**：安装入口从侧栏整体搬进一次性弹窗，长段说明删干净。侧栏不再有安装说明块；首次打开页面时在播放条上方浮出一行操作路径（iPhone/iPad：「分享 → 添加到主屏幕」；安卓：「⋮ → 安装应用」；其余：「浏览器菜单 → 添加到主屏幕」），带关闭按钮、Esc 也能关，关一次写进 `localStorage`（`zephyr.pwa.installHint`）后不再自动弹；已经处于 standalone（`display-mode: standalone` 或 iOS `navigator.standalone`）、或浏览器根本没有 Service Worker（含以 `file:` 打开）时完全不弹。HTTPS 且浏览器给出 `beforeinstallprompt` 时，那一行本身就是安装按钮，点击走原生安装、事件单次可用。离线提示压成一句「离线不可用，需连接服务器」，「网络可用；播放控制仍需连接服务器」整句删除，缓存准备失败的提示压成「离线不可用，重新加载可重试」。manifest 图标补上 `any maskable` 用途，`index.html` 补 `apple-mobile-web-app-title`，`sw.js` 的 `CACHE_VERSION` 由 v29 升到 v30；证书仍归部署侧，HTTP 与 HTTPS 两种入口都不报错。
- **服务端本机音频设备枚举与选择**：服务端自己那台机器的播放设备改为真实枚举，不再凭空造一条 `local::default`。Windows 读注册表 `MMDevices\Audio\Render` 的活动端点，设备号形如 `win:<guid>`，再按组合名称映射到 waveOut 索引；Linux 合并 `aplay -l` 的 `hw:C,D` 与 `aplay -L`/PipeWire/Pulse sink。枚举到的输出带着系统上报的名字进入音频设备表，并和终端一样支持激活与改名（服务端本机一律解码成 PCM，故不给 DSD 输出列）；插拔后下一次状态读取即重扫。选择关系存进 `server_state`（虚拟本机节点没有 nodes 行），未选择时仍走系统默认输出；设备消失后行与标签保留但标记为不可用，显式选择时报新错误码 `local_device_unavailable`（三语词条已补）。安卓终端补上同一标准：Kotlin 用 `AudioManager.getDevices(GET_DEVICES_OUTPUTS)` 枚举输出、`AudioDeviceCallback` 热插拔上报，设备号形如 `and:<id>`，AAudio 经 `AAudioStreamBuilder_setDeviceId` 路由到所选输出（用 `dlsym` 取符号以保持 API 26 底线，Android 9 以下回落默认输出并记日志）。`sw.js` 的 `CACHE_VERSION` 由 v30 升到 v31。
- **网络播放输出的统一启用闸门**：UPnP / DLNA 渲染器与 AirPlay 音箱（AirPlay 仅 Linux 服务端）从此只有「播放设备」这一处入口。搜索到的设备直接登记进列表且**默认未启用**，旧版那个「批准」按钮与并行的批准列表取消——批准与启用本来就是同一个决定的两次表达，留两套只会让人猜哪一处才算数。服务端在每一条推送入口（DLNA/AirPlay 的播放与队列、快捷播放与自动播放、旧接口兼容路径）先读 `node_devices.enabled`，未启用即返回错误码 `device_not_activated` 与指名设备的文案，并且不建立输出端点、不启动 sidecar、不发一帧音频。启用状态按稳定标识存库（DLNA 认 UDN，AirPlay 认设备标识/MAC），换 IP、重新发现、服务重启都不丢；一段时间不应答只标「离线」，不自动删行。播放途中关掉开关会立即停止该设备的播放并释放端点（DLNA 真的向音箱发一次 `Stop`，AirPlay 结束 sidecar 进程），并记入操作日志。升级时做一次性的映射：旧版已批准的 DLNA 设备变成「已启用」，批准后又被手动关掉的仍是未启用，只有批准记录却没有设备行的补建一行，整步由 `server_state` 的 `dlna_device_gate_v1` 标记守着、重复启动不再改动数据。新增 `GET /api/v1/devices/network` 把两类设备与「已发现但不可驱动」的候选合并成一份列表，界面据此渲染设备类型徽标、在线状态与开关，播放目标选择器只列已启用且在线的设备。
- **AirPlay 输出（仅 Linux 服务端）**：服务端可以把音频推给局域网里的 AirPlay 音箱，走的是一条与 DLNA 并列的输出路径——服务端把 S16LE 裸 PCM 灌进 `cliairplay` 子进程的标准输入，播放控制交给一条命名管道，RAOP / AirPlay 2 的握手、加密与时序都由上游完成。设备发现复用 ZAT 的 mDNS / DNS-SD 栈，浏览 `_raop._tcp` 与 `_airplay._tcp` 两类服务：一台现代音箱会在两个不同端口上分别应答，会话建立时由上游择优。默认每 3 分钟做一次、每次 2 秒的浏览窗口——一次浏览是共享 UDP/5353 上的一串查询，再密就成了网路上最吵的东西；候选音箱 9 分钟不应答才离开列表，手动「忽略」记 24 天，与 DLNA 共用一套习惯。这一版固定给音箱 44100／16／立体声（`pcm_s16le`）：RAOP 在 ANNOUNCE 阶段协商格式，这个 profile 是每台在网音箱都接受的，也是 cliairplay 自己的默认值，更高采样率属于逐设备的能力问题、本版不开。需要配对的 AirPlay 2 音箱走 PIN 配对（`POST /api/v1/airplay/devices/{id}/pair` → 音箱屏上出码 → 回传），有密码的经典 RAOP 走密码框；配对凭据与接收端密码一律不回传客户端、不写日志、不进错误文案，接口只给「已配对／需要配对」这类状态。一台音箱一个进程、一次只推一台，多房间留后续版本。平台限制来自上游产物本身：cliairplay 只发布 Linux 二进制，所以 Windows 服务端整块 AirPlay 只说明原因、不给可点的开关，Linux 安装包与容器镜像则自带固定版本。
- **ffmpeg 转为安装期依赖**：服务端所有 DSD→PCM 转换与网盘在线播放都以 ffmpeg 为唯一解码器，本版起 Linux 安装脚本检测缺失时自动 `apt-get install -y ffmpeg`（`HIFIHUB_SKIP_FFMPEG=1` 跳过，非 apt 主机只给手动命令），容器镜像直接内置，Windows `start.ps1` 与服务端启动日志检测缺失时给出 `winget install Gyan.FFmpeg` 提示；自备二进制用 `HIFIHUB_FFMPEG` 指定。未安装时相关转换路径明确报错，原生 S16LE 本机播放不受影响。
- **Windows 服务端新增安装程序**：`Zephyr-HiFi-Kit-server-0.94-windows-amd64-setup.exe` 由 `packaging/windows/install.iss` 与 `scripts/build-windows-installer.sh` 在流水线的 Windows 作业里编译，输入是那份已逐文件校验过的 bundle 目录——复制的是整个目录而不是手写文件清单，安装程序与 ZIP 因此不会各走各的，也不引入第二个服务端可执行文件。按当前用户安装、不要管理员：不注册 Windows Service（服务端落进 Session 0 就打不开 WinMM 输出，本机播放直接没声）、不写 HKLM、不加防火墙规则、不改执行策略；开始菜单给「启动服务端」「打开控制台」与「Zephyr HiFi Kit Remote」三项，另有两个可选任务：把 `start.ps1` 挂到当前用户的启动文件夹、在桌面放遥控快捷方式；完成页多一个默认不勾选的「打开遥控」。安装时若发现服务端在跑，先说明「会结束它、本机播放会停」再动手，选否则中止；卸载先停进程再删程序目录，数据目录原样保留并打印位置。发布流水线同时把该安装程序列为必需资产（缺了就发不出去），并双向断言打包契约：Linux 包必须带 `cliairplay` 及其四个随附文件，Windows 包必须不带。ZIP 仍是基准路线，两条写法分别写在 INSTALL.md 2.1 与 2.10。
- **Windows 桌面遥控客户端**：Windows 发布包在 `remote/` 下新增 `zephyr-remote.exe` 与 `zephyr-remote-cli.exe`——前者是 WebView2 图形界面（`windowsgui` 子系统，双击即用、不开黑框），启动后在局域网自动发现服务端；后者供脚本与定时任务做播放控制，子命令覆盖服务端发现与连接、`status`、播放/暂停/停止、上下曲、`jump`/`seek`、音量（含步进）、`queue`/`mode`、`search`/`add` 与节点/设备查询，机器可读输出便于脚本集成。旁边的 `WebView2Loader.dll` 出处与 SHA-256 固定在 `packaging/webview2/`；两个 exe 与服务端一样嵌入品牌图标与版本资源，客户端本体不安装、不写注册表，`remote/` 整个目录随 ZIP 与安装程序一并交付。
- **品牌图标单源生成**：控制台、Agent UI、安卓核心与官网的全部 favicon、PWA 与触屏图标改由 `cmd/brandicon` 从同一份几何常量渲染（`packaging/brand/zephyr-mark.svg` 是同一形状的可评审表述），CI 断言提交的图标与重新渲染逐字节一致；图标内嵌 PNG 统一 32bpp RGBA 并经 Windows shell 路径实测渲染，服务端与遥控客户端的 exe 嵌入该图标及随发布版本走的版本信息（ProductName/FileVersion/CompanyName）。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI 默认版本、容器镜像标签、安装文档、官网下载入口与 APK 链接一并提到 0.94。GitHub Release `v0.94` 尚未创建，发布之前那些下载链接指向还不存在的资产。

**English**

- **Install chain completed**: the install entry moves out of the sidebar entirely and into a one-time popup, with the long explanations deleted. The sidebar keeps no install block; on the first page open a single operation path floats above the player bar (iPhone/iPad: 分享 → 添加到主屏幕; Android: ⋮ → 安装应用; elsewhere 浏览器菜单 → 添加到主屏幕), it has a close button and answers Esc, and closing it once records `zephyr.pwa.installHint` in `localStorage` so it never auto-opens again. Nothing appears in a standalone window (`display-mode: standalone` or iOS `navigator.standalone`) or in a browser without a Service Worker, `file:` included. On HTTPS with a `beforeinstallprompt` in hand that same line is the install button itself, and the event stays single-use. The offline note collapses to one line, Offline unavailable — connect to a server, the Network available; playback control still requires a server connection sentence is deleted outright, and a failed cache now reads Offline unavailable — reload to retry. Manifest icons declare the `any maskable` purpose, `index.html` carries `apple-mobile-web-app-title` and `CACHE_VERSION` in `sw.js` moves from v29 to v30; certificates remain a deployment concern and neither entry errors.
- **Server-local audio device enumeration and selection**: the server machine's own outputs are now enumerated instead of inventing a `local::default` row. Windows reads the active endpoints under `MMDevices\Audio\Render`, names them `win:<guid>` and maps each to a waveOut index by its composed label; Linux merges the `hw:C,D` entries of `aplay -l` with the `aplay -L`/PipeWire/Pulse sinks. An enumerated output reaches the device table carrying the name the OS reported and, like a terminal's DACs, gets activation and rename controls — the server's own path always decodes to PCM, so no DSD column is offered — and a hotplug is picked up by the next status read. The choice is stored in `server_state` (the virtual local node has no nodes row), an unset choice still plays through the machine default, and an output that disappears keeps its row and label but reads as unavailable: selecting it explicitly now raises the new `local_device_unavailable` code with its three-language entries. The Android terminal reaches the same standard: Kotlin enumerates `AudioManager.getDevices(GET_DEVICES_OUTPUTS)`, re-reports through `AudioDeviceCallback`, names outputs `and:<id>`, and AAudio routes with `AAudioStreamBuilder_setDeviceId` resolved via `dlsym` to keep the API 26 floor (below Android 9 it falls back to the default output and logs it). `CACHE_VERSION` in `sw.js` moves from v30 to v31.
- **One enable gate for network outputs**: UPnP/DLNA renderers and AirPlay speakers (AirPlay on Linux servers) now have exactly one entry point — 播放设备. A device that discovery finds is listed straight away and starts **switched off**; the old 批准 button and its parallel approval list are gone, because approving and enabling were the same decision expressed twice, and two mechanisms only leave an operator guessing which one counts. Every push path reads `node_devices.enabled` before anything else — the DLNA and AirPlay play and queue endpoints, quick and automatic playback, and the compatibility routes — and answers `device_not_activated` naming the device without building an endpoint, starting a sidecar or sending a single frame. The flag is keyed to the stable identity (DLNA UDN, AirPlay device id/MAC), so a new address, a fresh discovery or a server restart keeps the operator's choice; a device that stops answering is marked offline and never auto-deleted. Switching an output off mid-track stops its playback and releases it immediately — a real SOAP `Stop` to a renderer, the sidecar killed for AirPlay — and is written to the audit log. Upgrading maps existing state once: renderers approved before this release become enabled, one switched off by hand stays off, and an approval with no device row gets its row backfilled, all guarded by the `dlna_device_gate_v1` marker in `server_state` so a restart changes nothing further. The new `GET /api/v1/devices/network` merges both kinds of output with the "found but undrivable" candidates into one list, which is what the console renders as kind badges, online state and a switch, while the playback target picker only offers enabled and online devices.
- **AirPlay output (Linux servers only)**: the server can now push audio to AirPlay speakers on the LAN through an output path that runs beside DLNA — it writes raw S16LE PCM into the standard input of a `cliairplay` child process and hands playback control down a named pipe, leaving the RAOP / AirPlay 2 handshake, encryption and timing to the upstream tool. Discovery reuses the ZAT mDNS / DNS-SD stack and browses both `_raop._tcp` and `_airplay._tcp`: a modern speaker answers the two services on different ports and the sidecar picks the better route when a session starts. The default is one 2-second browse pass every 3 minutes, because a browse is a burst of queries on the shared UDP/5353 port and a denser loop would be the loudest thing on the LAN; a candidate leaves the list after 9 silent minutes and a manual 忽略 sticks for 24 days, the same habit as the DLNA list. This release feeds speakers 44100／16／stereo (`pcm_s16le`): RAOP negotiates its format in ANNOUNCE, that profile is what every receiver in the field accepts, and it is cliairplay's own default, whereas a higher rate is a per-device capability question this release does not open. AirPlay 2 speakers that require pairing go through the PIN flow (`POST /api/v1/airplay/devices/{id}/pair` → the code appears on the speaker → submit it back), legacy RAOP behind a password uses the password field; pairing credentials and receiver passcodes are never returned to a client, never logged and never placed in error text, and the API reports states such as paired or pairing-required only. One speaker gets one process and one speaker plays at a time, with multi-room left for a later version. The platform restriction comes from the upstream artifact itself: cliairplay publishes Linux binaries only, so a Windows server shows the reason instead of a clickable switch, while the Linux package and the container image ship the pinned version.
- **ffmpeg becomes an install-time dependency**: every DSD→PCM conversion and WebDAV online playback decodes through ffmpeg. The Linux installer now installs it automatically when missing (`apt-get install -y ffmpeg`; `HIFIHUB_SKIP_FFMPEG=1` skips, non-apt hosts get the manual command), the container image ships it, and Windows `start.ps1` plus the server's startup log detect its absence and print a `winget install Gyan.FFmpeg` hint; a self-supplied binary is selected with `HIFIHUB_FFMPEG`. Conversions fail with an explicit error when it is missing; native S16LE local playback does not depend on it.
- **A Windows installer joins the release**: `Zephyr-HiFi-Kit-server-0.94-windows-amd64-setup.exe` is compiled in the CI Windows job from `packaging/windows/install.iss` through `scripts/build-windows-installer.sh`, and its input is the bundle directory that job has already checked file by file — the installer copies that curated directory rather than a hand-written file list, so the installer and the ZIP cannot drift into two different products, and no second server executable is introduced. It installs per user with no administrator token: no Windows Service (a server parked in Session 0 cannot open a WinMM endpoint, so local playback would simply be silent), no HKLM, no firewall rule, no execution-policy change; the Start Menu gets “start the server”, “open the console” and “Zephyr HiFi Kit Remote”, plus two optional tasks — dropping `start.ps1` into the current user's Startup folder, and a desktop shortcut for the remote; the finish page adds a default-unchecked “open the remote”. Installing asks before closing a running server — saying plainly that playback on this machine stops — and aborts if the operator declines; uninstalling stops the process, deletes the program directory and leaves the data directory in place with its path printed. The release job now lists the installer among the required assets and asserts the packaging contract in both directions: a Linux bundle must carry `cliairplay` and its four companion files, a Windows bundle must not. The ZIP stays the reference route, documented in INSTALL.md 2.1 with the installer in 2.10.
- **A desktop remote for Windows**: the Windows release now carries `remote/zephyr-remote.exe` and `remote/zephyr-remote-cli.exe` — the first is a WebView2 GUI (built as a `windowsgui` binary, so double-click opens the window, not a console) that discovers servers on the LAN by itself; the second drives playback from scripts and cron, with subcommands covering server discovery and connect, `status`, play/pause/stop, next/previous, `jump`/`seek`, volume with step variants, `queue`/`mode`, `search`/`add` and node/device queries, in machine-readable output. The `WebView2Loader.dll` beside them is pinned in `packaging/webview2/` with its provenance and SHA-256; both executables carry the same brand icon and version resource as the server, the client installs nothing and writes no registry keys, and the whole `remote/` directory ships in both the ZIP and the installer.
- **Brand icons from one source**: every favicon, PWA and touch icon across the console, the agent UI, the Android core and the docs site is now rendered by `cmd/brandicon` from one set of geometry constants (`packaging/brand/zephyr-mark.svg` is the reviewable statement of the same shape), and CI asserts the committed icons match a fresh render byte for byte; the PNGs inside the .ico are uniformly 32bpp RGBA and were verified against the Windows shell path, and the Windows server and remote executables embed the icon plus version info (ProductName/FileVersion/CompanyName) derived from the release version.
- **Unified release**: the server, Linux agent, Android core and APK version constants, the CI default version, the container image tags, the install documents and the website and APK download links all move to 0.94. The GitHub Release `v0.94` has not been created yet, so until it is published those download links point at assets that are not there.

### 推荐与升级注意事项 / Upgrade notes

- **从 0.93 升级到 0.94 只需替换二进制**：数据库结构与曲库索引都不变，服务端本机的输出选择是新写进 `server_state` 的 `local_dac_device` 键。旧版留下的那条 `local::default` 行不会被删除，也不会被静默改写——它只是不再算一个可用设备：列表里标记为不可用，显式选择报 `local_device_unavailable`，重选一台真实枚举到的输出即可。没选过任何设备的机器行为不变，仍走系统默认输出。回滚 = 把 0.93 的可执行文件放回原位并重启。
- **Linux 本机出声的前置条件**：机器上要有 `aplay`／`pw-play`／`paplay` 之一，且服务端运行账户能访问 `/dev/snd/*`。改账户成员关系（`usermod -aG audio`）或给单元加 drop-in `SupplementaryGroups=audio` 都可以；若单元设了 `PrivateDevices=true` 或用 `DeviceAllow=` 收紧设备，节点在命名空间里不可见，设备列表会明确报不可用而不是静默缺席。
- **Windows 枚举的取舍**：活动端点取自注册表 `MMDevices\Audio\Render`，不是 WASAPI 的 `IMMDeviceEnumerator` COM 调用，为的是让发布版保持 `CGO_ENABLED=0` 的纯 Go 交叉编译；端点名与 waveOut 设备的对应按序号判重，因为 `WAVEOUTCAPS2W.szPname` 只有 32 个字符，长名字截断后按字符串比较会把同一个扬声器列两遍。
- **安卓侧未做真机验收**：`AudioManager.getDevices(GET_DEVICES_OUTPUTS)` 枚举、`AudioDeviceCallback` 热插拔上报与 AAudio `setDeviceId` 路由已按接口实现并在构建中通过，但本批没有在任何实机上验证过选设备后的实际出声；低于 Android 9 的系统回落默认输出。
- **安装提示只动前端**：弹窗状态记在浏览器 `localStorage` 的 `zephyr.pwa.installHint`，安装提示本身没有新增接口或权限变化；`CACHE_VERSION` 升到 v31 就是为了让旧的侧栏安装说明缓存失效。
- **AirPlay 依赖发布包自带的上游二进制**：Linux 服务端发布包与容器镜像都打入固定版本的 `cliairplay`（当前 `0.5.24`，记在 `packaging/cliairplay/VERSION`），`SHA256SUMS` 取自上游同名清单里那两行 Linux 资产。`scripts/fetch-cliairplay.sh` 逐文件比对 SHA-256，缺失或不符即中止构建；`install.sh` 安装时再校验一次，通过后装到 `/usr/bin/cliairplay`，把上游 `LICENSE`、`THIRD_PARTY_NOTICES.md` 一并放进 `/usr/share/doc/cliairplay/`，最后跑一次 `--check` 自检。自备版本写 `HIFIHUB_CLIAIRPLAY=/path/to/cliairplay`，与服务端同目录的二进制也会被自动找到。校验不过只影响 AirPlay 这一条输出：DLNA、终端播放与服务端本机音频都不依赖它，控制台的 AirPlay 卡片会给出「未找到可用的 cliairplay」这类可解释的原因，而不是一个点了没反应的开关。卸载保留 `/usr/bin/cliairplay`（那是与本项目无关的共享上游二进制），只删自己的文档目录。AirPlay 是推送，不需要像 DLNA 那样为音箱开放拉流端口 `7900`；容器 bridge 网络下 mDNS 组播能否到达音箱由部署侧处理，见 INSTALL.md 第 8 节。新增 `HIFIHUB_AIRPLAY`（总开关，Linux 默认开）、`HIFIHUB_AIRPLAY_INTERVAL`、`HIFIHUB_AIRPLAY_IF`、`HIFIHUB_AIRPLAY_PUBLISH_IP` 四个环境变量，全部有默认值，不改即可用。
- **Binary swap from 0.93**: nothing in the schema or the library index changes; the server-local output choice is a new `local_dac_device` row in `server_state`. The `local::default` row an older version left behind is neither deleted nor silently rewritten — it simply stops counting as usable: listed but unavailable, and choosing it explicitly raises `local_device_unavailable`, so pick one of the enumerated outputs instead. A machine where nobody ever picked a device behaves as before and uses the system default. Rollback is putting the 0.93 executable back and restarting.
- **Linux prerequisites for local sound**: one of `aplay`, `pw-play` or `paplay`, plus a server account that can reach `/dev/snd/*` — either `usermod -aG audio` or a `SupplementaryGroups=audio` unit drop-in. A unit with `PrivateDevices=true` or a narrowed `DeviceAllow=` cannot see the device nodes, and the picker then says so instead of quietly listing nothing.
- **The Windows trade-off**: active endpoints come from the `MMDevices\Audio\Render` registry keys rather than the WASAPI `IMMDeviceEnumerator` COM interface, which keeps release builds pure Go under `CGO_ENABLED=0`. Endpoint-to-waveOut matching deduplicates by index, because `WAVEOUTCAPS2W.szPname` is truncated at 32 characters and comparing the short string against the full endpoint label used to list one speaker twice.
- **The Android leg is unverified on hardware**: the `AudioManager.getDevices(GET_DEVICES_OUTPUTS)` enumeration, the `AudioDeviceCallback` hotplug report and AAudio `setDeviceId` routing compile and pass their unit tests, but no real device was checked for actual sound after picking an output; below Android 9 playback falls back to the default output.
- **The install popup is front-end only**: the dismissal state lives in the browser's `localStorage` under `zephyr.pwa.installHint`, the popup itself adds no endpoint or permission, and `CACHE_VERSION` at v31 exists to retire the old sidebar copy from cache.
- **AirPlay rides on an upstream binary the release ships**: the Linux server bundle and the container image both carry a pinned `cliairplay` (currently `0.5.24`, recorded in `packaging/cliairplay/VERSION`), with the two Linux lines of `SHA256SUMS` taken verbatim from the upstream release. `scripts/fetch-cliairplay.sh` compares every file against those hashes and stops the build on a missing download or a mismatch; `install.sh` checks again at install time, then puts the binary at `/usr/bin/cliairplay`, copies the upstream `LICENSE` and `THIRD_PARTY_NOTICES.md` into `/usr/share/doc/cliairplay/`, and runs a `--check` smoke. A binary you supply works through `HIFIHUB_CLIAIRPLAY=/path/to/cliairplay`, and one beside the server executable is found on its own. Verification failure costs only this output: DLNA, terminal playback and server-local audio do not need it, and the AirPlay card states a reason — no usable cliairplay — instead of offering a switch that does nothing. Uninstalling keeps `/usr/bin/cliairplay`, which is a shared upstream binary rather than ours, and removes only our documentation directory. AirPlay is push, so unlike DLNA it asks for no stream port `7900` that speakers would dial back into; under a container bridge network, whether multicast mDNS reaches the speakers stays a deployment question (see INSTALL.md §8). Four environment variables are new — `HIFIHUB_AIRPLAY` (master switch, on by default on Linux), `HIFIHUB_AIRPLAY_INTERVAL`, `HIFIHUB_AIRPLAY_IF` and `HIFIHUB_AIRPLAY_PUBLISH_IP` — and all of them have defaults, so nothing has to be set.

## 0.93 — 2026-12-06

**中文**

- **扫描设置下放到每个音乐源**：设置-音乐文件夹不再有全局「自动增量扫描」卡片。每个音乐源在自己的卡片上有一行两态设置：「自动扫描」开关与间隔（分钟，1 至 43200），仅管理员可编辑；新建源默认启用、间隔默认 30 分钟；关掉时该行不再要求填间隔，手动「更新扫描」不受影响。保存后该源立即按新间隔计时、无需重启，若关掉的是正在被扫描的那个源则中止本轮且不动已有索引。页面上没有任何全局开关，`HIFIHUB_AUTO_SCAN`（默认 `true`）退化为进程级总闸与默认值来源，`HIFIHUB_AUTO_SCAN_INTERVAL`（默认 `30m`）是给未填自有间隔的源的默认间隔，两者都只能在启动时设置。
- **接口下线与兼容读**：`PATCH /api/v1/settings/autoscan`（含「恢复启动配置」）删除，调用返回 405；`GET /api/v1/settings/autoscan` 保留为只读兼容口，回显旧的 `library.autoscan.v1` 与环境变量底值，不再参与调度。错误码 `settings_autoscan_required`、`settings_autoscan_save_failed` 随之移除，`settings_autoscan_invalid` 继续由 `PATCH /api/v1/mounts/{id}` 的越界扫描字段发出。
- **存量换算**：服务端启动时把 `mounts.auto_scan=-1`（旧的「跟随全局」）按当时生效的全局值一次性换算成 1 或 0，越界的 `scan_interval_min` 归 0；换算幂等，重复启动不再改动数据，合法的用户自有间隔原样保留。
- **Linux 服务端本机播放**：服务端自身的音频输出现在也出现在「播放设备」里（`local::default`，显示名“系统默认输出”），与已有的 Windows 本机播放共用同一条解码、DSP、队列与状态链路，不注册为终端、不占授权席位。实现方式是把 S16LE 裸 PCM 写进 `aplay`／`pw-play`／`paplay` 的标准输入并按真实时钟出料，因此发布版仍是不依赖 libasound 的纯 Go 交叉编译产物；机器上没有这三个命令时，该设备照旧不出现。暂停与跳转沿用 Linux 终端的 ALSA 语义（丢弃播放器缓冲里尚未出声的几十毫秒），采样率超过 192 kHz 或其他格式仍由 `ffmpeg` 回退转换，不支持 MQA/DoP 位完美直通。
- **播放栏无设备时的引导**：底部播放控制栏在没有可用播放设备时点播放/上一首/下一首（或键盘空格、左右方向键）不再毫无反应：控制栏仍保持“控制已禁用”的灰色状态，但按下会把用户带到既有的播放设备选择弹层并停留其中；一个设备都选不出来时改跳「播放设备」页。选择设备后会补发这一次操作意图（仅在同一次手势内、一分钟内有效），不会莫名起播。
- **遥控设备列表搬到播放设备页**：设置-授权信息里的「手机与平板的播放授权」整块移到「播放设备 → 设备列表」下方的「遥控设备列表」卡片，设置侧不再留第二个入口。卡片照旧列出已授权设备与最近使用、等待批准的配对请求，并提供「添加遥控授权」（展开后填 6 位配对码批准，再点一次收起）、「刷新」与逐台「重命名／撤销授权」；「服务端访问方式」与「音频传输加密」两段说明一并跟来，空状态与读取失败提示保持原样。`GET/POST/PATCH/DELETE /api/v1/play/grants*` 与权限判定原样复用，服务端行为零改动；地图视图自己的控制器图层继续独立工作。设备页每 4 秒重绘一次，配对列表按自己的 5 秒节奏读取，只有进入列表或点刷新时才立刻重读。
- **系统状态显示磁盘**：主页「系统状态」新增磁盘一行，展开后按文件系统列出容量。数据来自 `GET /metrics/server` 的新字段 `disks`：服务端先量自己的数据目录，再量每个音乐源在本机的挂载点，按真实文件系统去重（同一块盘上的多个目录只出一行），顺序保持数据盘在前、其余最多两行。Linux 走 `statfs`，Windows 走 `GetDiskFreeSpaceEx`，两处都给出 `path`/`kind`/`total_bytes`/`used_bytes`/`free_bytes`/`percent`，`used + free` 恒等于 `total`；其他平台不返回磁盘行。卡片沿用既有进度条范式：收起时一行「磁盘 4.2 / 6.9 G · 61 %」，展开后每个卷一条计量条，使用率 ≥85% 文字转琥珀色、条子用默认琥珀渐变，≥95% 条子转红；无数据时显示「—」，不撑破卡片，移动端自动换行。
- **前端缓存**：`sw.js` 的 `CACHE_VERSION` 由 v15 升到 v29。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK 的版本常量、构建与发布脚本、CI 默认版本、容器镜像标签、安装文档、官网下载入口与 APK 链接一并提到 0.93。GitHub Release `v0.93` 尚未创建，发布之前那些下载链接指向还不存在的资产。

**English**

- **Scan settings move onto each source**: 音乐文件夹 no longer carries a global 自动增量扫描 card. Every source row has a two-state switch plus an interval in minutes (1–43200), administrator-only; a new source starts enabled on the 30-minute default, and a switched-off source is no longer asked for an interval while manual 更新扫描 keeps working. Saving re-times that source without a restart, and turning off the source being walked aborts the round without touching existing rows. No global control exists on the page: `HIFIHUB_AUTO_SCAN` (default `true`) is now a process-level kill switch and default source, and `HIFIHUB_AUTO_SCAN_INTERVAL` (default `30m`) is the interval for sources without their own value — both are start-time settings only.
- **Endpoint retirement and compatibility read**: `PATCH /api/v1/settings/autoscan` (write and 恢复启动配置) is deleted and answers 405; `GET /api/v1/settings/autoscan` stays as a read-only compatibility view of the old `library.autoscan.v1` row plus the process defaults, and no longer feeds the scheduler. `settings_autoscan_required` and `settings_autoscan_save_failed` are gone; `settings_autoscan_invalid` is still emitted by `PATCH /api/v1/mounts/{id}` for an out-of-range scan field.
- **Data conversion**: at boot, stored `mounts.auto_scan=-1` (the legacy "follow the global card") is converted once to 1 or 0 from the global value in force, and out-of-range `scan_interval_min` becomes 0. The statement is idempotent and leaves a valid custom interval untouched.
- **Server-local playback on Linux**: the server's own audio output now shows up in 播放设备 (`local::default`, labelled “系统默认输出”) and shares the existing decode, DSP, queue and status path with the Windows implementation. It registers no terminal and consumes no licence seat. S16LE PCM is piped into `aplay`, `pw-play` or `paplay` and released against the real clock, so release binaries stay pure Go and never link libasound; without any of those three commands the device simply does not appear. Pause and seek keep the Linux terminal's ALSA semantics (the few tens of milliseconds still sitting in the player are dropped), rates above 192 kHz and other formats still fall back through `ffmpeg`, and MQA/DoP bit-perfect pass-through is not supported.
- **Guidance when the bar has no output**: pressing play, previous or next in the bottom control bar (or Space and the arrow keys) with no usable playback device no longer does nothing. The transport keys stay greyed out as before, but the press now opens the existing playback-device picker and leaves it in front of the user; when there is nothing to pick at all it lands on the 播放设备 page instead. Picking a device replays that one press — within the same gesture and for a minute at most — so playback continues instead of the user pressing twice, and nothing starts on its own later.
- **Remote controller list moves to the device page**: the 手机与平板的播放授权 block leaves 设置-授权信息 and becomes the 遥控设备列表 card under 播放设备 → 设备列表, with no second entry left in settings. It still lists authorized devices with their last use and the pairing requests waiting for approval, and offers 添加遥控授权 (expand it and type the 6-digit code to approve, click again to fold it away), 刷新 and per-device 重命名／撤销授权; the 服务端访问方式 and 音频传输加密 explanations travel with it, and the empty and failed-read states are unchanged. `GET/POST/PATCH/DELETE /api/v1/play/grants*` and the permission checks are reused as they were, so the server behaves identically, and the map's own controller layer keeps working. The device page repaints every 4 s while the card reads on its own 5 s clock, re-reading immediately only when the list is entered or its refresh is pressed.
- **Server status shows disk**: 系统状态 on the overview gained a disk row, and expanding the card lists every filesystem. The numbers come from the new `disks` field of `GET /metrics/server`: the server measures its own data directory first, then the local mount point of each music source, de-duplicating by real filesystem (several folders on one volume produce one row) with the data volume kept first and at most two further rows. Linux uses `statfs`, Windows `GetDiskFreeSpaceEx`, and both emit `path`/`kind`/`total_bytes`/`used_bytes`/`free_bytes`/`percent` where `used + free` always equals `total`; other platforms return no disk rows. The card keeps the existing meter idiom — one collapsed line reading 磁盘 4.2 / 6.9 G · 61 %, one bar per volume when expanded, the text turning amber at 85 % and the bar amber-gradient there, red at 95 %. A payload without rows still shows —, the card never overflows and the strip wraps on mobile.
- **Front-end cache**: `CACHE_VERSION` in `sw.js` moves from v15 to v29.
- **Unified release**: the server, Linux agent, Android core and APK version constants, the build and release scripts, the CI default version, the container image tags, the install documents and the website and APK download links all move to 0.93. The GitHub Release `v0.93` has not been created yet, so until it is published those download links point at assets that are not there.

### 推荐与升级注意事项 / Upgrade notes

- **从 0.92 升级到 0.93 只需替换二进制**：数据库结构与数据文件都不变，遥控授权只是换了页面入口，`play-grants.json`、配对码与授权判定原样沿用。回滚 = 把 0.92 的可执行文件放回原位并重启。
- **磁盘行来自免鉴权接口**：`GET /metrics/server` 一直是公开端点，0.93 起它的响应多了 `disks`，同网段访客因此能看到数据目录与每个音乐源挂载点的绝对路径和容量（与原本就公开的 version、uptime、db_bytes 同一层级）。不想暴露就在防火墙侧限制该路径，或继续用 0.92。
- **Linux 服务端本机出声有前置条件**：机器上要有 `aplay`／`pw-play`／`paplay` 之一，且服务端运行账户在 `audio` 组里；缺一时「系统默认输出」不出现在播放设备列表。本批未在真实 Linux 硬件上做过出声验证，安装脚本会给出检测结果与提示。
- Moving from 0.92 is a binary swap: the schema and the data files are unchanged, and the remote controller list only moved inside the console — `play-grants.json`, the pairing codes and the grant checks carry over as they were. Rollback is putting the 0.92 executable back and restarting.
- The disk rows come from an unauthenticated endpoint: `GET /metrics/server` has always been public and now also answers `disks`, so a device on the same LAN can read the absolute path and capacity of the data directory and of every locally mounted source, at the same level as the version, uptime and database size it already revealed. Restrict that path at the firewall, or stay on 0.92, if that exposure is unwanted.
- Server-local playback on Linux has prerequisites: one of `aplay`, `pw-play` or `paplay` has to exist and the account running the server has to be in the `audio` group, otherwise 系统默认输出 simply does not appear. This batch has not been verified for actual sound on real Linux hardware; the installer reports what it found.

## 0.92 — 2026-12-06

**中文**

- **定时增量扫描**：服务端按固定间隔（默认 30 分钟）对已挂载音乐源跑与设置页「更新扫描」相同的增量流程，新拷入的专辑无需再手动触发。它与手动扫描共用同一个扫描槽；到点时槽被占用，本轮只记一条 `定时增量扫描跳过：已有扫描进行中` 并等下一轮，不排队、不堵锁，本轮结束后才重新计时。
- **扫描容错**：当前读不到的文件本轮记为「延后」并保留旧索引，下一轮重试，不再因为一个正在拷贝的文件让整轮扫描失败；一轮内全部文件都被延后时不写索引并报错；扫描失败会清掉自己的续扫游标，避免坏游标反复阻塞续扫。
- **设置页开关与间隔**：音乐文件夹新增「自动增量扫描」卡片，可开关扫描并设间隔（1 至 43200 分钟），仅管理员可读写。保存后调度立即按新值计时、无需重启；关闭时正在跑的一轮中止且不改已有索引；「恢复启动配置」把两个字段交还环境变量。`HIFIHUB_AUTO_SCAN`（默认 `true`）与 `HIFIHUB_AUTO_SCAN_INTERVAL`（默认 `30m`）只作为启动默认值，设置页保存过的字段以 `library.autoscan.v1` 为准，未编辑的字段继续跟随环境变量。
- **组件版本删除**：新增 `DELETE /api/v1/apps/{id}/versions/{ver}/{arch}`，同时移除构件与签名文件；仍被已发布 BOM 或终端安装记录引用时返回 409 `apps_version_in_use` 并列出引用方，必须先解除引用。组件库、版本表与 BOM 表对没有管理员会话的访客不再显示任何写操作。
- **控制台整理**：第三方 APT 安装源从软件包页的独立卡片改为组件库标题栏「添加组件」旁的并列入口；新建组件时可填写 APT 包名，按已配置源的发行版代号登记一条 distro 版本记录，未配置时回落到 Debian 官方代号 `bookworm · trixie · bullseye`。
- **设置**：音乐数据概况回到「备份与维护」分区顶部，不再单独占用一个区块与锚点。
- **启动窗口修正**：开机续扫先占用扫描槽，定时扫描在同一窗口走「跳过并记日志」而不是在扫描锁上排队等续扫结束；`SetAutoScanDefaults` 不再提前唤醒调度器，首个定时扫描遵守 2 分钟启动延迟；续扫结束后按 `last_scan` 判定，不会紧接着重扫同一目录。
- **统一发布**：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.92。

**English**

- **Scheduled incremental scan**: every mounted music source is re-walked on a fixed interval (30 minutes by default) through the same update-mode flow as 更新扫描, so a copied-in album indexes itself. It shares the single scan slot with manual scans: a due pass that finds the slot busy logs `定时增量扫描跳过：已有扫描进行中`, waits for the next round instead of queueing, and only restarts its timer once the round returns.
- **Scan tolerance**: a file that cannot be read right now is deferred and keeps its old rows for the next pass, so one file being copied no longer fails the whole walk; a round that defers every file writes nothing and reports an error; a failed round clears its own resume cursor so a bad cursor cannot block the next resume.
- **Switch and interval in settings**: the 自动增量扫描 card under 音乐文件夹 toggles the scan and sets the interval (1–43200 minutes), administrator-only. A save takes effect without a restart, turning it off aborts the pass in flight without touching existing rows, and 恢复启动配置 hands both fields back to the environment. `HIFIHUB_AUTO_SCAN` (default `true`) and `HIFIHUB_AUTO_SCAN_INTERVAL` (default `30m`) are startup defaults only; a field saved in the settings page is served from `library.autoscan.v1` and unedited fields keep following the environment.
- **Catalog version deletion**: `DELETE /api/v1/apps/{id}/versions/{ver}/{arch}` removes the package and its signature; when a published BOM or a terminal install record still references the version the server answers 409 `apps_version_in_use` and names the references, which have to be detached first. The catalog, version table and BOM table show no write control to visitors without an administrator session.
- **Console tidy-up**: third-party APT sources leave their own card on the packages page for a sibling button beside 添加组件 in the catalog header; the create form can register a distro-APT version from a package name plus the codenames of the configured sources, falling back to the Debian codenames `bookworm · trixie · bullseye`.
- **Settings**: 音乐数据概况 returns to the top of 备份与维护 instead of owning a separate block and anchor.
- **Boot-window fix**: the interrupted-scan resume claims the scan slot first, so a scheduled pass in that window logs a skip instead of queueing on the scan lock behind the resume; `SetAutoScanDefaults` no longer wakes the scheduler early, so the first scheduled pass honours its 2-minute start delay; and because the resume stamps `last_scan`, the source is not walked again right after it.
- **Unified release**: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all use 0.92.

### 推荐与升级注意事项 / Upgrade notes

- **从 0.91 升级到 0.92 只需替换二进制**：数据库结构未变，新增的扫描设置写入既有的服务端状态表（`server_state` 的 `library.autoscan.v1`），`settings-admin.json`、曲库索引与播放授权文件都不需要迁移。回滚 = 把 0.91 的可执行文件放回原位并重启；0.92 保存过的扫描设置 0.91 不识别，回滚后按环境变量默认值扫描。
- **定时扫描会占用扫描槽**：定时 pass 与手动扫描、开机续扫互斥。看到 `定时增量扫描跳过：已有扫描进行中` 属于预期，不是错误；扫描进行中在设置页再点「更新扫描」同样会被跳过。
- **拷贝大目录时**：未完成的文件本轮延后、下一轮再试，索引可能出现「文件已在目录但曲目未出现」的短暂窗口，属预期；日志中的 `deferred` 计数即本轮延后的文件数。
- Moving from 0.91 is a binary swap: the schema is unchanged, the new scan settings live in the existing `server_state` table (`library.autoscan.v1`), and `settings-admin.json`, the library index and play grants need no migration. Rollback is putting the 0.91 executable back; scan settings saved by 0.92 are not understood by 0.91, which then follows the environment defaults. A scheduled pass shares the scan slot with manual scans and the boot resume — seeing `定时增量扫描跳过：已有扫描进行中` is expected, not an error. While a large folder is being copied, unfinished files are deferred to the next round, so a track may exist on disk a little before it appears in the library; the `deferred` counter in the progress payload reports how many files waited.

## 0.91 — 2026-12-05

**中文**

- 功能面就是 0.90，本版只额外带两项改动，0.90 那条目里的描述原样适用，不再重复一遍。
- **为什么记为 0.91 而不是 0.90.1**：发布流水线把三段号标签判定为「只重建并发布 APK」的安卓热修线（`.github/workflows/ci.yml` 的 `meta` 作业，约定见本文件顶部）。若按 `v0.90.1` 打标签，Release 里不会有任何服务端产物，一个改了网页与协议的补丁版就没有可下载的包。因此改用两段号走完整发布线，`v0.90` 标签与其 Release 保持原样、不删除。
- **协议正式切换为 GNU AGPL-3.0**：由 PolyForm Noncommercial 1.0.0 改为 AGPL-3.0，完整条文见 `LICENSE`。协议改动落在 `v0.90` 标签之后的 `main`（`9a6b07c`），本版是第一个按 AGPL-3.0 发布的版本；`v0.90` 及更早版本仍按其发布时的协议，已经取得的副本条款不变。第三方组件继续遵循各自许可，依赖中除 BSD / MIT / Apache-2.0 / Unlicense 外只有一项 MPL-2.0（`hashicorp/golang-lru`，仅存在于测试依赖图，不参与任何二进制链接）。
- **窄屏输出行的触摸高度**：`<720px` 的拓扑树里，输出设备行与行内按钮加上 `min-height: 44px`。实测原高 37.6px，低于端到端套件的 44px 触摸目标下限；断言本身未放宽，宽屏与 720px 以上布局不变（`1454af3`）。
- **端到端套件跟随设备页新结构**：设备选择相关的断言从旧的终端中心钩子迁到拓扑钩子（模式切换、终端卡、输出行、`pb-device-pick`、`data-state` / `aria-pressed`），覆盖意图一条不减；设备图同时接收聚合读与逐终端回落读的模拟输出（`a97c4b7`、`df6ca0d`、`e7ccd43`）。
- **边界不变**：`signature_mode=enforce`、播放门控、路由分层的默认拒绝、自签证书模型与 CSP `frame-ancestors 'none'` / `X-Frame-Options: DENY` 均未削弱；没有新增鉴权开关，也没有改动旧终端的明文回落路径。

**English**

- The feature set is 0.90's; this release adds two changes and the 0.90 entry above describes everything else.
- **Why 0.91 and not 0.90.1**: the pipeline treats a three-segment tag as an Android-only hotfix line (the `meta` job in `.github/workflows/ci.yml`; see the convention at the top of this file). A `v0.90.1` tag would therefore publish a Release with no server artifact at all — impossible for a patch that changes the web console and the license. So the patch ships as a two-segment release on the full line, and the `v0.90` tag and its release stay exactly as they are.
- **The license becomes GNU AGPL-3.0**, replacing PolyForm Noncommercial 1.0.0 (full text in `LICENSE`). The change landed on `main` after the `v0.90` tag (`9a6b07c`) and 0.91 is the first release published under it; `v0.90` and earlier keep the terms they were released with, and copies already received are unaffected. Third-party components keep their own licenses — the only non-BSD/MIT/Apache-2.0/Unlicense entry in the dependency set is MPL-2.0 (`hashicorp/golang-lru`), reachable only through a test dependency graph and linked into no binary.
- **Mobile output rows are thumb-sized**: in the <720px tree each output row and its button now carry `min-height: 44px`. They measured 37.6px against the end-to-end suite's 44px touch-target floor, which was kept as-is rather than relaxed; wide layouts are unchanged (`1454af3`).
- **The end-to-end suite follows the device page** onto its new hooks (mode switch, terminal cards, output rows, `pb-device-pick`, `data-state` / `aria-pressed`) without dropping a single coverage intent, and the map now receives the mocked outputs on both the aggregate read and the per-terminal fallback (`a97c4b7`, `df6ca0d`, `e7ccd43`).
- **Nothing was relaxed**: `signature_mode=enforce`, the play gate, deny-by-default route tiers, the self-signed certificate model and CSP `frame-ancestors 'none'` / `X-Frame-Options: DENY` all stand, with no new authentication switch and no change to the legacy plaintext terminal path.

### 推荐与升级注意事项 / Upgrade notes

- **从 0.90 升级到 0.91 只需替换二进制**：本版只改了一条窄屏 CSS 与版本字符串，`hifihub.db`、`settings-admin.json`、曲库索引与播放授权文件都不需要迁移；回滚 = 把 0.90 的可执行文件放回原位并重启。从 0.90 之前的版本升级仍建议全新安装并先备份数据目录（0.90 重做了「播放设备」页，指向旧页面结构的说明与截图会失效）。
- **`v0.90` 已被 `v0.91` 取代**：0.90 的标签与 Release 不删除、不改写，仍可下载，但日常使用请取 0.91——它是第一个按 AGPL-3.0 发布、且窄屏输出行达到 44px 的版本。
- **协议**：自 0.91 起适用 GNU AGPL-3.0。它允许商业使用与再分发，附加条件是把修改后的程序通过网络提供给他人使用时，同时提供对应完整源码并保留版权与许可声明。0.90 及更早副本仍按各自发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT）。
- **局域网访问建议用 `http://<主机地址>:8080`**：8443 的叶证书是自签的，SAN 只覆盖 `localhost`、主机名与主机自身 IP，不含 `.local` 名称，浏览器首次访问必然提示一次；这是自签体系的既定行为，不是本版回归。mDNS 组播在部分路由器/AP 下不通时，终端回落网段扫描与签名的 `/api/v1/discover`，人工访问控制台请直接使用 IP。
- **仍未验证的两项**：真实窄屏手机上的像素观感（本版以端到端套件的 44px 断言验证，未在实机截图核对）；终端重连与 ZAT 的 TLS 版本需要实机通电后回归——本轮验证环境的 5 台真实终端全部离线，只有服务端本机音频在线。待确认终端的「添加 / 忽略」仍标注 beta，首次接入新终端请保留指纹核对。
- Moving from 0.90 is a binary swap: one narrow-screen CSS rule plus the version string, so the database, administrator settings, library index and play grants need no migration, and rollback is putting the 0.90 executable back. **`v0.90` is superseded by `v0.91`** — its tag and release stay published and downloadable, but 0.91 is the one to use, being the first release under AGPL-3.0 and the first whose mobile output rows reach 44px. Prefer `http://<host>:8080` on a LAN because the self-signed 8443 leaf carries no `.local` name. Still unverified: the pixel result on a real narrow phone (asserted at 44px in the suite, not screenshotted on hardware) and terminal reconnect with its TLS version, since all five real terminals were offline in the verification environment and only the server's own output was reachable.

## 0.90 — 2026-12-05

**中文**

- 播放设备页整块重做为拓扑视图：这一页此前把同一批设备列了两遍——上半部分是手机端设备选择器，下半部分是终端列表。现在只剩一个视图：服务端在中间，终端是卡片，输出设备挂在卡片下，连线表示正在推流的关系。「拓扑 / 列表」分段控件固定在页头，两种模式下都常驻可见、当前态高亮，选择写入本地存储，刷新后保持；列表模式直接展开每台终端的输出，不再多一层折叠。选择器原本承载的能力没有丢：换输出走播放条的设备菜单，投送与设为输出走拓扑卡片，搜索走页面搜索框。
- 一次请求读完整张图：新增 `GET /api/v1/topology` 聚合接口，把机群状态与每台终端的输出合并成一次读取，替代此前"一台终端一个请求"的画法；无法使用该接口的会话自动回落逐终端路径，并在页面上说明当前走的是哪条路径。慢变化层（待确认终端、授权控制器）改为十五秒节奏，不再每次重绘都取。
- 图上补齐三类此前看不见的对象：新发现但尚未登记的终端以虚线卡片停在环外，可直接「添加」或「忽略」；已授权的播放控制器作为卡片出现（带详情与撤销），不画成链路，因为它控制播放而不承载音频；空闲但就绪的输出链路在打开「空闲链路」开关后以细线显示，开关状态记在本地。
- 移动端窄屏（<720px）不做可缩放画布，改为纵向树：服务端 → 终端卡 → 输出设备行。点终端卡展开它的输出，点输出弹出底部面板，面板带收起按钮。
- 终端自助入网（beta）：未登记的终端会在局域网多播自我申报（新增 `zat` 申报协议与终端侧 mDNS 服务类型，身份是一把可持久化的 P-256 密钥），服务端浏览该服务类型、按机器码与地址去重后只在内存里保留半小时；管理员在设备页看到地址、短指纹、架构与版本，自行决定添加或忽略——忽略只是静默一天，不代表任何判断。添加前服务端会反拨终端申报的地址，把它证明的身份与广播内容逐项比对，指纹不符不会误收。
- 同一终端的并发播放请求不再叠加：一次点按可能在几十毫秒内产生多个播放请求（点按本身、队列因空闲自启、自动切歌尚未察觉）。此前"取代旧流并安装新流"这一步只受读锁保护，两个请求会读到同一个播放槽，后一个不取消前一个就直接替换，而 SETUP 的确认通道只有一个槽位——落败方会在胜出方之后重发 SETUP，同一个 DAC 里叠进两路 PCM，表现为 `终端 SETUP 失败（播放被新请求取代），服务端 PCM 回退失败`、约 8 秒的 SETUP 超时以及曲目互相穿插。本版把每个终端的读取-取消-等待-安装收进同一把锁，SETUP 确认按会话号路由，被取代的请求在后续每个关口安静退出而不再重发 SETUP 或回退服务端 PCM，同一 (终端, 设备, 曲目) 的并发请求共享一次执行与结果，自动切歌改为每台终端单飞。
- 控制台的画面稳定性：4 秒轮询在状态未变时不再重建 DOM（同串写保护 + 连线路径记忆），封面图地址收敛到单一哈希，播放进度一类只随时间变化的文案改为就地更新的槽位；队列可按行拖拽排序且保留双击；播放信息里的采样率/位深/声道改由接口真值提供，不再用容器与编解码猜测填充；同一窗口在应用形态下整块安装提示不再残留，回到浏览器形态会自动恢复。
- 若干运维侧修正：终端的 DHCP 地址变化后，设置页的音频设备列表跟随心跳请求的真实来源地址而不是注册时抓到的旧地址；ZAT 的 TLS 连接在握手异步完成时不再被明文写入器覆盖（此前首包之后即报对端关闭）；告警确认后会按"类型+节点"静默 24 小时，重启不丢；终端安装脚本区分"当前是 root"与"缺少 sudo"。
- 边界不变：`signature_mode=enforce`、播放门控、路由分层默认拒绝、自签证书与 CSP 的 `frame-ancestors 'none'` / `X-Frame-Options: DENY` 均未削弱；本轮没有新增鉴权开关，也没有改动旧终端的明文回落路径。
- 统一发布：服务端、Linux 终端、音频包、容器镜像、安卓 APK、智能体插件及官网下载入口统一为 0.90。

**English**

- The playback-device page is now one topology view instead of two stacked lists. The phone-oriented picker that repeated the fleet above the terminal list is gone: the server sits in the middle, terminals are cards, their outputs hang underneath, and a link means audio is actually flowing. A 拓扑 / 列表 segmented control lives in the page header, stays visible in both modes, highlights the current one and is remembered across reloads; the list mode opens each terminal's outputs directly, with no second fold to click. Nothing the picker used to do was dropped — changing output lives in the player bar's device menu, casting and set-output live on the topology card, filtering in the page search.
- The map now reads the whole fleet in one request: a new `GET /api/v1/topology` aggregate replaces one call per terminal. Sessions that cannot use it fall back to the per-node path and say so on the map. Slow layers (pending terminals, authorized controllers) moved to a fifteen-second clock instead of running on every repaint.
- Three groups the map could not show before: newly discovered terminals wait outside the ring as dashed cards with inline add / ignore, authorized playback controllers arrive as cards with a detail and a revoke (never as links — they control playback rather than carry audio), and ready-but-silent outputs appear as hairlines when the opt-in idle-links toggle is on.
- Narrow screens (<720px) get a vertical tree rather than a pannable canvas: server → terminal card → output row. Tapping a card expands its outputs; tapping an output opens a bottom sheet with a collapse action.
- Self-announcing terminals (beta): an unregistered terminal advertises itself on the LAN through a new enrollment protocol and agent mDNS service type, identified by a persistent P-256 key. The server browses that service type, keeps what it hears in memory, deduplicated by machine id and address, expiring after half an hour. The admin sees address, short fingerprint, architecture and version, and decides — adding is a claim, ignoring only silences the terminal for a day. Before any credential exists, the server dials the address the terminal claimed and compares what it proves against what it broadcast, so a mismatched fingerprint is never accepted.
- Concurrent play requests no longer stack on one terminal. A single tap could produce several plays within tens of milliseconds (the tap, an idle queue starting itself, an auto-advance that has not noticed the tap). The supersede-and-install step was guarded only by a read lock, so two plays read the same slot, the second replaced it without cancelling the first, and the SETUP acknowledgement had one channel for both — the loser resent a SETUP behind the winner and one DAC rendered two sessions' PCM, which surfaced as `终端 SETUP 失败（播放被新请求取代），服务端 PCM 回退失败`, roughly eight-second SETUP timeouts and tracks interleaving. Per terminal the read, cancel, await and install now happen under one lock, acknowledgements are routed by session id, a superseded request stops quietly at every remaining gate instead of resending a SETUP or falling back to server-side PCM, identical (terminal, device, track) requests share one execution and its result, and auto-advance is single-flight per device.
- Console stability: an unchanged poll no longer rebuilds the DOM (identical-write guard plus link-geometry memoization), the cover art resolves to a single hash, and text that only moves with time is patched in place; queue rows reorder by drag and keep double-click working; sample rate, bit depth and channel count now come from the API instead of being inferred from the container; an installed window no longer leaves a fragment of the install block behind and restores it if it returns to browser mode.
- Operations fixes: a terminal whose DHCP address changed is now followed by its heartbeat peer address rather than the address captured at registration (which left the settings device list pointing at a dead host); a ZAT TLS connection whose handshake completed asynchronously is no longer overwritten by the plaintext writer, which used to kill the first frame after the handshake; an acknowledged alert stays quiet for 24 hours per kind and node and survives a restart; the terminal installer tells "running as root" apart from "sudo is missing".
- Nothing was relaxed: `signature_mode=enforce`, the play gate, deny-by-default route tiers, the self-signed certificate model and CSP `frame-ancestors 'none'` / `X-Frame-Options: DENY` are unchanged, and no new authentication switch or old-terminal plaintext path was touched.
- Unified release: server, Linux terminals, audio bundles, container images, the Android APK, the agent plugin and the website download entries all move to 0.90.

### 推荐与升级注意事项

- **建议全新安装，而不是热升级。** 0.90 收敛了设备入口并把「播放设备」页整块重做，指向旧页面结构的说明与截图会失效；升级前请先备份数据目录（数据库 `hifihub.db`、`settings-admin.json`、曲库索引与播放授权文件）。全新安装同样保留这些数据——需要清理的只是程序本体与旧静态资源。
- **局域网访问建议用 `http://<主机地址>:8080`。** HTTPS 端口 8443 的叶证书是自签的，SAN 只覆盖 `localhost`、主机名与主机自身的 IP，**不含 `.local` 名称**，因此首次访问浏览器必然提示一次不受信任；这与 0.90 的改动无关，是自签体系既定行为。mDNS 组播在部分路由器/AP（组播隔离、IGMP snooping）下不通，届时终端发现会回落网段扫描与签名的 `/api/v1/discover`，人访问控制台请直接使用 IP 地址。
- **移动端窄屏（<720px）为纵向树布局**（终端卡展开/收起 + 输出底部 sheet），不提供可缩放画布。该布局通过了结构级测试（断点判定、展开状态、底部面板的开与收），但**真机手感与像素观感尚未在真实窄视口设备上验证**，如出现错位或点击区偏小，请带机型与截图反馈。
- **待确认设备的「添加 / 忽略」标注为 beta。** 服务端与终端两侧都有测试覆盖（申报身份比对、按机器码去重与半小时过期、忽略后 24 小时抑制、反拨失败的重试），但**尚未在真实新终端上完成端到端添加**：本轮验证环境的待确认列表为空，只回归了已登记终端的回连与 TLS。首次接入新终端时请保留指纹核对这一步，比对不符不要添加。
- **并发播放串行化在本版首次上线，验证压力面有限。** 同一目标的并发重复请求会合并为一次执行并共享同一会话；不同曲目的并发请求按序执行，落败方以 `播放被新请求取代` 单独结束并返回 HTTP 400，不再出现服务端 PCM 回退包装与第二次 SETUP。整队长时间自动切歌与真实终端下的持续压力**未做长测**。若需要回退：换回上一版可执行文件并重启即可，配置与数据库无需变动；`v0.89` 标签与其 release 产物保持原样，可直接取用 `Zephyr-HiFi-Kit-server-0.89-windows-amd64.zip`。自行部署时请在替换二进制前保留上一版副本，回滚就是把它放回原位。
The same five points in English:

- **Prefer a clean install over an in-place upgrade.** 0.90 folded the device entries together and rebuilt the playback-device page, so instructions and screenshots that point at the old structure are stale. Back up the data directory first — the database, the administrator settings file, the library index and the play grants. A clean install keeps all of it; only the program itself and the old static assets need to be removed.
- **Use `http://<host>:8080` on the LAN.** The 8443 leaf certificate is self-signed, and its SAN set covers `localhost`, the machine name and the machine's own addresses — it deliberately does not contain a `.local` name, so a browser will warn once. That is the existing self-signed model, not a 0.90 regression. mDNS multicast is blocked by some routers and access points (multicast isolation, IGMP snooping); terminals then fall back to a subnet sweep and the signed `/api/v1/discover` probe, and people should open the console by IP address.
- **Narrow screens (<720px) render a vertical tree** (expandable terminal cards plus a bottom sheet for an output) rather than a pannable canvas. Structural tests cover the breakpoint, the expand state and the sheet opening and closing; the feel on a real phone and the pixel result in a real narrow viewport are **not yet verified** — please report with device model and a screenshot.
- **The add / ignore flow for pending terminals is beta.** Both the server and the terminal side are covered by tests (identity comparison against what was broadcast, dedup by machine id with a half-hour expiry, a 24-hour suppression on ignore, retry when the callback fails), but the flow has **not been completed end to end against a physical new terminal**: the pending list in the verification environment was empty, and only the reconnect and TLS path of already-registered terminals was regression-checked. Keep verifying the fingerprint before adding.
- **Concurrent play serialization ships for the first time in this release, under limited pressure.** Repeated concurrent requests for one target coalesce into a single execution sharing one session; concurrent requests for different tracks serialize, and the loser ends alone with `播放被新请求取代` plus HTTP 400 instead of a server-side PCM fallback and a second SETUP. Long queue auto-advance runs and sustained pressure on real terminals were **not load-tested**. To roll back, put the previous binary back and restart — configuration and database stay as they are; the `v0.89` tag and its release assets are untouched and `Zephyr-HiFi-Kit-server-0.89-windows-amd64.zip` remains available. Keep a copy of the previous binary before replacing it, and rollback is simply putting that copy back.

### 协议变更 / License change

- 本仓库的开源协议由 PolyForm Noncommercial 1.0.0 改为 **GNU AGPL-3.0**（完整条文见 `LICENSE`）。改动落在 `v0.90` 标签之后的 `main` 上，自下一个发布版本起生效；`v0.90` 及更早版本仍按其发布时的协议（0.88–0.89 为 PolyForm Noncommercial 1.0.0，0.87 及更早为 MIT），已经取得的副本条款不因本次变更而改变。
- AGPL-3.0 允许商业使用与再分发，附加条件是：把修改后的程序通过网络提供给他人使用时，必须同时让这些人拿到对应完整源码，并保留版权声明与许可文本。
- 第三方组件继续遵循各自许可。依赖中除 BSD / MIT / Apache-2.0 / Unlicense 之外只有一项 MPL-2.0（`hashicorp/golang-lru`，仅出现在测试依赖图里，不参与任何二进制的链接），没有 GPLv2-only、SSPL、BUSL 之类与 AGPL-3.0 冲突的项；`third_party/` 里内置的每份上游副本都附带其原始许可文本。

License note in English:

- The project moves from PolyForm Noncommercial 1.0.0 to **GNU AGPL-3.0** (full text in `LICENSE`). The change lands on `main` after the `v0.90` tag and takes effect with the next release; `v0.90` and earlier stay under the terms they were published with (PolyForm Noncommercial 1.0.0 for 0.88–0.89, MIT for 0.87 and older), and copies already received keep those terms.
- AGPL-3.0 permits commercial use and redistribution. Its extra condition: if you offer a modified program to users over a network, you must also make the complete corresponding source available to those users and keep the copyright and license notices intact.
- Third-party components stay under their own licenses. Apart from BSD / MIT / Apache-2.0 / Unlicense, the only other license in the dependency set is MPL-2.0 (`hashicorp/golang-lru`, reachable only through a test dependency graph and linked into no binary); nothing GPLv2-only, SSPL or BUSL conflicts with AGPL-3.0, and every vendored copy under `third_party/` ships with its upstream license text.

## 0.89 — 2026-12-04

**中文**

- 终端零配置发现：服务端启动即发布 `_zephyr-audio._tcp.local`，TXT 记录带实例名、ZAT 端口、HTTP 端口、协议版本与编解码能力，终端一次多播往返就能找到服务端，不必再扫整个 /24。发现层是新增的 `zat/mdns` 共享包（含 Linux 与 Windows 套接字实现），不依赖 avahi 或 Bonjour。UDP/5353 被占用、主机没有组播接口时只告警不阻断启动：终端仍会回落网段扫描与签名的 `/api/v1/discover` 探测，能力不会因发布失败而消失。
- ZAT 传输加密与回退：连接首字节嗅探决定走 TLS 还是明文，`HIFIHUB_ZAT_TLS` 提供 `auto`（默认）/`off`/`require` 三档。`auto` 下新版终端用 TLS、旧终端仍可明文接入，`require` 则拒绝明文；ZAT 源与控制台共用同一张平台叶证书，一个私钥、一个指纹供运维核对与终端 pin（SPKI）。叶证书换发时随服务端地址推送一并下发新指纹，避免终端状态文件里留下过期指纹导致连不上。
- 播放控制台铺满视口：居中弹框形态取消，队列在宽屏移到右列并自行滚动，不再被底部控制坞压住；窄屏去掉首尾渐隐，约三行高的滚动区不再截断列表。库与专辑的曲目行推送按钮提亮。
- 队列带上真实源规格：队列条目携带完整曲目身份（碟号/曲号、作曲家、风格、年份、容器、文件大小），DSD 与 DoP 播放显示实际规格，不再只有一个编解码徽标。
- 终端改名不再被回滚：终端每次上报状态都会重发注册时抓到的名字，此前会覆盖运维在服务端做的重命名；现在只有在存储名仍为空或还是 `node_id` 占位时才采纳上报的别名。
- 品牌标识覆盖全部客户端：服务端控制台、终端控制台、安卓终端与官网统一引用同一份 SVG，并附逐字节一致的 `favicon.ico` 与 `apple-touch-icon.png`，由测试守住不漂移；安卓控制台的资源白名单补上此前 404 的图标路径。
- 端到端回归：新增 `e2e/` Playwright 套件，五条用例覆盖管理员解锁、侧栏导航、语言切换、终端详情抽屉与播放门控的配对审批-撤销。测试跑在一次性种子的服务端上——临时 GPG 信任根、临时数据目录、曲目、播放列表与一台已授权终端，进程退出即随之清理；管理员密码由运行器随机生成、只经环境变量传递，登录用例在输入密码前停止 tracing，trace、视频与 HTML 报告都不会带上凭证。CI 增加 `e2e` job，`needs: build`，Ubuntu + Node 24 + `npm ci` + `playwright install --with-deps chromium`，失败时上传 trace 与报告。
- CI 稳定性：音频 job 的 apt 事务改为整段重试——`Acquire::Retries` 只重取单个文件，镜像 502 或 unattended-upgrades 仍持有 dpkg 锁时，安装步骤会在同一次运行里以 exit 100 失败，而所有编译与测试门都是绿的。新增 `scripts/ci-apt.sh` 统一重试口径。
- 仓库卫生：`agent/tmp/`、`build/`、`build-trackrow/` 与 Playwright 的输出目录纳入忽略；新增 `scripts/clean-workspace.sh`，默认只列出可回收内容，加 `-y` 才删除，受保护路径与仍有跟踪文件的路径一律拒绝。
- 边界不变：`signature_mode=enforce`、播放门控、路由分层默认拒绝与自签证书机制均未削弱，ZAT 明文只可能在 `auto`/`off` 策略下出现，且只服务于尚未升级的终端。
- 统一发布：服务端、Linux 终端、音频包、容器镜像、安卓 APK、智能体插件及官网下载入口统一为 0.89。

**English**

- Terminals find the server without configuration: the server publishes `_zephyr-audio._tcp.local` at startup, with TXT records carrying the instance name, ZAT port, HTTP port, protocol version and codec capabilities, so a terminal locates it in one multicast round-trip instead of sweeping its /24. The discovery layer is a new shared `zat/mdns` package (with Linux and Windows socket implementations) that needs neither avahi nor Bonjour. When UDP/5353 is already held or the host has no multicast-capable interface the server only warns and keeps booting: terminals still fall back to a subnet sweep and the signed `/api/v1/discover` probe, so a failed advertisement never removes discovery.
- ZAT transport encryption with fallback: the first byte of a connection decides TLS or plaintext, and `HIFIHUB_ZAT_TLS` offers `auto` (default), `off` and `require`. Under `auto` new terminals use TLS while older ones still connect in plaintext; `require` refuses plaintext. The ZAT source shares the platform leaf with the console — one key on the host, one fingerprint for an operator to verify and for terminals to pin (SPKI). When the leaf is reissued, the new fingerprint travels with the server-address push, so a terminal's state file cannot keep a stale pin and lock itself out.
- The playback console fills the viewport: the centred popup is gone, the queue moves to a right-hand column on wide windows and scrolls inside it instead of painting over the bottom control dock, and the fade on short viewports is dropped so a three-row list no longer truncates. Push buttons on library and album track rows are brightened.
- Queue entries carry the real source specs: full track identity (disc/track number, composer, genre, year, container, file size) now travels with the queue, so DSD and DoP playback shows what is actually being streamed instead of a single codec badge.
- Administration renames survive: terminals resend the alias captured at first registration with every status report, which used to revert a rename made in the console. A reported alias is now adopted only while the stored name is still empty or the `node_id` placeholder.
- The brand mark reaches every client: the server console, the terminal console, the Android terminal and the website all reference one SVG, with byte-identical `favicon.ico` and `apple-touch-icon.png` copies guarded by tests, and the Android console whitelist now admits the icon paths it previously 404'd.
- End-to-end regression coverage: a new `e2e/` Playwright suite runs five specs — administrator unlock, sidebar navigation, language switching, the terminal detail drawer, and the play gate's pairing approve-then-revoke. They drive a throwaway seeded server whose GPG trust root, database, tracks, playlist and one authorized terminal are created for the run and removed with it. The administrator password is generated by the runner and only travels through the environment; the login spec stops tracing before the credential is entered, so traces, videos and the HTML report cannot carry it. CI gains an `e2e` job: `needs: build`, Ubuntu with Node 24, `npm ci`, `playwright install --with-deps chromium`, and traces plus the report uploaded on failure.
- CI stability: apt transactions in the audio jobs are now retried as a whole. `Acquire::Retries` only refetches single files, so a mirror 502 or a dpkg lock still held by unattended-upgrades failed the install step with exit 100 in runs where every compile and test gate had passed. `scripts/ci-apt.sh` centralizes the retry policy.
- Repository hygiene: `agent/tmp/`, `build/`, `build-trackrow/` and the Playwright output directories are ignored, and the new `scripts/clean-workspace.sh` lists what is reclaimable by default, deletes only with `-y`, and refuses protected or still-tracked paths outright.
- Nothing was relaxed: `signature_mode=enforce`, the play gate, deny-by-default route tiers and the self-signed certificate machinery are untouched. ZAT plaintext can only appear under the `auto`/`off` policies, and only for terminals that have not upgraded yet.
- Unified release: server, Linux terminals, audio bundles, container images, the Android APK, the agent plugin and the website download entries all move to 0.89.

## 0.88 — 2026-12-02

**中文**

- 局域网默认可达：三个访问开关的默认值一并放宽——`HIFIHUB_HTTPS_REDIRECT=false`（HTTP 文档请求不再 308 跳转，HTTPS 端口照常可用）、`HIFIHUB_PLAY_PAIRING=false`（局域网内的设备免配对直接进入播放层）、`HIFIHUB_ADMIN_ALLOW_HTTP=true`（私网来源的管理操作允许明文 HTTP）。手机浏览器打开 `http://<服务端>:8080` 即可直接使用，不再需要先信任证书或输入配对码。
- 边界不变：公网或非私网来源仍要求 HTTPS 或服务端本机连接，管理端点仍默认拒绝未授权会话；`signature_mode=enforce`、播放门控、CSP `frame-ancestors 'none'` 与自签证书机制均未削弱。三个开关仍是启动环境变量，界面只能读取不能在网络上翻转。
- 设置页：播放授权卡片新增只读的“服务端访问方式”区块，按当前配置显示播放配对、明文管理与强制跳转三项状态及其含义。
- 设置页结构：手机与平板的播放授权管理并入“授权信息”栏目，与授权信息下的其他条目同区块展示，不再单独成卡。
- 音乐库列表统一：专辑、曲目、风格、年份、作曲家、文件目录、收藏等全部曲目视图改用同一个曲目行组件，行高、序号与操作图标对齐一致；宽屏在第三列显示元数据文字，窄屏只保留图标。
- 详情页返回：专辑与播放列表详情页记住进入前的来源视图（主页、风格/年份/作曲家/目录列表、收藏等）并原样返回，不再一律落回专辑网格；经“相似专辑”继续下钻时保留最初的来源，避免返回时跳进刚离开的专辑。
- 终端安装脚本与兼容性：按 `ID_LIKE` 归族识别同源衍生发行版（Armbian 等不再判为不支持，衍生关系不明的只告警放行）；`aplay` 降级为排障工具，缺失不再阻断安装；检测到 `/dev/snd` 时优先取 `<包>_<版本>_<架构>_audio.deb`，取不到再回退管理包并提示。`INSTALL.md`、README 支持矩阵与终端兼容判定、添加终端向导的平台正则同步更新。
- 许可证：由 MIT 改为 PolyForm Noncommercial 1.0.0，仅限非商业使用；`LICENSE`、设置页“关于我们”、README 与官网同步更新，分发时须保留版权声明与许可声明。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.88。

**English**

- Reachable on the LAN by default: three access switches now ship open — `HIFIHUB_HTTPS_REDIRECT=false` (HTTP document requests are no longer 308-redirected, the HTTPS port stays available), `HIFIHUB_PLAY_PAIRING=false` (devices on the local network reach the playback tier without pairing) and `HIFIHUB_ADMIN_ALLOW_HTTP=true` (management actions from private-source addresses are allowed over cleartext HTTP). A phone browser can open `http://<server>:8080` directly, with no certificate to trust and no pairing code to enter.
- Nothing else moved: public or non-private sources still need HTTPS or a connection on the server itself, administration endpoints stay deny-by-default for unauthorized sessions, and `signature_mode=enforce`, the play gate, CSP `frame-ancestors 'none'` and the self-signed certificate machinery are untouched. The three switches remain boot-time environment — the UI can read them but cannot flip them over the network.
- Settings: the playback-authorization card gains a read-only “How the server is reached” block showing the pairing, cleartext-management and redirect states with what each means.
- Settings layout: phone and tablet playback authorization now lives inside the “Authorization” section instead of standing on its own card.
- Unified track lists: every track view in the library — albums, tracks, genres, years, composers, folders, favorites — renders through one shared track-row component, so row height, numbering and action icons line up. Wide layouts show metadata text in a third column, narrow layouts keep the icons only.
- Detail pages remember where you came from: album and playlist detail pages return to the exact view you opened them from (home, a genre/year/composer/folder list, favorites) instead of always landing on the album grid. Drilling on through “similar albums” keeps the original origin, so Back never bounces you into the album you just left.
- Terminal installer and compatibility: distributions are grouped through `ID_LIKE`, so same-family derivatives such as Armbian are no longer reported as unsupported (an unclear lineage only warns); `aplay` is now optional and missing it no longer blocks installation; when `/dev/snd` is present the script prefers `<pkg>_<version>_<arch>_audio.deb` and falls back to the management package with a warning. `INSTALL.md`, the README support matrix, the agent compatibility checks and the add-terminal wizard platform regex all say the same.
- License: MIT is replaced by PolyForm Noncommercial 1.0.0 — noncommercial use only. The `LICENSE` file, the in-app About section, the READMEs and the website all say so, and the copyright and license notices must travel with any copy.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, the MCP plugin and website downloads all move to 0.88.

## 0.87 — 2026-12-01

**中文**

- 无浏览器主机：新增 `hifihub-server admin` 子命令（`status` / `init` / `passwd` / `pair ls|approve|deny|revoke` / `cert show|pem`），只与本机 `<DataDir>/admin.sock`（0600）通信，在没有浏览器也无法本机访问的 Linux 主机上即可初始化管理员、锁定后重置密码、批准配对码与读取证书指纹；密码不再作为命令行参数传递，改由终端静默输入或 `--password-file` / 标准输入读取。套接字通道只被授权跳过重置密码时的旧密码校验，其余管理操作仍走同一个管理员网关。
- HTTPS 控制台：服务端首启自动生成 ECDSA P-256 自签叶证书并监听 8443（地址默认镜像 HTTP 绑定主机，可用 `HIFIHUB_TLS_CERT` / `HIFIHUB_TLS_KEY` 换成自有证书），证书跨重启复用，浏览器核对一次指纹即可长期使用；`admin cert pem` 导出 PEM 供手机/平板安装。远程浏览器的文档请求一律 308 跳转 HTTPS，API、`/dl/` 下载与本机请求不受影响；TLS 监听失败不影响明文入口与 ZAT。`GET /api/v1/settings/tls` 只输出元数据，私钥永不经 API 暴露。
- 访问分层：API 路由分为公开 / 播放授权 / 管理员三层并默认拒绝，播放会话与终端配对由服务端签发并持久化到 `play-grants.json`，仅持有播放授权的终端不能再调用管理端点；设置页新增播放授权管理，可列出待配对请求与已授权终端并批准、拒绝、撤销。
- 手机端与窄屏：手机浏览器凭配对码获得播放会话后可完整使用播放控制台并全屏显示；专辑详情页曲目行改用与音乐库-曲目列表同源的组件（时长、副行、加入播放列表一致）；窄屏下顶部“已连接”文字收为状态点、操作日志图标隐藏、推送播放弹框末行按钮图标化并去掉取消。
- 修复：音乐库-曲目“加入播放列表”报错（未定义引用）已解决，专辑详情行与曲目索引带补回该图标。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.87。

**English**

- Headless hosts: a new `hifihub-server admin` subcommand (`status` / `init` / `passwd` / `pair ls|approve|deny|revoke` / `cert show|pem`) talks only to the local `<DataDir>/admin.sock` (0600), so an administrator can be initialized, a locked-out password rotated, pairing codes approved and the certificate fingerprint read on a Linux box with no browser and no local access. Passwords never travel in argv — they come from a silent terminal prompt or `--password-file` / stdin. The socket is authorized for exactly one thing: skipping the old-password check on a reset; every other administration path still goes through the same administrator gate.
- HTTPS console: the first boot generates an ECDSA P-256 self-signed leaf and listens on 8443 (the address mirrors the HTTP bind host by default; `HIFIHUB_TLS_CERT` / `HIFIHUB_TLS_KEY` switch to your own pair). The certificate is reused across restarts, so verifying the fingerprint once keeps working; `admin cert pem` exports the PEM for phones and tablets. Browser document requests over HTTP are redirected with 308, while API calls, `/dl/` artifacts and local requests are untouched, and a failed TLS bind never takes down the plain listener or ZAT. `GET /api/v1/settings/tls` returns metadata only — the key never crosses the API.
- Access tiers: routes are split into public / play-authorized / administrator with deny-by-default. Play sessions and terminal pairings are issued by the server and persisted to `play-grants.json`, so a play-only terminal can no longer reach administration endpoints. A new settings section lists pending pairing requests and granted terminals and lets you approve, deny or revoke them.
- Phone and narrow screens: a phone browser that has paired can use the full playback console in a fullscreen layout; album-detail rows now use the same track-row component as the library track list (duration, secondary line and add-to-playlist all consistent). On narrow viewports the “connected” label collapses to a status dot, the audit-log icon is hidden, and the push-to-play dialog's last row becomes icon-only without a cancel button.
- Fixes: the error when adding a track to a playlist from the library track list is resolved, and the album-detail rows and index rail keep the add-to-playlist icon again.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, the MCP plugin and website downloads all move to 0.87.

## 0.86 — 2026-12-01

**中文**

- 曲库分组：多艺人专辑与合辑按发行级统计派生 `album_group_artist` / `album_group_kind`（70% 主艺人判定 + COMPILATION/TCMP 标签），合辑不再被拆成多张专辑，也不再写入固定“群星”文本；浏览、统计与前端统一改用派生分组键，群星名称随界面语言显示。
- 标签解析：重写反乱码评分（textScore），CUE 改为逐行解码并修正 ID3v2 四处解析问题，补齐多容器标签容错；新增“强制重解析”入口，用于存量曲库回填分组与标签。
- 音乐库排序：专辑页默认按最新添加时间倒序，新增艺术家、播放次数与随机排序；整批扫描造成的添加时间并列改用文件修改时间参与排序，随机采用服务端种子，保证翻页不重不漏。
- 本地入库：上传的 deb/tar.bz2 由服务端用自身 GnuPG 密钥环自动代签后入库，用户不再需要准备 detached `.asc` 签名；`signature_mode=enforce`、禁止覆盖已有制品与入库校验保持不变。
- 控制台与向导：播放控制台双击队列行立即播放该曲目；添加终端向导第 1 步只保留别名与配对码，服务端地址由服务端下发终端可达地址预填；“关于我们”改为面向管理员的专属标语。
- 终端与安卓：ZAT 状态上报实际输出采样率，音源采样率/位深/码率与实际输出分开显示，重采样标注 SRC，修复 DSD 倍率徽章；安卓播放界面合并 ZAT 状态与服务端队列，元数据延迟时不再空白；安卓应用内升级校验同域下载、包名、版本、ABI、大小、SHA-256 与签名并拒绝降级。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.86（并入未单独发布的 0.85.1–0.85.3 安卓热修内容）。

**English**

- Library grouping: multi-artist albums and compilations derive `album_group_artist` / `album_group_kind` from release-level statistics (70% majority rule plus COMPILATION/TCMP tags), so a compilation is no longer split into several albums and the hard-coded “群星” label is gone; browsing, statistics and the console all use the derived key and the various-artist name follows the UI language.
- Tag parsing: the mojibake scorer (textScore) was rewritten, CUE sheets now decode per track, four ID3v2 parsing issues were fixed and multi-container tag handling is more tolerant. A forced re-parse entry backfills grouping and tags for existing catalogs.
- Library sorting: albums default to newest-added first, with artist, play-count and random options added. Scan-batch ties on `added_at` now fall back to the file modification time, and random ordering uses a server seed so pages stay disjoint while paging.
- Local import: uploaded deb/tar.bz2 packages are signed automatically with the server's own GnuPG keyring before import, so users no longer need a detached `.asc`. `signature_mode=enforce`, no-overwrite and import validation remain unchanged.
- Console and wizard: double-clicking a queue row plays that track; the first add-terminal step keeps only the alias and pairing code while the server supplies a terminal-reachable address, and the About card now shows a personalized tagline.
- Terminal and Android: ZAT reports the actual output sample rate, source rate/bit-depth/bitrate are shown separately from real output with an SRC marker when resampled, and DSD rate badges are fixed. The Android console merges ZAT state with the server queue so delayed metadata no longer leaves the card blank, and in-app updates verify same-origin download, package, version, ABI, size, SHA-256 and signing certificate while rejecting downgrades.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all move to 0.86 (absorbing the unpublished 0.85.1–0.85.3 Android hotfixes).

## 0.85 — 2026-11-30

**中文**

- 本地入库上传分析：浏览器选择 deb 或 tar.bz2 后自动读取版本、架构、格式、systemd 单元与依赖，确认后原子入库；保留强制签名校验并禁止覆盖已有制品。
- 播放控制台：EQ 按钮随开关闭合点亮；手机 ≤640px 下仅播放控制台全屏，重排传输键与进度条并适配安全区，其他弹窗与桌面布局保持不变。
- Linux 终端遥控：监听 evdev 媒体键，支持播放/暂停、停止、上一首和下一首，包含设备热插拔、去抖与状态统计。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.85。

**English**

- Local import analysis: uploading a deb or tar.bz2 package now reports version, architecture, format, systemd units and dependencies before confirmed atomic import; mandatory signature verification and no-overwrite behavior remain intact.
- Playback console: the EQ button illuminates when enabled. At 640px or narrower, only the playback console becomes full-screen with compact transport/progress rows and safe-area spacing; other dialogs and desktop layouts are unchanged.
- Linux terminal remote control: evdev media-key monitoring supports play/pause, stop, previous and next, with device hotplug handling, debounce and status statistics.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all move to 0.85.

## 0.84 — 2026-11-29

**中文**

- 播放设备迁移：播放会话与队列可转到另一台音频设备并保留播放进度，源设备队列不被清空，之后可以切回继续使用。
- 控制台交互：“添加曲目”面板整合播放列表入口与设备迁移操作，调整按钮展开状态和入口层级。
- 终端兼容性：Linux Agent 上报操作系统、架构、系统版本与音频依赖检查，控制台在安装前展示兼容结果。
- 音频包：新增 armhf 音频终端包；debpack 校验音频二进制的 CGO、GOOS、GOARCH 与 GOARM，管理包和音频包保持独立分发。
- 播放目标：管理包终端不再作为可播放设备展示，直接播放返回 `audio_backend_unavailable`；未上报 flavor 的旧终端保持兼容。
- SSH 入网：服务端根据请求地址、终端路由和本机网卡推导终端可达地址，替换空地址或 loopback 地址；显式局域网地址保留，非法地址仍拒绝。手动安装命令、安卓说明和 SSH 安装共用该地址。
- 统一发布：服务端、Linux Agent、安卓核心与 APK、构建脚本、CI、容器镜像、MCP 插件及官网下载入口统一为 0.84。

**English**

- Playback handoff: active sessions and queues can move to another audio device without losing progress, while the source queue stays intact for later use.
- Console workflow: the Add Tracks panel combines playlist access and device handoff, with refined button expansion and entry hierarchy.
- Terminal compatibility: Linux agents report OS, architecture, release and audio-dependency checks before installation.
- Audio packages: armhf gains an audio terminal bundle, and debpack validates CGO, GOOS, GOARCH and GOARM while keeping management and audio distributions separate.
- Playback targets: management-only terminals are excluded from playable devices and direct playback returns `audio_backend_unavailable`; legacy endpoints without a reported flavor remain compatible.
- SSH enrollment: the server derives a terminal-reachable URL from the request, terminal route and local interfaces, replacing empty or loopback addresses while preserving explicit LAN URLs and rejecting invalid ones. Manual commands, Android guidance and SSH installation share the result.
- Unified release: server, Linux agent, Android core and APK, build scripts, CI, container images, MCP plugin and website downloads all move to 0.84.

## 0.83 — 2026-11-28

**中文**

- Windows 服务端新增本机播放：设置页提供“服务端本机音频”（`local::default`），经 WinMM 输出到系统默认设备，不占终端授权席位；复用 ZAT 解码、DSP、队列、暂停/恢复、定位、停止、统计与自动续播。
- 本机音频采用有界三缓冲连续入队与真实播放时钟，修复同步单缓冲的衔接间隙和 PTS 单位错误；支持 S16LE、既有采样率与最多双声道，其他 PCM 由 ffmpeg 转换，DSD 默认转 PCM；不支持 MQA/DoP 位完美直通。
- 修复 ffmpeg PCM 输出把编码器名误作 muxer 的问题，分别使用 `pcm_s16le/pcm_s24le/pcm_s32le` 与 `s16le/s24le/s32le`。
- 封面移出 SQLite：原图与缩略变体按内容哈希存入 `artwork` 目录，启动时一次性迁移旧数据库并移除 blob 列；补齐容量、缺失与孤立封面统计、清理及备份说明。曲库导出只含封面元数据，完整备份须包含 artwork 目录。
- 曲库与播放修复：专辑详情页点击艺术家进入该艺术家专辑；相似专辑按 `total` 分页加载全部曲目；清空队列同时停止当前播放；空闲播放设备接收队列后正确激活播放。
- 界面与安卓：合并顶部连接/安全状态、精简文案、移除重复音频设备标题和无意义收藏提示；USB DAC 原型补齐 Android 构建路径与错误提示，仍不承诺任意 DAC 可用。

**English**

- Local Windows playback: Settings adds “Server local audio” (`local::default`), routed through WinMM to the system default output without consuming a terminal seat. It reuses ZAT decoding, DSP, queues, pause/resume, seeking, stop, statistics and automatic continuation.
- Local audio uses bounded three-buffer submission and a real playback clock, fixing synchronized single-buffer gaps and PTS unit errors. S16LE, the existing sample rates and up to two channels are supported; ffmpeg converts other PCM and DSD defaults to PCM. MQA/DoP bit-perfect passthrough is not supported.
- Fixed ffmpeg PCM output selection by separating codecs (`pcm_s16le/pcm_s24le/pcm_s32le`) from muxers (`s16le/s24le/s32le`).
- Artwork moves out of SQLite into content-addressed files under `artwork`, with a one-time migration that removes the blob column. Capacity, missing/orphan reporting, cleanup and backup guidance are included. Music-data exports carry cover metadata only; complete backups must include the artwork directory.
- Library and playback fixes: album-artist links open that artist's albums, related albums paginate all tracks by `total`, clearing the queue stops current playback, and queueing on an idle device activates playback correctly.
- Interface and Android: merged connection/security status, trimmed copy, removed the duplicate Audio Devices heading and meaningless favorite toast, and completed the Android build path and diagnostics for the USB DAC prototype without claiming arbitrary-DAC support.

## 0.82 — 2026-11-28

- 版本号统一：服务端此前停在 0.70，安卓终端已单独迭代到 0.80/0.81，现合并为单一发布号 0.82（`metrics.Version`、Linux Agent `BuildVersion`、安卓 `androidcore.Version` 与 APK `versionName/versionCode` 全部一致）；0.71–0.81 为未发布的安卓端内部版本，因此直接从 0.82 接续，保证终端升级只增不减。
- 扫描提速与韧性：长扫描改为分批提交（每 400 条），扫描期间索引持续可见、进程重启可续跑；断点续跑按目录游标整体跳过已扫目录并保留计数；修复 UNC 卷根目录尾部分隔符令 `filepath.Rel` 不返回而卡死在 walked=400 的死循环；封面读取移出数据库事务，避免 SMB 读把单连接池占住。
- 播放不再被扫描阻塞：`PlaybackPath` 等纯读路径不再获取扫描持有的源锁，40 分钟扫描期间仍可推流。
- 歌词：缓存全部结果（含"无歌词"），每首源文件只读一次；内嵌/同名歌词提取加 6s 硬超时，NAS 卡住不再拖住请求；增强型 LRC 的行内方括号时间标签不再泄漏到显示文本。
- 安卓终端修 sound：AAudio 开流 -898 改为采样率×性能模式×格式协商梯并回退 PCM_FLOAT；高码率断流改为按 DAC 原生时钟开流、终端内重采样，播放状态显示真实输出采样率而非请求值。
- 安卓终端新功能：队列上一首/下一首、局域网服务端自动发现、锁屏/通知栏 MediaSession 控制、终端歌词页与逐句高亮；USB DAC 原生输出进入探测—校验—音桥原型阶段（独立测试页）。
- 安卓自动授权：注册即按剩余席位自动授权（安卓无操作员确认步骤），席位用尽仍保持未授权待手动补授。
- 首页：移除"统计终端"下拉，收听统计改为全部设备累计；统计引导语随 1/7/30 天窗口动态切换并支持中英双语；引导语与日期切换按钮同行，且与下方统计卡片保持间距。
- 音频设备列表：播放设备改为按终端折叠展开，收起时不再重复铺出设备行。

## 0.70 — 2026-11-28

- 设置维护统计提速：cover_hash 三表加索引，孤立封面判定从约 28s 降至毫秒级（此前设置页打开需等待近 10s）。
- 扫描断点续跑：_walk 游标持久化，进程重启后自动从中断处继续，长 NAS 扫描不再因部署/重启从头再来。
- 启动时自动恢复被中断的扫描（2h 上限），完成即清除游标。

## 0.69 — 2026-11-28

- 修复 24bit 音频投送噪音：流送分帧不再丢弃不足整帧的尾部字节（24bit WAV/非对齐读路径此前每 chunk 丢字节导致相位错乱）。
- 修复暂停/恢复后终端无声：ALSA start_threshold 改为一个 period，underrun prepare 后立即恢复播放。
- 封面：新增 ID3v2 APIC/PIC、MP4 covr、Ogg/Opus、APEv2 内嵌封面解析；FLAC 目录内逐首重试；扫描回填存量封面。
- 扫描改异步任务：设置·音乐文件夹显示进度条与实时计数（已处理/新增/更新/封面回填），断连不中断扫描。
- 备份与维护从设置分区独立为侧栏顶级页；维护概况新增封面/歌词缓存容量与孤立封面、专辑数统计。
- 应用目录更名组件库、注册应用更名添加组件；按参考组件表入库 8 个协议组件（角色/架构/安装策略），关于我们同步组件来源。
- 播放控制台 EQ 改开关样式胶囊（文字 EQ + 迷你开关），播放栏 EQ 图标移至音量后并统一图标格式。
- 终端管理新增重启/关机入口（管理员审计代理）；Agent 升级本地缺包时自动下载最新签名包。
- 新增歌词懒缓存（内嵌/同名字幕）与终端歌词读取接口。
- 新增 hifihub-player MCP 插件（stdio）：供 Qoder/WorkBuddy 等智能体检索曲库与控制播放。
- 补提交 0.68 遗漏的 agent discover 包源码。

## 0.68 — 2026-11-24

**中文**
- 每播放设备独立 DSP：16 段图形 EQ、11 组常用参考曲线（含流行、爵士、乡村、古典）、最多 8 组 PEQ、前置增益和软限幅；配置持久化并支持运行中热更新，MQA/DoP 位完美路径自动绕过。
- 播放状态按设备隔离：队列、随机顺序、播放模式、音量和定时关闭使用稳定的 `node_id::hw` 标识，升级时迁移旧终端状态。
- DSD 安全默认值：新设备默认 PCM 转换，仅对明确选择 DoP 的输出启用 DoP；避免 DAC 把 DoP 标记帧当作 PCM 输出噪音。
- 音频设备中心：终端列表与播放设备表格整合到设置，支持多 DAC 激活、命名、DSD 模式、EQ 状态与删除终端；播放栏和控制台只显示播放设备名。
- 管理安全与接入：本机 localhost 自动签发管理员会话，远程敏感操作仍要求登录；DSP 修改纳入管理员门禁。安卓安装令牌改为 6–8 位数字验证码，Linux 令牌保持兼容。
- 曲库整理与音频修复：补强 ID3v2/ID3v1、DSF、DFF、AIFF、Ogg、MP4 标签解析与目录兜底；整理支持预览、计划校验、事务回填且不修改音频文件。修复高位深/高采样率投送噪音与无年份专辑推送按钮。

**English**
- Per-device DSP: 16-band graphic EQ, eleven reference curves including pop, jazz, country and classical, up to eight PEQ filters, preamp and soft limiting; settings persist and update live, while MQA/DoP bit-perfect paths bypass DSP automatically.
- Device-isolated playback state: queues, shuffle order, playback mode, volume and sleep timers use stable `node_id::hw` identities, with legacy terminal state migrated on upgrade.
- Safe DSD defaults: new devices convert DSD to PCM unless DoP is explicitly selected, preventing unsupported DACs from playing DoP marker frames as noisy PCM.
- Audio Devices hub: terminals and playback-device tables now live in Settings with multi-DAC activation, naming, DSD mode, EQ status and terminal deletion; the player bar and console show playback-device names only.
- Administration and enrollment: localhost receives a trusted admin session automatically while remote sensitive operations still require login; DSP writes are admin-gated. Android enrollment uses 6–8 digit numeric codes, with Linux token compatibility retained.
- Library and audio fixes: stronger ID3v2/ID3v1, DSF, DFF, AIFF, Ogg and MP4 tag parsing plus directory fallbacks; organization supports previews, plan validation and transactional backfill without modifying audio files. Fixed high-bit-depth/high-rate streaming noise and push buttons for albums without year metadata.

## 0.67 — 2026-11-23

**中文**
- 播放设备激活制：终端列表行内新增默认展开的「播放设备」条，列出终端上报的全部输出；管理员可激活并自定义命名（如「客厅 DAC」），登记持久化在服务端；升级时自动把当前偏好设备迁移为已激活，播放不中断。
- 播放控制台设备选择改造：播放器弹层只列已激活的播放设备（自定义名优先、未上报禁用）；移除原始 ALSA 输出选择与配置弹窗的「DAC 仲裁 / DAC 设备」控件，仲裁保留服务端自动运行。
- 服务端边界：SetDevice 拒绝未激活设备；设备激活与命名接口管理员门禁并入审计。

**English**
- Activated playback devices: each terminal list row gains an always-expanded inline device strip listing every reported output; admins activate and custom-name them (e.g. "Living DAC"), persisted server-side; upgrades migrate the current preferred device as activated so playback never breaks.
- Player device picker rework: the player popover lists only activated playback devices (custom names first, absent ones disabled); the raw ALSA output picker and the config modal's DAC arbitration/device controls are removed, arbitration keeps running automatically server-side.
- Server boundary: SetDevice rejects unactivated devices; activation and naming endpoints are admin-gated and audited.

## 0.66 — 2026-11-23

**中文**
- 设备热插拔同步：ZAT STATUS 新增可选设备列表字段；终端以 /proc/asound/cards 探测声卡变化并随心跳上报，DAC 插拔或开关机后控制台设备列表秒级刷新，无需重连；旧终端不受影响（需终端 Agent 0.66）。
- 设备名称展示：终端抽屉「设备与维护」的 ALSA 输出选项与 DAC 设备行显示终端上报名称（如 AUDIO · hw:3,0），不再只有 hw 编号。
- 设置页排版：修复音乐文件夹 / 备份与维护 / 关于我们各卡片黏连无间距的问题，分区内卡片间距统一 16px。

**English**
- Hotplug sync: ZAT STATUS carries optional ALSA device-list fields; the agent probes /proc/asound/cards for card changes and reports them with its heartbeat, so the console device picker refreshes within seconds of a DAC plug/unplug or power cycle without reconnecting. Older agents are unaffected (requires terminal agent 0.66).
- Device names: the terminal drawer's Devices & Maintenance tab shows reported ALSA names in the output picker and the DAC device row (e.g. AUDIO · hw:3,0) instead of bare hw ids.
- Settings spacing: fixed cards sticking together in Music Folders / Backup & Maintenance / About; card spacing within each section is now a uniform 16px.

## 0.65 — 2026-11-23

**中文**
- 专辑封面效率：封面按专辑目录一次性解析（内嵌优先，旁置 cover/folder 等图片兜底），惰性生成 96/256/384/640 四档缩略索引并按显示尺寸供给，immutable 缓存；列表不再整张下发原图，清晰度与流量兼顾。
- 专辑详情页：独立页面展示大封面与艺术家/年份/风格等信息；曲目支持多选与批量入队/推送；相似专辑独立成行（无相似时隐藏）；新增「打开文件夹」定位到源目录；窄屏封面与信息居中。
- 界面样式统一：清理死代码并加入样式守卫测试；弹层样式合并、颜色收敛为 RGB 变量、静态内联样式迁入类；各页页头、工具栏、空状态与表单统一为共享组件。
- 安全加固：告警确认/全部确认/解决/扫描纳入管理员门禁；ZAT HELLO 的密钥摘要比对改为常量时间比较；控制台所有响应增加 nosniff 与禁止 iframe 嵌套头；govulncheck 对服务端与终端模块扫描均无已知漏洞。

**English**
- Cover efficiency: covers resolve once per album directory (embedded first, sidecar cover/folder images as fallback) and lazily render 96/256/384/640 px indexed variants served at display size with immutable caching; lists no longer download full originals.
- Album page: a dedicated page with a large cover and artist/year/genre info, multi-select tracks with bulk queue/push actions, a separate related-albums row (hidden when empty), an "open folder" jump to the source directory, and a centered hero on narrow screens.
- Style unification: dead CSS removed behind a style-guard test; popovers merged, colors consolidated into RGB tokens and static inline styles moved into classes; page headers, toolbars, empty states and forms share common components.
- Security hardening: alert ack/ack-all/resolve/scan now require the admin session; the ZAT HELLO secret-digest comparison is constant-time; every console response carries nosniff and frame-ancestors 'none'; govulncheck reports no known vulnerabilities for the server and agent modules.

## 0.64 — 2026-11-22

**中文**
- 播放队列：终端空闲时「加入队列」「下一首播放」「替换队列」立即起播（队列非空也生效），暂停中的会话不被顶掉；播放中入队仍不打断。
- 推送稳定性：MQA 检测加入 20 秒超时保护与阶段日志，网络挂载读取卡住时不再无限阻塞推流；检测并发限流并后台回写结果。
- 终端接入：添加终端新增「SSH 自动安装」，一次填写主机/账号/密码或私钥，服务端探测架构与系统、展示并校验主机指纹后自动安装，凭据不落盘，最多两个并发任务。
- 应用目录：新增「获取方式」分类（发行版源 / 厂商公开包 / 本地上传），列表分为「公开应用」与「自备上传」两组，新建时可选、管理员可随时重分类。
- 播放栏与控制台：三区布局重排，终端与输出设备改为图标弹层，音量改为图标+滑杆弹层，收藏靠右，播放控制+进度同组；窄屏自动两行堆叠。
- 定时关闭：15/30/60/120 分钟后停止播放，按终端持久化，服务端到点自动停止，播放栏与控制台显示倒计时。
- 交互修复：弹窗内下拉弹层无法点击（背景层拦截默认行为）与定位越界（改用原生 Popover 顶层渲染）问题；音量弹层不再压住进度条。
- 设置：授权信息精简（移除无效的信任根操作、许可证扩容折叠为高级项、密钥卡改为验签公钥），BOM 部署模板折叠为高级项，自升级卡按服务可用性显示。

**English**
- Queue: add-to-queue, play-next and replace-queue start playback immediately on an idle terminal even when the queue is non-empty; paused sessions are never displaced, and queue edits never interrupt playback.
- Push reliability: MQA detection is bounded to 20 seconds with stage logging, so stalled network-mount reads can no longer block streaming; detection is concurrency-limited with background result persistence.
- Onboarding: the add-terminal wizard gains SSH auto-install. Enter host, account and password or private key once; the server detects arch/OS, shows and verifies the host fingerprint, then installs. Credentials are never stored and at most two jobs run concurrently.
- App catalog: new "obtained via" classification (distro / vendor / local upload); the list splits into Public apps and Self-supplied groups, selectable on creation and reclassifiable by admins.
- Player bar and console: three-zone layout with terminal/device icon popovers, an icon + slider volume popover, favorite at the far right, transport and seek grouped; narrow widths stack into two rows.
- Sleep timer: stop playback after 15/30/60/120 minutes, persisted per terminal and enforced server-side, with a countdown in the bar and console.
- Interaction fixes: popover menus inside modals could not be clicked (modal backdrop swallowed the default action) and were positioned off-screen; they now render in the native top layer. The volume popover no longer overlaps the seek bar.
- Settings: authorization simplified (dead trust-root actions removed, license expansion folded into Advanced, keys card renamed to verification keys), BOM templates folded into Advanced, and the self-update card follows service availability.

## 0.63 — 2026-11-22

**中文**
- CUE：同目录 `.cue` 解析为独立曲目（WAV/FLAC 位完美样本切片），被引用的整轨隐藏；播放时长、进度与 seek 均按切片区间计算。
- 标签修复：对写入为“?”的标签按文件名/上级目录回退修复，支持预览与一次性存量回填；无法恢复的艺术家显示为“未知艺术家”。
- 专辑：卡片显示封面、艺术家、年份、风格与收藏心形，艺术家可点击；相似专辑只在专辑详情显示，列表页不再展示。
- 音乐库：曲目统一为列表视图；艺术家/专辑/曲目保留服务端分页与跳页；侧栏“音乐库”“播放列表”二级菜单默认展开。
- 播放列表：新增独立详情页（重命名/删除/推送、↑↓排序、单曲移除、添加曲目指引），侧栏直接列出各播放列表。
- 播放控制台：搜索框语音输入（Web Speech），新增全套播放快捷键与 `?` 帮助浮层；修复 MQA/DSD 徽章错位。
- 导航与设置：操作日志改为右侧抽屉（加宽并完整显示）；设置合并为单页（顶部锚点、滚动联动）；修正导航顺序、高亮联动与溢出遮挡。
- 收藏：专辑批量收藏状态与心形即时切换，新增批量收藏键接口。

**English**
- CUE: cue sheets expand into virtual sample-window tracks (bit-perfect WAV/FLAC), the referenced image track is hidden, and duration/progress/seek use the window clock.
- Tag repair: lossy "?" tags are rebuilt from file names and parent folders, with preview and a one-time stock backfill; unrecoverable artists fall back to Unknown artist.
- Albums: cards show cover, artist, year, genre and a favorite heart with clickable artists; related albums appear on detail views only.
- Library: one list layout for tracks, retained server paging/jump; the sidebar Library and Playlists groups start expanded.
- Playlists: dedicated detail pages with rename/delete/push, reorder, per-track removal and add-track guidance.
- Console: voice search, full playback hotkeys with a help overlay, and aligned MQA/DSD badges.
- Navigation/settings: audit moved to a wider right drawer; settings merged into one anchored page with scroll sync; fixed nav order, highlighting and overflow.
- Favorites: batch album favorite state with instant hearts and a batch keys endpoint.

## 0.62 — 2026-11-21

**中文**
- 修复：仅接受 32 位 ALSA 槽位的直连 DAC（如 AUDIO）无法播放 16-bit MQA-CD；严格直通现将 16 位样本零损失左对齐装入 32 位 hw。
- 启动时自动重连状态为“已挂载”的音乐源（支持 NAS 启动较晚的重试），避免重启后 SMB 会话丢失。
- DSD→PCM 回退可使用已安装的 ffmpeg；服务端通过 `HIFIHUB_FFMPEG` 指定可执行文件。
- 播放控制：模式选择改为收藏旁的模式图标，点击展开顺序/列表循环/单曲循环/随机四种线性图标；MQA 仅在检测到 MQA 音源时显示金色图标。
- 播放模式权限：按终端切换播放模式不再要求管理员登录，底栏快捷图标与弹出控制台内的模式图标均可直接切换。
- 艺术家索引：扫描时物化艺术家索引（排序键、首字母、曲目数），前端一次缓存并按 A–Z/0–9/# 平铺瓦片筛选，艺术家检索从数百毫秒降至毫秒级；艺术家以首字图标墙展示。
- 分页：暂时固定每页数量（艺术家 27、专辑 28、曲目 24），移除自适应档位；新增首页/末页、上一页/下一页、页码输入跳转和当前范围显示。
- 曲目视图：默认瓦片式封面网格（标题、艺术家/专辑、时长、编码与 MQA/DSD 标记），可在工具栏切换列表并记住选择。
- 首页“新添加的专辑”改为按专辑内最晚入库曲目时间倒序，展开最多显示 50 张；分组与排序结果缓存，减少总览重绘开销。

**English**
- Fix: bit-perfect playback failed on direct DACs that only expose 32-bit ALSA slots (for example MQA-CD 16-bit on AUDIO); 16-bit samples are now zero-padded into 32-bit hw slots without losing payload bits.
- Saved music sources marked mounted are reconnected on startup, with retries while a NAS finishes booting, so a reboot no longer loses the SMB session.
- The DSD→PCM fallback can use an installed ffmpeg; `HIFIHUB_FFMPEG` points the server at the executable.
- Playback controls: the text mode selector is now a mode icon beside the favorite button, opening four linear icons (sequence, repeat all, repeat one, shuffle); the gold MQA icon appears only for detected MQA sources.
- Playback mode no longer requires an admin login; both the player-bar shortcut and the icons inside the player console switch immediately.
- Artist index: a materialized artist index (sort key, initial, track count) is built during scans and cached once by the client, with A–Z/0–9/# tiles and a monogram artist wall; artist lookup drops from hundreds of milliseconds to milliseconds.
- Pagination: per-page counts are temporarily fixed (artists 27, albums 28, tracks 24), with first/last, previous/next, page-number jump and a visible result range.
- Tracks: a tile view with cover, title, artist/album, duration and codec/MQA/DSD badges is now the default, with a remembered list-view toggle.
- Home "Newly added albums" now sorts by the album's latest-added track (newest first) and expands to at most 50; grouping and ordering are cached across overview repaints.

## 0.61 — 2026-11-21

**中文**
- DSD 透传：服务端解析 DSF/DFF，按 DoP（DSD over PCM）打包 24 位帧（0x05/0xFA 标记逐帧交替），ZAT 以 176.4/352.8kHz 等载波速率推流；终端只用严格 `hw:` 直通并锁定软件音量。
- DSD 回退：终端不接受 DoP 时自动改用 ffmpeg 解码为 PCM（标记为“DSD→PCM 回退”），保证可播放；未安装 ffmpeg 时给出明确错误。
- 服务端主动配置：终端离线时，服务端先以节点密钥 HMAC 校验终端身份，再向其本地接口下发当前服务端地址，终端持久化并自动重连；终端侧扫描作为兜底。无需手动修改终端配置。
- 音乐库与播放栏显示 DSD/DoP 状态；DSD 曲目首次播放后会补齐时长与规格。

**English**
- DSD passthrough: the server parses DSF/DFF and packs 24-bit DoP frames (0x05/0xFA markers alternating per frame) over ZAT at 176.4/352.8 kHz carriers; terminals use a strict `hw:` path with software volume locked.
- Fallback: when the terminal cannot take DoP, the server decodes with ffmpeg to PCM and marks the session as converted; a clear error is returned when ffmpeg is absent.
- Server-driven configuration: for an offline terminal the server first verifies the terminal with a node-secret HMAC, then pushes its current address to the terminal's local API; the terminal persists it and reconnects. Client-side scanning remains a fallback; no manual terminal configuration is needed.
- DSD/DoP state is shown in the library and player bar; first play fills in DSD duration and format metadata.

## 0.60 — 2026-11-20

**中文**
- MQA（含 MQA-CD）：扫描识别标签，并在曲库扫描/首次播放时解析前 3 秒 PCM 的 36 位同步字，无标签文件也能识别。
- 位完美直通：MQA 曲目只允许 `hw:` 直连设备，禁用插件回退、重采样与软件音量（锁定 100%），24 位音频可零损失装入 32 位 hw 槽位。
- 终端与界面：ZAT 协商新增 MQA 能力与 `bit_perfect` 回执；音乐库、队列、播放栏显示 MQA 标记并锁定音量。MQA 展开仍由 DAC 完成，不做软件 unfolding。
- 不满足条件的终端或输出设备会拒绝播放并给出明确原因，避免无声降级。

**English**
- MQA / MQA-CD detection from tags and, for untagged files, the 36-bit sync word in the first three seconds of PCM, both at scan time and on first play.
- Bit-perfect passthrough: MQA tracks only play on direct `hw:` devices with no plug fallback, resampling or software volume (locked at 100%); 24-bit payloads may use zero-padded 32-bit hw slots.
- ZAT exposes MQA capability and a `bit_perfect` acknowledgement; library, queue and player bar show MQA and lock the volume. Unfolding stays in the DAC.
- Endpoints or outputs that cannot guarantee the path refuse playback with an explicit reason instead of degrading silently.

## 0.59 — 2026-11-20

**中文**
- 音乐库：曲目支持逐项勾选，新增批量操作栏，可加入队列、下一首播放、替换队列、加入播放列表，并支持选择当前页或全部筛选结果。
- 播放模式：按终端保存顺序 / 列表循环 / 单曲循环 / 固定随机顺序，跨浏览器与终端一致，自动续播遵循该模式。
- 播放栏：点击控制栏空白区域可打开播放控制台。
- 总览：最近听过拆分为“歌曲 / 专辑”两个标签页，新增基于播放历史的最近歌曲。

**English**
- Library: per-track checkboxes with a bulk bar for enqueue, play next, replace queue, add to playlist, plus select-page and select-all-filtered.
- Playback modes per endpoint: sequence / loop-all / loop-one / frozen shuffle, persisted server-side and honored by auto-advance.
- Player bar: clicking the bar (outside controls) opens the player console.
- Overview: "Recently played" now has Songs / Albums tabs with track-level history.

## 0.58 — 2026-11-20

**中文**
- 新增：Windows / 非 CGO 构建接入纯 Go FLAC 解码（16/24/32-bit），不依赖 libFLAC 或外部程序，ZAT 仍推送 PCM。
- 依赖：vendor 公共领域 FLAC/bitio/errutil 代码，离线可构建。
- 说明：MQA 与 DSD 支持（P2/P3）尚未包含；MQA 仍只能输出 core PCM，DSD 透传待后续版本。

**English**
- The Windows / non-CGO server now decodes FLAC (16/24/32-bit) in pure Go and keeps streaming PCM over ZAT.
- Public-domain FLAC/bitio/errutil sources are vendored for offline builds.
- MQA unfolding and DSD passthrough remain for P2/P3.

## 0.57 — 2026-11-20

**中文**
- 修复：音乐库专辑列表使用的 `img.cover.lb-art` 仍会裁切图片；现与专辑网格一致改为完整显示。
- 说明：0.57 是 0.56 的封面显示修复版，其余 0.56 内容不变。

**English**
- Fix: album-list covers (`img.cover.lb-art`) still cropped; they now display in full like the album grid.
- 0.57 is a cover-display bugfix on top of 0.56.

## 0.56 — 2026-11-20

**中文**
- 封面：专辑图改为完整显示，不再裁切；支持 `folder.jpg`/`cover.png`/`front.webp` 等侧车图片（同一目录及多碟布局的父目录，取最大有效图）。
- 标签编码：Windows 服务端可自动识别 GBK、Big5、Shift-JIS、Windows-1251 标签，也允许在“编辑源”中手动指定编码；合法 UTF-8 不会被转换。
- 说明：编码设置保存在音乐源上；修改后需执行一次“全量重扫”以更新已索引的元数据与封面。
- 限制：非 Windows 服务端暂不转码旧编码；MP3/AAC/DSD 标签解析仍未加入（本次仅 FLAC/WAV）。

**English**
- Covers: album art is shown in full, and conventional sidecar images (`folder.jpg`, `cover.png`, `front.webp`, ...) are used when no embedded art exists.
- Text: Windows servers auto-detect GBK, Big5, Shift-JIS and Windows-1251 tags, with a per-source manual override; valid UTF-8 is never converted.
- Run a full rescan after changing the encoding. Legacy decoding currently applies to FLAC/WAV tags on Windows only.

## 0.55 — 2026-11-20

**中文**
- 修复：部分终端输出设备只接受特定 PCM 格式（例如 `AUDIO` 仅接受 S32），`hw:X,Y` 打开失败时自动回退到 `plughw:X,Y`，由 ALSA 完成格式转换。
- 行为：严格 `hw:` 设备仍优先；只有打开或参数设置失败时才使用 `plughw:`。回退路径可能进行格式转换，不再保证设备原生位完美。
- 说明：该修复只影响终端 PCM 输出格式；Windows 管理版服务端仍不能解码 FLAC。

**English**
- Fix: when a terminal device rejects the negotiated PCM format, fall back from `hw:X,Y` to `plughw:X,Y` so ALSA can convert.
- The strict hardware path remains preferred; the fallback may convert formats and is not guaranteed bit-perfect.

## 0.54 — 2026-11-20

**中文**
- 新增：终端通过 ZAT 上报 ALSA 设备名称；服务端播放状态和输出设备下拉显示“名称 · hw”，例如 `AUDIO · hw:3,0`、`b1 · hw:0,0`。
- 兼容：未上报名称的旧 Agent 自动回退为只显示 `hw:X,Y`。
- 说明：这是显示增强，不改变音频路径。Windows 管理版服务端仍只解码 WAV/PCM，FLAC/DSD/AAC 需要 Linux 音频版或转为 WAV。

**English**
- Terminals report ALSA card names over ZAT; server playback status and output selectors show `name · hw`.
- Older agents fall back to hardware ids only. No audio-path change.

## 0.53 — 2026-11-20

**中文**
- 修复：终端自动升级在 `/etc/hifihub/agent.env` 被修改后停在 `dpkg` 配置提示，导致升级中断、运行版本不变。
- 变更：升级安装改为 `dpkg --force-confdef --force-confold` 非交互执行，保留现有配置并避免无 TTY 时卡死。
- 兼容：0.53 起自动升级可正常完成；仍运行 0.4.3 且已受该问题影响的终端，需要手工完成一次到 0.53+ 的安装。

**English**
- Fix: unattended upgrades stalled on the `agent.env` conffile prompt.
- Upgrades now use noninteractive `dpkg --force-confdef --force-confold`, preserving the existing configuration.

## 0.52 — 2026-11-20

**中文**
- 新增：终端中心显示“当前版本 → 服务端目标版本”，支持单台、所选和全部终端的 Agent 直接升级。
- 新增：Agent 上报构建类型（音频版/管理版）；服务端按类型选择安装包（音频包使用 `_audio` 后缀），避免把音频终端刷成管理版。
- 新增：升级进度、失败原因与重试；播放中的终端等待空闲；SHA256 校验与幂等下发。
- 新增：音频分发包导入工具（Linux/Windows），便于服务端同时维护两种构建。
- 修复/说明：0.52 的升级执行器仍可能被 `dpkg` 配置提示阻塞，已由 0.53 修复；0.52 由 0.53 取代。

**English**
- Terminal center shows current vs target Agent version with direct per-terminal and bulk upgrades.
- Agents report audio/management build flavor; the server selects the matching package.
- Superseded by 0.53, which fixes the conffile prompt hang.

## 0.51 — 2026-11-20

**中文**
- 新增：控制台三语界面（简体中文、繁體中文、English），可设置服务端默认语言与浏览器语言偏好。
- 新增：API 错误结构化与本地化（保留旧错误码/原始诊断），日期、数字和相对时间按语言格式化。
- 官网：英文为默认首页，中文版位于 `/zh.html`，导航与页脚可手动切换并保留当前栏目。
- 修复：静态资源改为 `no-cache`，升级后不再沿用旧脚本。

**English**
- Trilingual console (zh-CN, zh-TW, en), server default language and per-browser preference.
- Localized API errors and locale-aware dates/numbers.
- English-first website with a manual Chinese switch.

## 0.50 — 2026-11-19 / 2026-11-20

**中文**
- 品牌统一为 Zephyr HiFi Kit（和风HiFi音乐播放套件），版本号 0.50。
- 产物统一命名：服务端 `Zephyr-HiFi-Kit-server-0.50`，客户端 `Zephyr-HiFi-Kit-terminal-0.50`。
- 新增：Windows amd64 服务端 ZIP、`start.ps1` 启动脚本与 Windows 配置文档。
- 新增：三步使用向导、音乐源复用与增量扫描、扫描失败/取消时保留索引与封面、关于我们合并与免责声明、管理员称呼显示。
- 文档：README.cn.md、README.en.md、INSTALL.md 与官网同步更新。
- 升级：由于更新器文件名变化，0.4.3 → 0.50 需要手动安装一次；数据目录与内部服务标识保持兼容。

**English**
- Unified Zephyr HiFi Kit branding and 0.50 artifact names.
- Added the Windows amd64 server ZIP, `start.ps1`, and Windows setup documentation.
- Added the three-step onboarding, source reuse, incremental scans, safer scan rollback, and consolidated About/disclaimer content.

## 0.4.3 — 2026-11-19

**中文**
- 新增音乐主页、曲库浏览、收藏、集中设置与终端中心。
- 服务端播放队列（上一首/下一首、自动续播）与终端“正在播放”控制台。
- Windows 服务端直连 SMB 共享；APT 安装源与本地包导入；内置 3 个终端席位。
- 修复终端 deb 安装、播放流控与部分控制台交互问题。

**English**
- Music home, library browsing, favorites, centralized settings, and terminal center.
- Server-side playback queue and now-playing console; Windows SMB direct access; APT source and local package imports.

## 0.3.0 — 2026-11-16

**中文**
- 真实音频链路：ZAT 推流、Linux libFLAC 解码与 ALSA 输出，音频版与管理版分离。
- 新增 Android 终端 APK（AAudio 输出），产品更名为 Zephyr Music Player。
- 修复 FLAC 关闭时双重释放、非特权启动与音频包发布流程。

**English**
- Real audio path: ZAT streaming, libFLAC decoding, and ALSA output; audio and management builds separated.
- Android terminal APK with AAudio; early packaging and playback fixes.

## 0.2.0 — 2026-11-13

**中文**
- 首个公开版本：单一下发源的 Hi-Fi 机群管理平台，包含终端注册、签名制品、BOM 期望态、灰度发布与播放门控的基础能力。

**English**
- First public release: single-source Hi-Fi fleet management with terminal enrollment, signed artifacts, BOM desired state, staged rollouts, and playback gating.

## 已知限制 / Known limitations

- Windows 管理版服务端只解码受支持的 WAV/PCM；FLAC、DSD、AAC 等需要 Linux 音频版服务端（libFLAC）或转换为 WAV。
- 管理版 Linux 终端 deb 不含 ALSA 播放；真实播放请使用音频版终端。
- 首次管理员初始化仅允许服务端本机 localhost 或直连 HTTPS。
- 发布与制品可用性以对应 GitHub Release 的自动验证结果为准；下载后请核对 `SHA256SUMS`。
