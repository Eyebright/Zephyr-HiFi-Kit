# 专辑封面自动补全 — 接入方案（调研 + 设计）

> 状态：设计决策已锁定（见第十节），**待实施**。本轮只做只读调研与方案设计，**未改动任何代码、未构建、未部署**。
> 文中「已核实」均为当前工作树源码可直接对证的事实（附 `文件:行`）；「建议」为本方案的设计选择（关键默认值已在第十节锁定）；「未确认」为仍需外部实测核实的点，清单见 10.2。
> 调研时间：2026-12-08，工作树 HEAD = `b05ebb4`。同日完成决策确认，默认值以第六节 env 表为准。

---

## 一、已核实的现状

### 1.1 存储层：内容寻址目录 + 三元组元数据表

| 事实 | 证据 |
| --- | --- |
| 封面目录：`CoversDir = env("HIFIHUB_COVERS_DIR", DataDir + "/artwork")` | `internal/config/config.go:237` |
| 目录为空时回落到 `filepath.Join(store.Dir, "artwork")` | `internal/library/library.go:322-324` |
| 布局：`<artwork>/<hash[0:2]>/<hash>` 原图、`<…>/<hash>@<size>` 变体；hash = 图片字节 sha256 hex，无扩展名；mime 只取 `covers.mime` | `internal/library/coverstore.go:49-59` |
| 变体尺寸白名单只有 `96/256/384/640`，首次请求懒渲染，渲染只产 PNG/JPEG | `internal/library/covers.go:22,104-106` |
| `covers` 表仅三列：`hash TEXT PRIMARY KEY / mime TEXT NOT NULL / created_at INTEGER NOT NULL` | `internal/store/store.go:765-769` |
| 写 `covers` 的唯一入口是 `coverInsert()`，老库带 legacy `data` BLOB 时同步镜像 | `internal/library/coverstore.go:37-47` |
| 写入原子性：先落盘后提交事务；`put()` 对同长度已存在文件直接跳过（天然幂等） | `internal/library/coverstore.go:103-135`、`internal/library/library.go:1445-1465` |
| Go 侧无 WebP 编码器：`golang.org/x/image/webp` 仅注册解码（sidecar 图） | `internal/library/covers.go:17` |
| 封面引用分布在 `tracks.cover_hash`、`play_history.cover_hash`、`favorites.cover_hash`、`artist_index`；后两者是快照不回填 | `internal/store/store.go:101` 起的 `columnList`、`library.go:1466-1470` |

### 1.2 提取时机：只在扫描时，且只走本地两级

```
ScanChanges → flushChanged / flushBackfill
   → readCover(ctx, track, root, coverCache)      library.go:1380
        1) cache.files[path] 命中且文件存在        → 复用
        2) media.ReadEmbeddedCover(path, container)→ FLAC PICTURE / ID3 APIC / MP4 covr / Ogg / APEv2 / WAV
        3) sidecarCover(dir, root)  ← media.ReadSidecarCover + 多碟父目录回退
   → commitCover → coverBytes → sha256 → art.PutOriginal + covers 行
```

- sidecar 名单已包含 `folder/cover/front/album/artwork/albumart/albumartsmall/封面` × `.jpg/.jpeg/.png/.webp`，并且会探 `artwork|arwork|art|covers|cover|scans` 子目录，最后退到目录内任意图片。`internal/media/cover.go:118-156,159-160`
- 内嵌图上限 8 MiB，超限跳过不截断。`internal/media/cover.go:29`
- 同一专辑内的封面通过 `scanCoverCache.albums[coverAlbumKey{dir, album, artist}]` 共享给缺图曲目；`flushBackfill` 用 `UPDATE tracks SET cover_hash=? WHERE id=? AND cover_hash=''` 只填空位。`library.go:1333-1366,1417-1435`
- WebDAV 远程源明确不提取封面，曲目 `cover_hash` 恒为空。`internal/library/scan_remote.go` 顶部注释
- 扫描收尾顺序：`tx.Commit()` → 条件性 `RebuildArtistIndex` → `s.pruneCovers()` → `clearScanCursor()`。`library.go:1285-1292`（这是自动补全入队的天然插入点）
- 单一扫描槽：`MarkScanStarted()` 抢占，扫描在请求外的 goroutine 里跑 2h context。`library.go:274-281`、`internal/api/media.go:137-150`

### 1.3 缺失时的行为：纯前端渐变占位，服务端无占位图

- 查询侧用 `COALESCE(MAX(NULLIF(cover_hash,'')),'')` 从 tracks 聚合，专辑/艺人/流派卡片同一口径（`browse.go:485`、`related.go`）。
- 前端 `coverArt(album, artist, cls, icSize, hash)`：有 hash 出 `<img src=/api/v1/covers/{hash}/{size}>`，无 hash 出 `<div class="cover" style="--h:hue">` + disc 图标。`internal/web/assets/app.js:3710-3719`，样式 `internal/web/assets/style.css:523-535`。
- 尺寸选择：`big→640 / rel-art→96 / lb-art→384 / 其余→256`。
- 引用点：`app.js:801,1337,3975,4188,4705`、`library-browser.js:359,435`、`favorites.js:154`。安卓终端与 Go agent 只透传 `cover_hash` 字段（`agent/internal/serverclient/client.go:138`），Windows 遥控器用 `trackMeta` 拿 `cover_hash`（`cmd/zephyr-remote/api.go:333,404-412`）。

### 1.4 对外接口

- `GET /api/v1/covers/{hash}`、`GET /api/v1/covers/{hash}/{size}`，注册为 **public 免鉴权**；响应 `Cache-Control: public, max-age=31536000, immutable` + `ETag`，并有 `X-Content-Type-Options: nosniff` 与 CSP sandbox。`internal/api/api.go:396-397`、`internal/api/media.go:230-280`
- 曲库浏览响应 `BrowseItem` 已含 `cover_hash`、`directory`、`mount_id`、`album_artist` 聚合口径字段。`internal/library/browse.go:44-65`
- 维护状态 `LibraryMaintenanceStatus()` 已统计 `Covers / CoversOrphan / CoversBytes / CoverFiles / CoversMissing / Albums / Lyrics` 等。`internal/library/maintenance.go:893-912`

### 1.5 在线出站的现成先例（可直接照搬的架构）

`internal/lrclib/lrclib.go` 是刚合入的在线歌词客户端，已经把「礼貌出站」的全部要素实现了一遍：

- 固定 pacing gap（clamp 到 200–500ms）、单 Client 互斥串行、429/503 → `Retry-After` 解析（支持秒数与 HTTP-date）+ cooldown 上限 5min、body 上限 4MiB、带 UA、`ErrNotFound` 与 `ErrRateLimited` 语义分离（后者绝不缓存为 miss）。
- 上层 `internal/library/lyrics.go`：`LyricsOptions{Online,Base,UserAgent,Gap,Timeout}` + `SetLyricsOptions()` + 懒建 client（从未触发就不建连接）；失败重试 24h、确认 miss 重试 30d；播放路径有 6s/8s 硬 deadline。
- 装配：`cmd/hifihub-server/main.go:353-358` 传 `UserAgent: "ZephyrMusic/" + metrics.Version`；开关来自 env（`internal/config/config.go:253-255`），并写进 `INSTALL.md:116-117` 的环境变量表。

