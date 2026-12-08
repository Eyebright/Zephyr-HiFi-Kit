# WebDAV 远程音乐源（账号 → 选目录 → 挂载）实现方案调研与设计

- 项目：Zephyr HiFi Kit 服务端（`hifihub/server`，Go 1.27 + SQLite，前端原生 JS 资产内嵌）
- 日期：2026-12-06
- 性质：只做代码调研与方案设计，**未改动任何代码、未提交、未推送**
- 目标体验：设置 → 音乐文件夹 → 添加远程源 → 选 WebDAV → 填地址/账号/密码 → 连接测试 → 浏览远端目录 → 选中文件夹 → 保存为音乐源 → 纳入现有扫描与播放
- 行号基准：本文所有行号与文件路径均为本次在工作区实测（`grep`/`awk` 逐条复核），非引用旧文档。前端资产的真实目录是 `internal/web/assets/`（平铺文件，**没有** `assets/app/` 子目录），前端测试在 `internal/web/*.test.cjs` 与 `internal/web/web_test.go`。若后续提交导致位移，以函数名为准。

---

## 0. 结论速览

**一句话结论：现有"音乐源"模型（`mounts` 表 + `kind` 列 + `configuredMount` 的 kind switch）就是为此类扩展预留的插槽，WebDAV 应当作为第三种 `kind` 接入，而不是新建一套并行体系。真正需要新写的只有两块：一个 WebDAV 客户端包，以及"远端目录如何喂给扫描器"的枚举层；播放侧则建议用「服务端只读缓存 + 播放前物化」而不是反向代理流式，因为本项目根本没有 HTTP 音频端点——服务端是唯一读文件的人，终端只收 PCM。**

五条关键判断（每条都有下方证据）：

1. **模型层零 DDL 阻塞**：`mounts.kind` 本身就是后来用 `addColumnIfMissing` 加的自由文本列（无 CHECK 约束），新增 `kind='webdav'` 不需要改表；只需要加 6 个新列（§3.2 列出，全部走 `addColumnIfMissing`，不写 `ALTER TABLE` 迁移脚本）。[store.go:116](/D:/OneDrive/文档/Music%20server/internal/store/store.go)、[sources.go:99](/D:/OneDrive/文档/Music%20server/internal/library/sources.go)
2. **播放不需要改协议**：`PlaybackPath` 返回的是**绝对路径字符串**，全服务端只有 3 个消费者（两处 ZAT 播放 + 歌词），终端从不知道文件在哪。只要"让远程文件在本地缓存里存在"，`decode`/`DoP`/`MQA`/`handoff`/队列全部原样工作。[library.go:1513](/D:/OneDrive/文档/Music%20server/internal/library/library.go)
3. **扫描是唯一真正的结构改动**：`scanChanges` 用 `filepath.WalkDir` + `os.Stat`/`EvalSymlinks`/`os.SameFile` 硬编码本地目录树，没有任何 `fs.FS` 抽象。需要把"枚举"与"提交"分层，但增量判定谓词（`mtime_ns + size`）与提交段可以完整复用。[library.go:783](/D:/OneDrive/文档/Music%20server/internal/library/library.go)、[library.go:885](/D:/OneDrive/文档/Music%20server/internal/library/library.go)
4. **远端源最容易犯的致命错误是"误删索引"**：现有 6 道防护里有 2 道（`mounts.Check` 的 `findmnt`、`os.SameFile(rootInfo,…)`）在 WebDAV 上语义不成立，且全库**没有任何"删除比例阈值"**。远端必须自建"清单完整性"闸门。[library.go:974](/D:/OneDrive/文档/Music%20server/internal/library/library.go)、[cifs.go:229-238](/D:/OneDrive/文档/Music%20server/internal/mount/cifs.go)
5. **凭据目前是明文**：`mounts.password TEXT` 直接躺在 SQLite 里，全仓 `crypto/aes`/`cipher`/DPAPI 命中为零。WebDAV 将是第一个需要"可还原密文"的凭据（节点密钥只做 SHA-256，因为只用于校验；SMB 密码是明文，因为要回传）。好消息：`golang.org/x/crypto`、`golang.org/x/sys` 都已在直接依赖里，且 `x/sys/windows` 确实导出了 `CryptProtectData`（`zsyscall_windows.go:1554`）。[store.go:562](/D:/OneDrive/文档/Music%20server/internal/store/store.go)

推荐方案（下文详述）：**`kind='webdav'` + `target` 复用为服务端只读缓存根目录 + 扫描用 Range 只读头部 + 播放前按需物化到缓存 + 手写的 `internal/webdav` 客户端包**。MVP 约 5–7 人日，完整版再加 4–6 人日。

---

## 1. 现状盘点

### 1.1 音乐源数据模型与表结构

主文件：[internal/library/library.go](/D:/OneDrive/文档/Music%20server/internal/library/library.go)、[internal/store/store.go](/D:/OneDrive/文档/Music%20server/internal/store/store.go)

| 对象 | 位置 | 关键内容 |
|---|---|---|
| `type Mount struct` | library.go:47-66 | `ID/Host/Share/Target/Username/Password(json:"-")/Domain/Version/TextEncoding/Writable/Status/Detail/CreatedAt/MountedAt/Kind/LastScan/ScanResult`；`Password string \`json:"-"\`` = 只写不读 |
| `type Track struct` | library.go:98-136 | 含 `Path`(绝对路径缓存)、`RelPath`(身份)、`Size`、`MtimeNS`、`CueStart/CueEnd`、`Decodable`、`MQAChecked` |
| `type AddMountRequest` | library.go:84-95 | `kind/path/host/share/username/password/domain/version/text_encoding/writable` |
| `type ScanResult` | library.go:68-81 | `Count/Added/Updated/Unchanged/Removed/Deferred`（`Deferred` 用 `omitempty` 保持历史 JSON 可解析） |
| `mountCols` | library.go:332 | `id,host,share,target,username,password,domain,version,text_encoding,writable,status,detail,created_at,mounted_at,kind,last_scan,scan_result` — **任何新列必须同步这里** |
| 状态常量 | library.go:40-43 | `unmounted / mounted / error / archived` |
| 哨兵错误 | library.go:1569 | `ErrNotMounted = fmt.Errorf("共享未挂载")`（全包仅 2 个哨兵，另一个是 `catalog.ErrNotFound`） |

`mounts` DDL：[store.go:556-571](/D:/OneDrive/文档/Music%20server/internal/store/store.go)

```sql
CREATE TABLE IF NOT EXISTS mounts (
  id TEXT PRIMARY KEY, host TEXT NOT NULL, share TEXT NOT NULL, target TEXT NOT NULL,
  username TEXT NOT NULL DEFAULT '', password TEXT NOT NULL DEFAULT '', domain TEXT NOT NULL DEFAULT '',
  version TEXT NOT NULL DEFAULT '3.0', text_encoding TEXT NOT NULL DEFAULT 'auto',
  writable INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'unmounted',
  detail TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, mounted_at INTEGER NOT NULL DEFAULT 0
);   -- kind / text_encoding / last_scan / scan_result 由 additiveMigrate 追加
```

要点：**`mounts` 没有任何 UNIQUE 约束**，同源判定完全在 Go 侧 `sameSource()` 完成（见 1.2）；`version` 是 SMB 协议版本，**不可挪用**为源修订号。

`tracks` DDL：[store.go:573-595](/D:/OneDrive/文档/Music%20server/internal/store/store.go) —— 绝对路径列名就叫 **`path`**（store.go:576，没有 `abs_path` 这种列），末尾 **`UNIQUE(mount_id, rel_path)`**（store.go:594）+ `idx_tracks_mount`。这就是"远程源只要保证 `(mount_id, rel_path)` 稳定，索引身份就稳定"的根据。

`track_identities`：[store.go:621-627](/D:/OneDrive/文档/Music%20server/internal/store/store.go) —— `UNIQUE(mount_id, rel_path)`（:626）+ `ON DELETE CASCADE`，注释写明"身份可跨越索引清理与临时缺失，但不能跨越源删除"。CUE 虚拟轨、临时离线文件都靠它保住 `id`/`added_at`。

`server_state(key,value)`：[store.go:541-544](/D:/OneDrive/文档/Music%20server/internal/store/store.go) —— 扫描游标等 KV 的宿主表。

迁移机制：`migrate()` = 幂等 `schema` 常量 + `additiveMigrate()`（[store.go:55-60](/D:/OneDrive/文档/Music%20server/internal/store/store.go)）。加列走 `cols := []col{…}` 列表（store.go:67-147，示例 `{"mounts","kind","TEXT NOT NULL DEFAULT 'smb'"}` 在 :116），由循环 :144-147 调用 `addColumnIfMissing()`（[store.go:274-296](/D:/OneDrive/文档/Music%20server/internal/store/store.go)，`PRAGMA table_info` 守卫 + `ALTER TABLE ADD COLUMN`）。**依赖新列的索引必须放在 store.go:152-163 的第二个循环里**（注释解释了原因：新库上列还不存在）。数据一次性迁移用 `server_state` 标记行，先例见 `backfillNodeSecretHashes`（store.go:171，由 :149 调用）。`db.SetMaxOpenConns(1)` 在 [store.go:41](/D:/OneDrive/文档/Music%20server/internal/store/store.go)。

### 1.2 源 CRUD 与路径校验

CRUD 分在两个文件：`configuredMount`/`UpdateMount`/`TestMount` 在 [internal/library/sources.go](/D:/OneDrive/文档/Music%20server/internal/library/sources.go)，`AddMount`(:289)/`GetMount`/`ListMounts`/`ArchiveMount`(:377)/`DeleteMount`(:398)/`Reconnect`(:433)/`Mount`(:458)/`Unmount`(:493) 在 library.go。

| 环节 | 位置 | 事实 |
|---|---|---|
| 目录校验 | sources.go:18-34 | `localDirectory()`：绝对路径 + 拒绝 `\x00\r\n` + `filepath.Clean` + **`EvalSymlinks`** + `os.Stat` + `IsDir`；返回规范化真实路径；**只校验不创建**（目录不存在就报错）。**它不看 `mount.IsUNC`**——全仓 `IsUNC` 只在 library.go:480 的 `Reconnect` 里用一次 |
| 越界守卫 | sources.go:36-39 | `withinRoot()` 用 `filepath.Rel` 判 `..` |
| 同源判定 | sources.go:41-54 | `local` 比 `Clean` 后路径再退化成 `os.SameFile`；`smb` 用 **`EqualFold(host)` + 精确 `== share`** |
| kind 分发 | sources.go:56-102 | `switch kind` :68；`case "local"` :69-85（Target=校验后的 path，Host=localhost，凭据列强制清空 :85）；`case "smb"` :86-97（Linux：`Target=path.Join(mountRoot,id)` :88；Windows :89-91：`Target="//"+host+"/"+share` 裸 UNC；:95 `spec().Validate()`）；`default` :98-99 → **`不支持的源类型：%s` ← 新 kind 的唯一正确插入点** |
| 更新 | sources.go:108-146 | 空 `Password` 保留旧值 :120-122；kind/物理位置不可变（:133-135 `修改源类型或实际位置请添加新音乐源`）；SMB 改凭据/选项必须先卸载 :136-139；**明文 `UPDATE mounts SET …password=?…`** :140-141 |
| 连通性测试 | sources.go:151-178 | 非 local 要求已挂载 :161-163，然后 `localDirectory`+`os.Open`+`ReadDir(1)` :164-177；全程只持 `sourceMu`，不改状态 |
| 归档 | library.go:377 | `ArchiveMount` 在 :391 一条 `UPDATE` 里清空 `username/password/domain` + `mounted_at=0`，**保留索引与扫描统计**（测试 sources_test.go:254-255 断言这一点） |
| 删除 | library.go:398 | 显式 `DELETE FROM tracks WHERE mount_id=?`（`tracks.mount_id` **没有** `ON DELETE CASCADE`） |
| HTTP | [media.go:33-57](/D:/OneDrive/文档/Music%20server/internal/api/media.go) | `addMount`：错误码按 kind 分流（:45-48 `source_add_failed` / `local_source_invalid`）；`Reused` 时 201→200 |
| 路由 | [api.go:325-335](/D:/OneDrive/文档/Music%20server/internal/api/api.go) | 11 条 mount/scan 端点全在 `adminScope`；`library/browse` 在 `playScope`（api.go:336） |

三层注册器是刻意的安全设计（api.go:124-134：`public` :124 / `playScope` :128 / `adminScope` :132），新端点不可能"忘了加鉴权就默认匿名可访问"。

### 1.3 扫描管线

核心：`scanChanges(ctx, id, full)` — [library.go:620-1136](/D:/OneDrive/文档/Music%20server/internal/library/library.go)，外层入口 `ScanChanges` :543（进入前若游标属于本源则清掉 :551-552）。

```
620 func (s *Service) scanChanges(...)
621-622 metadataMu 全程持有（不是 sourceMu！）→ 扫描期间 AddMount/UpdateMount/Mount/Unmount/
         Archive/Delete/元数据整理 apply 全部被阻塞
631-632 闸① m.Status != StatusMounted → ErrNotMounted
634-637 闸② 非 local：s.mounts.Check(ctx, m.Target)  ← 遍历前先验挂载仍活着（Linux 查 findmnt）
639     root, _ := localDirectory(m.Target)          ← 硬要求本地目录
643     rootInfo, _ := os.Stat(root)                 ← 稍后做整轮一致性比对
647     scanIdentities(ctx, id) → rel → (id, added_at)
651-660 previous=ListTracks → remaining / prevByRel（全源索引行一次性载入内存）
667-677 full 清游标；否则命中 InterruptedScan 则设 resumeRel（空索引时拒绝续跑）
679/875-878 walkedSinceSave 计数，每 256 个文件 saveScanCursor(id, rel)（游标函数 :243，KV :244-245）
689-722 flushChanged：每 400 条变更一批独立事务（Commit :722）
724-769 flushBackfill：封面回填同样分批（Commit :764）
776-782 deferFile(rel)：从 remaining 摘掉 + result.Deferred++  ← "读不到"绝不等于"已删除"
783     filepath.WalkDir(root, ...)                  ← 唯一的遍历手段
790-792 符号链接目录项直接跳过；793-801 非常规文件/扩展名过滤（.cue + audioExts）
802-811 EvalSymlinks + withinRoot 再收敛（目录越界 → SkipDir）
812-838 游标目录级 SkipDir（注释明写"避免在网络挂载上重复列举"）：跳过的目录把条目从
        remaining 摘掉并计入 Unchanged，**不当作删除**
841-847 .cue 文件登记 cueJob
851-865 rel := ToSlash(RelPath)；文件级游标 skip（在 d.Info() 之前，零 I/O）同样摘出 remaining
885     ★增量谓词：!full && live && MtimeNS!=0 && MtimeNS==info.ModTime().UnixNano() && Size==info.Size()
                   → result.Unchanged++（:885），不 probe、不读标签、不改写整行
899-903 scanProbe(=media.ProbeFile，:533 变量绑定) → 失败 deferFile
904-912 MQA 候选二次检测（mqa.DetectFile(p)，也是路径入参）
914     media.ReadTagsWithEncoding(p, m.TextEncoding)
944-950 每满 400 条 flushChanged
961-966 ★闸③ 全 Deferred 视为整源失败："曲库扫描失败：%d 个音频文件本轮都无法读取"
967     expandCueJobs(...)                            ← CUE 展开
974     result.Removed = len(remaining)               ← 剩余即删除集，无阈值
989     sourceMu.Lock()（仅提交段）
991-1003 提交前把封面网络读全部做完（注释：不能让单连接池被 SMB 读挟持）→ readCover :1217
1013    BeginTx；defer Rollback                       ← 一切删除/写入都在这个事务里
1018/1115 rememberTrackIdentities（前后各一次）
1021-1026 for _, t := range remaining { DELETE FROM tracks WHERE id=? }
1080    repairStoredTags(ctx, tx)
1085-1089 闸④ 提交前再次 mounts.Check
1090-1094 闸⑤ finalRoot := os.Stat(root) + !os.SameFile(rootInfo, finalRoot)
              → "扫描期间源目录发生变化，保留已有索引"
1104-1114 闸⑥ 逐文件 scanLstat 复核（os.SameFile + size + mtime）→ 漂移只记 Deferred，不致命
1122    last_scan / scan_result 只在成功提交时写
1125    tx.Commit()；1134 clearScanCursor()
```

游标本身存在 `server_state` 的 `scan_cursor_mount`/`scan_cursor_rel` 两行（library.go:233-249），`InterruptedScan()` :232 是对外读取入口——**它是全局单槽**，不是每源一行。

**"并发写入导致整轮作废"的真实机制**（用户特别问到）：没有 generation counter、没有表哈希、没有 `RowsAffected` 乐观锁；就是**在 `Commit()` 之前重跑文件系统身份校验，任何不一致就直接 `return err`，靠 `defer tx.Rollback()` 把整轮（含分批提交的批次？——不，分批 `flushChanged` 是独立事务并已提交，见下方风险）撤销**。整轮原子性只对"提交段"成立，对"walk 阶段分批提交"不成立，这是既有语义，远程源必须沿用同一心智模型。

**行为规范（测试即契约）**：[internal/library/sources_test.go:129-218](/D:/OneDrive/文档/Music%20server/internal/library/sources_test.go) `TestLocalScanChangesIncrementalAndFull` 用"故意把 catalog 元数据改脏"的方式证明：未变文件**绝不重新 probe、绝不改写 `scanned_at`/`added_at`**；仅改 mtime 或仅改 size 都必须失效重读；`mtime_ns=0` 的历史行即使 size 相同也必须重读；全量重扫必须修好元数据同时保住 `ID` 与 `AddedAt`。任何远程扫描实现都要过同样的断言。另外 `TestLocalSourceLifecycleNeverCallsSMBOrDeletesFiles`（:17-88）断言"删除源绝不删文件"。

定时增量扫描：[internal/library/autoscan.go](/D:/OneDrive/文档/Music%20server/internal/library/autoscan.go) —— 默认 30 分钟间隔 + 1 分钟漂移重试 + 2 分钟启动延迟（:34-36，`HIFIHUB_AUTO_SCAN`/`HIFIHUB_AUTO_SCAN_INTERVAL`，config.go:164-165）。`pass()` :350-396 按 `ListMounts()` 顺序逐源处理：非 `mounted` 直接跳过 :362-365；是否到期用 `m.LastScan` 与**全局** interval 比较 :369（**没有 per-source 间隔，也没有 per-source 扫描模式**）；错误只记日志继续下一源 :378-384；`Deferred>0` 标记 `retrySoon` :385-390。但 **`MarkScanStarted` 抢不到全局唯一扫描槽时是 `return retry` —— 直接放弃整轮剩余源**（:373-376）。这条对远程源是重大排期风险（见 §7.6）。