### 1.6 迁移与备份的既有约束（补封面必须绕开或同步的三处）

| 约束 | 证据 | 影响 |
| --- | --- | --- |
| 加列走 `columnList` + `addColumnIfMissing`（幂等） | `internal/store/store.go:192`、`380-401` | 新表用 `CREATE TABLE IF NOT EXISTS`，加列走这张清单 |
| `MigrateCovers.rebuildCoversTable()` 重建 `covers` 时只搬 `hash,mime,created_at` | `internal/library/covermigrate.go:161-170` | **不能给 `covers` 加列**，否则老库先补封面再迁移会把新列丢掉 |
| 音乐库备份只带 `hash,mime,created_at`，且导出前 `validateLibraryBackup` 校验引用完整性 | `internal/library/maintenance.go:115-120,291` | 同上；provenance 独立表可完全不进备份 |
| `pruneCovers` 要求 tracks/play_history/favorites 三处都不再引用才算孤儿 | `library.go:1466-1470` | 回滚必须同批处理引用与 `covers` 行 |
| 扫描与播放共用单连接池，网络读必须在事务外 | `library.go:820` 注释 | worker 严禁在事务里发 HTTP |
| 管理台维护动作受 `withLibraryMaintenance`（libraryGate）与 `settingsLibraryIdle`（有播放即 409）双重门 | `internal/api/library_browse.go:69-77`、`settings_maintenance.go:12-41` | 手动触发复用同一门 |
| 预览→确认 token→应用的既有范式 | `internal/api/settings_maintenance.go:162-214`、`internal/library/metadata_organization.go:142-156` | 候选确认沿用 |

### 1.7 元数据侧缺口：完全没读 MusicBrainz ID（已核实）

- `internal/media.Tags` 只有 Title/Artist/Album/Genre/AlbumArtist/Composer/Lyrics/Year/Disc/Track/Compilation（`tags.go:15-29`），全仓 grep `musicbrainz|mbid|ufid` 在 `internal cmd docs web` 下 **零命中**。
- `Tags.set()` 对未知 key 直接 `return`（`tags.go:365-368`），所以 Vorbis 里的 `MUSICBRAINZ_ALBUMID` 当前被丢弃；FLAC/Ogg/MKA 原生走 `parseVorbisTags`（`tags.go:173-207`，所有 key 都会进 `set`）→ 加 case 即可。
- ID3 侧 `id3Field()` 不映射 `TXXX`/`UFID`（`internal/media/id3.go:154-205`），Picard 写的 `TXXX "MusicBrainz Album Release Id"` 与 `UFID "http://musicbrainz.org"` 都读不到 → 需要在 `parseID3v2` 的 visit 回调里加分支（`walkID3v2` 已把每个帧的 id+payload 交出来，改动局限）。**分发路径已核实**：`tags.go:60-66` 只对 Ogg/MP4 家族走 `needsAudioMeta → readAudioMetaTags`，MP3/WAV/AIFF/DSF 始终走自家 `parseID3v2` → ID3 侧必须自己加，不能指望 audiometa。
- 建议 TXXX description 按**大小写不敏感**匹配，并同时接受两种常见拼法（模块缓存 `internal/mp3/names_test.go:14-15` 已核实 audiometa 自己就接受）：Picard 风格的 `MusicBrainz Album Id` 与全大写的 `MUSICBRAINZ ALBUM ID`；`UFID` 只认 owner=`http://musicbrainz.org`。
- MP4/MKA 走 audiometa：`github.com/simonhull/audiometa v0.16.0` 的 `internal/types.Tags` **已导出** `MusicBrainzAlbumID / MusicBrainzTrackID / MusicBrainzArtistID` 与 `All()` 原始键迭代器（模块缓存实测）→ `readAudioMetaTags` 加三行即可（`internal/media/tags_formats.go:191-219`）。

### 1.8 外部服务口径（已核实的官方文档）

| 项 | 结论 | 来源 |
| --- | --- | --- |
| MusicBrainz 限速 | 每应用**每秒不超过 1 次**；超限按 **503 Service Unavailable**（不是 429）拒绝；IP 速率过高时全量拒绝直到降速 | musicbrainz.org/doc/MusicBrainz_API、/Rate_Limiting |
| User-Agent | 必须 `Application name/<version> ( contact-url )` 或 `( contact-email )`；blank/Java/Python-urllib/Apache-HttpClient 视为 anonymous 并额外限速 | /Rate_Limiting#Provide_meaningful_User-Agent_strings |
| 定时策略 | 明确反对「整点/固定时刻唤醒批量查询」，要求随机间隔铺开 | /Rate_Limiting#Scheduling |
| API 根与端点 | `https://musicbrainz.org/ws/2/`；`lookup /release/<mbid>?inc=release-groups`、`search /release?query=…&fmt=json`；browse 默认 limit 25、上限 100；非商业使用免费、无需 key | /MusicBrainz_API |
| CAA 图片端点 | `/release/{mbid}/front`（307 跳 archive.org）、`/release/{mbid}/{id}`、`/release/{mbid}/({id}|front|back)-(250|500|1200)`；`/release-group/{mbid}/` 与 `/release-group/{mbid}/front[-(250|500|1200)]` 同样存在 | /Cover_Art_Archive/API |
| CAA 缩略图尺寸 | 只有 **250 / 500 / 1200**（`small`/`large` 是已弃用的别名）→ 用户口径里的「500/1200」与此一致，**CAA 侧没有 1000 变体**，所以 1000px 统一规格由本地缩放产出（见 4.2），不是从 CAA 直接取 | 同上 |
| CAA 状态码 | 400 非 UUID、404 无 release 或未选 front、307 跳转（跳转后再 404 是可能的）、503 超限；文档写「coverartarchive.org 目前无速率限制规则」 | 同上 |
| CAA 版权 | 官网原文：所有图片由用户上传到 Internet Archive，**「All images are copyrighted by their respective copyright owners」** | coverartarchive.org |
| Deezer | 开发者文档页需登录接受条款才可见（developers.deezer.com/api）；社区有近期「album 对象里封面字段缺失」的报告 → 端点形状、`cover_xl` 尺寸、配额与 ToS **均未确认**，实现前需实测。**已据此决策：`HIFIHUB_COVERS_DEEZER` 默认 `false`**，用户显式开启（见第十节第 1 条） | 见文末 sources |

---

## 二、回退链（建议）

作业单位是**专辑**，不是曲目：`album_key = sha256( norm(album_group_artist) + "\0" + norm(album) )`，其中 `album_group_artist` 取 `COALESCE(NULLIF(album_group_artist,''), COALESCE(NULLIF(album_artist,''), artist))`（与 `browse.go:263` 的 `albumArtistSQL` 同一口径，避免卡片与作业对不上）。

| 级 | 名称 | 触发条件 | 命中判定 | 何时停 |
| --- | --- | --- | --- | --- |
| L1 | 内嵌图（重扫一次） | 该专辑全部曲目 `cover_hash=''` | `media.ReadEmbeddedCover` 成功且 ≥300px | 命中即写库，`source='tag'`，**不发任何请求** |
| L2 | 同目录 sidecar | L1 未命中 | `media.ReadSidecarCover(dir)`（已含 cover/folder/front/album/artwork/封面 + 子目录 + 任意图），必要时再试 `sidecarParent` | 命中即写库，`source='sidecar'` |
| L3 | CAA by release MBID | 有 release MBID（L0 标签读到，或 L4 搜索拿到）且在线源开启 | `GET /release/{mbid}/front-500`；404 再试 `/front-1200`；再 404 退 `/front`（307 原图） | 命中即入库，`source='caa-release'` |
| L3b | CAA by release-group | L3 两个尺寸都 404，且已拿到 release-group MBID | `GET /release-group/{rgmbid}/front-500` → `-1200` → `/front` | 命中即入库，`source='caa-release-group'`，置信度不加权威分 |
| L4 | MusicBrainz 搜索 | 无标签 MBID，或 L3/L3b 未命中 | `GET /ws/2/release?query=release:"…" AND artist:"…"&fmt=json&limit=5&inc=release-groups`；本地重排后取首个有效 release 的 MBID → 回到 L3 | 见 2.1 |
| L5 | Deezer 兜底 | L3–L4 全部 no-hit 且 `HIFIHUB_COVERS_DEEZER=true`（**默认 `false`**，需运维显式开启） | `GET /search/album?q=artist:"…" album:"…"` → `data[].cover_xl`（1000px 量级，未确认） | 命中后**必须过阈值**，否则只进候选 |
| L6 | 标记待人工 | 上述全 no-hit，或最佳候选分数落在 [50,70) | 写 `album_cover_jobs.state='manual'`（no-hit）或 `'candidate'`（有候选图），`next_at=+30d` | 停止本轮；不再降级 |

短路规则（重要，决定「何时停」）：

1. **有图即停**：任何一级成功且分数 ≥70 → 入库、`state='resolved'`、后续级别不再执行。
2. **限流不是答案**：任何一级返回 503/429/超时/断网 → `state='pending'`、`next_at=+指数退避`，**绝不**降级到下一级（与 `lrclib.ErrRateLimited` 的语义一致：被限流说明不了"这张专辑没有封面"）。
3. **硬门槛不过不入库**：命中图片但分数 <70 → 继续跑完剩余级别，取全链最高分留作候选；全部跑完仍 <70 → `state='candidate'`。
4. **MBID 优先**：标签里读到 release MBID 时（`media.Tags.MusicBrainzAlbumID`，需新增）直接进 L3，跳过 L4 搜索，省一次最贵的请求。
5. **release-group MBID 的来源**：CAA 的 release-group 端点要的是 **release-group MBID**，不是 release MBID。所以从 L4 搜索的 `inc=release-groups` 里顺带取，或标签只有 release MBID 时用一次 `/ws/2/release/{mbid}?inc=release-groups`。**不要**试图从 release MBID 推导 rg MBID（两者不同）。

---

## 三、匹配与置信度（建议）

### 3.1 归一化

新建 `internal/textnorm` 包，把已经验证过的逻辑从 `lrclib` 提出来共用（一次低风险重构，行为不变）：

- `Normalize(s)`：小写、去括号内注释（半角/全角 `()[]{}``【】（）《》〈〉`）、只保留字母数字（`unicode.IsLetter/IsDigit`，CJK 原样保留）。源自 `lrclib.normalizeName`（`lrclib.go:409-434`）。
- `Same(a,b)`、`Contains(list,want)`：含 `, ; & / 、 ， ＆` 拆分，覆盖 "Foo, Bar"/"Foo & Bar" 复合署名。源自 `lrclib.go:394-407`。
- `PinyinKey(s)`：复用 `internal/library/browse.go:115-119`（`go-pinyin`，已是直接依赖）→ 中文/繁简/全半角差异的第二判定通道。
- 建议（P1）：用已是直接依赖的 `golang.org/x/text` 加繁简 `transform` 归一化（繁↔简），进一步降低中文专辑误配率。

### 3.2 打分（0–100）与硬门槛

硬门槛（任一不满足 → 永不自动写入，最多进候选）：

| 门槛 | 判定 |
| --- | --- |
| 艺人 | `norm` 相等，或互为 alias/`Contains`，或 pinyin 相等；合辑/OST 例外见 3.3 |
| 专辑名 | `norm` 相等，或（长度 ≥4 且 Levenshtein/norm 长度 ≤0.15）；两者都判不过则拒绝 |
| 图片本身 | 可 `image.Decode`、长边 ≥300px、非纯单色（建议：缩到 8×8 后灰度方差 >3）、字节 ≤8MiB（沿用 `media.maxCoverBytes`） |
| 发行类型 | 库内专辑曲目数 >3 时，候选 release 的 `primary type` 必须是 `album`（防把单曲封面贴到全长专辑卡） |

权重（自动写入需 ≥70）：

| 维度 | 分值 |
| --- | --- |
| 专辑名 norm 全等 40 / pinyin 全等 20 / 仅模糊命中 25 |
| 艺人 norm 全等 25 / alias 或 Contains 15 |
| 年份：`|Δ|≤1` +15；`|Δ|≤3` +5；`|Δ|>3` 且双方都非 0 **−20**；一方为 0 不加分不扣分 |
| 曲目数：相等 +15；`|Δ|≤2` +8；`|Δ|>4` **−25**；未知（0）不扣分 |
| 来源权威性：标签 MBID→CAA +10；无标签 MB 搜索→CAA +5；CAA release-group +0；Deezer −10 |
| `approved=true`（CAA 社区审核过）+5 |

阈值：`≥70` 自动写库；`50–69` 进候选队列（`state='candidate'`）；`<50` 丢弃候选只记 `state='manual'` + 原因。分数与各项命中明细写进 `job.score_breakdown` JSON，人工确认时直接展示，避免"不知道为什么被拒"。

### 3.3 特殊规则

- **合辑 / Various Artists**：`tracks.compilation=1` 或 `album_group_kind='various'` 或专辑名归一化含 `various artists|greatest hits|best of|原声带|合辑|精选` → 艺人**不作硬门槛**，改由「专辑名全等 + 曲目数 `|Δ|≤2`」把关；MB 查询用 `artist:"Various Artists"`。
- **原声带 / OST**：常见标签艺人是影视公司或"Original Soundtrack" → 同上，且允许 `secondary type in (soundtrack, compilation)` 通过发行类型硬门槛。
- **古典 / 作曲家主导**：`album_group_artist` 为空时回退 `composer`（照搬 `lyrics.go:341-348` 的 `lyricsArtist` 逐级回退逻辑）。
- **中文专辑**：MB `query` 用原文（MB 对 CJK 标题可用）；命中判定允许「norm 不等但 pinyin 相等」；繁简混排先 `transform` 再比（P1）；`album_group_artist` 含空格/中点（`・`/`·`）时两侧都归一化。
- **多碟**：曲目数按 `COUNT(DISTINCT disc_number||'/'||track_number)` 计；MB 侧用 release 的 `media[].tracks` 之和，Deezer 用 `nb_tracks`；专辑目录是 `Disc 1/` 形态时按 `sidecarParent` 的父目录聚合成一个作业（`library.go:1426-1441` 已有父目录判定可复用）。
- **CUE 分轨**：同一镜像文件的虚拟曲目共享 `coverAlbumKey`，天然合并为一个作业，无需特判。