### 1.4 元数据读取层：公共边界是路径，内部已是 `io.ReaderAt`

| 能力 | 位置 | 远程友好度 |
|---|---|---|
| `media.Probe(head []byte, fileSize int64)` | [probe.go:35](/D:/OneDrive/文档/Music%20server/internal/media/probe.go) | **完全纯函数**，只要前 64 KiB + size（`const headRead = 64 * 1024`，probe.go:29） |
| `media.ProbeFile(path)` | probe.go:74-89 | `os.Open` :75 + `io.ReadFull(buf[:headRead])` :84；远程成本 = 1 次 Range GET |
| `media.readTags(r io.ReaderAt, size int64, encoding)` | [tags.go:69](/D:/OneDrive/文档/Music%20server/internal/media/tags.go) | **已经是 ReaderAt**（未导出，FLAC/WAV/Vorbis 各分支都只用 `r.ReadAt`：:71/:111/:124/:197/:226）→ 与 HTTP Range 一一对应 |
| `media.ReadTagsWithEncoding(path, enc)` | tags.go:45-67 | 唯一远程不友好的地方：`os.Open(path)` :46 |
| `readAudioMetaTags(path)` → `audiometa.Open(path)` | [tags_formats.go:193](/D:/OneDrive/文档/Music%20server/internal/media/tags_formats.go) | ⛔ **Ogg/M4A 阻塞点**：`needsAudioMeta` :222 命中 `OggS`/`ftyp` 时把已打开的 `*os.File` 关掉、改传路径；`audiometa` v0.16.0 的 `openReader(io.ReaderAt,…)` 存在但**未导出** |
| `readID3v1(r,size)` | [id3.go:370](/D:/OneDrive/文档/Music%20server/internal/media/id3.go) | 需要 `ReadAt(size-128)` → 远程要多一次**尾部 128 字节** Range |
| `ReadEmbeddedCover(path, container)` | [cover_embedded.go:17-33](/D:/OneDrive/文档/Music%20server/internal/media/cover_embedded.go) | 分发到 `ReadID3Cover` :35 / `ReadMP4Cover` :202 / `ReadOggCover` :288，**每个都自己 `os.Open`**；FLAC/ID3 系（mp3/dsf/dff/wav/aiff/adts）可头部化；**M4A 需扫 `moov`（非 faststart 时在文件尾）**、**APE 需读 `size-32` 页脚** |
| `ReadSidecarCover(dir)` | [cover.go:124](/D:/OneDrive/文档/Music%20server/internal/media/cover.go) | 2 次 `os.ReadDir` + `readCoverFile`→`os.ReadFile` :207（`maxCoverBytes=8MiB`，cover.go:30）→ 远程要列目录 + 整图下载 |
| `media.ReadCueSheet(path, enc)` | [cue.go:48-49](/D:/OneDrive/文档/Music%20server/internal/media/cue.go) | `os.ReadFile`，小文本；切点路径拼接在 [library/cue.go:41-69](/D:/OneDrive/文档/Music%20server/internal/library/cue.go)（`filepath.Join` :46/:63、`os.Stat` :48、大小写兜底 `os.ReadDir` :54） |

结论：**"扫描期只需头部读取"这一半已经天然成立**，改造集中在"把两个导出函数从 path 换成 ReaderAt"，而不是重写解析器。

### 1.5 播放路径（本次调研最关键的发现）

`PlaybackPath` — [library.go:1513-1568](/D:/OneDrive/文档/Music%20server/internal/library/library.go)：`GetTrack` → `GetMount` → `Status==mounted`(:1526) → `backupRelPath` 越界检查 → CUE 虚拟轨回溯到镜像文件（:1537 `invalid cue track relative path`）→ **`localDirectory(m.Target)`(:1540)** → `EvalSymlinks`(:1544)+`withinRoot` → `os.Stat`+`IsRegular` → **返回绝对路径字符串**。它是纯读、不持 `sourceMu`，有回归测试 `TestPlaybackPathNotBlockedByScanLock`（[library_test.go:1322](/D:/OneDrive/文档/Music%20server/internal/library/library_test.go)）。

调用点只有 3 处（`internal/api/` 完全不碰路径）：

| 调用点 | 位置 | 用途 |
|---|---|---|
| `startPlayDeviceOnce` | [zatserver.go:720](/D:/OneDrive/文档/Music%20server/internal/zatserver/zatserver.go) | MQA 嗅探 + 打开解码器 |
| `openTrackDecoder` | zatserver.go:1297 | **每次 seek 都重新解析并重开** |
| `GetLyrics` | [lyrics.go:62](/D:/OneDrive/文档/Music%20server/internal/library/lyrics.go)（函数起 :52） | 内嵌/边车歌词 |

再下游：`decode.Open(path string)`（[decode.go:39](/D:/OneDrive/文档/Music%20server/internal/decode/decode.go)，内部 `media.ProbeFile(path)` + 按 `pr.Codec` 分支 :44-49）、`OpenSegment(path,…)`（[segment.go:23](/D:/OneDrive/文档/Music%20server/internal/decode/segment.go)）、`OpenFFmpegPCM*`（[ffmpeg.go:46/:65](/D:/OneDrive/文档/Music%20server/internal/decode/ffmpeg.go)，:76 `exec.Command(ffmpegPath(), …, "-i", path, …)`）、`decode/dsd.go` 的 DSF/DFF 用 `f.ReadAt`。**每一个解码入口都以路径为入参。**

决定性的两条事实：

1. **服务端没有任何"音频字节"HTTP 端点。** 全部 183 条路由枚举见 api.go:140-396；有 Range/206 能力的端点只有封面、安装包、APK、静态资产（都靠 stdlib `http.ServeContent`/`ServeFile`，见 [media.go:269-279](/D:/OneDrive/文档/Music%20server/internal/api/media.go)、repo.go:25、dl.go:41、android_update.go:83）。`internal/api/` 里 `"audio/*"` 字面量出现次数为 0。
2. **音频是通过 ZAT（TCP 7800）推给终端的已解码 PCM**：`zat.Setup` 帧只带 `SessionID/TrackID/Format/Rate/Channels/TotalSamples/MQA/DoP`（zatserver.go:881/:952/:1322），`TrackMeta` 也不含路径或 URL。终端从不接触音源。

因此"反向代理 + Range 流式播放"这个常见思路，在**本项目**里并不解决任何传输问题（终端本来就不直连音源），它只影响"服务端能不能边下边解"。这直接决定了 §8 的选型。

### 1.6 凭据存储现状

- `mounts.password` / `username` / `domain`：**明文 TEXT**（store.go:561-563）。写入 `INSERT INTO mounts` 在 library.go:321-326，读取走 `mountCols`(:332)，回传给挂载器是 `Mount.spec()`（library.go:276-283，`Password: m.Password` 在 :280）→ `mount.Spec`（**定义在 [internal/mount/cifs.go:30-39](/D:/OneDrive/文档/Music%20server/internal/mount/cifs.go)，`Password` 字段在 :35**，不是 zat 协议层的字段）。
- **全仓零加密**：`aes.`/`cipher.`/`DPAPI`/`GCM`/`Encrypt`/`Decrypt` 在非测试代码中无命中（`crypto/pbkdf2`、`crypto/sha256` 有，但都是单向校验，不可还原）。
- 已有保护措施只有四条：JSON 层 `json:"-"`（API 永不回显，`api_errors_test.go:213-230` 断言密码不进响应体）、Linux CIFS 的**瞬时 0600 凭据文件**（[cifs.go:240-261](/D:/OneDrive/文档/Music%20server/internal/mount/cifs.go) `writeCredentials`：`os.CreateTemp(credDir,…)` :241 + `f.Chmod(0o600)` :246，任何一步失败都 `os.Remove`）、Windows 走 `WNetAddConnection2` 内存传参（[winunc.go:89-116](/D:/OneDrive/文档/Music%20server/internal/mount/winunc.go)，密码只作为 UTF16 指针 :101），以及日志安全方法 `Spec.Redacted()`（cifs.go:87-103）+ `String()` 强制走 Redacted（:106）。凭据目录本身是配置项：`MountCredDir = DataDir/cifs`（config.go:163）。
- 归档清列：library.go:377 `ArchiveMount`，:391 一条 `UPDATE … username='',password='',domain=''` 抹掉三项凭据。
- **备份与恢复本来就不含凭据**（好消息）：导出 SQL 显式列出列名 —— [maintenance.go:234](/D:/OneDrive/文档/Music%20server/internal/library/maintenance.go) `SELECT id,<kind>,host,share,target,version,writable,created_at,status='archived' FROM mounts`，无 username/password/domain；恢复侧 `cols := "id,host,share,target,version,writable,created_at,status"`（maintenance.go:648）同样不含。（附带发现：`text_encoding` 也不在恢复列里，恢复会丢这个设置——这是既有小缺陷，不要照抄，见 §3.5。）
- 参考强度分级：`settings-admin.json` 用 PBKDF2-SHA256/600k 迭代（settings_admin.go:32 `settingsIterations = 600000`、:55 派生、:540 校验）；play grant 只存 SHA-256 摘要 + 0600 落盘 + **加载时拒绝非 0600**（play_access.go:136 写、:85 校验、:159 摘要）；`nodes.secret` 与 `license.key` 同样是明文（store.go:80-81 的 `secret` / `secret_hash`  additive 列，回填见 :171）。**"需要原样回传的密钥"目前一律明文**，WebDAV 会是第一个改变这一现状的地方。
- `config.Config` 全部来自环境变量，**没有任何配置文件写出器**（[config.go:138-192](/D:/OneDrive/文档/Music%20server/internal/config/config.go)）；`DataDir` 默认相对 `./data`(:141)、`MountDir=/mnt/zephyr`(:162)、`MountCredDir=DataDir/cifs`(:163)、`CoversDir=DataDir/artwork`(:158)、`DBPath=DataDir/hifihub.db`(:159)、`ControlSocket=DataDir/admin.sock`(:175)。Windows 的实际位置由外部启动脚本设 `HIFIHUB_DATA_DIR`（INSTALL.md:95/129-137）。**唯一的"生成一个 0600 密钥类小文件"先例**是 discovery id：`os.MkdirAll(dir,0o755)` + `os.WriteFile(path, id, 0o600)`（config.go:212-213，随机 16 字节 hex :207-211）——§6.3 的主密钥文件照此办理。
- **不存在任何"缓存目录"概念**：没有 `CacheDir` 字段、没有淘汰/水位代码。最接近的是内容寻址封面库 `DataDir/artwork`（[coverstore.go](/D:/OneDrive/文档/Music%20server/internal/library/coverstore.go)，原子 temp+rename）和 `DataDir/update` 下载暂存（config.go:185）。

### 1.7 前端设置页结构

目录 [internal/web/assets](/D:/OneDrive/文档/Music%20server/internal/web/assets) 是 **35 个平铺文件**（无子目录、无组件库、没有 `<dialog>`/`showModal`、没有自定义元素），`index.html` 只有 107 行。三个命令式浮层原语都在 [app.js](/D:/OneDrive/文档/Music%20server/internal/web/assets/app.js)：`confirmDlg`(:309)、`openModal`(:335)/`setModalBody`(:351)/`setModalFoot`(:352)/`closeModal`(:357)、`openDrawer`(:368)。`openModal` 内部先 `closeModal()`，**同一时刻只有一个弹窗**；`modalSeq`(:334) 是异步竞态守卫。轮询有专门管理器：`poll()`(:411)/`stopPoll`(:422)/`stopPrefix`(:423)，`openDrawer` 关闭时按前缀清理（:401）——新弹窗的轮询必须走这套，不能裸 `setInterval`。

设置页相关：

| 内容 | 位置 |
|---|---|
| 分区表 `SETTINGS_SECTIONS` | [settings.js:54-60](/D:/OneDrive/文档/Music%20server/internal/web/assets/settings.js) —— `profile/folders/authorization/maintenance/about`，**这个数组被测试深比较锁死**（settings.test.cjs:276） |
| 音乐文件夹区块骨架 | settings.js:357-364 `settingsFoldersShell()`：添加本地目录表单（`#settings-local-path`，:359）、`settings-nas-add` 按钮与 `#settings-folder-error`（:360）、`#settings-sources` 列表与 `#settings-count-note`（:361）、自动增量扫描卡（:362）、**内联编辑容器 `#settings-folder-editor`（:363，`.card.hidden`）** |
| 拉取 | settings.js:367-396 `settingsRefreshFolders`：并行 `GET /mounts` + `GET /library/browse?category=folders&page_size=96` **翻页取每源曲目数**，失败降级为"—"并给 `settingsNote` 警告 :391-393 |
| 源卡片与按钮 | settings.js:397-422；**`settingsMountKind(m)` 在 :365 把一切非 local 塌缩成 `"smb"`** ← 新 kind 必须改这里；徽章文案在 :406/:409-410，动作按钮在 :414-418（更新扫描/全量重扫…/挂载-卸载-启用-停用/连接检测/编辑源/移除并保留索引…/彻底删除索引…），进度容器 `#scan-prog-<id>` 与测试结果容器 `[data-settings-test-result]` 同在 :418 |
| 扫描进度条渲染 | settings.js:424-431 `settingsPaintScanProg`，phase ∈ `starting/walking/writing/error`，用 `walked/total_estimate` 算百分比 |
| 添加本地目录 | settings.js:501-512 `settingsLocalAdd()`：`POST /mounts {kind:"local",path}`，处理 `reused` 文案 :509 |
| 连接测试 | settings.js:521-534 `settingsMountTest()`：`POST /mounts/{id}/test`，成功文案写进 `[data-settings-test-result]` :528-530，失败走 `settingsFailure(e,"settings-folder-error")` :532 |
| 编辑表单（内联，非弹窗） | settings.js:535-548 `settingsEditMount()` + :549-567 `settingsSaveMount()`：按 `local` 二分支渲染字段；密码字段 `type=password autocomplete="new-password"` :540；host/share/path 强制 `readOnly` :545；提交后立刻把内存里的密码清空 :555 与 finally :566 |
| SMB 添加弹窗 | app.js:3485-3506 `openMountAdd()`（`#mnt-host/#mnt-share/#mnt-user/#mnt-pass/#mnt-domain/#mnt-ver/#mnt-rw` + `#mnt-err` 横幅）与 :3507-3524 `submitMountAdd()`（客户端校验在 :3511-3514）——**这就是"填地址账号 → 提交"的可抄模板** |
| 扫描动作/轮询 | app.js:3525-3568 `libMountAct()`（全量重扫前 `confirmDlg` :3530）+ `watchScan()` :3547-3566（**800 ms 轮询 `/mounts/{id}/scan/progress`**）；`ACT` 动作表 :5114（`lib-scan` :5234 等）；`libArchive` :3569 / `libDelete` :3575 |
| 权限门禁 | settings.js:71 `settingsAdmin()`（= `SETTINGS.session?.authenticated`）← 唯一真值来自 `GET /settings/session`（api.go:142，响应字段 `configured/authenticated/can_setup/secure_context/local/play`，settings_admin.go:408）；:77 `settingsButton(…, {admin:true, task})`、:80 `settingsRequireAdmin()`、:89-111 `settingsApplyAccess()` 扫 DOM 置灰、:61-68 遗留动作白名单、:969-980 **capture 阶段拦截器**（未解锁时连 `ACT` 都进不去，且只接管 `#settings-page, #modal-root, #drawer-root` 内的 `[data-act]`）；app.js:532 `canManage()` 是同一判定的别名 |
| 动作分发约定 | settings.js:940-965 一张 `"settings-xxx": ds => …` 映射表 + :967 `change` 表；新增交互就是往这两张表加键 + 在渲染里打 `data-act` |
| 可抄的多步弹窗先例 | 向导 app.js:1207 `WZ` 状态机 + :1242 `wzStepsHtml()` + :1271/:1323/:1368 三个步骤渲染（**同一个 modal 用 `setModalBody` 重入换内容**）；两阶段导入 app.js:2047 `IMP` + `setModalFoot` 换按钮不换壳 |
| 已有"面包屑下钻"先例 | [library-browser.js:63](/D:/OneDrive/文档/Music%20server/internal/web/assets/library-browser.js) `.lb-crumbs`（`data-act="lb-back" data-index` 逐级返回）——它浏览的是**已索引**目录，数据来自 `internal/library/browse.go`，不是文件系统 |
| 样式归属 | 源卡片/表单样式在 [settings.css](/D:/OneDrive/文档/Music%20server/internal/web/assets/settings.css)（152 行）：`.settings-note` :23-30、`.settings-card-foot` :47、`.settings-source-add` :48-50、`.settings-source-list/.settings-source/-top` :52-55。**新增 class 必须在 JS 里被字面引用**（style-guard，见 §1.9） |
| 服务端目录选择器 | **不存在**。`internal/api` 里 `os.ReadDir` 只出现一次（importupload.go:444 清理暂存）。`importlocal.go:39-41` 只要求 `filepath.IsAbs` |

**实测发现的一个既有缺陷（不要照抄）**：`settingsAbsolutePath()` 在 settings.js:505 与 :556 被调用，但在 `internal/web/` 全量检索中**找不到任何定义**。落地 WebDAV 表单时应顺手确认"添加本地目录"路径校验是否真的生效（并补一条 settings.test.cjs 断言），否则新代码会继承同一个 `ReferenceError`。

i18n：三语固定 `[zh-CN, zh-TW, en]`（[i18n.js:4](/D:/OneDrive/文档/Music%20server/internal/web/assets/i18n.js)），四个命名空间目录（i18n-app/i18n-settings/i18n-features/i18n-errors，见 i18n.test.cjs:8），**两套相反的键规则**：`app` 用 `mNNN` 语义码（`"m765": ["添加 SMB 共享","新增 SMB 共享","Add SMB share"]`，[i18n-app.js:788](/D:/OneDrive/文档/Music%20server/internal/web/assets/i18n-app.js)，SMB 弹窗占 m765-m792）；`settings` **用简体中文原文本身当键**，且每条只写**两个**元素 `[zh-TW, en]`，由文件末行 `I18n.register("settings", … [source, ...translations])` 自动补齐 zh-CN（[i18n-settings.js:5](/D:/OneDrive/文档/Music%20server/internal/web/assets/i18n-settings.js)→:536，模板替换在 settings.js:30-33 的 `settingsHTML`）。错误码目录 `i18n-errors.js:5` 用裸 snake_case 键，**每条必须写满三个元素**（共 244 行，例：:224 `source_add_failed`、:225 `local_source_invalid`）。插值只支持 `{name}` 且非递归。

### 1.8 依赖与可复用代码