### 3.4 候选队列怎么存

建议**两张新表**，都走 `internal/store/store.go` 的 `CREATE TABLE IF NOT EXISTS` 建表块：

```sql
-- 1) 在线图片的来源与许可备注。键是 hash（图片本身），与 covers 表同生命周期，
--    但独立成表，避免 rebuildCoversTable 与备份导出丢列（见 1.6）。
CREATE TABLE IF NOT EXISTS cover_provenance (
  hash         TEXT PRIMARY KEY,
  source       TEXT NOT NULL,      -- caa-release|caa-release-group|mb-search|deezer
  source_id    TEXT NOT NULL DEFAULT '',   -- release/release-group MBID 或 deezer album id
  source_url   TEXT NOT NULL DEFAULT '',
  width        INTEGER NOT NULL DEFAULT 0,
  height       INTEGER NOT NULL DEFAULT 0,
  bytes        INTEGER NOT NULL DEFAULT 0,
  license_note TEXT NOT NULL DEFAULT '',
  fetched_at   INTEGER NOT NULL DEFAULT 0
);

-- 2) 作业队列 = 待补清单 + 候选列表 + 负结果缓存，三合一，避免多表对不齐。
CREATE TABLE IF NOT EXISTS album_cover_jobs (
  album_key     TEXT PRIMARY KEY,
  mount_id      TEXT NOT NULL DEFAULT '',
  directory     TEXT NOT NULL DEFAULT '',
  album         TEXT NOT NULL,
  album_artist  TEXT NOT NULL,
  mbid          TEXT NOT NULL DEFAULT '',
  rgmbid        TEXT NOT NULL DEFAULT '',
  state         TEXT NOT NULL DEFAULT 'queued',  -- queued|running|resolved|candidate|manual|pending|rejected|disabled
  source        TEXT NOT NULL DEFAULT '',
  source_id     TEXT NOT NULL DEFAULT '',
  cover_hash    TEXT NOT NULL DEFAULT '',
  score         INTEGER NOT NULL DEFAULT 0,
  score_breakdown TEXT NOT NULL DEFAULT '{}',
  candidates    TEXT NOT NULL DEFAULT '[]',      -- JSON 数组，最多 3 项
  attempts      INTEGER NOT NULL DEFAULT 0,
  last_error    TEXT NOT NULL DEFAULT '',
  next_at       INTEGER NOT NULL DEFAULT 0,
  fetched_at    INTEGER NOT NULL DEFAULT 0,
  reviewed      INTEGER NOT NULL DEFAULT 0,     -- 人工确认后 1，自动链不再覆盖
  updated_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS album_cover_jobs_due ON album_cover_jobs(state,next_at);
```

- 候选图**不落 `<artwork>`**，落 `<data>/artwork-candidates/<album_key>/<n>.jpg`。原因：`artwork` 是内容寻址 + 备份完整性校验的对象（`validateLibraryBackup` 会因"引用缺 covers 行"而让导出直接失败），未确认的字节混进去既污染统计（`coverStore.Usage()`）又可能被 `pruneCovers` 之外的清理漏管。人工采纳时才走正式 `coverBytes()` 入库并删候选文件。
- 队列 TTL（**已定：90 天**）：`manual` / `candidate` / `rejected` 三类且 `reviewed=0` 的行，`updated_at` 超过 90 天后回收（同时删对应 `artwork-candidates/<album_key>/` 目录）。回收挂在 `CleanLibrary` 新增 `kind='cover-jobs'`（沿用 `library.go` 已有的 kind 分派模式），**由维护页手动触发，不自动跑**。`resolved`、`reviewed=1`、`pending`、`queued`、`running` 五类不清。
- 幂等：入队一律 `INSERT ... ON CONFLICT(album_key) DO NOTHING`（`resolved`/`reviewed=1` 的行不得被自动流程重置）。

---

## 四、图片管线（建议 · 尺寸与建表口径已锁定）

1. **只取缩略图**：CAA 依次 `-500` → `-1200` → `/front`（原图，兜底但最贵）；Deezer 用 `cover_xl`。**不请求 `/front` 原图作为首选**，避免把 archive.org 的未缩放扫描拉下来。
2. **统一 1000px JPEG（规格已锁定）**：解码 → 长边缩到 **≤1000**（沿用 `renderCoverVariant` 的等比、**不 upscale** 算法，`covers.go:75-108`）→ `jpeg.Encode(quality=86)`。精确语义：**入库原图长边上限 1000px，而非一律放大到 1000px**——CAA `-500` 命中就存 500px，`-1200` 或 `/front` 命中才降采样到 1000px。源带透明通道（PNG/GIF）时保留 PNG 不重编码，避免丢 alpha。WebP 输入可解码（`x/image/webp` 已注册）但**没有编码器** → 一律转 JPEG/PNG。
3. **校验后再入库**：`media.ValidCoverData(mime,data)`（8MiB 上限、格式白名单）→ 失败视为该级 no-hit（不把坏图写进内容寻址库）。
4. **sha256 内容寻址**：`sha256(data)` → `art.PutOriginal(hash, data)` → `coverInsert(hash,'image/jpeg')` → `cover_provenance` 行。**顺序照搬 `coverBytes()`：先落盘再开事务**，事务回滚只留下孤儿文件，由 `pruneCovers()` 回收。
5. **落库引用**：`UPDATE tracks SET cover_hash=? WHERE mount_id=? AND directory LIKE ? AND album=? AND cover_hash=''`（按作业范围收窄；带 `cover_hash=''` 守卫保证幂等）。若允许覆盖既有在线图，守卫改成 `AND cover_hash=?`（旧 hash），照搬 `metadata_organization.go:515-543` 的 guards 范式。
6. **增量迁移（老库零风险，口径已锁定）**：新表靠 `CREATE TABLE IF NOT EXISTS`；**决定不给 `covers` 加列**，provenance 走独立表 `cover_provenance`（见 3.4）→ `MigrateCovers` 的 `rebuildCoversTable`（只搬三列）与音乐库备份（只带三列）**都不用改**，也没有「先补封面还是先迁移」的顺序依赖。若将来改为在 `covers` 上加 `source/source_id/fetched_at`，则必须同步改四处：`store.go:765` 建表 + `columnList` 条目、`coverstore.go:40-47` `coverInsert`、`covermigrate.go:161-170` 重建语句、`maintenance.go:115-120,291` 备份结构与导出 SQL。
7. **既有变体自动失效（`CoverSizes` 不扩）**：新 hash 天然没有 `@96/@256/@384/@640` 文件，首请求懒渲染即可，无需额外改动。**本特性不扩 `covers.go:22` 的变体白名单**（现有 UI 最大只请求 640px，`app.js` 尺寸映射 `big→640`，见 1.3）；1000px 只是入库原图的上限规格，不是一个可请求的变体档位。

---

## 五、出站规范（建议）

新包 `internal/coverart`，内含 `musicbrainz.go` / `caa.go` / `deezer.go` 三个 client，全部照 `lrclib` 的骨架（`Options{Base,UserAgent,Gap,Timeout,HTTPClient}`、互斥串行、`gate()`、`RetryAfter()`）。

| 项 | MusicBrainz | CAA | Deezer |
| --- | --- | --- | --- |
| 最小间隔 | **≥1050ms 硬下限**（不允许配置更低） | 150ms | 500ms |
| 并发 | 1（单 Client 互斥） | 1 | 1 |
| UA | `ZephyrMusic/<ver> ( https://github.com/… )` — MB 要求带 contact | 同左 | `ZephyrMusic/<ver>` |
| 限流码 | **503**（文档口径）+ 容忍 429 | 503 | 429（未确认） |
| Retry-After | 读秒数与 HTTP-date，缺省 30s，上限 30min | 同左 | 缺省 60s |
| 超时 | 单请求 8s | 单请求 12s（走 archive.org） | 单请求 8s |
| body 上限 | 1 MiB（JSON） | 8 MiB（沿用 `media.maxCoverBytes`） | 8 MiB |

其他规则：

- **指数退避 per job**：`attempts=n` → `next_at = now + min(2^n · 6h, 7d)`，写回 `album_cover_jobs`。
- **负结果缓存**：确认 no-hit（全链答完没图）→ `state='manual'`、`next_at=+30d`；限流/超时/断网 → `state='pending'`、`next_at=+24h`（与 `lyricsFailureRetry`/`lyricsMissRetry` 口径一致）。
- **singleflight**：单 worker goroutine + 表队列 ⇒ 天然无重复请求。手动重试并发点同一专辑时，用 `UPDATE album_cover_jobs SET state='running' WHERE album_key=? AND state<>'running'` 的 CAS 认领，**不引入新依赖**（`golang.org/x/sync` 目前是 indirect，见 `go.mod:24`，若将来多 worker 再提升为直接依赖并走 BOM/依赖审计流程）。
- **绝不影响扫描与播放**：
  1. worker 是独立 goroutine（`go lib.CoverFillLoop(ctx)`，仿 `main.go:366` 的 `AutoScanLoop`），生命周期只跟 ctx。
  2. 入队函数只做一条 `INSERT … ON CONFLICT DO NOTHING`，放在扫描提交之后（`library.go:1292` 与 `scan_remote.go:270` 附近），不占扫描时间、失败只 `slog.Warn`。
  3. 每轮 pass 有作业数上限（默认 200）与 wall-clock 上限（默认 20min），到点休息到下一轮，避免大曲库首轮把出站点满。
  4. HTTP 一律在事务外；写库用小事务（每张专辑一个短事务）。
  5. 手动触发走 `withLibraryMaintenance`/libraryGate，与扫描互斥；`settingsLibraryIdle` 只在真正写曲库的动作用（补封面不需要停播放，但候选"采用/忽略"建议同样用 libraryGate，不用 idle 门）。
  6. 间隔带 jitter，且**不得**用整点定时（MB 文档明令反对）。
- **隐私边界**：出站即向第三方暴露专辑名/艺人名（可能是用户未发布的录制）。必须在 `INSTALL.md` 写明并给一键关闭。

---

## 六、触发与开关（默认值已锁定）

配置全部走 env（与 autoscan / lyrics 一致，不新增 server_state 设置面）：

| 环境变量 | 默认值 | 含义 |
| --- | --- | --- |
| `HIFIHUB_COVERS_ONLINE` | `true` | 在线级（L3–L5）总闸；`false` 时 worker 只跑 L1/L2，**零出站请求** |
| `HIFIHUB_COVERS_AUTO_FILL` | `true`（**已确认默认开启**） | 扫描后自动入队；设 `false` 则只响应手动触发。开启动机是「裸 MP3 / WebDAV 源自动有封面」，隐私口径见 8.1，`INSTALL.md` 与 README 三语必须写明会向第三方出站专辑名/艺人名 |
| `HIFIHUB_COVERS_DEEZER` | `false`（**已确认默认关闭**） | Deezer 兜底级（L5）需运维显式开启；理由：接口形状与 ToS 未确认（1.8）。开启后该级置信度仍 −10，低分只进候选 |
| `HIFIHUB_COVERS_GAP` | `0`（用各源下限） | pacing 覆写，客户端内 clamp（MB 侧硬下限 1050ms，见第五节） |
| `HIFIHUB_COVERS_MB_BASE` / `_CAA_BASE` / `_DEEZER_BASE` | 空（官方地址） | 指向自建镜像，内网/离线部署用 |
| `HIFIHUB_COVERS_BATCH` | `200` | 单轮 pass 作业数上限 |
| `HIFIHUB_COVERS_PASS_INTERVAL` | `15m` | pass 之间的基础间隔（带 jitter，不得整点） |
| `HIFIHUB_COVERS_MIN_SCORE` | `70` | 自动写库阈值（`50–69` 进候选，`<50` 只记 `manual`） |

触发入口：

1. **扫描后自动**：`ScanChanges` 收尾 + `scan_remote.go` 收尾 → 只入队（`HIFIHUB_COVERS_AUTO_FILL=true`，已定）。**WebDAV 远程源纳入首批补全范围**（已定，见第十节第 5 条）：该源曲目在扫描期就没有本地封面，必然直接进 L3+ 在线链——出站量最大，也正是收益最大、最需要候选队列的一块。
2. **管理台「补封面」**：`POST /api/v1/settings/maintenance/cover-fill {scope, mount_id?, limit?, force?}` → 入队 + 立即唤醒 worker；返回 `{enqueued, online, deezer, min_score}`。`force=true` 才允许覆盖既有在线图（永不覆盖 `reviewed=1`）。
3. **单专辑重试**：`POST /api/v1/settings/maintenance/cover-fill/album {album_key, force}`。
4. **单曲级**：单曲没有独立封面语义（专辑级聚合），改为"按曲目所属专辑重试"，入口放曲目行的 ⋯ 菜单（`app.js` 已有 `data-act` 模式）。
5. **定时**：`CoverFillLoop` 只处理 `next_at<=now` 的 `queued`/`pending` 行，重启后从表恢复，不需要额外持久化。

---

## 七、API / 前端（建议，最小改动）

后端：