- `go.mod`（[go.mod](/D:/OneDrive/文档/Music%20server/go.mod)）已有 `golang.org/x/crypto v0.59.0`(:11)、`golang.org/x/sys v0.50.0`(:13)、`github.com/simonhull/audiometa v0.16.0`(:9)；`golang.org/x/net v0.62.0` 只是间接依赖(:28)。已有 4 条 `replace … => ./third_party/...`(:36-44) 先例。
- **没有可用的 WebDAV 客户端**：`x/net/webdav` 只有服务端实现（上游已删除 client.go，v0.62.0 实测无 `client.go`）；全仓 `webdav|PROPFIND|rclone|sftp` 命中为零（除 `e2e/node_modules`）。→ 要么手写 `internal/webdav`（纯 stdlib `net/http`+`encoding/xml`，可用 `httptest.Server` 完整单测），要么 vendor `github.com/studio-b12/gowebdav` 到 `third_party/`。**推荐手写**，理由见 §4.1。
- **可复用的"远程源"骨架在 `internal/mount`**：`Backend` 接口只有三方法 `Mount/Unmount/Check`（[backend.go:6-10](/D:/OneDrive/文档/Music%20server/internal/mount/backend.go)），`NewBackend(run, credDir)` :14-16 按平台选 `winBackend`（winunc.go:50）或 cifs `Manager`（backend_other.go:5-6 → cifs.go:191）；`Spec.Validate()`（cifs.go:109）+ `validateSegment`（cifs.go:132-140，禁 `/ \ , 空白 \x00`）是**现成的"用户输入即系统边界"校验范式**。§3.4 的 `configuredMount` webdav 分支照它的形状写。
- 可直接照抄的两段现成代码：**出站内网 HTTP** 用 [proxy.go:30-66](/D:/OneDrive/文档/Music%20server/internal/api/proxy.go)（`&httputil.ReverseProxy{…}` :46 + hop-headers 清理 + 注入 `http.Transport` :58 + 双超时）；**自签证书可信化** 用 [peer.go:36-74](/D:/OneDrive/文档/Music%20server/internal/discovery/peer.go)（`InsecureSkipVerify: true` :48 + `VerifyConnection` :49 里做 SPKI 钉扎 + `MinVersion: TLS12` + `ErrUseLastResponse` 禁跳转）。
- **`golang.org/x/sys/windows` 确实导出 DPAPI**：`CryptProtectData`/`CryptUnprotectData`（模块内 `zsyscall_windows.go:1554`/`:1570`，x/sys v0.50.0），且 `golang.org/x/sys` 已是直接依赖 → 可选的 Windows 侧主密钥包裹**不需要新增依赖**。
- **没有任何服务端"目录浏览"能力可复用**，`internal/remote` 是 SSH 装终端、`internal/catalog` 是软件包目录，都无关。

### 1.9 机器强制的测试门槛（新功能必须逐条满足）

| 门槛 | 位置 | 具体约束 |
|---|---|---|
| **错误码 ↔ 三语词条** | [api_errors_test.go:234-338](/D:/OneDrive/文档/Music%20server/internal/api/api_errors_test.go) | 用 AST 扫 `internal/api/*.go` 非测试文件，收集 `writeErr/writeErrorCode/fail/writeMountResult` 第 2 参、`invalidInput/newAPIError` 第 0 参、`writeServiceError` 第 3 参，以及 `statusErrorCode`/`serviceErrorCode` 里所有字符串 `return`；再用**行正则** `^\s*(\w+): (\[.*\]),?$` 解析 `i18n-errors.js`：键必须裸标识符、数组必须一行、**恰好 3 个非空串**、不得重复。缺一个就 `missing three-language dictionary entry` |
| 目录词条一致性 | [i18n.test.cjs:140-164](/D:/OneDrive/文档/Music%20server/internal/web/i18n.test.cjs) | 四个目录都要求三语非空 + `{占位符}`集合相同；并扫描 `app.js/settings.js/experience.js/library-browser.js/favorites.js/terminal-center.js/terminal-install.js` 里 `I18n.t/appT/lbT/fvT/tcT/tiT` 引用的键必须存在 |
| 资产清单（真正会咬人的一条） | [pwa.test.cjs:111-120](/D:/OneDrive/文档/Music%20server/internal/web/pwa.test.cjs) | 从 `index.html` 反推所有 `src/href` 资产，除 `/server-config.js` 外**必须逐个出现在 `sw.js` 的 `STATIC_PATHS` 里**；不得重复；不得含 `api|media|cover|stream|token|?` |
| 脚本引用顺序 | [web_test.go:34-38](/D:/OneDrive/文档/Music%20server/internal/web/web_test.go) | 表里列的 **17 个** `<script src="/x.js"></script>` 必须各出现一次且字节偏移严格递增（`index.html` 实际有 18 个 script 标签，`voice-search.js` 不在校验名单里）→ 新 JS 文件要插在正确的依赖槽，且不能加任何属性；同一测试还断言 CSS 链接（:43、:72） |
| 缓存版本 | [sw.js:5](/D:/OneDrive/文档/Music%20server/internal/web/assets/sw.js) `CACHE_VERSION="v14"`，:6 拼成 `CACHE_NAME` | **没有测试锁死版本号字符串**，但 `STATIC_PATHS`（:8，`STATIC_SET` :19）逐条 install（:54/:68）；改了 shell 资产必须手工 bump，否则老客户端继续命中旧缓存 |
| CSS/CSP 守卫 | [style-guard.test.cjs:34-52](/D:/OneDrive/文档/Music%20server/internal/web/style-guard.test.cjs) | **任何 `.class` 定义了就必须被字面引用**（:34-35 `unreferenced CSS classes`，白名单/动态前缀除外）；`app.js` 内联 `style="` ≤28（:38-40）；十六进制色预算 `favorites.css`=3 / `style.css`=38，**其他 CSS 文件（含 settings.css）预算为 0**（:45-52），且禁止裸 `rgba(` 数字 → 用 `rgb(var(--*-rgb), .x)` |
| 设置页文案契约 | settings.test.cjs:474-497 | 锁定字符串 `2 个已配置 · 1 个保留索引`(:482)、`新增 1 / 更新 2 / 未变 3 / 缺失 4`(:483)、`上次成功扫描`(:484)、`重新连接`(:485)、`NAS 凭据已移除`(:486)、`移除并保留索引`(:487)、`彻底删除索引`(:488)、`data-legacy="lib-scan-full"`(:489)；锁定 XSS 转义(:490-491)；**锁定"未解锁时源卡片里每个 button 都带 disabled"**(:492) 与解锁后按挂载态置灰(:495-496)。分区顺序另有 :276 深比较 |
| 扫描语义 | [sources_test.go:129-217](/D:/OneDrive/文档/Music%20server/internal/library/sources_test.go) | §1.3 已述；同文件还有 `TestLocalSourceLifecycleNeverCallsSMBOrDeletesFiles` :17、`TestArchiveSourceAndReAddPreserveIndex` :219、`TestLocalSourceValidationAndErrors` :302、`TestMountUpdatePasswordPreservationAndSafeSMBTest` :334、`TestScanDoesNotFollowSymlinks` :370、`TestSourceTextEncodingValidation` :398 —— 远程源需等价测试 |
| 备份/恢复列断言 | maintenance_test.go:239 与 `TestLibraryBackupWithoutScanColumns` :342-355 | 用 `pragma_table_info` 断言 `tracks.mtime_ns` / `mounts.last_scan` / `mounts.scan_result` 列存在并覆盖"旧库无这些列"的降级路径；**加新列要同步 §3.5 的导出/恢复/校验三处** |

---

## 2. 总体方案选型

### 2.1 三种"让远程源可扫描可播放"的落地形态

| 维度 | **A. 交给操作系统挂载**（davfs2 / rclone mount / Windows 映射网络驱动器） | **B. 服务端反向代理 + Range 真流式解码** | **C. 服务端只读缓存（推荐）** |
|---|---|---|---|
| 与现有代码的贴合度 | 最高：`kind='webdav'` 只需复用现有 `mount.Backend` 三方法，扫描播放零改动 | 最低：`decode.Open(path)`、`media.ProbeFile(path)`、`audiometa.Open(path)`、ffmpeg `-i path` 全要开 ReaderAt 分支 | 中：扫描要加枚举层；播放只加"确保文件已在本地" |
| 跨平台 | ⛔ Windows 无 WebDAV 文件系统驱动、Linux 需 FUSE/特权、树莓派需装包。**直接违反"单二进制、纯 Go 可测"原则**（PROTOCOL.md §13） | ✅ 纯 Go | ✅ 纯 Go |
| 首轮扫描耗时 | 慢（每文件多次元数据 RPC 且 FUSE 缓存不可控） | 快（每文件 1–3 次 Range，几十 KB～1 MB） | 快（同 B，元数据走 Range） |
| 磁盘占用 | 0 | 0 | = 缓存上限（可 5–100 GiB，可控可淘汰） |
| 首次播放延迟 | 取决于 FUSE 预读，不可控 | **最优**：只需头几 MB 起解 | 中：单文件下载完才起解（局域网 1 首 FLAC ≈ 3–5 s；外网 5 Mbps ≈ 60–100 s）→ 需 P2 预取 |
| seek | 由 FUSE 决定 | 天然 Range（但 FLAC/DSD 随机读会放大请求数） | ✅ 已在本地，与本地源完全一致 |
| DSD / DoP | 可行 | ⚠️ `decode/dsd.go` 需 `ReadAt` 随机块 + 大文件（DSF 500 MB+）→ 大量 Range | ✅ 一次下完，之后与本地无异 |
| MQA（需前几秒解码） | 可行 | ⚠️ 需边下边解，最麻烦 | ✅ 天然支持 |
| 歌词/边车封面/内嵌封面 | 可行 | 需给 5 个 `media` 函数各开 ReaderAt 入口 | ✅ 全部走本地路径，零改动 |
| 断网/远端不可达行为 | FUSE 悬挂 → **现有代码里有两处专门防"死 SMB 句柄"超时**（lyrics.go:103-124 硬超时 6 s、zatserver.go:616 + 调用点 :729-734） | 播放直接失败 | ✅ 缓存副本仍可读，最平滑 |
| 失败模式风险 | 高（外部进程/权限/内核版本） | 高（改动面大、CGO flac 无法走流） | 中（改动集中，可回退） |

**推荐 C**，并在 C 内部采用"B 的技巧"——扫描阶段用 Range 只读头部，避免首轮全量下载。这是"A 的零改动体验 + B 的低扫描成本"的交集，且完全留在纯 Go 里。

### 2.2 核心设计原则（一句话）

> **沿用 SMB 已经确立的做法："让远程看起来是本地路径"。** Windows 上 SMB 源的 `target` 是裸 UNC，Linux 上是内核挂载点；WebDAV 没有跨平台文件系统层，所以用**服务端自建的只读缓存树**充当这个 `target`。扫描时 `rel_path` 就是远端相对路径，播放时 `<target>/<rel_path>` 就是缓存文件。

这条原则的价值：`localDirectory(m.Target)`(:1539)、`withinRoot`、`EvalSymlinks`、`os.SameFile(rootInfo,…)`(:1094)、`sidecarCover`、`ReadCueSheet`、`decode.Open`、ffmpeg 回退、歌词、handoff、队列推进——**全部不需要理解"远程"这个概念**（前提是 `EnsurePlayable` 已把文件放到 `<target>/<rel_path>`）。

### 2.3 数据流

```
设置页弹窗 ──POST /mounts/remote/test──▶ internal/webdav 客户端 ──PROPFIND Root──▶ WebDAV 服务器
        └─POST /mounts/remote/browse──▶ Depth:1 列表（不落库，凭据只在请求内存里）
        └─POST /mounts {kind:"webdav"} ─▶ mounts 行（target=<data>/webdav/<id>）
        └─POST /mounts/{id}/mount ─────▶ MkdirAll(target) + HEAD/Root 可达性 → status=mounted
        └─POST /mounts/{id}/scan ─────▶ 枚举：PROPFIND 递归 → 清单(rel,size,mtime,etag)
                                        增量：mtime_ns+size 谓词（同 :885）
                                        变更项：Range 0-65535（+尾部 128B）→ Probe/readTags
                                        提交：复用 :1013 之后的同一事务段
播放：zatserver → EnsurePlayable(id) → 缺失则 GET → <target>/<rel>.part → rename → PlaybackPath → decode
后台：预取下一首 + 水位 LRU 淘汰
```

---

## 3. 源模型扩展与 DB 迁移

### 3.1 复用 `mounts` vs 新建表

| 方案 | 优点 | 缺点 | 结论 |
|---|---|---|---|
| **复用 `mounts`，新增 `kind='webdav'`** | `sameSource` 去重、`Archive/Delete` 保留索引、状态机、扫描统计、单槽调度、备份导出、UI 卡片、错误码……**全部免费继承**；与 `local`/`smb` 同构 | 列变多、`local/smb/webdav` 三套字段共存 | ✅ 采用 |
| 新建 `webdav_sources` + `mount_id` 外键 | 字段干净 | 必须复制 `ArchiveMount`/`DeleteMount`/`Reconnect`/`autoscan`/`maintenance` 五条链路的行为；`tracks.mount_id REFERENCES mounts(id)` 还得造影子行；回归面反而更大 | ⛔ 不采用 |
| 把凭据放独立 `secrets` 表 | 便于轮换与审计 | 多一次 join 与一套生命周期；`play-grants.json` 式文件更贴合本机密钥模型 | 折中：凭据仍留在 `mounts`（密文列），主密钥放文件 |

### 3.2 列设计与语义映射

| 新/复用列 | 类型与默认 | `local` | `smb` | `webdav` |
|---|---|---|---|---|
| `kind`（已有 :116） | TEXT | `local` | `smb` | **`webdav`** |
| `host`（已有） | TEXT NOT NULL | `localhost` | NAS 名 | **URL 的 host:port**（用于展示与同源判定） |
| `share`（已有） | TEXT NOT NULL | 显示标签 | 共享名 | **显示标签**（默认取选中目录的最后一段） |
| `target`（已有） | TEXT NOT NULL | 源目录 | 挂载点/UNC | **只读缓存根目录** `<DataDir>/webdav/<mnt-id>` |
| `username/password/domain/version/writable`（已有） | — | 空 | SMB 值 | `username`/`password(密文)`；`domain`、`version`、`writable` 保持空/0，**不复用** |
| `text_encoding`（已有） | TEXT | 同 | 同 | 同（WebDAV 规范要求 UTF-8，但不少国产网关用 GBK 文件名 → 复用现有三值 `auto/gbk/latin1` 校验） |
| **`base_url`** | `TEXT NOT NULL DEFAULT ''` | '' | '' | scheme://host[:port][/root]，**规范化后不含 userinfo、不含尾斜杠** |
| **`remote_path`** | `TEXT NOT NULL DEFAULT ''` | '' | '' | 选定目录的服务器内绝对路径，如 `/音乐/FLAC`（大小写敏感、以 `/` 开头、以 `/` 结尾归一） |
| **`tls_mode`** | `TEXT NOT NULL DEFAULT 'verify'` | '' | '' | `verify` / `pin` / `insecure` |
| **`cert_pin`** | `TEXT NOT NULL DEFAULT ''` | '' | '' | `tls_mode=pin` 时的 base64(SHA-256(SPKI))，复用 `zat.SPKIPin` 概念 |
| **`cred_cipher`** | `TEXT NOT NULL DEFAULT ''` | '' | '' | `plain`(历史)/`aes-gcm`/`dpapi`；`password` 列语义随之变为 base64(nonce+ct) |

新表：**不需要**。缓存清单/下载状态建议用 `server_state` KV 或直接靠文件系统（`.part` 文件 + `tracks.path` 是否 `os.Stat` 可得）表达，避免再引入一张需要迁移/备份/清理的表。若 P2 需要精确的下载队列，再建 `webdav_cache(path TEXT PRIMARY KEY, size INTEGER, mtime_ns INTEGER, etag TEXT, fetched_at INTEGER, state TEXT)` —— 那时记得索引放在 store.go:152-163 的第二循环。

### 3.3 DB 迁移 SQL 草案

新库靠 `schema` 常量（store.go:556-571 之后追加列），老库靠 `additiveMigrate()`。两处都要写，因为 `schema` 只对全新库生效。

```go
// internal/store/store.go — additiveMigrate() 的 []col 列表末尾（现 :116-119 附近）
{"mounts", "base_url",     "TEXT NOT NULL DEFAULT ''"},
{"mounts", "remote_path",  "TEXT NOT NULL DEFAULT ''"},
{"mounts", "tls_mode",     "TEXT NOT NULL DEFAULT 'verify'"},
{"mounts", "cert_pin",     "TEXT NOT NULL DEFAULT ''"},
{"mounts", "cred_cipher",  "TEXT NOT NULL DEFAULT 'plain'"},
{"mounts", "cache_bytes",  "INTEGER NOT NULL DEFAULT 0"},
```

等价的显式 SQL（运维/排障视角，实际由 `addColumnIfMissing` 生成，幂等）：

```sql
ALTER TABLE mounts ADD COLUMN base_url    TEXT    NOT NULL DEFAULT '';
ALTER TABLE mounts ADD COLUMN remote_path TEXT    NOT NULL DEFAULT '';
ALTER TABLE mounts ADD COLUMN tls_mode    TEXT    NOT NULL DEFAULT 'verify';
ALTER TABLE mounts ADD COLUMN cert_pin    TEXT    NOT NULL DEFAULT '';
ALTER TABLE mounts ADD COLUMN cred_cipher TEXT    NOT NULL DEFAULT 'plain';
ALTER TABLE mounts ADD COLUMN cache_bytes INTEGER NOT NULL DEFAULT 0;
```

同步必改的读取列清单：

```go
// internal/library/library.go:332
-const mountCols = `id,host,share,target,...,kind,last_scan,scan_result`
+const mountCols = `id,host,share,target,username,password,domain,version,text_encoding,writable,
+  status,detail,created_at,mounted_at,kind,last_scan,scan_result,base_url,remote_path,tls_mode,cert_pin,cred_cipher`
```

同步改动清单：`mountCols`（:332）、`scanMount()` 的 `row.Scan` 参数表（:334-346，扫描序列在 :338-339）、两处 `SELECT `+mountCols`（`GetMount` :351、`ListMounts` :361）、`INSERT INTO mounts`（`AddMount` 体内 :321-326）、`UpdateMount` 的 `UPDATE`（sources.go:140-141）。**`GetMount` 的注释明写"password included for internal use"**（:348-349）——密文列接入后这一层是唯一解密入口，别在 API 层解。

一次性数据迁移（把历史明文升级为密文，可选，放 P2）：仿 `backfillNodeSecretHashes`（store.go:171）+ `server_state` 标记行 `'mounts_credential_encrypted_v1'`，逐行 `password` → AES-GCM 密文并置 `cred_cipher='aes-gcm'`；主密钥缺失时**跳过并保持 `plain`**，绝不因此让源不可用。

### 3.4 `sources.go` 的改动面（草图）

```go
case "webdav":                                     // sources.go:98 之前插入
    u, err := url.Parse(strings.TrimSpace(req.BaseURL))
    if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
        return Mount{}, fmt.Errorf("WebDAV 地址必须是 http(s) 绝对 URL")   // → 错误码 webdav_url_invalid
    }
    if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
        return Mount{}, fmt.Errorf("WebDAV 地址不能包含账号、查询或片段")   // → webdav_url_normalized
    }
    rp, err := normalizeRemotePath(req.RemotePath)  // 必须 "/" 开头、无 ".."、无控制字符
    m.Host, m.Share = u.Host, labelOrDefault(path.Base(rp))
    m.Kind, m.BaseURL, m.TLSMode = "webdav", u.Scheme+"://"+u.Host+rp-…, req.TLSMode
    m.Target = filepath.Join(s.cacheRoot, id)       // 新字段 cacheRoot = cfg.DataDir+"/webdav"
    m.Domain, m.Version, m.Writable = "", "", false
```

`sameSource()`（:41-54）加 webdav 分支：**`strings.EqualFold(host)` + 大小写敏感的 `path.Clean(remote_path)` + 同 scheme/port**（远端路径区分大小写，不能照抄 local 的 `os.SameFile` 退化，也不能像 smb 那样让 share 参与）。

`UpdateMount()`（:108-146）：`kind/base_url/remote_path` 一旦定下即**不可变**（沿用 :133-135 的"修改实际位置请添加新音乐源"），允许改的只有 `share`(标签)、`username`、`password`、`text_encoding`、`tls_mode`、`cert_pin`；**改 `base_url`/`remote_path` 必须让缓存作废**（否则 `rel_path` 指向错误内容 → 直接拒绝而不是静默迁移）。要求 `status!=mounted` 才能改凭据（与 SMB 同规则，:138）。

`TestMount()`（:151-178）：webdav 走 `PROPFIND Depth:0` 自身份 + `PROPFIND Depth:1` 子项一次，替代 `os.Open`+`ReadDir(1)`。

`Mount()`（library.go:458）：webdav 分支 = `MkdirAll(target, 0700)` → 可达性检查（`PROPFIND Depth:0`）→ 写 `mounted_at`。**必须创建目录**：`localDirectory()` 只做 `EvalSymlinks`+`Stat`+`IsDir`（sources.go:22-32），缓存目录不存在时 `scanChanges` 的 :639、`TestMount` 的 :164、`Mount` 的 :471、`PlaybackPath` 的 :1540 都会直接报错——这也是"由 `AddMount` 立即建目录"这条设计的原因。`Unmount()`（:493）：只改状态，**保留已下载的缓存**（下次挂载零成本）。另外 `Reconnect()`（:433）用 `mount.IsUNC(m.Target)`（:480）判定 SMB 源是否仍可达，**这是全仓唯一一处 `IsUNC` 调用**；webdav 分支要在此加"缓存目录存在 + 远端可达"的等价判断，否则重启后源永远停在 `unmounted`。

### 3.5 备份 / 恢复 / 维护链路的同步改动（易漏，全部实测过）

[maintenance.go](/D:/OneDrive/文档/Music%20server/internal/library/maintenance.go) 里 mount 是**逐列显式处理**的，漏一处就会出现"备份能出、恢复报错"或"恢复后源指向错位置"：

| 位置 | 现状 | 需要做的 |
|---|---|---|
| `ExportLibrary` :217/:234 | `SELECT id,<maintenanceOptional(kind,'smb')>,host,share,target,version,writable,created_at,status='archived'`（`maintenanceOptional` 定义在 :174） | 用 `maintenanceOptional(mountCols,"base_url","''")` 同款手法追加 `base_url,remote_path,tls_mode,cert_pin,cred_cipher`；**继续排除 username/password/domain** |
| `validateBackupSource` :420-436 | `switch kind { case "smb": … case "local": … default: return false }` → 非 `local/smb` 的备份**直接 `ErrInvalidLibraryBackup`** | 新增 `case "webdav"`：校验 `base_url` 是 http(s) 绝对 URL、`remote_path` 以 `/` 开头、`host=="localhost"` 必须为假 |
| `restoredSource` :438-456 | `if Kind=="smb"` 重算 target；`else v.Target=filepath.Clean(v.Target)` | webdav 分支必须**重映射** `v.Target = filepath.Join(s.cacheRoot, v.ID)`（跨机恢复时缓存目录不存在，绝不能沿用导出时的绝对路径） |
| 恢复 UPSERT :648-665 | `cols="id,host,share,target,version,writable,created_at,status"`（:648），`if mountCols["kind"] {…} else if v.Kind != "smb" { return ErrInvalidLibraryBackup }`（:658-664），执行在 :665 | cols 里补 `base_url,remote_path,tls_mode,cert_pin`（含 `update=` 子句）；`else if` 的"只有 smb 允许"断言改成"kind 属于已知集合" |
| :648 与 :234 | `text_encoding` **既不在导出列也不在恢复列里** | 顺手补上（否则 webdav 源的编码设置会被静默丢弃）。这是既有缺陷，改动需在 CHANGELOG 注明 |
| `sourceMu.TryLock` :591/:835 | 维护/备份入口抢不到 `sourceMu` 就拒 | 缓存清理任务同样要 `TryLock`。注意 **`scanChanges` 只在提交段（:989）持 `sourceMu`，walk 阶段只持 `metadataMu`（:621）** → 淘汰并发必须另设互斥（例如按挂载 ID 的分片锁），不能指望 `sourceMu` 保护整个远程读取过程 |

兼容性结论：以上列全部走 `maintenanceOptional()`，因此**旧备份文件在新服务端仍可恢复**（缺列 → 用 fallback），新备份在旧服务端会因 `validateBackupSource` 的 `default: return false` 拒绝 —— 需要把"新版备份在旧版服务端不可恢复"写进发布说明（单一版本号约定见项目既有约定）。

---

## 4. WebDAV 客户端：`internal/webdav` 新包

### 4.1 为什么手写而不是引依赖

| 选项 | 评估 |
|---|---|
| 手写（`net/http` + `encoding/xml` + `strconv`） | 核心需求只有 4 个动词（OPTIONS/PROPFIND/GET+Range/HEAD）与 1 个 XML 解析，约 500–700 行；**可用 `httptest.Server` 在 Windows 上零 CGO 全量单测**，符合 PROTOCOL.md §13 的"纯 Go 可测"原则；无新依赖 |
| vendor `github.com/studio-b12/gowebdav` 到 `third_party/` | 省 ~400 行；但需要 1 条 `replace` + 上游维护度一般、`os.PathError` 语义、无法精细控制重试/退避/并发；且我们要的 Depth:1 分页与 mtime 容错都得改它的代码 |
| `x/net/webdav` | ⛔ **只有服务端**，客户端已在上游删除（v0.62.0 实测无 client.go） |

→ **手写**，把 vendor 作为"若后期需要兼容怪服务器再考虑"的退路。

### 4.2 包结构与接口草图

```
internal/webdav/
  client.go     Client{base *url.URL, hc *http.Client, maxConns, timeout} 
  propfind.go   Stat()/List() + multistatus XML 解码
  range.go      Object 实现 io.ReaderAt / io.ReadSeekCloser（含小块 LRU + 读前合并）
  encode.go     路径分段 percent-encode（RFC 3986 unreserved 集）
  errors.go     语义化错误：AuthFailed / NotFound / Forbidden / RateLimited / Unreachable / Malformed
  client_test.go propfind_test.go range_test.go encode_test.go  ← 全部基于 httptest.Server
```

```go
type Entry struct {
    Href   string     // 服务器返回的原始 href（已解码）
    Path   string     // 相对 base 的规范化路径，"a/b.flac"，斜杠分隔
    Name   string
    IsDir  bool
    Size   int64      // getcontentlength；目录/缺失 → 0
    Mtime  time.Time  // getlastmodified（RFC 1123，秒精度）
    ETag   string
    HasXML bool
}

func (c *Client) Options(ctx context.Context) (caps []string, err error)   // 探测 DAV: 1,2 与支持的方法
func (c *Client) Stat(ctx context.Context, p string) (Entry, error)        // PROPFIND Depth:0
func (c *Client) List(ctx context.Context, dir string) ([]Entry, error)    // PROPFIND Depth:1
func (c *Client) ListAll(ctx context.Context, fn func(Entry) error) error   // 递归 + 每目录一次请求
func (c *Client) Open(ctx context.Context, p string) (*Object, error)      // HEAD 拿 size/etag
type Object struct{ ... }  // ReadAt([]byte,int64) / Size() / Stat() / Close() / io.Reader(顺序快路径)
```

`Object` 满足 `io.ReaderAt` 只解决**扫描侧**的一半问题，必须看清边界：

- ✅ 能直接吃：`media.readTags(r io.ReaderAt, size, enc)`（tags.go:69）、`readID3v1`（id3.go:370）、`media.Probe(head []byte, fileSize)`（probe.go:35，纯函数）—— 只要上层把 head 字节准备好或走 `ReaderAt` 版本。
- ❌ **不能直接吃：整个 `internal/decode`**。`decode.Open(path string)`（decode.go:39）内部先 `media.ProbeFile(path)`（probe.go:74-75 是 `os.Open`），再分派到 `openWAV(path)`（wav.go:23 `os.Open`）、`openFLAC(path, pr)`（flac_pure.go:30 `os.Open`）、`openDSD(path, pr)`（dsd.go:227，其 `dsfSource.f`/`dffSource.f`/`dsdDecoder.f` 字段类型都是 `*os.File`，见 :31/:108/:174），ffmpeg 分支也是把路径当参数传给子进程。→ 想"边下边解"要改 4~5 个解码入口的签名与字段类型，blast radius 远超收益。**这正是 §8 选择"先落盘再播"的硬依据。**
- 若要给媒体层开一个 reader 入口，还需注意 `audiometa.Open(path)`（tags_formats.go:193）**没有**导出接受 `io.Reader` 的变体，Ogg/M4A 分支目前无法在不改第三方行为的前提下喂远端流。

### 4.3 PROPFIND 列目录的落地细节

- 请求：`PROPFIND <href>`，`Depth: 1`，`Content-Type: application/xml`，体为 `allprop`（`<?xml version="1.0"?><d:propfind …><d:allprop/></d:propfind>`）。用 allprop 而非 named prop，减少各家实现的属性名分歧；解析时只认 `getcontentlength`/`getlastmodified`/`resourcetype`/`displayname`/`getetag`。
- 响应：`207 Multi-Status`。**把 `Status` 里非 2xx 的个体响应剔除**（有些服务器会回一项 403）。
- 目录识别：`<d:collection/>` 存在 **或** href 以 `/` 结尾 **或** `getcontenttype == httpd/unix-directory` —— 三条 OR，缺一条就会在某些网关上把目录当 0 字节文件索引。
- `mtime` 只有**秒级精度**（RFC 1123）。→ `MtimeNS` 用 `UnixNano()` 仍然安全，但要清楚：**同一秒内改名 + 改大小**在 WebDAV 源上不可区分。缓解：把 `ETag` 作为第三指纹候选（§7.2）。
- 部分服务器对 `Depth:1` 的大集合返回 403/424/507（WebDAV-RFC 规定 Depth 不支持应回 **403 Forbidden**）。→ 遇到 403 且是 Depth:1 请求，**降级为 `Depth:0` + 逐子项 `Depth:0`**（成本高，加告警），而不是放弃整个源。
- 幂等性/一致性：无 `NextToken` 标准。所以"完整性"只能靠"每个目录都成功返回 207"来证明 —— 这是 §7.3 那道闸的依据。

### 4.4 Range 读取

- 先 `HEAD`（或 `PROPFIND Depth:0`）拿 `Content-Length` + `Accept-Ranges`/`ETag`。
- 读头：`Range: bytes=0-65535` → 期望 **206**；若返回 **200** 说明不支持 Range（`IgnoreUnknown`）→ 对 ≤2 MiB 的小文件可整取，大文件则**记 deferred**（不能截断读，否则 FLAC/WAV 长度错乱）。
- MP3 尾读：`Range: bytes=<size-128>-`（`readID3v1` 需要，id3.go:370）。
- 合并策略：`Object` 维护 `headCache []byte`（64 KiB）+ `tailCache [128]byte`；扫描阶段每文件最多 2 次 GET（头 + 可选尾），**标签区超过 64 KiB 时按 ≤1 MiB 增量补齐**（`maxTagBytes`，tags.go:32）。
- 禁用 `If-Range` 冲突：ETag 变了就丢弃缓存并整轮把该文件记 deferred。

### 4.5 URL 编码与路径规则（最容易踩的坑）

- 路径按 `/` 分段，每段做 percent-encode，**只保留 unreserved 集**（`A-Za-z0-9-._~`），空格→`%20`（不是 `+`），`#`/`?`/`%`/非 ASCII 必须编码；UTF-8 字节序列编码。
- **不要**用 `url.JoinPath` 后交给 `http.Client` 自动转义 —— `net/http` 不会二次编码已编码的字符，也不会帮你编码非 ASCII；实测过 `url.URL.Opaque` 与 `EscapedPath()` 的差异会导致中文目录 404。
- 响应里的 `href` 要 `url.PathUnescape` 后再与请求路径比对，且比对前统一 `path.Clean`；服务器可能返回带根前缀的完整路径（如 `/remote.php/dav/files/user/音乐`）→ 用"相对 base 的最长公共前缀剥离"而不是假设根是 `/`。
- 文件名解码：WebDAV 规范要求路径 UTF-8；不少 Alist/网盘网关用 GBK 字节直接塞进 207 body → 复用 `mounts.text_encoding`（auto/gbk/latin1），解码失败回退 `auto`。**注意这是"文件名"编码，与 `media.ReadTagsWithEncoding` 的"标签"编码同列但两个用途，需在 UI 文案说明。**

### 4.6 TLS、超时、重试、退避、并发

| 项 | 取值与依据 |
|---|---|
| TLS | 默认系统根证书校验；`tls_mode=pin` 走 SPKI 钉扎（照抄 discovery/peer.go:45-55 的 `InsecureSkipVerify + VerifyConnection` 写法）；`insecure` 仅在管理员显式勾选时启用并在 UI 常驻警示 |
| `MinVersion` | `tls.VersionTLS12`（与 peer.go:46 一致） |
| `Client.Timeout` | 元数据类（OPTIONS/PROPFIND/HEAD）**10 s**；对象读**不设 Client 超时**，改用"每请求 context + 空闲超时"（大文件下载 500 MB 会误杀） |
| Transport | `MaxIdleConnsPerHost:8`、`MaxConnsPerHost: cfg.WebDAVConcurrency`（默认 4，扫描枚举 1 + 元数据 2 + 播放/缓存 1）、`IdleConnTimeout:90s`、`DisableCompression:true`（FLAC/DSF 已压缩，gzip 只增延迟） |
| 重试 | 仅幂等请求（OPTIONS/PROPFIND/HEAD/GET）；**3 次**；连接错误/5xx/429 重试，4xx（除 401/403/429）**不重试** |
| 退避 | `min(500ms·2^n, 8s)` + ±25% 抖动；429 优先读 `Retry-After` |
| 401 | 视为**凭据失效**而非可重试错误 → 源置 `error` + `webdav_auth_failed`，停止本轮，不做重试风暴（网盘网关常把 429 伪装成 401，故同时保留一次 `OPTIONS` 复核） |
| 并发上限 | 客户端级 `semaphore`（`golang.org/x/sync v0.25.0` 已在 go.mod:29 间接依赖，可提为直接依赖，或手写带缓冲 channel —— 后者零依赖成本） |
| 连接复用 | 每个 mount 一个 `Client`（Transport 独立），避免不同源互相抢连接池；`Unmount` 时 `CloseIdleConnections()` |

### 4.7 大目录分页

WebDAV 没有标准分页。策略：
1. 默认一次 `Depth:1` 拿全层；
2. 若响应 `Content-Length` 或条目数超阈值（默认 5000 项 / 8 MiB）→ 记日志 `listing_large`，改用 `Range` 对 207 body 分块？—— 协议不允许。**改为受控降级**：要求 `Depth:1` 的条目按 `orderby`（`D:displayname Ascending`）分批 + `limit`（非标准，各家支持度差）。因此现实做法是：
   - 首选：提示用户**把目录挂深一层**（选择更具体的专辑/艺人目录作为源根）；
   - 兜底：接受一次性大响应（客户端 64 MiB 上限，超 → `webdav_listing_too_large` 错误码，UI 明确提示）。
   这条写进"未决问题"，需要用户确认实际远端形态。

---

## 5. 「连接测试 → 浏览目录 → 选中文件夹」

### 5.1 后端接口草图（全部 `adminScope`）

| 方法/路径 | 用途 | 请求 | 响应 |
|---|---|---|---|
| `POST /api/v1/mounts/remote/test` | 不落库的连通性 + 能力探测 | `{kind:"webdav", base_url, username, password, tls_mode, cert_pin}` | `{ok:true, dav:["1","2"], root:{path,mtime}, supports_range:true, listing_capped:false}` |
| `POST /api/v1/mounts/remote/browse` | 未保存状态下逐级浏览 | 同上 + `{dir:"/音乐", offset:0, limit:200}` | `{dir, parent, entries:[{name,path,is_dir,size,mtime,has_audio,selectable}], total, truncated}` |
| `GET /api/v1/mounts/{id}/browse` | 已保存源改选目录 | `?dir=&offset=&limit=` | 同上（凭据从库取，绝不回传） |

约定：
- **凭据一律走 POST body，绝不进 query string**（不进 access log、不进 Referer、不进浏览器历史）。响应体的 `entries` 只含路径/大小/时间，**永不含任何 `Authorization` 痕迹**。
- ⚠️ 因为是 POST，`requireSettingsAdmin`（settings_admin.go:571-582）会把它当 **mutation**（:573 `mutation := r.Method != GET && != HEAD`）→ 走 `settingsRequestAllowed`（:227）三连：① 非安全上下文直接 403 `settings_secure_context_required`（:232-235，提示语已含 `HIFIHUB_ADMIN_ALLOW_HTTP`）；② `sameOriginRequest`（:237）CSRF 校验；③ **`Content-Type` 必须是 `application/json`**（:241-247，只有制品上传例外），否则 400。→ 前端必须用现有 `api("POST", …)` 封装（它已带 JSON 头与同源 cookie/头），不要用 `fetch` 裸写。
- `has_audio`：该子树是否含音频扩展名（服务端对每个子项做一次浅探测或缓存提示）。用现有 `audioExts`（library.go:524-528，17 个扩展名）判定，让 UI 能灰掉空目录，省一次无效扫描。
- 未保存的临时凭据**不落盘**。审计侧已核实是安全的：`withAudit`（api.go:642）的注释与实现都明确 `Detail` 只写 `method + " " + path`（api.go:666），**从不记录请求体**，因此 `POST /mounts/remote/test` 里的密码不会进审计表；GET 类请求直接跳过审计（:644-647）。三层注册器本身已统一挂上 `withAudit`（api.go:125/129/133），新接口无需额外处理。
- 限流：每会话 `remote/browse` 每分钟 ≤60 次、`remote/test` ≤10 次（防把远端打成 DDOS 目标，也防密码爆破式探测）。注意服务端目前**没有**通用限流中间件，需在 handler 内自建按会话的令牌桶（`internal/api` 里无现成实现可抄）。