- `GET /api/v1/covers/{hash}` 与 `/{size}` **不改**（public + immutable，把可变 provenance 塞进这类响应会让浏览器/终端缓存住错信息）。
- `BrowseItem` 增 `cover_source`（`browse.go:44-65` 结构体 + 该文件 SQL 显式列加一个 `LEFT JOIN cover_provenance` 的聚合），值：`''`（本地内嵌/sidecar 或未知）/`tag`/`sidecar`/`caa-release`/`caa-release-group`/`mb-search`/`deezer`。`/api/v1/tracks` 列表**不加列**（多处显式 SELECT，改动面大且前端不用）。
- **`cover_source` 的定位（已定）**：只服务管理台展示与诊断，**不作为对终端/第三方客户端的契约字段**——它会随 `BrowseItem` 自然透传，但终端不展示、文档不宣传、`cmd/zephyr-remote/api_contract_test.go` 不加断言；将来若要对外承诺，另走接口版本化。
- 新增 admin-only：
  - `GET /api/v1/settings/maintenance/cover-status` → `{enabled, online, deezer, albums_missing, queued, pending, candidates, resolved_last_pass, covers_orphan}`
  - `GET /api/v1/settings/maintenance/cover-candidates?limit=&offset=` → 候选列表（含每张候选图的 `thumb_url/score/source/width/height/score_breakdown`）
  - `GET /api/v1/covers/_candidates/{album_key}/{index}` → 只读 `artwork-candidates` 目录（校验 `album_key` 为 64 hex、`index` ∈ 0..2，`nosniff` + CSP sandbox，照搬 `coverGuard`）
  - `POST /api/v1/settings/maintenance/cover-candidates/accept {album_key, index}` → 正式入库 + `tracks` 更新 + `reviewed=1`
  - `POST /api/v1/settings/maintenance/cover-candidates/reject {album_key}` → `state='rejected'`、`next_at=0`（不再提示）
  - `POST /api/v1/settings/maintenance/cover-fill/reset {album_key}` → 清该专辑引用为 `''`、`state='manual'`（回滚入口）
- 缺失占位：**继续由前端渐变生成**（`app.js:3710`），服务端不新增占位图路由；只给占位 `<div>` 加 `title`/`aria-label` 指向「设置 → 数据库维护 → 专辑封面」。

前端（不做重设计）：

- `settings.js` 维护区（约 997 行的「专辑重新分组」tile 同层）加一行卡片：显示在线源状态 + 待补/候选数量 + 两个按钮（预览 / 开始补全），按钮沿用 `data-act` + `data-settings-admin` + `data-settings-task="maintenance"` + `disabled` 轮询机制；候选确认列表复用 `openModal` + `.q-row` 结构。
- 不新增 JS/CSS 文件（避免动 `index.html` 脚本清单与 `internal/web/web_test.go:34,79` 的资产白名单）。
- 文案必须进 `internal/web/assets/i18n-settings.js`（中文原文为键，补 zh-TW/en 两列）；新错误码必须进 `internal/web/assets/i18n-errors.js`（三语齐全），否则 `internal/web/settings_autoscan_test.go:145-177`、`internal/api/api_errors_test.go:244` 直接失败。
- 终端侧（agent/安卓/Windows 遥控器）零改动：仍只消费 `cover_hash` + `/api/v1/covers/{hash}/{size}`。

---

## 八、风险与测试

### 8.1 风险

| 风险 | 边界与对策 |
| --- | --- |
| **版权与再分发** | CAA 官网明确图片版权归原版权方；本方案只写入用户自己的曲库、不聚合导出、不给第三方客户端提供批量抓取。`covers/{hash}` 是 public 免鉴权（现状即如此），补全后"知道 hash 才能取"成为唯一防线——hash 64 hex 不可枚举，但**日志与备份不得记录完整 URL 之外的引用**。`license_note` 逐行记录来源，便于事后说明与删除。 |
| **Deezer 口径未确认** | 文档需登录、社区有封面字段缺失报告、ToS 对第三方客户端抓取封面未明确 → 独立开关 + 置信度扣分 −10 + **默认 `false`（已定）**：把不确定的外部依赖变成运维的显式选择，而不是隐式默认行为。P1 实现时仍需先实测端点形状再落地（1.8）。 |
| **误配封面** | 只写 `cover_hash=''`（默认不覆盖已有图）；每张在线图都有 `cover_provenance` + `job.score_breakdown` + `source_url`；回滚 = `cover-fill/reset` 清引用 → `state='manual'`；旧 hash 由既有 `pruneCovers()` 回收（三处引用都不再指它才删，见 1.6）。**必须**给 worker 写完后的路径安排一次 `pruneCovers()`（下一轮 pass 末尾调用即可），否则被替换的在线图不会被回收。 |
| **隐私出站** | 批量扫描后自动补全 = 把整个曲库的专辑名/艺人发出去（比 LRCLIB 的按需查询强得多）。**已定默认开启**（`HIFIHUB_COVERS_AUTO_FILL=true`），`false` 可退回纯手动；`INSTALL.md` 与 README 三语需说明，且首轮出站前应在维护页显示待补专辑数量，让用户有机会先关再跑。 |
| **离线 / 内网环境** | `HIFIHUB_COVERS_ONLINE=false` 时 worker 只跑本地级；`*_BASE` 指向内网镜像可保留在线能力而不 outbound。DNS 失败/无路由必须短路为 `pending` 且退避 ≥24h，不得产生重试风暴（测试点 T5）。 |
| **备份一致性** | `cover_provenance` 与 `artwork-candidates` 都不进音乐库 JSON 备份，`validateLibraryBackup` 不受影响；但恢复后 provenance 缺失会让 `cover_source` 显示为空——`INSTALL.md` 需写明"要完整保留补全记录请备份整个数据目录"。 |
| **老库迁移竞态** | **已定用独立 `cover_provenance` 表，此风险关闭**：补全与 `MigrateCovers` 没有顺序依赖。仅当将来改为给 `covers` 加列时才重新出现——那时必须先完成 `MigrateCovers` 再启用补全（`rebuildCoversTable` 只搬三列，见 1.6），并按 4.6 同步四处 SQL。这是选独立表的决定性理由。 |
| **单连接池争用** | worker 与扫描/播放共用 `s.db`。禁止事务内 HTTP、小事务、每轮 pass 上限；手动触发走 libraryGate。 |
| **候选目录泄漏** | `artwork-candidates` 必须避开 `.part-*` 与 `Usage()` 的统计范围（`coverStore` 只走 `c.root`，天然隔离）；采纳/拒绝/过期三处都要删文件，避免无限增长。 |

### 8.2 需要新增的测试点

`internal/coverart`（httptest 假服务）：