### 5.2 新增错误码 ↔ 三语词条（`api_errors_test.go:234` 会逐个校验）

已核实这道闸的**真实扫描范围**，直接影响新错误码该写在哪：

- `TestAPIErrorDictionaryCoverage`（api_errors_test.go:234）先按行正则读 `../web/assets/i18n-errors.js`（:245 `^\s*(\w+): (\[.*\]),?$` → 必须**单行、裸键、数组内恰好 3 个非空串、键不得重复**，:255-266），再 **AST 遍历 `internal/api/*.go` 的所有非测试文件**（:276-296），对 `writeErr`/`writeErrorCode`/`fail`/`writeMountResult` 的第 3 个实参、`invalidInput`/`newAPIError` 的第 1 个、`writeServiceError` 的第 4 个（:298-306），以及 `api.go` 里 `statusErrorCode`/`serviceErrorCode` 的字符串字面量 return（:313-329）逐个 `check()`。
- 推论：错误码若只在 `internal/webdav` 或 `internal/library` 里产生，**不会**被该测试扫描到。因此 WebDAV 错误必须在 `internal/api` 的映射函数里以字面量出现（推荐在 `api.go` 新增 `webdavErrorCode(err) string`，把每个 `webdav_*` 用 `return "webdav_xxx"` 写全 —— 与 `serviceErrorCode` 同等待遇，测试即可覆盖），否则三语词条漏一条也不会报警。
- 占位符 `{name}` 三语必须完全一致：`i18n.test.cjs:151`（同一测试还要求 3 个非空串，:146）。
- ⚠️ 本仓库的 i18n 是 **4 个目录、两套键名约定**：`i18n-app.js`（`app.mNNN`，3 个字面量）、`i18n-features.js`（`features.<name>`，3 个）、`i18n-errors.js`（裸码，3 个）、**`i18n-settings.js` 用简体中文原文当键、只写 2 个译文**，由文件末尾的 `I18n.register("settings", …[source, ...translations])` 自动补齐成 3 元素（i18n-settings.js:537）。→ **WebDAV 向导文案一律走 settings 目录**，写 2 个译文即可，别按 3 个字面量去写 `i18n-features.js`，除非确实要放进全局命名空间。

```js
// internal/web/assets/i18n-errors.js —— I18n.register("errors", { … }) 内追加
  webdav_url_invalid:        ["WebDAV 地址无效，请填写 http(s) 开头的完整地址", "WebDAV 位址無效，請填寫 http(s) 開頭的完整位址", "Invalid WebDAV address: use a full http(s) URL"],
  webdav_auth_failed:        ["认证失败，用户名或密码不正确", "認證失敗，使用者名稱或密碼不正確", "Authentication failed: wrong username or password"],
  webdav_unreachable:        ["无法连接到 WebDAV 服务：{reason}", "無法連線到 WebDAV 服務：{reason}", "Cannot reach the WebDAV server: {reason}"],
  webdav_tls_untrusted:      ["服务器证书不受信任，请核对指纹或改用可信证书", "伺服器憑證不受信任，請核對指纹或改用可驗證憑證", "Untrusted server certificate: verify the fingerprint or use a trusted certificate"],
  webdav_listing_failed:     ["无法列出远程目录，已保留已有索引", "無法列出遠端目錄，已保留既有索引", "Cannot list the remote folder; existing index kept"],
  webdav_listing_too_large:  ["该目录条目过多，请选择更具体的子目录", "此目錄項目過多，請選更精確的子資料夾", "Too many entries: pick a more specific folder"],
  webdav_not_directory:      ["所选路径不是目录", "所選路徑不是目錄", "The selected path is not a folder"],
  webdav_range_unsupported:  ["该服务器不支持分段读取，无法安全扫描，请改用 SMB 或本地目录", "此伺服器不支援分段讀取，無法安全掃描，請改用 SMB 或本機目錄", "Server does not support range reads; use SMB or a local folder instead"],
  webdav_fetch_failed:       ["播放文件下载失败，源可能已离线", "播放檔案下載失敗，來源可能已離線", "Failed to download the track; the source may be offline"],
  webdav_source_invalid:     ["WebDAV 源配置无效：{reason}", "WebDAV 來源設定無效：{reason}", "Invalid WebDAV source: {reason}"],
  webdav_cache_full:         ["缓存空间不足，请清理或调高上限", "快取空間不足，請清理或調高上限", "Cache is full: free space or raise the limit"],
  credential_unavailable:    ["凭据无法解密，请重新输入密码", "憑證無法解密，請重新輸入密碼", "Stored credential cannot be decrypted: re-enter the password"],
```

注意两点：① `webdav_tls_untrusted` 的 zh-TW 里我上面写的"指纹"用了简体字，落地时要改成"指紋"——没有任何测试查简繁混排，只有人工/用户反馈能发现。② 唯一会自动抓中文泄漏的断言是 `settings.test.cjs:74`（`locale === "en"` 时 `assert.doesNotMatch(shellSettings(), /[\u3400-\u9fff]/)`）与 :73 的 `doesNotMatch(/settings\.\w+|undefined/)`，**但它只覆盖设置页外壳**：`settings.test.cjs:48` 的 harness 只加载 `i18n.js, i18n-app.js, i18n-settings.js, i18n-errors.js, app.js, settings.js` 六个文件，**新增的 `webdav.js` 不在其中**，弹窗 body 不在断言范围内。→ 落地时必须二选一：把 `webdav.js` 追加进 :48 的加载列表并补一条"en locale 下向导 HTML 不含 CJK"的断言，或者把向导渲染函数留在 `settings.js` 内以复用现有断言。

### 5.3 前端交互（复用现有设施，不引新组件）

**先说清必须同步改的现有代码（不改就会错乱）：**

| 位置 | 现状 | WebDAV 需要 |
|---|---|---|
| settings.js:365 `settingsMountKind(m)` | `return m.kind === "local" ? "local" : "smb"` —— 三元兜底 | 必须显式加 `webdav` 分支，否则 webdav 源被当 SMB 渲染 |
| settings.js:366 `settingsMountLabel(m)` | 非 local 走 `` `${m.host}/${m.share}` `` | 加 webdav 分支显示 `base_url` 的 host + `remote_path`，否则出 `undefined/undefined` |
| settings.js:409 类型徽标 | `settingsBadge(local ? "本地目录" : "NAS / SMB", …)` | 新增 `远程 / WebDAV` 徽标（并补 i18n-settings 条目） |
| settings.js:410 元信息行 | `${local ? "" : …`SMB ${m.version} · 可写/只读`…}` | webdav 无 writable/version 语义 → 改成按 kind 三分支（建议显示"缓存 N GiB · 上次同步 …"） |
| settings.js:406 状态文案机 | `扫描中/已移除·索引保留/已挂载/未挂载/连接异常/未知` | 远程源"不可达"应复用 `连接异常`+`m.detail`，新增"离线·索引保留"可选 |
| settings.js:414-418 动作按钮 | `lib-scan / lib-scan-full / lib-mount / lib-archive / lib-delete` + `settings-mount-test`（"连接检测"，:417，其 `blocked: scanning \|\| (!local && !mounted)`）+ `settings-mount-edit` | webdav 的"挂载"语义 = 建缓存目录 + 探测连通，后端 `Mount()` 需按 kind 分派；:417 的禁用条件对 webdav 恰好合理（未挂载时不给测），按钮集合不动 |
| settings.js:401 空态提示 | "还没有音乐源。先添加本地目录或 NAS 共享…" | 补"或远程 WebDAV 目录"（三处文案同步） |

**入口与门禁**：`settingsRequireAdmin()`（settings.js:80）+ `settingsApplyAccess()`（:89-95）会在未解锁时把 `[data-settings-admin]` 元素 `disabled` 并挂 title「请先解锁管理员」；按钮统一由 `settingsButton()`（:78）生成，`opts.admin:true` 自动带上该属性与 `data-settings-task`（配合 `SETTINGS.busy`，:50）。→ 「添加远程源」按钮必须走 `settingsButton(..., {admin:true, task:"webdav:add"})`，绝不要自己写 `<button>`（否则 style-guard 与禁用逻辑双双漏网）。

**新文件方案**：放 `internal/web/assets/webdav.js`（约 350 行），因为 settings.js 已 985 行、且 `settings.test.cjs:48` 锁定了它的加载列表。新文件必须同时登记 4~5 处（详见 §1.9）：`index.html` 脚本槽位（`settings.js` 之后、`experience.js` 之前）、`web_test.go` 的顺序数组（当前 17 项）、`sw.js:STATIC_PATHS` + **bump `CACHE_VERSION`**、`i18n.test.cjs:158` 的文件数组、以及 `settings.test.cjs:48` 的 harness 列表。新 CSS 若加类必须被字面引用（style-guard 查死类），并受 `settings.css`（现 152 行）与内联 style ≤28 处、十六进制预算约束。

**流程**（照抄添加终端向导的步骤条形态：`WZ` 状态机 app.js:1207-1208、`wzStepsHtml()` :1242、`openModal(…, {narrow:true, onClose})` :1269、三步渲染 :1271/:1322/:1368；一个 modal 反复重入，不套 modal）：

```
第 1 步「连接」：地址 / 用户名 / 密码 / （高级 <details>：TLS 模式、路径编码、标签编码）
              [连接检测] → 成功：显示 "根目录可访问 · 支持分段读取 · DAV 1,2"
                          失败：I18n.message() 出语义码 + "Original diagnostic:" 原始诊断
第 2 步「浏览」：当前路径 + 面包屑（复用 .lb-crumbs，library-browser 已有）
              单层列表：目录项可进入；含音频的目录可"选中此文件夹"
              顶部 [上一级] [刷新]；底部状态 "共 N 项，已显示 M 项"
              加载中：行内置灰 + 复用 SETTINGS.busy（settings.js:50/78/94）
第 3 步「保存」：名称（默认目录末段）、编码、[保存并扫描]
              → POST /api/v1/mounts {kind:"webdav",…} → 成功后关闭 modal
              → 用现有 libMountAct(id,"scan")（app.js:3525）+ watchScan(id)（:3547）触发并跟进扫描，避免另写轮询
              → 已存在的同源 → result.reused → 提示"复用已有索引"（与 SMB 归档复用同款文案，见 settings.js:412）
```

细节约束：`openModal` 一次只有一个 → 三步都在同一 modal 内换 body；异步回调必须先存 `modalSeq`（app.js:334，:337/:358 递增）再比对，现成范式是 app.js:2135 取 `const modal = modalSeq` + :2149 `if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return` 的三重陈旧守卫；未解锁管理员时按钮已被 `settingsApplyAccess` 置灰（:94），无需再自造拦截；窄屏 modal 直接用 `.fullscreen-modal` 变体（style.css:614-623），浏览目录树在手机上是主要场景；SMB 添加弹窗 `openMountAdd()`（app.js:3485-3506）与 `submitMountAdd()`（:3507-3524）是"表单 + 错误占位 `#mnt-err` + 提交后刷新列表"的现成模板，字段/提示写法照抄即可。

---

## 6. 凭据安全

### 6.1 威胁模型（要防的是谁）

真实风险按优先级：① **数据库文件被拷走**——这不是假设：`DataDir` 默认值是 `./data`（config.go:141，相对进程工作目录），而本仓库工作区就在 `D:\OneDrive\文档\Music server`，只要从工作副本直接起服务，`data/hifihub.db` 就落在 OneDrive 同步根里，明文密码会被云同步；② 备份文件（已确认不含凭据 ✅，`ExportLibrary` 的 SELECT 排除 username/password/domain，maintenance.go:234）；③ 日志与错误消息泄漏；④ 非管理员读取 —— 这层**已经双重封死**：`Mount.Password` 带 `json:"-"`（library.go:54，注释 :6-7 明确"never serialized to API clients"），且 11 条 mount 路由**全部**是 `adminScope`（api.go:325-335，含 `GET /mounts`、`GET /mounts/{id}`），非管理员连列表都拿不到。→ WebDAV 沿用即可，无需新增门禁。

### 6.2 方案对比

| 方案 | 能还原原密码？ | 跨平台 | 可单测 | 密钥放哪 | 评价 |
|---|---|---|---|---|---|
| 维持明文（现状） | — | ✅ | ✅ | — | 对①完全无防护，且是把 WebDAV 账号交给公网服务器，风险高于 SMB 内网账号 |
| 只存哈希（play_access 式） | ⛔ 不能 | ✅ | ✅ | — | 不可行：每次请求都要重发原文 |
| **AES-256-GCM + 本机主密钥文件** | ✅ | ✅ | ✅ | `<DataDir>/keys/master.key` 0600 | ✅ **采用**（`crypto/aes`+`crypto/cipher` 是 stdlib，零新依赖） |
| Windows DPAPI（`CryptProtectData`） | ✅ | ⛔ 仅 Windows | ⛔ Linux/树莓派无法测 | 绑用户/机器 | 作为**可选增强**：用它包装主密钥，而不是直接加密凭据。`x/sys/windows` 已导出该函数（实测 `zsyscall_windows.go:1554` `CryptProtectData` / `:1570` `CryptUnprotectData`，`x/sys v0.50.0` 已是 go.mod:13 的直接依赖，零新增依赖） |
| 系统 keyring | ✅ | ⛔ Linux 需 Secret Service（无头树莓派没有） | ⛔ | — | 不采用 |
| 管理员口令派生（PBKDF2） | ✅ | ✅ | ✅ | — | ⛔ 管理员口令可改（`changeSettingsAdmin` 已支持），源会瞬间全部失效 |

### 6.3 推荐实现（P2）

```go
// internal/secretbox/box.go  （新包，约 120 行 + 全量单测）
func LoadOrCreate(keyPath string) (*Box, error)   // 32B crypto/rand；已存在则校验 len==32
func (b *Box) Seal(plain string) string           // base64(nonce(12) || AES-256-GCM(plain))
func (b *Box) Open(sealed string) (string, error) // nonce 长度/认证失败 → ErrKeyMismatch

// internal/library/credentials.go
// cred_cipher='plain' 时原样返回（兼容历史行与首次迁移）；'aes-gcm' 失败 → ErrCredentialUnavailable
```

- 密钥目录 `0700`、文件 `0600`。**Windows 上 `os.Chmod` 语义有限**，项目已有三段现成写法可照抄（`internal/secure/selfsigned.go`）：`keyFileMode = 0600` 常量（:35）、只在非 Windows 上 chmod（:275-277 目录、:373-376 文件）、加载时校验权限位但**仅在非 Windows 上生效**（:192-196 `runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0` → 直接拒绝加载）。→ 沿用同一策略并在文档/UI 说明"Windows 的 ACL 交给安装脚本/DPAPI 增强"。密钥目录名照 `config.go:163` 的 `MountCredDir = DataDir + "/cifs"` 惯例取 `DataDir + "/keys"`（新增 `Config.KeysDir`，env `HIFIHUB_KEYS_DIR`）。
- Windows 增强（可选，P2 后半）：`cred_dpapi_windows.go` 用 DPAPI 包裹主密钥 → 主密钥文件即使被拷走也无法在其他机器/其他用户下解开；Linux 侧退化为纯文件密钥。用构建标签隔离，保证 `go test ./...` 在两个平台都跑纯 Go 路径。
- **AAD 绑定**：`Seal` 时把 `mount_id` 作为 additional authenticated data，防止把 A 源的密文整行复制到 B 源。
- ⛔ 不要用管理员口令派生密钥：设置页本就支持改管理员口令（`settings_admin.go` 的 change-password 流程，路由见 api.go 的 admin 段），口令一换全部源瞬间失效。
- API 层继续 `json:"-"`，新增 `GET /api/v1/mounts/{id}/credential-status` → `{has_credential:true, cipher:"aes-gcm", updated_at:…}`，让 UI 能显示"已保存凭据（已加密）/ 待重新输入"。

### 6.4 日志与诊断纪律（有现成先例，必须照做）

- 给 webdav `Spec`/`Client` 实现 `Redacted()` 与 `String()`（照抄 cifs.go:87-106）。
- **绝不用 `req.URL.User` 携带凭据**：`net/http` 的错误串会包含 `url.URL.String()`，一旦带 userinfo 就可能出现在 `slog.Warn` 里。只用 `req.SetBasicAuth(user, pass)`，并且**URL 构造时强制剥离 userinfo**（§3.4 已加校验）。
- `Detail` 字段（`mounts.detail`，展示给管理员）与 `writeMountResult` 的 `detail` 必须过一道 `redact(err)`：截断 + 去 Authorization/URL 用户段。`api_errors_test.go:213-230` 已经证明密码不得出现在响应里 —— 保持这条测试通过即可。
- 单测必须新增一条"任意错误消息中不含 `Password` 字面量"的断言。现成写法在 `internal/library/sources_test.go:345-350`：`UpdateMount(... Password: "replacement")` 后 `json.Marshal(m)`，再 `if strings.Contains(string(b), "replacement") || strings.Contains(string(b), "password") { t.Fatal… }`（:350）——把 SMB 用例复制成 webdav 用例即可。

### 6.5 密钥丢失 / 迁移

| 场景 | 行为 | 依据 |
|---|---|---|
| 主密钥文件被删 | 该源 `status=error` + `credential_unavailable`，**索引、缓存、其他源全部不受影响**；管理员重输密码即恢复（`UpdateMount` 覆盖密文），无需重扫 | 沿用 `ArchiveMount` 的"保留索引"哲学（sources_test.go:254-259） |
| 整机迁移（含 DB 与 keys 一起拷） | 解密成功，源直接可用 | — |
| 只迁 DB（如恢复到另一台机） | 解密失败 → 同上，逐个源重输密码；备份文件本来就不含凭据 | maintenance.go:234/648 |
| 明文 → 密文升级 | 后台 `backfill` 逐行 `Seal` 并回写；**失败行保留明文不阻塞启动**，UI 提示"该源凭据尚未加密" | 仓库已有完全同构的先例：`backfillNodeSecretHashes()`（store.go:171，"Reopening covers legacy writes without replacing existing hashes…"）在 `additiveMigrate()` 末尾被调用（:149），另有 `backfillListeningSnapshots()`（:164 调用）。照它的形态写 `backfillMountCredentialCiphers()`：独立事务、只补 `cred_cipher='plain'` 的行、出错只 `slog.Warn` 不返回 fatal |

---

## 7. 扫描适配

### 7.1 唯一必要的重构：枚举层与提交层解耦

现状 `scanChanges` 的 walk 段（`filepath.WalkDir(root, …)` 在 library.go:783，闭包到 :960 结束，随后的 :961-966 是"全 deferred 硬失败"判定）把"发现文件"和"处理文件"绑在一起。建议**不重构 local/smb 代码路径**，而是抽出"处理一个候选文件"的闭包 + 抽出枚举接口：

```go
type scanCandidate struct { Rel string; Size int64; MtimeNS int64; IsDir bool; ETag string; Abs string }

// 返回 (changed, remaining(已扣除), seen, cueJobs, listingComplete, err)
func (s *Service) enumerateLocal(ctx context.Context, root string, resumeRel string, fn func(scanCandidate) error) (bool, error)   // 现有 WalkDir 逻辑原样搬进来
func (s *Service) enumerateWebDAV(ctx context.Context, c *webdav.Client, base string, resumeRel string, fn func(scanCandidate) error) (bool, error)
```

- 提交段（:974 `result.Removed = len(remaining)` → :1013 `s.db.BeginTx` 的删除循环、身份保留、`last_scan`）以及**增量谓词（:885：`!full && live && oldTrack.MtimeNS != 0 && oldTrack.MtimeNS == info.ModTime().UnixNano() && oldTrack.Size == info.Size()`）完全不动**，只是喂给它的 `info` 变成 `scanCandidate`。
- **锁的真实边界对远程源极其有利，必须照它的规矩写**：`scanChanges`（:620）全程只持 `metadataMu`（:621-622），walk 期间**不持** `sourceMu`；直到提交段才拿 `sourceMu`（:989-990），注释 :986-988 明写"The walk above is read-only over the source; only the commit phase needs exclusivity against mount lifecycle changes, so pushes and mount ops are not blocked for the whole scan"。→ 结论：**远程枚举可以慢，但绝不能在 :989 之后做任何网络 I/O**（同一段的 :991-992 注释就是为此把封面解析挪到事务之前："Resolve all cover art over the network BEFORE opening the transaction: the single-connection pool must not be held hostage by SMB reads"，配合 `store.go:41` 的 `SetMaxOpenConns(1)`）。`EnsurePlayable` 因此也不能在 `tx` 内调用（§8.3）。
- `EvalSymlinks`/`withinRoot`（:802-808，另有 :1544/:1548 的播放侧同款）在 webdav 枚举里由 `path.Clean` + 拒绝 `..`/绝对 href 替代 —— 这是安全等价物（防远端返回恶意 href 把 `rel_path` 写成 `../../etc/passwd`，因为 `rel_path` 之后会被 `filepath.Join(target, rel)` 用于缓存落盘，**这条必须做**）。现成可抄的两个校验器：`normalizeRelPath`（metadata.go:263-270：反斜杠→斜杠、`path.Clean`、去掉前导 `/`）与 `backupRelPath`（maintenance.go:386-396：`fs.ValidPath` + 逐段 `backupPathSegment`）。**`fs.ValidPath` 本身就拒绝 `..` 段与前导斜杠**，直接复用它做远端 href 的入库前校验最省事，也保证与备份导入校验一致。
- 改动风险由既有测试兜底（重构后必须全绿，逐条对应本次改动的语义）：`sources_test.go:17 TestLocalSourceLifecycleNeverCallsSMBOrDeletesFiles`（证明生命周期不碰 SMB、不删文件）、`:129 TestLocalScanChangesIncrementalAndFull`、`:219 TestArchiveSourceAndReAddPreserveIndex`、`:370 TestScanDoesNotFollowSymlinks`；`scan_tolerance_test.go:22/73/117` 三个 deferred 用例（不可读、遍历中被改、全不可读硬失败）；`library_test.go:1297 TestScanResumesFromPersistedCursor`、`:1322 TestPlaybackPathNotBlockedByScanLock`（后者正是"扫描持锁期间播放仍可用"的现成断言，远程源必须保持）；`reconnect_test.go:9/35`（启动重连只恢复 mounted 源、无凭据时报错不崩）——`credential_unavailable` 的行为应照 `:35` 那条的语义扩展。这六组是本次重构的回归护栏。

### 7.2 增量判定：`mtime_ns + size` 够用吗

直接用 `getlastmodified` 会得到**秒级** mtime。风险场景：远端在同一秒内替换文件且大小恰好相同 → 漏检。缓解（按代价递增）：

1. **MVP：`mtime + size`**（与本地源完全同构，零新逻辑，测试可复用）。
2. P2：`tracks` 加 `etag TEXT` 列（走 `addColumnIfMissing`），谓词加 `|| (old.ETag != "" && old.ETag != entry.ETag)`。注意这会让"仅 mtime 相同"的文件也重读标签 → 需要新的等价测试证明未变文件仍不重写。
3. 服务器时钟偏移（NAS 时钟错 2 小时很常见）不会导致误删，只会导致一次"全量重读" → 可接受；但**首轮必须把远端 mtime 原样落库**，之后只做同源自比。

### 7.3 绝不误删索引（本方案最重要的安全属性）

远端"看起来空了"的原因比本地多得多：密码失效后某些网关返回 200 + 空集合、临时配额、Alist 缓存未热、部分目录 403、服务器只允许 1 个并发会话。**现有 6 道闸有 2 道在 WebDAV 上失效**：

| 现有闸 | WebDAV 上是否有效 |
|---|---|
| :631 `m.Status != StatusMounted` → `ErrNotMounted` | ✅ |
| :635 `mounts.Check(ctx, m.Target)`（仅 `m.Kind != "local"` 时走，:634） | ⚠️ 需给 `Backend` 加 webdav 实现，且语义要更强 |
| :639 `localDirectory(m.Target)`（缓存根目录，`Mount` 时已创建） | ✅ 但只能证明"目录在"，不能证明"远端可达" |
| :961-966 `result.Deferred>0 && Added==0 && Updated==0 && Unchanged==0` → 硬失败 | ✅ |
| :1094 `os.SameFile(rootInfo, finalRoot)`（`finalRoot` 来自 :643 的 `rootInfo` 重新 stat） | ⚠️ 对缓存目录恒真 → **必须换成远端一致性证明** |
| 删除比例阈值 | ⛔ **全仓不存在**（删除集合就是 :974 `result.Removed = len(remaining)`，随后 :1021-1026 逐行 `DELETE FROM tracks`，中间没有任何比例判断） |

新增三道（全部集中在 webdav 分支，不改 local/smb）：

1. **完整性标记**：`enumerateWebDAV` 只有在**每个需要递归的目录都成功返回 207** 时才置 `listingComplete=true`。任何目录失败 → 该子树所有条目 `delete(remaining, rel)` + `result.Deferred++`。现成语义模板就在游标续跑处：:858-860 的注释写着"Already processed before the interruption: keep the index row and move on without re-probing over the network"并 `delete(remaining, rel)` + `result.Unchanged++`；:824 也有一段"跳过整棵已走过的目录时对 `remaining` 逐键删除"的写法可照抄（但远程要的是 `Deferred` 而非 `Unchanged`）。且 **`listingComplete=false`**。
2. **删除闸门**：提交段 `if m.Kind == "webdav" && !listingComplete { 跳过 :1021 的删除循环，result.Removed=0 }`。即"没把握就不删"，把删除留到下一轮完整的 walk。
3. **规模突变保护**：`if m.Kind=="webdav" && len(remaining) > 0 && len(remaining) >= len(previous)*9/10 && len(previous) >= 20 { 放弃删除 + status=error + webdav_listing_failed }`。这是本仓第一道"删除比例阈值"，**对远程源才启用**（本地源保持现有语义不变，避免破坏既有测试）。
4. 提交前把 :1086 的 `mounts.Check` 换成 webdav 版 `Stat(root) == collection && 至少 1 个子项可读`。

配套：`ScanResult`（library.go:68-81）增加 `Skipped bool \`json:",omitempty"\``（沿用 `Deferred` 的 `omitempty` 手法，:75-79 的注释明确写了"omitempty keeps stored scan_result JSON stable"——老库的 `scan_result` JSON 不能被新字段破坏），用于在 UI 上显示"本轮因源不完整已跳过清理"。

⚠️ **一个必须绕开的现成行为**：`ScanChanges`（:543）在 `scanChanges` 返回 error 时，如果 `InterruptedScan()` 报告的游标属于本源就 `clearScanCursor()`（:552-554，实现见 :248-249 的全局 `DELETE`）。也就是说：**远程源一旦以硬失败收场，整轮已走完的游标被抹掉，下一轮从头再来**（对 3 万文件的网盘源就是几十分钟白跑）。所以"源不可达/凭据失效"应当返回**软结果**（`ScanResult{Skipped:true}` + `status=error` 单独写，而不是 `return err`），只有"配置本身非法"才走硬失败。这条写进 P1 的验收点。

### 7.4 元数据获取：Range 头部读取（推荐）+ 兜底

给 `internal/media` 开两个导出入口（改动小、可单测、不影响现有 path 版本）：

```go
func ProbeReader(r io.ReaderAt, size int64) (ProbeResult, error)   // 复用 headRead 读取 + Probe(head,size)
func ReadTagsReader(r io.ReaderAt, size int64, encoding string) (Tags, error)  // 直接转调已存在的 readTags(tags.go:69)
```

`scanChanges` 里把 `scanProbe`/`ReadTagsWithEncoding` 的调用改成一个 seam：

```go
type sourceReader interface {                 // local/smb 用 *os.File；webdav 用 *webdav.Object
    io.ReaderAt
    Size() int64
}
```

- **Ogg/M4A 兜底**（`needsAudioMeta` tags_formats.go:222 → `audiometa.Open(path)` 无 reader 入口）：
  - 方案 ①（推荐，MVP）：把该文件**下载到临时文件**（`<DataDir>/tmp/`）后调现有 `readAudioMetaTags(tmpPath)`，用完即删。Ogg/Opus/M4A 都是有损格式（常见 5–12 MB），一次性代价可接受，且**零第三方改动**。
  - 方案 ②（P3）：像 `third_party/flac` 那样 vendor `audiometa` 并导出 `OpenReader`（上游 `openReader` 已存在，约 5 行）。收益是省掉整文件下载，成本是第 5 条 `replace`。
- **封面**：MVP 阶段对 webdav 源的封面走"内嵌 → 边车"两段，但都改成"先 Range 取头部/列目录（该目录的 PROPFIND 结果其实已在枚举阶段拿到，可直接复用清单判定边车候选，避免 `cover.go:125/139` 的两次 `os.ReadDir`）"。M4A 的 `moov` 在尾部时**不要**在扫描期做（请求数不可控）→ 首轮跳过、记 `cover_deferred`，P2 用"播放时补封面"策略。
- **MQA**（`mqa.DetectFile(p)` 在 library.go:910，前置条件 :908 `!pr.MQA && pr.Codec=="flac" && pr.Channels==2 && mqaRate(pr.Rate)`，需要解码前几秒 PCM）：MVP 对 webdav 源**不做 MQA 检测**（置 `MQAChecked=true, MQA=false` 会让 UI 说"不是 MQA"，不可接受）→ 正确做法是保持 `MQAChecked=false` 并在 UI 显示"未检测"，P2 用缓存文件补检测。
- **CUE**：`newCueJob`（cue.go:27）读 `.cue` 文本（小文件，Range 整取即可）；`resolveCueAudio`（:41）的 `os.Stat`/`os.ReadDir` 换成 §7.1 的清单查询 —— 清单已经包含同目录全部条目，天然支持大小写不敏感回退（:54-67 那段逻辑可以直接对 map 做）。

### 7.5 首轮成本与游标

- 首轮 = 递归 PROPFIND（约 1 请求/目录）+ 每文件 1–2 次 Range。1000 专辑 × 12 曲 ≈ 12000 文件 → **约 12000–36000 次请求**。局域网（RTT 1 ms）约 3–15 分钟；外网（RTT 50 ms）串行要 10–30 分钟，**必须靠 §4.6 的并发（默认 4）压缩到 3–8 分钟**。
- 游标机制（每 256 个文件 `s.saveScanCursor(id, rel)`，library.go:875-879；读取 :231-241，写入 :243-245，清理 :248-249）对远程**价值更大**：目录级 `SkipDir` 续跑（:816-832）与文件级 `rel <= resumeRel` 跳过（:856-865，注释 :858-859 明写"without re-probing over the network"）语义直接适用。**但游标是全局单键**（`scan_cursor_mount` + `scan_cursor_rel` 各一行 `server_state`）→ 多个远程源并发扫描会互相覆盖，靠"单扫描槽"保证安全（§7.6 第 1 条）；P2 改成每源一键。

### 7.6 与定时增量扫描的配合

五个已知约束（全部实测过，锚点在 `internal/library/autoscan.go`，除非注明 `library.go`）：

1. `MarkScanStarted`（library.go:213-221）是**全局唯一槽**（判 `s.prog.Running`），`pass()` 抢不到槽时直接 `return retry`（autoscan.go:371-374）——注释 :347-349 写得很明白："a busy slot ends the pass"。→ **一个慢的远程源会让排在其后的所有源整轮不扫**。缓解顺序靠 `ListMounts()` 的天然次序（注释 :346 "oldest configuration first"），新建源自然是最后，MVP 无需改动；P2 引入"每源一个槽 + 全局并发 2"（`MarkScanStarted` 改为按 mountID 记账），并把游标键改成 `scan_cursor_mount/<id>`。
2. **`Deferred>0` → 1 分钟后重来**，这对远程源是风暴：`pass()` 末尾 `if res.Deferred > 0 { a.retrySoon[m.ID] = true; retry = true }`（:384-388），调度循环 `if retry && opts.DriftDelay < next { next = opts.DriftDelay }`（:442-444），而 `defaultAutoScanDrift = time.Minute`（:35）。远程源只要有一轮出现任何 deferred（网络抖动、远端限流都算），就会被**每分钟重扫一次**。→ webdav 分支必须把"远端不可达/凭据失效"记为 `Skipped` 而**不是** `Deferred`（§7.3 的软失败正好一并解决此事），否则等于给自己上了一个 1 分钟 DDOS。
3. 增量最小间隔来自 `Interval`（注释 :22-24：既是两轮间隔也是"源上次成功扫描的最小年龄"，默认 30 分钟 :34）；`due := m.LastScan <= 0 || minAge <= 0 || now-m.LastScan >= minAge`（:369），且注释 :366-368 明说"刚失败的源 `last_scan` 仍是上次成功值 → 一直保持 due"。→ 失败退避仍需新增：给 `mounts` 加 `next_try_at INTEGER`，`pass()` 的 `due` 判定追加 `&& (m.NextTryAt <= 0 || now >= m.NextTryAt)`，失败时按 `min(2^n · Interval, 6h)` 退避，避免把网盘打成封号。
4. `metadataMu` 全程持有（`scanChanges` :621-622）→ 一轮 10 分钟的远程扫描期间，**AddMount/UpdateMount/Mount/Unmount/Archive/Delete/元数据整理全部阻塞**——它们入口都拿同一把锁（:290/:378/:399/:459…，随后再拿 `sourceMu`）。管理员在 UI 上点了没反应 = 体验事故。缓解：MVP 必须在 UI 提示"扫描进行中，源管理暂时不可用"（现有 `SETTINGS.busy` + `m.detail` 已部分覆盖，见 §5.3 的 :404/:414-418）；**播放不受影响**（提交段才短暂拿 `sourceMu` :989，且 `PlaybackPath` 刻意不取它，:1510-1512 注释 + `library_test.go:1322 TestPlaybackPathNotBlockedByScanLock` 断言）。P2 把 `metadataMu` 拆成"每源锁 + 全局索引锁"。
5. 启动时序对远程源友好，可直接复用：`StartDelay = 2 * time.Minute`（:36）先让开机工作（中断扫描续跑、`Reconnect`）用完磁盘。但 `Reconnect` 本身必须给单源加超时（见 §7.7）。

### 7.7 状态机

```
unmounted ──Mount()──▶ mounted ──Scan──▶ mounted (+scan_result)
    ▲                    │
    │                    ├─ PROPFIND 失败/凭据失效 ─▶ error (detail 语义码)
    │                    │                             └─ Reconnect/重试成功 ─▶ mounted
    └──────Unmount───────┘        （缓存与索引保留，可播放已缓存曲目）
任意状态 ──ArchiveMount──▶ archived（凭据抹掉、索引与统计保留）──AddMount(同源)──▶ 复用同一 id
```

`Reconnect`（library.go:433-454）先 `ListMounts()`，对 `m.Status != StatusMounted` 的源直接 `continue`（:438-440），其余**串行**调用 `s.Mount(ctx, m.ID)`，失败只把 `err.Error()`/`mounted.Detail` 收进 `failures`（:445/:449）。→ webdav 自动纳入，但有三个必须处理的点：① **无单源超时**：一个公网 WebDAV 卡在 TCP 连接（或 §4.6 的 3 次重试 × 10 s）就会拖住开机，必须给 `Reconnect` 的每次 `Mount` 包一层 `context.WithTimeout(5s)`；② `failures` 字符串会上报给调用方并可能进日志 → 正是 §6.4"绝不用 `req.URL.User` 携带凭据"的理由（错误串常含 `url.URL.String()`）；③ 远程源启动即失败应保持 `status=mounted` 之外的中性态并保留索引（推荐沿用 `unmounted` + `detail`，别让开机日志把"网盘 token 过期"渲染成源损坏）。

---

## 8. 播放适配

### 8.1 约束回顾

- 终端只收 PCM，服务端是唯一读文件者 → **"反向代理给终端"这个选项不存在**。
- 三个消费点都是 path（zatserver.go:720 / :1297、lyrics.go:62）+ 全部 `decode.Open(path)`。
- seek = 关闭解码器 + 重新 `PlaybackPath` + 重开（zatserver.go:1111-1130）→ 高频调用，**不能每次 seek 都重下**。
- 泵由 DAC 时钟节流（zatserver.go:1084-1093：`if e.bufferedEstimateMS() <= paceMaxMS { break }` + `time.After(40 * time.Millisecond)`）→ 读盘延迟直接体现为"卡顿"。**项目已经为网络挂载踩过两次坑并留下了带注释的对策**，直接引用即可：`extractLyricsBounded`（lyrics.go:106-124，:103-105 注释"reads … off the source mount with a hard deadline so a stalled network share cannot hang the request"，6 s 超时在 :121）与 `detectMQABounded`（定义 zatserver.go:616，调用 :729-734，:726-728 注释写着"has been observed to stall indefinitely on a dead SMB handle"）。→ WebDAV 的 `EnsurePlayable` 必须同样有硬超时 + 有界并发（`select default` 跳过，而非排队）。