- T1 顺序与短路：L1 命中不发请求；L3 命中不再跑 L4/L5。
- T2 503（非 429）→ `ErrRateLimited` 且**不降级**、不缓存为 miss；`Retry-After` 秒数与 HTTP-date 两种形式。
- T3 CAA 404 → `-500`→`-1200`→`/front` 退避；release-group 端点回退；307 跟随后 404 视为 no-hit。
- T4 UA 断言：必须含 `ZephyrMusic/<ver> (` contact `)`。
- T5 无网/DNS 失败/ctx 取消：不写 `covers`、不产生重试风暴、`state` 复位为 `pending`。
- T6 串行：并发 20 个作业，同一时刻最多 1 个 in-flight（`http.RoundTripper` 计数）。
- T7 间隔下限：`Gap` 配置成 10ms 时被 clamp 到 ≥1050ms（MB）。

`internal/textnorm`：表驱动覆盖 CJK、全半角、繁简、`feat.`、`/`、`、`、复合署名、空串、超长串。

`internal/library`（补全主流程，沿用 `lyrics_online_test.go` 的 fake-client 注入风格）：

- T8 分数边界：69 进候选、70 自动写；硬门槛各自单独不过（艺人不同、标题模糊、曲目数差 5、年份差 4、type=single）。
- T9 合辑规则：`compilation=1` 时艺人不同仍可写入；非合辑时不可。
- T10 多碟/CUE 聚合为一个作业；`album_key` 稳定性（改名前后、分页顺序不变）。
- T11 幂等：同一作业跑两次不多产 `covers`/`cover_provenance` 行、`artwork` 文件数不变（`coverstore.put` 同长跳过）。
- T12 `reviewed=1` 与 `resolved` 不被自动流程覆盖；`force=true` 才覆盖，且覆盖走 `AND cover_hash=?` 守卫。
- T13 回滚：`cover-fill/reset` 后 `cover_hash=''`、下一轮 `pruneCovers()` 删掉旧 hash 文件与 `covers` 行，且备份导出仍能通过 `validateLibraryBackup`。
- T14 候选目录隔离：候选图不出现在 `coverStore.Usage()`/`Missing()` 统计里；采纳后候选文件被删。
- T15 图片管线：700×700 输入不 upscale；1400×1400 出 1000px；**CAA `-500` 命中的 500px 图入库仍是 500px**（锁定 4.2 的「长边 ≤1000」语义，不是一律放大到 1000）；WebP 输入出 JPEG；带 alpha 的 PNG 保留 PNG；>8MiB 拒绝。
- T16 迁移：老库（legacy `data` 列在）先补封面再 `MigrateCovers` → provenance 与作业状态完好。
- T17 与扫描互斥：libraryGate 持有时手动触发返回可诊断错误码，不排队阻塞请求。
- T18 `WebDAV` 源曲目：无本地图 → 直接进 L3+，且 `Skipped` 计数不受影响。

API / 前端：

- T19 路由鉴权：`cover-status`/`cover-candidates`/`accept`/`reject`/`reset` 均需 admin；`covers/_candidates/…` 拒绝非 64hex 的 `album_key`（错误码 `cover_hash_invalid` 同族）。
- T20 i18n 契约：新文案在 `i18n-settings.js` 三语齐全、新错误码在 `i18n-errors.js` 三语齐全（沿用 `settings_autoscan_test.go` 的 `loadCatalog` 断言模式）。
- T21 `cmd/zephyr-remote/api_contract_test.go`：确认新增字段不破坏遥控器契约（该文件当前不含 `cover` 断言，只需回归跑通）。
- T22 默认值断言（锁定第十节）：全新实例（无相关 env）下解析结果必须是 `Online=true / AutoFill=true / Deezer=false / MinScore=70 / Batch=200 / PassInterval=15m / 原图长边上限 1000`；`Deezer=false` 时整条 L5 零请求（`http.RoundTripper` 计数为 0）。沿用 `config` 层既有默认值测试风格。

---

## 九、分阶段落地（建议）

### P0 — 最小可用（本地重扫 + MB/CAA 高置信自动补，无人审 UI）

只做到"裸 MP3 / WebDAV 源专辑自动有封面"，全部走 ≥70 硬门槛，无候选概念（低置信直接 `manual`，只统计不展示）。

| 文件 | 改动 |
| --- | --- |
| `internal/media/tags.go` | `Tags` 增 `MusicBrainzReleaseID`/`MusicBrainzReleaseGroupID`；`Tags.set` 加 `MUSICBRAINZ_ALBUMID/ALBUMRELEASEID/RELEASEGROUPID` 等 case |
| `internal/media/id3.go` | `parseID3v2` visit 分支加 `TXXX`（description 匹配 MusicBrainz*）与 `UFID`（owner=`http://musicbrainz.org`） |
| `internal/media/tags_formats.go` | `readAudioMetaTags` 取 `file.Tags.MusicBrainzAlbumID` |
| `internal/textnorm/` (新) | 从 `lrclib.go:394-434` 提 `Normalize/Same/Contains/PinyinKey`；`lrclib` 改为调用 |
| `internal/coverart/` (新) | `musicbrainz.go`、`caa.go`（含 500/1200/front、307、503 处理）、`client_test.go` |
| `internal/library/coverfill.go` (新) | 作业枚举（`SELECT DISTINCT album, albumArtistSQL … WHERE cover_hash=''`）、L1–L4 链、打分、入库、`CoverFillLoop`、`EnqueueCoverJobs` |
| `internal/store/store.go` | 两张新表建表语句（`cover_provenance` 可先只写 `source/source_id/fetched_at`） |
| `internal/config/config.go` | `HIFIHUB_COVERS_ONLINE/_AUTO_FILL/_MB_BASE/_CAA_BASE/_GAP/_BATCH/_MIN_SCORE` |
| `internal/library/library.go:1292`、`scan_remote.go:270` | 扫描收尾入队（一行调用 + `slog.Warn`） |
| `cmd/hifihub-server/main.go:~366` | `lib.SetCoverOptions(...)` + `go lib.CoverFillLoop(ctx)` |
| `INSTALL.md` | 环境变量表加行 + 隐私/离线说明 |
| 测试 | T1–T7、T8–T12、T15–T16、T19 的接口骨架部分、T22 的非 Deezer 默认值部分 |

工作量：**约 5–7 人日**（tags 三处 1d；textnorm 重构 0.5d；coverart 两个 client + 测试 1.5d；coverfill 主流程 + 入库 + 迁移 1.5d；测试补齐 1.5d）。

### P1 — 候选队列与管理台确认

| 文件 | 改动 |
| --- | --- |
| `internal/library/coverfill.go` | 候选图存 `artwork-candidates/`、`state='candidate'`、accept/reject/reset 服务方法 |
| `internal/coverart/deezer.go` (新) | Deezer client，**默认 `false`**（需显式开启）；动手前先实测端点形状 / `cover_xl` 字段 / 配额（1.8 未确认项），实测不过就把本级整体推后，不阻塞其余 P1 内容 |
| `internal/api/settings_covers.go` (新) | `cover-status` / `cover-candidates` / `accept` / `reject` / `cover-fill` / `cover-fill/album` / `_candidates/{key}/{n}` 图像端点 |
| `internal/api/api.go:164-173` | 路由注册（`a.adminScope`） |
| `internal/library/maintenance.go` | `LibraryMaintenanceStats` 增 `AlbumsMissingCover`/`CoverCandidates`/`CoverJobsPending`；`CleanLibrary` 增 `kind='cover-jobs'` |
| `internal/web/assets/settings.js` | 维护区新 tile + 候选确认 modal（无新文件） |
| `internal/web/assets/i18n-settings.js` / `i18n-errors.js` | 三语文案与新错误码 |
| `internal/library/browse.go` | `BrowseItem.CoverSource` + SQL JOIN |
| `internal/config/config.go` | `HIFIHUB_COVERS_DEEZER`（默认 `false`） |
| 测试 | T13、T14、T17–T21、T22 的 Deezer 关闭零请求断言 |