### 8.2 方案对比（这是用户点名要的表格）

| 指标 | **C1 播放前整文件物化（推荐 MVP）** | C2 顺序前缀物化 + 增长文件 | B 真流式 Range 解码 |
|---|---|---|---|
| 首声延迟 | 局域网 3–5 s / 外网 30–120 s（50 MB FLAC @5 Mbps） | 局域网 <1 s / 外网 3–10 s | 最低（约 100 KB 起解） |
| 改动面 | **最小**：新增 `EnsurePlayable`，`PlaybackPath` 与 `decode` 零改动 | 中：需保证解码器不会读到未写完的尾部（WAV 可，FLAC/DSF 不可靠） | **大**：`media.ProbeFile`/`ReadTagsWithEncoding`/`audiometa.Open`/`decode.Open`/`OpenSegment`/DSF-DFF `ReadAt`/ffmpeg `-i` 全要开 reader 分支；CGO libFLAC 需 `seek callback` 适配 |
| seek | ✅ 本地，瞬时 | ⚠️ 目标超过已下载前缀 → 阻塞等待或回退重下 | ⚠️ 每次 seek = 新 Range 会话；FLAC 需索引 → 反复读头 |
| DSD/DoP | ✅ | ⚠️ DSF `ReadAt` 块跳读，增长文件语义复杂 | ⚠️ 需 `Accept-Ranges` + 大量小请求 |
| 磁盘占用 | 缓存上限内 | 同 | 0 |
| 断网后 | ✅ 已缓存可播 | 部分 | ⛔ 立刻失败 |
| 与 handoff/队列推进 | ✅ 无耦合 | ✅ | ⚠️ 目标设备切换会重开新流 |
| 失败可观测性 | 高（下载是显式步骤，能报进度） | 低 | 低（混在解码错误里） |
| **结论** | **MVP 采用** | P3 可作为体验优化 | 不采用（投入产出比最差） |

### 8.3 缓存布局与物化

```
<DataDir>/webdav/<mnt-id>/<rel-path>          ← 与远端目录结构 1:1，因此 target+rel 映射平凡
<DataDir>/webdav/<mnt-id>/<rel-path>.part     ← 原子写（先例：coverstore.go:107-133 的 CreateTemp(".part-*")→校验 size→Rename；崩溃残留由 :239-241 的清扫回收；play_access.go:141/:148 的 Sync+Rename 同款）
<DataDir>/webdav/<mnt-id>/.state              ← 可选：缓存版本、上限、淘汰统计
```

- 新增 `func (s *Service) EnsurePlayable(ctx context.Context, trackID string) (string, error)`：解析 `PlaybackPath` 期望路径 → 若本地文件存在且 `size`/`mtime_ns` 与 `tracks` 行一致则直接返回；否则下载到 `.part` → `fsync` → `Rename`（原子，避免读到半截文件）→ 再返回 `PlaybackPath`。
- 在 zatserver 的 3 个调用点**之前**插一次 `EnsurePlayable`（不修改 `PlaybackPath` 本身，保住它的"纯读、不持 `sourceMu`"契约和 `library_test.go:1322`）：zatserver.go:720 前、`openTrackDecoder`（:1296-1305，内部 :1297 调 `PlaybackPath`）里对远程源命中缓存则跳过、lyrics.go:62 处对远程源若未缓存则**直接返回"歌词不可用"**而不是触发整文件下载（歌词不该阻塞播放）。
- ⚠️ **seek 会重新走 `PlaybackPath`**（`queueStep`/pump 的 seek 分支在 zatserver.go:1111-1113 调 `s.openTrackDecoder`）→ 若缓存未命中就重下，用户每拖一次进度条就重传 50 MB。`EnsurePlayable` 必须以"本地命中即返回"为第一优先，并且**下载中不持有任何 DB 连接/锁**。
- 失败 → 新错误码 `webdav_fetch_failed`（§5.2 已登记），UI 按现有 `detail()` 机制显示（i18n.js:78-87：`summary + " · " + t("core.diagnostic", {detail})`）。
- 单曲下载超时：`min(10min, size/预估带宽 + 30s)`，与 `update/fetch.go:34` 的 `Timeout: 10 * time.Minute` 同量级。**不要用 `http.Client.Timeout` 兜大文件**（§4.6 已说明）。
- 播放期禁止持有 DB 连接（`store.go:41` `SetMaxOpenConns(1)`）——`EnsurePlayable` 必须是"先查库、释放、再下载、再查库"，绝不能在 `tx` 内做网络 I/O。铁律的现成注释在两处：library.go:991-992（"the single-connection pool must not be held hostage by SMB reads"）与 :1510-1512（`PlaybackPath` 不得取 `sourceMu`，否则"pushes would queue behind a forty-minute scan"）。

### 8.4 空间水位与淘汰

- 新配置：`HIFIHUB_WEBDAV_CACHE_DIR`（默认 `DataDir/webdav`）、`HIFIHUB_WEBDAV_CACHE_LIMIT`（默认 **50 GiB**）、`HIFIHUB_WEBDAV_CONCURRENCY`（默认 4）。本仓 Windows 服务端的 `DataDir` 默认落在 `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data`（INSTALL.md:129-137，环境表 :95）→ **必须文档提醒 C 盘容量**，并允许指到别的盘。写法照 `config.go:162-163` 的 `MountDir`/`MountCredDir`（`env("HIFIHUB_MOUNT_CRED_DIR", c.DataDir+"/cifs")`），**同时把三行补进 INSTALL.md:95 那张环境表**（该表是本仓唯一的部署事实来源）。
- 淘汰：按 `atime`（每次 `EnsurePlayable` 成功后写 `<rel>.atime` 或 `cache_bytes` 记账）做 LRU，后台 goroutine 在 `sourceMu.TryLock()` 成功时清扫（复用 `coverstore.go:232` 的 `WalkDir` 统计写法与 `pruneCovers`（library.go:1306-1324，先查孤儿 hash 再 `Remove`）/`coverStore.Usage()`（coverstore.go:230，一次 Walk 得出文件数与字节数）的心智模型 —— **容量展示不用新建记账表**）。低于高水位(85%)不动，超过高水位清到低水位(70%)，**永不删除正在播放曲目所在目录**（`s.ScanProgress()`/播放态可判定，沿用 `TryLock` 的"忙就跳过"语义，见 maintenance.go:591/:835）。
- 记账列 `mounts.cache_bytes`（§3.3 已给出），由清扫任务重算，避免每次下载都写库。
- 删除源（`DeleteMount` library.go:398）必须连带清缓存目录；归档（`ArchiveMount` :377）**保留**缓存（与"保留索引"一致，sources_test.go:219 那条测试断言的就是"归档不删数据"）。

### 8.5 预取（P2）

- 队列推进是 `queueStep`（zatserver/queue.go:573-629）末尾的 `return s.StartPlayDevice(ctx, target.NodeID, ids[next], …)`（:628），首曲另有 :506/:542 两处 → 天然的"下一首"信号：当前曲目开始播放即后台 `EnsurePlayable(next)`，限并发 1，可被取消（并发闸的现成范式就是 `s.detectSem` + `select default` 的"忙就跳过"，zatserver.go:616-622）。
- 专辑级顺序播放时命中率极高（局域网几乎零等待）；DSD 大文件（DSF 500 MB+）预取要额外判断剩余空间，空间不足时降级为"按需下载"并提示。

---

## 9. 权限、SSRF、重定向与不可信远端

**权限边界（明确、无需新机制）**：11 条 `mounts` 路由全部 `adminScope`（api.go:325-335），新 `remote/test`/`remote/browse`/`{id}/browse` 同样 `adminScope`。三层注册器（api.go:124/128/132）保证 `adminScope` = `withAudit` + `requireSettingsAdmin`（settings_admin.go:571-582：先 `settingsRequestAllowed` 再查 `admin.authenticated`，未登录 401 `settings_login_required`）。凭据 `json:"-"`（library.go:54）不回显。前端三重阳锁：`settingsRequireAdmin()`（settings.js:80-83，未解锁时弹 toast「请先在设置页解锁管理员；只读浏览不受影响。」并返回 false）+ `settingsApplyAccess()`（:89-95，把 `[data-settings-admin]` 置 `disabled` 并挂 title）+ `settingsButton()` 生成时即写 `disabled`（:78）；非管理员整页还显示 `只读浏览` 徽章（:216）。管理写还要求安全上下文（HTTPS 或回环，`allowPrivateHTTP`/`HIFIHUB_ADMIN_ALLOW_HTTP` 时才放行私网明文，settings_admin.go:194-199/:232-235）——**这条对 WebDAV 有额外含义**：管理员从局域网用 `http://` 访问且未开该开关时，连"连接测试"都会 403，UI 要把这个码翻成可操作的指引（词条已含变量名，够用）。

**SSRF 取舍（需要用户拍板，这里给推荐）**：

- 事实：能添加 `kind='local'` 源的人已经可以让服务端读**任意绝对路径**（`localDirectory` 只校验绝对路径 + 是目录，sources.go:18-34），且 `importlocal.go:39-41` 也能让服务端读任意本机文件并计算哈希。**管理员权限 ≫ 内网读权限**。在这种模型下再对 WebDAV 施加"禁内网"限制，**防护收益接近 0，而"挂家里/公司 NAS 的 WebDAV"恰恰是主场景**，一旦屏蔽 `192.168.0.0/16`、`127.0.0.1`、`169.254.169.254` 会直接废掉功能（本项目的服务端与 NAS 通常就在同一内网段）。
- 推荐策略：
  1. **允许内网与本机地址**（默认）；提供 `HIFIHUB_REMOTE_SOURCE_ALLOW_PRIVATE=true` 与 `=false` 两档，`false` 时拒绝私网/环回/链路本地，给"公网暴露的服务端 + 低信任管理员"场景使用。
  2. 无论哪档都强制：scheme ∈ {http,https}、URL 不含 userinfo/query/fragment、端口显式白名单以外允许但**拒绝 0/负数**、Host 不得是 IPv6 区的字符串注入（用 `url.Parse` + `net.SplitHostPort` 复核）。
  3. **不盲目跟随重定向**：默认 `CheckRedirect` 返回 `http.ErrUseLastResponse`（现成写法见 discovery/peer.go:74，update/fetch.go:35 也是自定策略），把 3xx 转成"目标已变更，请确认新地址"的错误让管理员显式确认；若要支持跳转，复用 `validateAssetURL`（update/fetch.go:75）的思路做**同源钉扎 + 私有网段再判定**（跳转后重新过策略，防止"公网 URL → 302 → 169.254.169.254"）。
  4. 响应体大小上限：PROPFIND body ≤64 MiB；标签读取 ≤`maxTagBytes`(1 MiB，tags.go:32)；封面 ≤`maxCoverBytes`(8 MiB，cover.go:30) —— 防止远端把服务端内存打满。
- **不可信远端内容的二阶风险**（这才是真风险，且现有代码已经处理过同类问题）：`rel_path` 由远端给出，会被用于 `filepath.Join(target, rel)` 落盘。必须走 `backupRelPath`（maintenance.go:386-396，内含 `fs.ValidPath` + 逐段 `backupPathSegment`，拒绝绝对路径、`..`、反斜杠、控制字符与 Windows 保留名）式校验 —— **而且这不是可选项**：`playbackPath` 已在 :1529 用 `backupRelPath(t.RelPath)` 把关，非法 rel 的曲目根本播不出来；扫描期不校验就会产出"索引里有、播放时炸"的死行。`sidecarParent` 的 UNC 尾分隔符怪癖（library.go:1269-1271 注释，函数 :1273）在 webdav 分支里不复现（因为 target 是本机目录），但**专辑名/文件名进入搜索索引与拼音排序**（`artist_index`、`go-pinyin`）时应与本地文件同等级对待，无额外风险。封面字节走 `http.DetectContentType`（covers.go:67）+ `IsCoverHash`（coverstore.go:81）白名单，已具备（`internal/api/media.go:252-267` 的 `coverGuard`：nosniff + CSP sandbox 写法要照抄给任何新增的字节回显端点）。

---

## 10. 错误与状态一览

| 场景 | 扫描里 | 播放里 | UI（源卡片 / 弹窗） |
|---|---|---|---|
| 连接不上（DNS/拒绝/超时） | 整源软失败 `webdav_unreachable`，**不删任何行** | `webdav_fetch_failed` | 状态徽标 `连接异常`（settings.js:406 已有的措辞）+ `m.detail` 原始诊断（:413 渲染 `.settings-source-detail`）；按钮自动变`重新连接`（:416 的三元 + settings.test.cjs:474 那条测试在 :485 断言 `/重新连接/` 字串） |
| 认证过期 / 密码被改 | 同上不删；连续 N 轮后置 `error` 并停止重试（`next_try_at` 退避） | 失败 | `credential_unavailable` / `webdav_auth_failed` → 卡片上给"需要重新输入凭据"提示（不显示密码）；编辑弹窗（settings.js:544）的"密码留空保留"逻辑对 webdav 同样适用 |
| 目录被删/改名 | 子树全部 deferred；整轮 `listingComplete=false` → **跳过删除** | 未缓存的曲目失败 | `webdav_listing_failed` + `本轮跳过索引清理`（新 `ScanResult.Skipped`） |
| 不支持 Range | 单文件 deferred，超阈值整源失败 | 失败 | `webdav_range_unsupported`（明确建议改用 SMB/本地） |
| 远端限流 429 | 退避重试 3 次后 deferred | 播放失败（预取让常见情形无感） | 记录在 `mounts.detail`，UI 不弹骚扰式 toast |
| 服务器返回超大集合 | 首轮很慢但不失败 | — | `webdav_listing_too_large` 只在 browse 弹窗触发，提示"选更具体的子目录" |
| 证书不受信 | 挂载/测试阶段失败 | — | `webdav_tls_untrusted` + 提供"查看指纹并信任"（写 `cert_pin`） |
| 缓存空间不足 | 不影响扫描（扫描不下载整文件） | `webdav_cache_full` | 设置里给"缓存占用 X / 上限 Y + 立即清理"（容量直接取 `coverStore.Usage()` 同款算法，无需新表） |
| 源离线但已缓存 | — | ✅ 正常播放；但 `playbackPath` 在 :1526-1528 用 `m.Status != StatusMounted` → `ErrNotMounted` 拦截，所以**离线时不要把状态改成 unmounted**，改成 `mounted` + 警告，或新增 `degraded` | `已缓存可播放，源暂时不可达` |
| 非管理员访问 | 后端 401 `settings_login_required`（settings_admin.go:577-580） | — | 按钮在渲染时即 `disabled`（settings.js:78/:94）+ 点击弹 toast「请先在设置页解锁管理员；只读浏览不受影响。」（:82）；整页显示 `只读浏览` 徽章（:216） |
| 局域网 http 明文管理 | 403 `settings_secure_context_required`（settings_admin.go:232-235） | — | 提示语已含 `HIFIHUB_ADMIN_ALLOW_HTTP`，WebDAV 弹窗要把该码原样透出，不要伪装成"网络不通" |

---

## 11. 分阶段计划与工作量

### P0 · 契约与骨架（0.5–1 人日）

| 项 | 内容 |
|---|---|
| 改动 | `store.go` 加 6 列；`library.Mount`/`AddMountRequest` 加字段；`mountCols`、`INSERT`、`UpdateMount`；`sources.go` 新增 `case "webdav"` + `sameSource` 分支；`config.go` 加 `WebDAVCacheDir/Limit/Concurrency/AllowPrivate` |
| 新增 | `internal/webdav/`（空壳 + `httptest` 假服务器骨架）；§5.2 全部错误码 + `i18n-errors.js` 三语条目 |
| 测试点 | `go test ./internal/store ./internal/library`（迁移幂等：跑两次 `migrate()`）；`TestAPIErrorDictionaryCoverage` 绿 |
| 产出判据 | 旧库升级无报错；`kind='webdav'` 能被拒绝但不影响现有源 |

### P1 · MVP：能加、能选目录、能扫、能播（5–7 人日）

| 子项 | 人日 | 关键文件 |
|---|---|---|
| WebDAV 客户端（Options/PROPFIND/List/Stat/Object+Range/编码/TLS/重试/并发） | 1.5 | 新建 `internal/webdav/*.go` + 4 个 `_test.go` |
| 扫描枚举层 `enumerateWebDAV` + 三道删除闸 + **软失败**（不可达/凭据失效返回 `Skipped` 而非 `err`，避免 :552-554 抹掉游标、避免 :384-388 的 `Deferred>0 → 1 分钟后重扫`风暴） | 1.5 | `library.go`（walk 段拆分）、`sources.go`、新建 `internal/library/remotesource.go` |
| `media.ProbeReader` / `ReadTagsReader` + ogg/m4a 临时文件兜底 | 0.75 | `internal/media/probe.go`、`tags.go`、`tags_formats.go` |
| `remote/test` + `remote/browse` + `{id}/browse` 端点 | 0.75 | 新建 `internal/api/remote_source.go`、`api.go` 注册 |
| 前端三步弹窗（新 `webdav.js`）+ `settingsMountKind` 三分支 | 1.5 | 新建 `internal/web/assets/webdav.js`，改 `settings.js:365/366/401/406/409-418/544`、`app.js`（SMB 弹窗 :3485-3524 作为表单模板；复用 :251 的 `api()` 以带 JSON 头）、`index.html`、`sw.js`（**bump CACHE_VERSION**）、`web_test.go` 顺序数组、`i18n.test.cjs:158`、`settings.test.cjs:48`、`i18n-settings.js` |
| 缓存物化 `EnsurePlayable` + zatserver 三处接入 | 1 | 新建 `internal/library/webdavcache.go`，改 `zatserver.go:720`、`openTrackDecoder`（:1296-1305）、`lyrics.go:62/70`（远程未缓存直接返回不可用） |
| 测试与文档 | 0.75 | 新增 `internal/library/webdav_scan_test.go`（复刻 `sources_test.go:129-218` 语义 + 误删防护用例）、`internal/api/remote_source_test.go`（含 `webdavErrorCode` 字面量映射，让 `TestAPIErrorDictionaryCoverage` 真正扫到）、`internal/web/webdav.test.cjs`；`CHANGELOG.md` 双语条目；`PROTOCOL.md §12/§14` 补错误码与默认值行；`INSTALL.md:95` 环境表补 3 个变量 |

**MVP 验收**（必须逐条实测）：添加 WebDAV 源 → 浏览并选中含 3 张专辑的目录 → 保存并扫描 → `ScanResult` 计数正确 → 音乐库能浏览/搜索/看到专辑 → 点播放能在局域网下出声（含 seek、下一首自动推进、handoff 到其他终端）→ 停止服务端并断网后已缓存曲目仍可播 → **删除远端某个文件后下一轮扫描只删该行，不会清空索引** → `go test ./...` + `node --test internal/web/*.test.cjs` 全绿。

### P2 · 完整版：凭据、缓存管理、离线状态、错误恢复（4–6 人日）

| 子项 | 人日 |
|---|---|
| `internal/secretbox` + AES-GCM 落库 + 明文回填迁移 + Windows DPAPI 包裹（构建标签隔离） | 1.5 |
| 缓存水位/LRU/记账/管理端"缓存占用 + 立即清理"卡片 | 1 |
| 下一首预取 + 失败退避 `next_try_at` + 429/Retry-After 精细化 | 1 |
| 每源扫描槽 + 游标键按源分离（改 `MarkScanStarted`/`server_state` 语义） | 1 |
| `etag` 第三指纹、封面/歌词/MQA 补齐、MQA 从缓存文件补检测 | 0.75 |
| 窄屏适配、新增 e2e `e2e/remote-source.spec.js`（现有 spec 只有 controller/i18n/login/navigation/play-access/pwa/terminal，**没有 settings-folders**；复用 `e2e/lib/harness.js:21 openConsole` + `:27 openSettings`）、三语 README/INSTALL 更新 | 0.75 |

### P3 · 可选演进（3–5 人日，可不做）

顺序前缀物化降首声延迟（1.5）；vendor `audiometa` 走真 ReaderAt（1）；远端变更的第二触发源（轮询 `getetag` 差异而非全量 walk，与另一份"增量监听"调研合并，1.5）；多 WebDAV 源并发扫描与带宽配额（1）。

### 成本汇总

| 阶段 | 人日 | 交付 |
|---|---|---|
| P0 | 0.5–1 | 契约 + 迁移 + 骨架 |
| P1 | 5–7 | **可用 MVP** |
| P2 | 4–6 | 生产可托付 |
| 合计（不含 P3） | **≈10–14 人日** | — |

### 风险与应对

| 风险 | 等级 | 应对 |
|---|---|---|
| 远端返回"看起来合法的空集合"→ 整源索引被清空 | **高** | §7.3 三道闸（完整性标记 / 跳过删除 / 删除比例阈值）+ 专项测试；先用隔离实例验证 |
| WebDAV 网关实现差异（Alist、群晖、Nextcloud、115/阿里云盘代理各自不同） | 高 | 客户端按"三条目录识别 OR"写宽容；每家建 fixture 假服务器；把"已知不兼容行为"记进 `docs` 或本仓调研文档 |
| 单扫描槽 + `metadataMu` 全程持有 → 远程扫描期间源管理不可用 | 中高 | P1 在 UI 明示；P2 拆锁 |
| 首轮扫描/外网带宽导致播放等待过长 | 中 | 扫描不下载整文件（§7.4）+ 预取（P2）+ 文档建议"局域网或选子目录" |
| C 盘被缓存撑满（数据目录默认在 `%LOCALAPPDATA%`） | 中 | 默认上限 50 GiB + 高水位 85% + 可换盘 + UI 显示占用 |
| 明文密码进 OneDrive 同步的 DB | 中 | P2 加密；P0 期间至少在文档提醒不要把 `data/` 放同步盘 |
| mtime 秒级精度漏检 | 低 | P2 `etag` 指纹 |
| 破坏既有测试门槛（三语词条 / 资产清单 / CSS 死类 / 脚本顺序 / CACHE_VERSION） | 高但机械 | §1.9 清单逐条勾；每阶段结束跑 CI 四道门（`node --test internal/web/*.test.cjs`、`go test ./...`、`scripts/smoke-test.sh`、Playwright） |
| 服务端页面禁止 iframe 嵌入 → 窄屏只能用真机/新窗口验证 | 低（已知环境约束） | 按既有做法用独立窗口验证窄屏 |

### 未决问题（需要用户确认后进入 P1）

1. **远端到底是什么**：群晖/威联通原生 WebDAV、Nextcloud，还是 Alist/OpenList/网盘挂载网关？这决定 mtime 精度、分页与 429 行为；若是后者，token 有效期与"密码过期"语义要单独设计。
2. **缓存盘与上限**：服务端跑在本机 Windows，`DataDir` 在哪块盘、可给多大？若只能给 10 GiB，则 DSD/大型曲库需要改走 P3 的流式方案，选型结论会变。
3. **曲库规模与网络**：多少专辑、局域网还是外网？外网场景下 MVP 的首声延迟是否能接受（这决定 P2 预取是否要提到 MVP）。
4. **是否必须支持 DSD 与 MQA**：两者都强烈偏好"整文件在本地"（MQA 甚至需解码前几秒），若要支持则 P2 的补齐项不能省。
5. **凭据加密是否进 MVP**：若远端是公网/网盘账号，我建议把 P2 的 secretbox（约 1.5 人日里的 0.5 天）提到 P1；若纯内网 NAS，可以按 MVP 明文（与今天 SMB 一致）先上。
6. **`unmounted` 与"已缓存"的关系**：离线但已缓存的曲目要不要允许播放？（当前 `playbackPath` 的 :1526-1528 状态闸会拦住）需要产品决定：新增 `degraded` 状态，还是"缓存存在即视为 mounted"。
7. **公网暴露时的 SSRF 档位**：服务端若已通过 Qoder/公网反代暴露，是否要把 `HIFIHUB_REMOTE_SOURCE_ALLOW_PRIVATE` 默认设为 `false`？（§9 的论证是"管理员权限 ≫ 内网读权限"，默认 `true`，但这属于用户的风险偏好。）
8. **既有本地缺陷是否顺手修**：§1.7 记录 `settingsAbsolutePath()` 在 settings.js:505/:556 被调用但全仓找不到定义（疑似添加本地目录时 ReferenceError）。它与 WebDAV 无关，但同属"添加音乐源"路径 —— 要不要在本次改造里一并修掉，需要用户点头。

---

## 12. 附录：主要文件与行号索引

| 文件 | 关键位置 | 与本方案的关系 |
|---|---|---|
| [internal/library/library.go](/D:/OneDrive/文档/Music%20server/internal/library/library.go) | 54（`Password json:"-"`）/ 68-81 `ScanResult`（:75-79 omitempty 注释）/ 213-221 `MarkScanStarted` / 231-249 游标读·写·清 / 289 `AddMount`（:290 `metadataMu`、:292 `sourceMu`）/ **321-326 `INSERT INTO mounts`** / **332 `mountCols`** / 334-346 `scanMount` / 350 `GetMount` / 377 `ArchiveMount` / 398 `DeleteMount` / 433-454 `Reconnect`（:438 跳过非 mounted）/ 524-528 `audioExts` / 543 `ScanChanges`（:552-554 失败即抹游标）/ **620-622 `scanChanges` + `metadataMu`** / 631 状态闸 / 634-635 `mounts.Check` / 639 `localDirectory` / 643 `rootInfo` / 651-657 `previous`/`remaining` / **783 `WalkDir`** / 802-808 `EvalSymlinks`+`withinRoot` / 816-832 目录级续跑 / 856-865 文件级续跑 / 875-879 每 256 存游标 / **885 增量谓词** / 907-913 MQA（:910 `mqa.DetectFile`）/ 961-966 全 deferred 硬失败 / **974 `result.Removed`** / 986-992 提交段 `sourceMu` + "先联网后开事务" 注释 / 1013 `BeginTx` / 1021-1026 删除循环 / 1086 提交前 `Check` / **1094 `os.SameFile`** / 1104-1114 逐文件复核 / 1306-1324 `pruneCovers` / **1513 `PlaybackPath`**（1526-1528 状态闸、:1529 `backupRelPath`、1539-1548 路径收敛、1557 `IsRegular`）/ 1569 `ErrNotMounted` | 源模型、扫描、播放、身份与全部安全闸 |
| [internal/library/sources.go](/D:/OneDrive/文档/Music%20server/internal/library/sources.go) | 18-34 `localDirectory`（绝对+Clean+EvalSymlinks+Stat，**不创建目录**）/ 36-39 `withinRoot` / 41-54 `sameSource` / **56-102 `configuredMount`**（:98-99 `default:` 即 `case "webdav"` 插入点）/ 108-146 `UpdateMount` / 151-178 `TestMount` | 新 kind 的唯一校验入口 |
| [internal/store/store.go](/D:/OneDrive/文档/Music%20server/internal/store/store.go) | **41 `SetMaxOpenConns(1)`** / 67-147 `additiveMigrate` 列清单（:144-147 循环）/ 149 + 164 backfill 调用 / 152-163 依赖新列的索引第二轮 / **171-… `backfillNodeSecretHashes`** / 274-296 `addColumnIfMissing`（`PRAGMA table_info` 守卫）/ 541-544 `server_state` / **556-571 `mounts` DDL**（:562 `password TEXT NOT NULL DEFAULT ''`）/ **573-595 `tracks` DDL**（:576 `path`、**594 `UNIQUE(mount_id, rel_path)`**）/ 621-627 `track_identities` / 80-81 `nodes.secret` | 迁移与表结构 |
| [internal/library/maintenance.go](/D:/OneDrive/文档/Music%20server/internal/library/maintenance.go) | 35-45 `backupSource` / 84-88 `audioRelPath` / 174 `maintenanceOptional` / 217 `ExportLibrary` / **234 导出 SELECT** / **386-396 `backupRelPath`**（`fs.ValidPath`）/ 401 / 420-436 `validateBackupSource` / 438-456 `restoredSource` / 458-462 `sameBackupSourceIdentity` / 591 + 835 `TryLock` / 648-662 恢复列清单 | 备份/恢复必须同步的列与 kind 判定 |
| [internal/library/autoscan.go](/D:/OneDrive/文档/Music%20server/internal/library/autoscan.go) | 22-27 `Interval`/`DriftDelay` 语义注释 / **34-36 默认 30 min / 1 min / 2 min** / 343 `retrySoon` / **346-395 `pass()`**（:369 `due`、:371-374 抢不到槽即结束整轮、:384-389 deferred→retry）/ 428-447 调度循环（**442-444 短重试 = 1 分钟**） | 定时增量与远程源的排期冲突 |
| [internal/library/cue.go](/D:/OneDrive/文档/Music%20server/internal/library/cue.go) · [metadata.go](/D:/OneDrive/文档/Music%20server/internal/library/metadata.go) | cue.go 27 `newCueJob` / 41-69 `resolveCueAudio`（:54 `os.ReadDir`、:58-60 大小写回退）/ 97 `expandCueJobs` / 239 `pathBase`；metadata.go **263-270 `normalizeRelPath`** | CUE 的文件系统触点与 rel 清洗 |
| [internal/library 测试](/D:/OneDrive/文档/Music%20server/internal/library/) | sources_test.go **17 / 129 / 219 / 302 / 334 / 345-350 / 370 / 398**；scan_tolerance_test.go **22 / 73 / 117**；library_test.go **1297 / 1322**；reconnect_test.go **9 / 35** | 扫描语义契约、归档保留索引、密码不回显、游标续跑、播放不被扫描锁 —— 远程版要等价复刻 |
| [internal/media/](/D:/OneDrive/文档/Music%20server/internal/media/) | probe.go 29 `headRead` / **35 `Probe`** / 74-89 `ProbeFile`；tags.go **32 `maxTagBytes`** / 45-67 `ReadTagsWithEncoding` / **69 `readTags(io.ReaderAt,…)`**；tags_formats.go **192 `readAudioMetaTags`**（:193 `audiometa.Open`）/ **222 `needsAudioMeta`**；id3.go **370 `readID3v1`**；cover.go 30 `maxCoverBytes` / 124 `ReadSidecarCover`（:125、:139 两次 `os.ReadDir`）；cover_embedded.go 17 / 35 / 202 / 288 | 新增 `ProbeReader`、`ReadTagsReader`；Ogg/M4A 是唯一硬阻塞点 |
| [internal/decode/](/D:/OneDrive/文档/Music%20server/internal/decode/) | decode.go 29 `Decoder` / **39 `Open(path)`**（:44-49 codec 分派）；wav.go **22-23**；flac_pure.go **29-30**；dsd.go **25 `dsdSource`** / :31 + :108 + :174 三处 `f *os.File` / 227 `openDSD`；ffmpeg.go 46 / 65 / **76 `exec.Command`**；segment.go 23 | `Open(path)` + `*os.File` 字段是"必须物化到本地"的直接原因 |
| [internal/zatserver/zatserver.go](/D:/OneDrive/文档/Music%20server/internal/zatserver/zatserver.go) · [queue.go](/D:/OneDrive/文档/Music%20server/internal/zatserver/queue.go) | zatserver **720** / 726-734（+616-622 `detectMQABounded`、`detectSem`）/ 1084-1093 泵节流 / **1111-1113 seek 重开** / 1287-1292 `openTrackFile` / **1296-1305 `openTrackDecoder`（:1297 再取 `PlaybackPath`）**；queue.go 506 / 542 / **573-629 `queueStep`（:628 起播）** | `EnsurePlayable` 的接入点与节拍约束 |
| [internal/library/lyrics.go](/D:/OneDrive/文档/Music%20server/internal/library/lyrics.go) | 62 `PlaybackPath` / 70 调用 / **103-124 `extractLyricsBounded`（:121 硬超时 6 s）** | 远程未缓存时快速失败 |
| [internal/api/api.go](/D:/OneDrive/文档/Music%20server/internal/api/api.go) | 124/128/132 三层注册器（都套 `withAudit`，:642 只记 method+path）/ **325-335 全部 `adminScope` 的 mounts 路由** / 336 `browseLibrary`(playScope) | 新端点在此登记 |
| [internal/api/media.go](/D:/OneDrive/文档/Music%20server/internal/api/media.go) · [settings_admin.go](/D:/OneDrive/文档/Music%20server/internal/api/settings_admin.go) · [proxy.go](/D:/OneDrive/文档/Music%20server/internal/api/proxy.go) · [importlocal.go](/D:/OneDrive/文档/Music%20server/internal/api/importlocal.go) · [play_access.go](/D:/OneDrive/文档/Music%20server/internal/api/play_access.go) | media.go **33-57 `addMount`** / 126-151 扫描 goroutine / **252-267 `coverGuard`** / 269-279 `writeCover`；settings_admin.go 194-205 `secureContext` / **227-247 `settingsRequestAllowed`**（:232-235 403、:241-247 JSON 强制）/ **571-582 `requireSettingsAdmin`**；proxy.go **30-67 `proxyToNode`**（hop-header 卫生）；importlocal.go 39-41；play_access.go **141/:148 `Sync`+`Rename`** | 处理器范式、门禁、原子写模板 |
| [internal/mount/](/D:/OneDrive/文档/Music%20server/internal/mount/) · [internal/secure/selfsigned.go](/D:/OneDrive/文档/Music%20server/internal/secure/selfsigned.go) · [internal/discovery/peer.go](/D:/OneDrive/文档/Music%20server/internal/discovery/peer.go) · [internal/config/config.go](/D:/OneDrive/文档/Music%20server/internal/config/config.go) | backend.go **6-10 `Backend` 接口**；cifs.go **30-39 `Spec`** / 42 `NeedsCredentials` / 45 `UNC()` / 49-57 `Credentials()` / **87-103 `Redacted()` + 106 `String()`** / 109 `Validate` + 132-140 `validateSegment` / 145 `IsUNC`（注释 142-144）/ 197 `Mount` / 218 `Unmount` / **229-238 `Check`（:234 `findmnt`）** / **240-261 `writeCredentials`（0600 临时文件）**；winunc.go 89-124 `winConnect` + 119-121 错误措辞 + 126 `Check`；secure/selfsigned.go **35 `keyFileMode=0600`** / 192-196 非 Windows 才校验权限 / 275-277 + 373-376 仅非 Windows chmod；peer.go **45-55 SPKI 钉扎** / :74 `ErrUseLastResponse`；config.go **141 `DataDir=./data`** / 158 `CoversDir` / **162-163 `MountDir`/`MountCredDir`** | 远程后端接口、凭据卫生与密钥文件权限的先例 |
| [internal/api/api_errors_test.go](/D:/OneDrive/文档/Music%20server/internal/api/api_errors_test.go) | **213-230**（响应不含密码）/ **234** `TestAPIErrorDictionaryCoverage` / 245 单行数组正则 / 255-266 三条非空 + 查重 / **276-311 只 AST 扫 `internal/api/*.go`** / 313-329 `statusErrorCode`/`serviceErrorCode` 字面量 | 三语词条的机器强制（决定错误码必须写在 api 层） |
| 前端测试 · [internal/web/](/D:/OneDrive/文档/Music%20server/internal/web/) | i18n.test.cjs 140-157（:146 三元素、**:151 占位符一致**、**:158 待检文件数组**）；settings.test.cjs **:48 harness 加载列表**、**:73/:74 en 无 CJK / 无 `settings.x` / 无 `undefined`**、474-497（:485 `/重新连接/`）；pwa.test.cjs precache 覆盖；style-guard.test.cjs 死类/内联 style/十六进制预算；web_test.go 脚本顺序数组 | 前端资产清单与文案断言（§1.9） |
| 前端资产 · [settings.js](/D:/OneDrive/文档/Music%20server/internal/web/assets/settings.js)（985 行）· [app.js](/D:/OneDrive/文档/Music%20server/internal/web/assets/app.js)（5609 行）· index.html（107 行）· sw.js · i18n-*.js | settings.js 50 `SETTINGS.busy` / **78 `settingsButton`** / **80-83 `settingsRequireAdmin`** / 89-95 `settingsApplyAccess` / 216 `只读浏览` 徽章 / 398-420 源卡片（:401 空态、:406 状态词、:409 类型徽章、:410 SMB 元信息、:412 归档复用、:414-418 动作、**417 连接检测**）/ 424-431 `settingsPaintScanProg` / **365-366 `settingsMountKind`/`Label`** / **544 编辑弹窗**；app.js **251 `api()`** / 334 `modalSeq`（:2135/:2149 三重陈旧守卫）/ 向导 1207-1208 + **1242 步骤条** + 1269 `openModal` + 1271/1322/1368 三步 / **3485-3524 SMB 添加弹窗**、3525 `libMountAct`、3547 `watchScan`；i18n-app.js 1118 行 / i18n-errors.js 244 行 / i18n-features.js 529 行 / i18n-settings.js 537 行（**末尾 `I18n.register` 自动补齐三元素**） | 前端改造面与可抄的两个多步弹窗先例 |
| [go.mod](/D:/OneDrive/文档/Music%20server/go.mod) | 11 `x/crypto v0.59.0` / 13 `x/sys v0.50.0` / 28-29 `x/net`、`x/sync`（indirect）/ 36-44 四条 `replace … => ./third_party/…` 先例 | 依赖现实（无需新增第三方；DPAPI 在 `x/sys/windows`，`CryptUnprotectData` :1570） |

---

*本文档为设计与调研产物，仓库代码未做任何改动，未产生任何提交。*