工作量：**约 4–5 人日**（服务端 2d；前端候选确认 UI 1.5d；i18n 与测试 1d。Deezer client 若因 1.8 未确认项实测不过而推后，约省 0.5d，不影响本阶段其余交付）。

### P2 — 批量补全、统计与治理

| 项 | 文件 |
| --- | --- |
| 批量分片与进度可视（按 mount 分批、显示本轮计数、ETA） | `internal/library/coverfill.go`、`internal/api/settings_covers.go`、`settings.js` |
| 按来源/年份/曲库分布的统计卡片（各源命中率、平均置信度、候选积压） | `internal/library/maintenance.go`、`settings.js` |
| 繁简归一化与别名表（`artist_aliases` 已有 alias 概念，可复用其口径） | `internal/textnorm`、`internal/library/aliases.go` |
| 撤销「本次补全」批量回滚（按 `fetched_at` 区间） | `internal/library/coverfill.go`、`internal/api/settings_covers.go` |
| WebDAV 源封面命中率专项（**补全本身 P0 起就已纳入**，见第六节入口 1 与第十节第 5 条；此处只做命中率统计与测试扩展） | 测试 T18 扩展 + 文档 |
| 可选：标签回写（把在线封面写进音频文件） | **不在本方案范围**——会触碰用户文件，需单独设计与授权 |

工作量：**约 4–6 人日**。

---

## 十、决策记录（已定 · 2026-12-08 确认）

原「待拍板清单」全部落定，实施时以本节为准；三条主决策由你确认，四条次要点按本方案原本的推荐值锁定。

| # | 事项 | 结论 | 生效位置 |
| --- | --- | --- | --- |
| 1 | Deezer 兜底默认值 | **默认关闭**：`HIFIHUB_COVERS_DEEZER=false`，需运维显式开启；开启后该级置信度仍 −10，低分只进候选。接口细节仍属未确认（1.8），P1 动手前先实测，实测不过则整级推后 | 第六节 env 表、2 节 L5、8.1 风险表、P1 文件表、T22 |
| 2 | 扫描后自动补 | **默认开启**：`HIFIHUB_COVERS_AUTO_FILL=true`，`false` 退回纯手动。首轮出站前维护页需显示待补专辑数（`cover-status.albums_missing`），`INSTALL.md` + README 三语写明出站内容 | 第六节 env 表与入口 1、8.1 隐私行、T22 |
| 3 | 原图尺寸 | **统一 1000px**，语义为「入库原图长边 ≤1000、不 upscale」（`-500` 命中即存 500px）。**不扩 `CoverSizes`**，变体档位保持 `96/256/384/640`，1000px 不是可请求的变体 | 1.8 CAA 尺寸行、4.2、4.7、T15 |
| 4 | provenance 落表方式 | **独立表 `cover_provenance`，不给 `covers` 加列**（决定性理由：`rebuildCoversTable` 只搬三列 + 备份只带三列，见 1.6）。备份因此不携带来源，恢复后 `cover_source` 显示为空，`INSTALL.md` 需说明「要保留补全记录请备份整个数据目录」 | 3.4 DDL、4.6、8.1 备份一致性行与老库迁移竞态行 |
| 5 | WebDAV 远程源 | **纳入首批补全范围**（P0 起，与本地源同一入队路径）。该源本地级必然落空、直接走 L3+，是出站量最大也是收益最大的一块；候选队列（P1）与统计（P2）随之覆盖 | 第六节入口 1、P2 表、T18 |
| 6 | 候选图 TTL | **保留 90 天**：仅 `manual`/`candidate`/`rejected` 且 `reviewed=0` 的行按 `updated_at` 回收，连带删 `artwork-candidates/<album_key>/`；挂在 `CleanLibrary(kind='cover-jobs')`，手动触发不自动跑。`resolved`/`reviewed=1`/`pending`/`queued`/`running` 不清 | 3.4 队列 TTL 条、第七节 accept/reject、P1 `maintenance.go` 行 |
| 7 | `cover_source` 暴露面 | **只服务管理台**：随 `BrowseItem` 自然透传，但不作为终端/第三方契约字段——终端不展示、文档不宣传、遥控器契约测试不加断言；将来要对外承诺另走接口版本化 | 第七节后两条、T21 |

### 10.1 最终生效的默认值一览

| 配置 | 默认值 |
| --- | --- |
| `HIFIHUB_COVERS_ONLINE` | `true` |
| `HIFIHUB_COVERS_AUTO_FILL` | `true` |
| `HIFIHUB_COVERS_DEEZER` | `false` |
| `HIFIHUB_COVERS_GAP` | `0`（各源下限：MB 1050ms / CAA 150ms / Deezer 500ms） |
| `HIFIHUB_COVERS_MB_BASE` / `_CAA_BASE` / `_DEEZER_BASE` | 空（官方地址） |
| `HIFIHUB_COVERS_BATCH` | `200`（单轮 pass 作业上限，另有 20min wall-clock 上限） |
| `HIFIHUB_COVERS_PASS_INTERVAL` | `15m`（带 jitter，禁止整点） |
| `HIFIHUB_COVERS_MIN_SCORE` | `70`（`50–69` 进候选，`<50` 只记 `manual`） |
| 入库原图长边 | `≤1000px`，JPEG q86（透明源保留 PNG） |
| 变体档位 | `96 / 256 / 384 / 640`（不扩） |
| 候选队列 TTL | `90 天`（仅 `manual`/`candidate`/`rejected`，手动清理） |

### 10.2 仍然未确认（实施期核实，不阻塞设计）

- Deezer 的端点形状、`cover_xl` 实际尺寸、`nb_tracks` 字段、速率配额与 ToS 对第三方客户端抓取封面的态度（1.8）。
- CAA 在生产环境下的实际限速表现：文档写「目前无速率限制规则」但保留 503，需按第五节的 `Retry-After` 处理并实测确认（T3）。
- `audiometa v0.16.0` 导出的 `MusicBrainzAlbumID` 在各容器下的实际覆盖率——**字段存在已核实**（模块缓存 `internal/types/tags.go`），但 MP4 依赖 `----:com.apple.iTunes:MusicBrainz Album Id` 自由 atom、MKA/FLAC 依赖 Vorbis comment 同名 key，写入方（Picard / 各类 ripper）不一定填 → 覆盖率需在 P0 用真机曲库抽样确认，并据此决定 L4 搜索的实际占比。
