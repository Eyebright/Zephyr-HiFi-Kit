# Zephyr Audio Transport (ZAT) 协议规格 · v0.1

> 状态：功能验证阶段草案（vertical slice）。本协议是 Zephyr HiFi Kit 自有的
> 音频传输协议，设计参照 Roon RAAT 的「服务端解码 → 缓冲流式推送 → 终端时钟驱动播放」
> 模型，但为独立实现，不兼容也不复用 RAAT 的私有报文。
>
> 本文件位于仓库根目录，**不属于官网 `docs/`**，不会被 GitHub Pages 发布。

---

## 1. 目标与范围

ZAT 把「真正的音频解决方案」融入现有的 Zephyr HiFi Kit 机群下发/监控平台：

- 服务端从 **SMB/CIFS 挂载** 的媒体库取音频，**识别格式**，**解码为 PCM**，
  经 ZAT **流式推送** 到指定终端。
- 终端 Agent 接收 PCM，经 **ALSA** 落地播放，并把播放状态回灌到现有的
  心跳 / 播放门控 / 审计体系。

ZAT 只负责「源 → 终端」的音频传输与播放控制；机群编排、签名下发、灰度、
席位授权、审计仍由现有平台承担，ZAT 复用其鉴权与节点模型。

### v0.1 垂直切片（本阶段交付）

| 维度 | v0.1 范围 |
| --- | --- |
| 编解码 | FLAC（CGO libFLAC 解码）、WAV/PCM（直读）。其余格式先**识别入库**，解码留 v0.2 |
| 传输 | TCP，长度前缀帧；控制 payload 用 JSON，音频 payload 用二进制 PCM |
| 终端数 | 单终端单会话（多房间同步留 v0.2） |
| 输出 | ALSA `hw:` 真实设备 + `plug:null` 回环（CI 无硬件验证） |
| 采样 | 源码原生采样率/位深直出，不做重采样（重采样留 v0.2） |
| 来源 | 内核 CIFS 挂载（`mount.cifs`）的媒体库目录 |
| 鉴权 | 复用每节点 secret（注册时签发），可选 TLS |

### v0.2+ 路线图（非本阶段）

UDP/QUIC 低延迟传输与自研可靠层、多房间时钟同步、MP3/ALAC/AAC/DSD 解码
（ffmpeg/minimp3）、重采样（libsamplerate）、音量归一化、与 AirPlay2/RAAT
终端的互通网关。

---

## 2. 角色与拓扑

```
        ┌────────────────────────── Server (x86_64 Linux) ──────────────────────────┐
        │  SMB/CIFS 挂载 ── 媒体库扫描/格式识别 ── 解码(libFLAC) ── ZAT 源端          │
        │  节点注册表(NodeID/IP/secret) ── 心跳/播放门控/审计 ── 控制台 UI            │
        └───────────────▲───────────────────────────────────────────┬───────────────┘
                        │ 控制+音频 (TCP, 终端主动外连)               │ 现有 HTTP/JSON
                        │                                            │ (注册/心跳/拉任务)
        ┌───────────────┴────────────────────────────────────────────▼──────────────┐
        │  Endpoint / 终端 Agent (amd64/arm64/armhf)                                  │
        │  ZAT sink ── 预缓冲 ── ALSA 播放 ── 本地播放 UI ── playing/active_proto 上报 │
        └────────────────────────────────────────────────────────────────────────────┘
```

**连接方向：终端主动外连服务端**（与现有「Agent 拉取、服务端是唯一下发源」模型一致，
NAT 友好）。服务端不主动拨号终端；服务端对终端本地 UI 的访问仍走现有反向代理
（`internal/api/proxy.go` 注入 `X-Node-Secret`）。

- **源端（Source）**：服务端 ZAT 监听端口（默认 `tcp/7800`，可配置）。
- **汇端（Sink）**：终端 Agent 内的 ZAT 客户端。

---

## 3. 与现有平台的集成点（复用，不重造）

| 现有机制 | 文件 | ZAT 如何复用 |
| --- | --- | --- |
| 节点注册 + 每节点 secret | `internal/node/node.go` `Register` | ZAT HELLO 用 `node_id` + secret 鉴权；secret 永不落日志 |
| 心跳播放状态 | `Heartbeat.Playing/ActiveProto/DacHolderPID` | ZAT 播放中 `Playing=true`、`ActiveProto="zat"`、`DacHolderPID=`ALSA 持有进程 |
| 服务端下发策略 | `HeartbeatResult.DacDevice/DacArbitration/PlayProtect` | 播放目标为已激活播放设备 `node_id::hw`；显式目标通过 `SETUP.lock_device` 锁定，兼容调用才使用终端偏好；`PlayProtect` 影响门控 |
| 播放门控 FR-3.10 | 服务端 + 终端双侧 | ZAT 播放即「正在播放」，系统升级/停服务/关机被既有门控拦截（409） |
| 本地控制门禁 | `ALLOW_LOCAL` + `X-Node-Secret` | 终端本地播放 UI 的变更路由沿用同一门禁 |
| 审计 | 现有审计 + CSV/JSON 导出 | ZAT 会话建立/播放/停止/错误写审计事件 |
| 发现协议诊断 | mDNS/DNS-SD | ZAT 服务以 `_zephyr-audio._tcp` 广告（`zat/mdns`），终端回落 /24 签名探测 |

---

### 3.1 Agent HTTP 入站认证

以下四个入口默认要求 `X-Node-Secret`，值为注册时签发的每节点 secret：

- `POST /api/v1/nodes/{id}/heartbeat`
- `POST /api/v1/nodes/{id}/snapshot`
- `GET /api/v1/nodes/{id}/commands`：控制台可另用有效管理员会话读取，仍遵守管理员安全上下文与同源校验；播放会话不能替代节点或管理员身份。
- `POST /api/v1/commands/{id}/result`：按数据库中该命令的所属节点验密，不能用其他节点的密钥回报结果。

服务端新增 `nodes.secret_hash`，保存 secret 字符串的 SHA-256 十六进制摘要，使用恒定时间摘要比较；启动时回填旧节点，注册与恢复节点时同步生成。**目前不是“只存哈希”**：原 `nodes.secret` 仍用于既有反向代理、地址推送、发现 HMAC 等协议，未在本轮迁移或删除，也不经节点 JSON 输出。

`HIFIHUB_NODE_AUTH=true` 为默认值，空值或非法值仍强制认证；`false` 仅临时宽限完全缺失 header 的已有远程节点。空 header、重复 header、错误 secret、不存在的节点及服务端本机节点不会被宽限。拒绝返回 `401 node_auth_required`；不存在的命令仍返回 404。宽限和拒绝均记录 `node_auth` 审计及结构化警告，包含真实连接来源与原因，不信任转发头、不记录密钥；宽限请求标为 `legacy_missing_secret/grace`，不是已认证身份。

新 agent 的 Linux/Android 管理客户端每次请求读取当前持久化 secret，并用于 JSON、包下载和分发下载；禁止跨源重定向泄露自定义认证头。升级顺序、旧版宽限风险和 HTTP 明文限制见 INSTALL 的“终端入站认证与升级宽限”。其他 public 入口未因此自动获得节点认证。

## 4. 发现与会话建立

1. 服务端在 ZAT 端口**绑定成功之后**发布 mDNS/DNS-SD 服务
   `_zephyr-audio._tcp.local`（`zat/mdns`，标准库 `net` + `github.com/miekg/dns` 手写
   线协议，不依赖 third-party mDNS 栈）。服务端绑定 `0.0.0.0:5353` 前用
   `ListenConfig.Control` 设 `SO_REUSEADDR`（Unix 另设 `SO_REUSEPORT`）并加入组播组
   `224.0.0.251`，因此可与树莓派 OS 自带的 avahi（同样设置 reuse）共享该端口。
   实例名 = 服务端 DiscoveryID（`<data>/server-id`，可用 `HIFIHUB_DISCOVERY_ID` 覆盖，
   非 DNS 标签字符剔除，`.`→`-`，截断到 63 字节）；发布前先在 700 ms 窗口内浏览同名
   服务（浏览走临时源端口，即使 5353 已被 avahi 占用也能发问），已被占用则自动改名
   `<id>-2` … `<id>-99`。记录 TTL 120 s，启动连发 2 次公告、之后每 60 s 刷新，停止时
   发 goodbye（PTR TTL 10 s + SRV/TXT/A TTL 0）让缓存尽快失效；应答按 RFC 6762 §7.1
   做 known-answer 抑制，SRV/TXT/A 置 cache-flush 位，服务类型 PTR 不置（共享记录）。
   TXT 记录：

   | 字段 | 含义 | 取值 |
   | --- | --- | --- |
   | `port` | ZAT 源端口 | `HIFIHUB_ZAT_ADDR` 实际绑定端口（默认 `tcp/7800`） |
   | `ver` | ZAT 线协议版本 | `1`（`zat.Version`） |
   | `caps` | 服务端可推 codec | `flac,pcm_s16le,pcm_s24le,pcm_s32le`（与 `HELLO_ACK.caps.codecs` 同源） |
   | `node` | 服务端 DiscoveryID | 与签名回复的 `server_id` 一致（冲突改名只改 DNS 实例名，此字段不变） |
   | `http` | 管理端口（仅探测提示） | `HIFIHUB_LISTEN` 端口（默认 `tcp/8080`） |

   **TXT 是提示而非凭据**：终端只从中取候选 IP 与 HTTP 探测端口（`port=`  advertise 的
   ZAT 端口不参与拨号），实际写入的 ZAT 地址必须来自
   `/api/v1/discover` 的 HMAC 签名回复（见 §6 发现条目），因此局域网内伪造 mDNS 响应无法
   把终端引到攻击者的监听端口。绑定/加入组播失败（无组播接口、容器未用 host 网络）只记
   warning，HTTP 与 ZAT 服务照常运行。`HIFIHUB_MDNS=false` 关闭
   发布；终端侧 `HIFIHUB_AGENT_MDNS=false` 关闭浏览。
   终端浏览从**临时源端口**向 `224.0.0.251:5353` 发 PTR 查询并置 RFC 6762 §5.4 的
   unicast-response（QU）位，应答因此单播回到该端口——终端全程不绑 5353、也不需要加入
   组播组，与 avahi/Bonjour/systemd-resolved 天然共存。900 ms 窗口内按 PTR→SRV/TXT→A
   逐跳补问（每实例每问一次，不重复发问），结果按 `ip:port` 去重。无应答或校验失败即回落
   /24 探测（`GET /api/v1/discover?node_id=…&nonce=…`，端口含当前端口与 8080）；Android
   受组播锁限制通常直接走 /24 回落，日志会说明原因。
   终端亦可由控制台「播放到终端」指令触发（指令经现有命令通道下发，含服务端 ZAT 地址与会话令牌）。
2. 终端按 §5.4 的策略拨号服务端 ZAT 端口（`off` 裸 TCP；`require` 先完成 TLS 1.3 握手；
   `auto` 先试 TLS，不被接受则重拨明文），再发送 `HELLO`（携带 `node_id`、secret 摘要、能力）。
   源端在 `Accept` 之后先 Peek 4 字节决定走哪条路径（§5.1），所以这一步对不认识 TLS 的终端
   零改动。
3. 服务端校验 secret 与节点状态（在线、已授权、席位充足），回 `HELLO_ACK`
   （携带会话 ID、服务端能力、 negotiated 默认参数）。
4. 服务端发 `SETUP`（曲目、PCM 格式、采样率、声道、预缓冲毫秒、目标 ALSA 设备及锁定标志）。
5. 终端回 `SETUP_ACK`（确认 ALSA hw params 可开），进入 `READY`。
6. 服务端发 `PLAY` 并开始推送 `AUDIO` 帧；终端预缓冲达标后开始 ALSA 写入。

> 兼容顺序：嗅探只窥探不消费（被窥探的字节由重放包装器交回），明文路径与引入 TLS 之前逐字节
> 相同；`Flags.bit1` 只是观测位，v0.1 没有任何接收方依赖它判定安全属性。旧终端连 `auto` 源端
> = 原明文路径；新终端连不认识 TLS 的旧源端 = 握手被拒后重拨明文；源端切到 `require` 后旧终端
> 收到 `ERROR{tls_required}` 再断连，拿到的是诊断而不是裸复位。**终端侧默认策略是 `auto`**：
> 升级后的终端会主动试握手，源端不接受就在 2 s 窗口后走明文，因此服务端打开加密不需要逐台改
> `HIFIHUB_AGENT_ZAT_TLS`；要关掉得显式写 `off`。
> 服务端把自身的 SPKI pin 记在连接日志（`transport=tls1.3`）并由 `Server.TLSPin()` 暴露，
> `/api/v1/discover` 的签名回复与服务端主动下发的 `server-endpoint` 都带 `zat_tls`/`zat_spki`
> （见 §5.4 与 §6），终端采纳后写进 `server-url.json`；没有下发也没有 pin 时靠 TOFU 或环境变量。

> secret 鉴权：HELLO 携带 `node_id` 与 `secret_sha256`（secret 的 SHA-256，
> 避免明文传输；启用 TLS 时可直接带 secret）。服务端按节点注册表比对。

---

## 5. 传输层与帧格式

v0.1 使用**单条 TCP 连接**复用控制与音频（控制帧小且少，音频帧大且连续；
TCP 保证有序可靠，简化垂直切片）。v0.2 再拆分控制/音频通道或改 UDP/QUIC。

### 5.1 帧头（固定 16 字节，大端）

```
偏移  长度  字段          说明
0     4     Magic         ASCII "ZAT1" = 0x5A 0x41 0x54 0x31
4     1     Version       0x01
5     1     Type          消息类型（见 5.2）
6     2     Flags         bit0=音频帧 bit1=TLS 内 bit2=需 ACK（其余保留 0）
8     4     Seq           uint32，每连接单调递增（控制与音频共用计数器）
12    4     PayloadLen    uint32，payload 字节数（不含帧头）
16    ...   Payload       控制帧=JSON(UTF-8)；音频帧=二进制（见 5.3）
```

- 接收方先读 16 字节帧头，校验 Magic/Version，再按 `PayloadLen` 读 payload。
- `PayloadLen` 上限 v0.1 为 1 MiB（音频帧典型 ≤ 64 KiB）；超限即 `ERROR` 并断连。
- 帧头前 4 字节同时是**传输判据**：服务端 `Accept` 后用 `bufio` Peek 4 字节（不消费），
  `0x16 0x03`（TLS record 的 Content Type=22 + Major=3）交给 TLS 栈握手，握手完成后仍按本节
  格式读帧；`ZAT1` 走原明文路径；两者都不是（包括不足 4 字节）直接断连并记录原因。被窥探的
  字节由重放包装器交回上层，嗅探对帧解析透明，TLS 会话内的帧布局与明文完全一致。
- 帧解析为纯 Go，可无 CGO 单测（见任务 #70）。

### 5.2 消息类型

| Type | 名称 | 方向 | Payload | 说明 |
| --- | --- | --- | --- | --- |
| 0x01 | HELLO | sink→source | JSON | 鉴权 + 能力声明 |
| 0x02 | HELLO_ACK | source→sink | JSON | 会话 ID + 服务端能力 |
| 0x03 | SETUP | source→sink | JSON | 曲目 + PCM 格式 + 缓冲参数 |
| 0x04 | SETUP_ACK | sink→source | JSON | ALSA hw params 确认 |
| 0x05 | PLAY | source→sink | JSON | 开始/恢复播放（可带起始 PTS） |
| 0x06 | PAUSE | source→sink | JSON | 暂停（保持 ALSA 句柄） |
| 0x07 | SEEK | source→sink | JSON | 跳转到样本位置 |
| 0x08 | STOP | source→sink | JSON | 停止并 drain |
| 0x09 | VOLUME | source→sink | JSON | 音量 0..100（软音量，v0.1） |
| 0x0A | STATUS | sink→source | JSON | 周期上报：位置/缓冲/时钟/状态 |
| 0x0B | TEARDOWN | 双向 | JSON | 关闭会话 |
| 0x0C | ERROR | 双向 | JSON | 错误码 + 描述 |
| 0x0D | PING | 双向 | JSON | 保活（带 nonce） |
| 0x0E | PONG | 双向 | JSON | 保活响应 |
| 0x10 | AUDIO | source→sink | 二进制 | PCM 帧（见 5.3） |
| 0x11 | TRACK_META | source→sink | JSON | 正在播放元数据（标题/艺术家/专辑/时长/封面 URL） |
| 0x12 | SET_DEVICE | source→sink | JSON | 兼容用首选 ALSA 输出（仅未锁定的 SETUP 生效） |
| 0x13 | HOST_ACTION | source→sink | JSON | 主机自身电源动作，仅 `caps.power` 声明过的动词 |

### 5.3 音频帧 payload（二进制，大端）

```
偏移  长度  字段
0     8     PTS        uint64，本帧首样本的「曲目内样本位置」（采样时钟）
8     4     TrackIDLen uint32
12    N     TrackID    UTF-8 曲目标识
12+N  ...   PCM        交错 little-endian 样本，格式由 SETUP 协商
```

- PCM 格式：`S16_LE` / `S24_LE`（3 字节紧凑）/ `S32_LE`，声道交错。
- 每帧样本数 = `len(PCM) / (channels * bytesPerSample)`。
- PTS 以**样本数**计（与采样率无关），终端按本地 ALSA 时钟消费，避免漂移。

### 5.4 传输加密（TLS 1.3）

ZAT 帧本身不加密，加密发生在它下面一层：源端按 §5.1 的嗅探结果决定这条连接是 TLS 会话还是
裸 TCP，两种情况下帧布局、序号、消息类型完全相同——**没有新增任何消息类型**，TLS 会话只把
帧头 `Flags.bit1` 置位。两端 `MinVersion = TLS 1.3`（1.3 无可协商的旧版本，也少一次往返）。

三态策略（常量集中在 `zat.TLSMode`，无法识别的取值回落各自默认——服务端与终端都是 `auto`，
不存在「大概加密了」的中间态）：

| 策略 | 源端（服务端） | 汇端（终端） |
| --- | --- | --- |
| `off` | 只接受 `ZAT1`；收到 TLS record 直接断连并记录原因 | 只发明文，永不握手（显式关闭，不会被默认值覆盖） |
| `auto`（**两侧默认**） | 明文与 TLS 都接受 | 先试 TLS；握手不被接受或 **2 s** 内无结果则**重新拨号**走明文——源端已把 ClientHello 当坏帧关掉那条 socket，无法复用 |
| `require` | 明文一律拒绝：先发一帧 `ERROR{code:"tls_required"}` 让旧终端拿到诊断，再断连 | 只走 TLS（握手窗口 10 s），握手不成即连接失败，绝不回落明文 |

- **信任来自 SPKI 钉扎而非 CA**：局域网叶子是自签的，终端没有可校验的签发链，因此用
  `InsecureSkipVerify` + `VerifyPeerCertificate`，在握手内比对叶子证书的
  `SHA-256(RawSubjectPublicKeyInfo)`，表示为 `sha256/<base64>`（`zat.SPKIPin` /
  `zat.CanonicalPin`，带不带 `sha256/` 前缀都接受）。`ServerName` 仍填对端 IP/主机名，
  便于日志与将来切换到真正的 CA 链。
- **TOFU**：策略为 `auto`/`require` 且尚无钉扎时，握手成功即记录看到的 pin 并持久化到
  `server-url.json`（`zat_spki`），此后每次握手都必须匹配。不匹配是**不可降级**错误：
  即使策略是 `auto` 也直接失败，因为「对方还在握手但换了密钥」正是中间人摘掉加密的表现。
- **pin 的稳定性取决于密钥的稳定性**：源端因主机新增地址（SAN 变化）或叶子到期而重签时，
  复用 `<data>/tls` 里的既有私钥只重签叶子，指纹（证书 SHA-256）会变、pin 不变。否则一次
  DHCP 重新分配就能把 `require` 的终端群锁在门外。
- **证书复用**：`HIFIHUB_TLS_CERT` + `HIFIHUB_TLS_KEY` 指定操作员证书对（局域网 CA），
  任一路径无效即回落 `internal/secure` 自签的实例叶子；ZAT 与控制台共用同一份证书材料，
  主机上不会出现第二套密钥。自签叶子私钥落盘 `0600`、目录 `0700`，权限被放宽（组可读）时
  视为不可用并重新生成，绝不明说「大概还能用」。
- 服务端本机输出（`local::*`）在进程内构造，不经 `Accept`，也就没有可升级的传输；
  `require` 下它照常播放。
- 加密是**逐连接**决定，不是全局开关：同一源端可以同时服务已升级与仍在明文的终端，
  因此 TLS 不需要协议版本升级，也不影响 §13 的位完美约束。

策略与密钥的传播（终端不必逐台配环境变量）：

- **发现应答**：`/api/v1/discover` 的签名回复多带 `zat_tls`/`zat_spki` 两个字段，签名
  `hmac_tls = HMAC-SHA256(node_secret, node_id|nonce|server_id|host|zat_port|zat_tls|zat_spki)`
  放在**另一个字段**里，原来的 5 段 `hmac` 形状一字不改——因此旧终端照旧校验通过，新终端
  校验 `hmac_tls` 后才采纳传输参数。缺字段、签名不对、或应答来自另一个端口，一律不采纳。
- **服务端主动下发**：`POST /local/api/server-endpoint` 的 body 同样可选携带这两个字段；
  不带就等于旧 payload。地址变了 → 重启终端（HTTP 与 ZAT 都要重连）；只有传输变了 →
  就地更新，生效边界是**下一次拨号**，正在播放的会话不被打断。
- **持久化与端点变更**：解析结果写进 `server-url.json`（`zat_tls`/`zat_spki`）。地址换了就丢掉
  旧地址的 pin 重新 TOFU（key 属于那台主机，跟着地址走会把它钉到别处）；策略是操作员的设定，
  跨地址保留。同一地址已有 pin 时，下发的新 key **不覆盖**它——同址换 key 正是钉扎要拦的事。
- **能力上报**：`HELLO.caps.tls` 是「这个终端会讲 TLS」的能力位，与策略无关（`off` 的终端也带
  `true`）。源端把能力位和该连接实际的传输一起折算成 `zat_tls_mode`（`tls`/`plain`/
  `unsupported`）落到节点表，控制台据此显示「已加密 / 明文 / 不支持加密」；从未上报过的终端字段
  为空，显示为未连接而不是「明文」，避免把旧版本误读成不安全。
- **Android**：终端核心是 `libzatagent.so`（c-shared），配置由 Kotlin shell 经
  `ZatStart(cfgJSON)` 传入，因此这两个字段用 `zat_tls`/`zat_spki` 两个 JSON 键透传，JNI 符号表
  不变。配对前 Android 只有**未鉴权**的 /24 健康探测（拿不到签名传输），所以它按 `auto` + TOFU
  起步：没有 pin 也能加密，握手不成则明文继续播。shell 侧 `ZatCore.transport()`（导出
  `ZatTransport`）与终端控制台 `/api/state` 的 `transport` 给出同一份生效结果。

---

## 6. 控制消息 payload（JSON 示例）

```jsonc
// HELLO (sink→source)
{ "node_id": "n-abc", "secret_sha256": "<hex>", "agent_version": "0.4.0",
  "caps": { "codecs": ["pcm"], "formats": ["S16_LE","S24_LE","S32_LE"],
            "rates": [44100,48000,88200,96000,176400,192000],
            "max_channels": 2, "alsa_devices": ["hw:0,0","hw:1,0"],
            "tls": true, "power": ["reboot","shutdown","suspend"] } }
// caps.tls 是能力位（这个构建会讲 ZAT-over-TLS），不是「本次已加密」的声明；缺失
// 才代表终端早于该传输。源端把能力位与本连接的实际传输一起写入节点的
// zat_tls_mode（tls/plain/unsupported），见 §5.4。
// caps.power 列出这台机器愿意执行的 HOST_ACTION 动作；省略或空数组表示「没有电源
// 控制」，源端据此决定是否显示按钮，因此旧终端不需要重新配对。

// HELLO_ACK (source→sink)
{ "session_id": "s-123", "server_version": "0.4.0",
  "caps": { "codecs": ["flac","wav"] }, "prebuffer_ms": 250 }

// SETUP (source→sink)
{ "session_id": "s-123", "track_id": "t-1", "format": "S24_LE",
  "rate": 96000, "channels": 2, "prebuffer_ms": 250,
  "alsa_device": "hw:1,0", "lock_device": true, "total_samples": 12345678, "gain_db": 0, "mqa": true,
  "dop": false, "dsd_rate": 0 }

// SETUP_ACK (sink→source)
{ "session_id": "s-123", "ok": true, "opened": { "format":"S24_LE","rate":96000,"channels":2 },
  "buffer_frames": 4096, "bit_perfect": true }

// PLAY / PAUSE / STOP / SEEK / VOLUME
{ "session_id": "s-123", "start_pts": 0 }          // PLAY
{ "session_id": "s-123" }                          // PAUSE / STOP
{ "session_id": "s-123", "advance": true }         // STOP（队列自动切曲，提示可保留设备句柄）
{ "session_id": "s-123", "pts": 4800000 }          // SEEK
{ "session_id": "s-123", "volume": 80 }            // VOLUME

// STATUS (sink→source, 每 ~500ms；会话建立前也上报，session_id 为空)
{ "session_id": "s-123", "state": "playing", "pts": 4800000,
  "buffer_ms": 240, "queue_ms": 180, "hw_ms": 60, "underruns": 0, "alsa_device": "hw:1,0",
  "pref_device": "hw:1,0", "clock_ppm": 0, "dac_holder_pid": 4242 }
// `queue_ms` 是已收到但未交给设备的 PCM，`hw_ms` 是设备已接收但未播出的部分，
// `buffer_ms` 始终是两者之和（旧终端只报 `buffer_ms`，新源按 `queue_ms+hw_ms` 优先）。
// 热插拔刷新（可选，仅声卡列表变化时携带；旧源忽略未知字段）：
// { …, "alsa_devices": ["hw:0,0","hw:3,0"],
//   "alsa_device_info": [{"hw":"hw:0,0","name":"b1"},{"hw":"hw:3,0","name":"AUDIO"}] }
// 非 nil 空数组表示设备已全部移除；字段省略表示本次不更新设备列表。

// SET_DEVICE (source→sink；兼容用终端偏好，仅 lock_device=false 时生效)
{ "device": "hw:1,0" }

// HOST_ACTION (source→sink；action ∈ {reboot, shutdown, suspend}，且必须出现在本连接 HELLO 的 caps.power 里)
{ "action": "reboot" }

// TRACK_META (source→sink)
{ "track_id":"t-1","title":"…","artist":"…","album":"…",
  "duration_ms":210000,"codec":"flac","rate":96000,"channels":2,"cover_url":"…","mqa":true,
  "dop":false,"dsd_rate":0 }

// MQA：HELLO.caps.mqa 声明终端支持位完美直通；SETUP.mqa=true 要求直连 hw:
// 设备、禁用插件/重采样与软件音量，SETUP_ACK.bit_perfect 确认零转换路径。
// 该确认只覆盖终端自己这一段：服务端若已用 ffmpeg 把码流转成 PCM（播放状态
// GET /api/v1/nodes/{id}/play 的 converted=true），位完美宣称由服务端撤回，
// 终端不必也不得改判。
// DSD：服务端把 DSF/DFF 打包为 DoP（24-bit，0x05/0xFA 逐帧交替），SETUP.dop=true
// 并给出源 dsd_rate，载波速率=dsd_rate/16；终端同样走严格 hw 路径。
// 发现：GET /api/v1/discover?node_id=…&nonce=… 返回 server_id、zat_port 与
// HMAC-SHA256(node_secret, node_id|nonce|server_id|host|zat_port)，终端校验后切换地址。
// 源端启用 TLS 视图后额外返回 zat_tls（off/auto/require）与 zat_spki，并另发
// hmac_tls = HMAC-SHA256(node_secret, node_id|nonce|server_id|host|zat_port|zat_tls|zat_spki)；
// 原 hmac 一字不改，所以旧终端照样校验。终端只有验过 hmac_tls 才采纳这两个字段，
// 并按 §5.4 的规则落盘（换地址丢 pin、同址不换 key）。
// 服务端主动配置：GET /local/api/identity?nonce=… 返回 node_id 与
// HMAC-SHA256(node_secret, node_id|nonce|server-endpoint)；服务端校验通过后才用
// X-Node-Secret 调用 POST /local/api/server-endpoint 下发 server_url/zat_addr，
// 以及同样可选的 zat_tls/zat_spki（不带即与旧 payload 完全相同）。

// ERROR
{ "session_id":"s-123","code":"decode_failed","detail":"…","fatal":true }

// TEARDOWN
{ "session_id":"s-123","reason":"user_stop" }
```

---

## 7. 会话状态机

```
IDLE ──HELLO──> AUTHENTICATED ──SETUP──> READY ──PLAY──> PLAYING
                                                   PLAYING ──PAUSE──> PAUSED
                                                   PAUSED  ──PLAY───> PLAYING
                                                   PLAYING ──SEEK───> PLAYING(新 PTS)
                                                   any ──STOP──> STOPPED ──TEARDOWN──> IDLE
                                                   any ──ERROR(fatal)/断连──> IDLE
```

- 终端在 `PLAYING` 时把 `Playing=true`、`ActiveProto="zat"` 写入心跳。
- `PAUSED`/`STOPPED` 时 `Playing=false`；ALSA 句柄在 `PAUSED` 保持，`STOPPED` drain 后关闭。
- 会话超时（无 PING/PONG 且无 STATUS > 15s）视为断连，服务端停流并写审计。

### 7.1 播放设备控制面

- 服务端按 `(node_id, hw)` 登记播放设备；控制面稳定标识为 `device_key = node_id + "::" + hw`。`default` 是始终存在的特殊输出，但仍需激活。
- 一台终端可登记多个播放设备，但同一 ZAT 连接只有一个音频流。选择同一终端的另一个设备会替换当前流，不构成多路同步播放。
- 全局播放器只接受已激活、终端在线且设备当前存在的目标。显式目标在首次 SETUP、seek 重开和 DSD 回退重开时均携带 `lock_device=true`；终端本地偏好不能覆盖它。
- 队列、播放模式、音量和睡眠定时按 `device_key` 隔离；自动续播沿用当前设备。节点级 `Playing` 是所有设备播放态的聚合安全信号，用于删除、维护和升级门控。
- STOP 只校验设备标识格式并停止匹配的当前流，不要求设备仍在线或仍存在，以便 DAC 拔除或停用后仍能清理会话。

### 7.2 主机电源控制

- 电源动作不属于任何会话：`HOST_ACTION` 只带 `action`，不带 `session_id`。sink 先停掉当前流（等价于 STOP + TEARDOWN），再执行动作，否则挂起/关机把 PCM 卡在管道里，恢复后是一串噪声而不是静音。
- 服务端主机的动作由服务端进程自己执行（`internal/hostpower`），终端主机的动作由 agent 执行并受 `allow_power` 门控；两者都把动词交给 `systemctl`，也就是交给 logind，进程本身不需要 root，权限来自一条只授予 `Reboot`/`PowerOff`/`Suspend` 的 polkit 规则。
- 未声明的动词由 sink 回 `ERROR{code:"power_unsupported"}`（非 fatal，会话继续）；三个动词之外的字符串在服务端就被白名单挡下（HTTP 400 `power_action_invalid`），不会变成任何一端的命令参数。成功执行则连接随机器断电/挂起消失，服务端按断连处理，节点行留在原地等下一次心跳。
- 控制台入口是管理员接口：`GET /api/v1/nodes/{id}/power` 读实时能力（离线或未升级的终端返回空列表），`POST /api/v1/nodes/{id}/power` 带 `{"action":"reboot|shutdown|suspend"}` 执行。两条都走 adminScope 安全上下文；动作与结果另记一行审计（`node_power`），因为通用审计只记方法与路径、不记请求体，而重启与关机的后果并不相同。
- 旧终端不报 `caps.power`，控制台因此不显示电源按钮——不需要重新配对，也不会有人对着没升级的终端点关机。

---

## 8. 缓冲、时钟与播放

- **预缓冲**：终端收到 `PLAY` 后先累积 `prebuffer_ms`（服务端默认 200ms，`SETUP` 可按流覆盖，
  取不到时回落 `HELLO_ACK` 值）PCM 再开首次 ALSA 写入，降低 underrun；整段曲目短于该目标时
  按剩余长度放行，软件队列已满时也直接放行，避免卡住控制帧。目标一旦达成即闭锁，队列短暂
  回落不会二次起播。缓冲电平在 `STATUS.buffer_ms` 上报，并按 `queue_ms` / `hw_ms` 分段。
- ** pacing**：服务端按曲目采样率 pacing 推送（不一次性灌满），把「终端已报水位 + 上次上报后
  已发送 − 按终端时钟折算的已消费」合成一个端到端数字，超过 600ms 停发，回落到 540ms 以下才
  恢复（滞回防振荡）。`STATUS.clock_ppm` 参与折算：终端时钟偏慢时消费估计相应收紧，修正量经
  死区（10ppm）、增益（0.5）与上限（300ppm）三重约束，漂移小即不动作。
- **时钟**：PTS 以样本计；终端 ALSA 消费时钟即播放时钟。`STATUS.pts` 为当前已写入
  ALSA 的样本位置。v0.1 单终端不做跨设备同步。
- **underrun**：ALSA 返回 `-EPIPE` → `snd_pcm_prepare` 恢复，`underruns++`，
  上报 `ERROR(code=underrun, fatal=false)`；服务端可补发缺失 PTS 区间。
- **overrun**：终端缓冲超上限 → 丢弃最旧帧并上报（v0.1 简单策略）。
- **音量**：`VOLUME.volume` 为 0..100 位置；软音量按 MPD 指数曲线
  `(e^(v/25)-1)/(e^4-1)` 映射为增益后对 PCM 样本缩放（S24/S32 注意溢出，
  仅 S16 输出加 TPDF 抖动）。严格直通（MQA/DoP）不动样本位：DAC 有可写
  UAC2 主音量时该位置改由 `SET_CUR` 承载（v0.2 硬音量），否则软件增益钉
  100、位置留待软件播放。

---

## 9. 格式协商与解码

1. 终端在 `HELLO.caps` 声明 ALSA 支持的 `formats/rates/max_channels` 与设备列表。
2. 服务端按源码（FLAC STREAMINFO / WAV fmt）得到原生 `rate/channels/bits`，
   与终端能力求交集；v0.1 **不重采样**，若源码率不在终端支持列表则 `ERROR(rate_unsupported)`。
3. 位深映射：FLAC 16bit→`S16_LE`，24bit→`S24_LE`，32bit→`S32_LE`；
   WAV 按 fmt 直读。`SETUP.format` 为最终协商结果。
4. 解码：服务端 CGO libFLAC 回调输出 PCM → 打包 `AUDIO` 帧。WAV 直读 data chunk。
5. 识别（纯 Go，任务 #70）：按 magic + 头解析 codec/rate/channels/bits/duration，
   入库供浏览；识别与解码解耦，未支持解码的格式仍可识别展示。

---

## 10. Gapless 与曲目切换

- 同一会话内切曲：服务端在 EOF 后发 `STOP{advance:true}`（提示队列将继续），终端 drain 尾缓冲后
  **保留 ALSA 句柄不 close**；随后的 `SETUP`（新 `session_id`/`track_id`）若与上一会话协商出的
  输出格式逐字段一致（format/rate/channels/MQA/DoP/DSD 模式与输出设备），走轻量复用路径——只重置
  缓冲与位点，不重开设备；音量与 `TRACK_META` 仍按新会话生效。advance 只是提示：旧终端忽略它即回退
  原关设备行为；终端在复用等待超时或格式不一致时也必须关闭句柄。
- 格式变化需重开 ALSA：`STOP{advance:true}` 后新 `SETUP` 格式不一致（含跨 PCM/DoP/MQA 边界），
  终端回退完整 close→reopen，允许短暂间隙。双槽预开（真 gapless 拼接）不在本节范围。
- 播放列表/队列由服务端控制台管理，ZAT 只承载单曲流与切换信令。

---

## 11. 安全

- **鉴权**：HELLO 用每节点 secret（SHA-256 摘要；TLS 内可明文）。secret 永不落日志、
  不入审计明文。会话 ID 绑定 node_id，跨节点串话拒绝。
- **授权门禁**：会话建立前过「许可证有效 + 终端已授权 + 席位充足」（复用现有三道检查）。
- **传输加密**：ZAT 支持 `off` / `auto` / `require` 三态（`HIFIHUB_ZAT_TLS`、
  `HIFIHUB_AGENT_ZAT_TLS`），传输层为 TLS 1.3（两端 `MinVersion=TLS1.3`），帧格式不变，
  仅 `Flags.bit1` 标识 TLS 内。服务端默认 `auto`（新旧终端可混跑），终端默认 `off`
  （旧 state 文件升级后行为逐字节不变）。细节与协商顺序见 §5.1/§5.4。
- **证书与信任**：证书复用平台 TLS 材料——`HIFIHUB_TLS_CERT`/`HIFIHUB_TLS_KEY` 指定操作员
  配对，缺省用 `internal/secure` 自签的实例叶子（ECDSA P-256，DNS/IP SAN 覆盖本机地址，
  私钥 `0600`/目录 `0700`）。自签叶子没有可校验的签发链，终端因此**不信 CA，只信钉扎**：
  `InsecureSkipVerify` + `VerifyPeerCertificate` 比对 `SHA-256(RawSubjectPublicKeyInfo)`，
  形式 `sha256/<base64>`（`zat.SPKIPin`）。
- **钉扎的生命周期**：终端首见加密会话按 TOFU 记录 pin 并持久化（`server-url.json` 的
  `zat_spki`），此后必须匹配；不匹配即拒连且**不降级为明文**，因为换密钥正是加密被中间人
  摘掉的信号。源端重签（SAN 变化或到期）复用同一私钥，pin 不随之漂移；换端点
  （`WithEndpoint`）则清 pin 重新 TOFU，避免把旧主机的信任带到新地址。
- **`require` 的可达性**：策略升到 `require` 后旧终端会收到 `ERROR{tls_required}` 再断连，
  日志与控制台能给出原因而不是连接被神秘复位；服务端本机输出不经 socket，不受影响。
- **播放门控**：ZAT 播放中，系统升级/停服务/关机被 FR-3.10 双侧拦截（服务端 409，
  终端本地控制台拒绝）。ZAT 自身的 STOP/PAUSE 不受门控限制（那是播放控制本身）。
- **CIFS 凭据**：挂载凭据加密存储于服务端 DB，挂载命令经白名单 Runner 执行，
  凭据不出现在日志/审计明文（见任务 #70/#72）。

---

## 12. 错误码

| code | fatal | 含义 |
| --- | --- | --- |
| `auth_failed` | 是 | secret/节点校验失败 |
| `not_authorized` | 是 | 许可证/授权/席位不满足 |
| `tls_required` | 是 | 源端策略为 `require` 而这条连接是明文（发送后立即断连，终端应改用 TLS 重连） |
| `rate_unsupported` | 是 | 源码采样率终端不支持（v0.1 不重采样） |
| `format_unsupported` | 是 | 位深/声道协商失败 |
| `decode_failed` | 是 | 服务端解码错误 |
| `alsa_open_failed` | 是 | 终端 ALSA 设备打开失败 |
| `underrun` | 否 | 终端缓冲耗尽，已 prepare 恢复 |
| `overrun` | 否 | 终端缓冲溢出，已丢弃旧帧 |
| `session_timeout` | 是 | 保活超时 |
| `mount_failed` | 是 | SMB/CIFS 挂载失败（服务端，会话前） |
| `power_unsupported` | 否 | HOST_ACTION 的动词未在本端 `caps.power` 中声明 |
| `device_gone` | 否 | 终端渲染时输出设备消失（ALSA 写失败 / waveOut 设备失效 / AAudio 断开）。`detail` 以机器可读原因前缀承载：`alsa_device_gone` / `usb_dac_gone` / `aaudio_disconnected` / `waveout_device_gone`，格式 `reason: 人读消息`；未知前缀按无原因处理。sink 发完此帧即停流但保持连接，等待源端降级到回退输出 |
| `internal` | 是 | 未分类错误 |

---

## 13. 一致性与验证策略

- **纯 Go 可测**（本机 Windows / 无 CGO）：帧编解码、Magic/Version/Seq 校验、
  控制消息 JSON 契约、会话状态机、格式识别 probe、CIFS 挂载命令构建。`go test ./...` 通过。
- **CGO 隔离**：libFLAC/ALSA 绑定用 `//go:build cgo && linux`；非 Linux 走纯 Go stub，
  保证全平台 `go test` 与现有 `CGO_ENABLED=0` 构建不被破坏。
- **Linux CI 回环**（ubuntu-latest + `libflac-dev`/`libasound2-dev`）：
  解码 FLAC → ZAT 流 → ALSA `plug:null` 写入，断言样本数/PTS 连续/无 underrun，
  证明闭环（无硬件）。ARM 经交叉工具链或 ARM runner 构建 deb。
- **真机出声**：在用户 Linux 终端（x86 小主机 / 树莓派）接 DAC 实测，
  本阶段不在 Windows 主机声称已出声。

---

## 14. 默认端口与配置

| 项 | 默认 | 说明 |
| --- | --- | --- |
| ZAT 监听 | `tcp/7800` | 服务端源端，可配置 |
| mDNS 服务 | `_zephyr-audio._tcp.local` | 实例名 = 服务端 DiscoveryID，冲突自动加 `-2`…`-99` |
| mDNS TXT | `port`/`ver`/`caps`/`node`/`http` | 只作提示，ZAT 地址须经 `/api/v1/discover` 签名确认 |
| mDNS 端口 | `udp/5353` | 服务端以 `SO_REUSEADDR`/`SO_REUSEPORT` 共绑，可与 avahi 并存；无组播接口时跳过发布 |
| mDNS 浏览 | 终端临时源端口 → `224.0.0.251:5353` | 查询置 QU 位，应答单播回临时端口，终端不绑 5353；900 ms 窗口 |
| mDNS TTL | 120 s（goodbye：PTR 10 s + SRV/TXT/A 0 s） | 启动连发 2 次公告，之后每 60 s 刷新 |
| 发现开关 | `HIFIHUB_MDNS=true`、`HIFIHUB_AGENT_MDNS=true` | 服务端发布 / 终端浏览，均可关闭 |
| ZAT 传输加密 | `HIFIHUB_ZAT_TLS=auto`、`HIFIHUB_AGENT_ZAT_TLS=auto` | 三态 `off`/`auto`/`require`；两侧同族别名 `false/0/none/plain→off`、`true/on/required/strict→require`；无法识别的取值按各自默认（两侧都是 `auto`），绝不静默当成「已加密」。`auto` 的握手窗口 2 s（`require` 为 10 s），不成即回落明文 |
| ZAT 钉扎 | `HIFIHUB_AGENT_ZAT_SPKI=sha256/<base64>` | 前缀可省（`zat.CanonicalPin` 归一化）；优先级 环境变量 > 发现/下发的签名通告 > `server-url.json` 的 `zat_spki` > 空（TOFU） |
| ZAT 传输传播 | `/api/v1/discover` 与 `/local/api/server-endpoint` 的 `zat_tls`/`zat_spki` | 都须经签名（发现侧另发 `hmac_tls`）才被采纳；落盘 `server-url.json`，生效边界是下一次拨号，不断正在播的会话 |
| 节点传输观测 | `nodes.zat_tls_mode`（`tls`/`plain`/`unsupported`，空=未上报） | 由 `HELLO.caps.tls` + 该连接实际传输折算；控制台终端列表与安全设置据此显示，`GET /api/v1/settings/zat` 汇总分布 |
| Android 传输透传 | `ZatStart` 配置的 `zat_tls`/`zat_spki`；`ZatTransport()` 读回 | JNI 符号表只增一个只读导出，APK 无 mDNS/签名通告时按 `auto` + TOFU 起步 |
| ZAT 证书 | `HIFIHUB_TLS_CERT` + `HIFIHUB_TLS_KEY` | 与控制台同一份材料；任一路径缺失/不可用即回落 `<data>/tls` 自签叶子（`off` 时根本不加载证书） |
| 预缓冲 | 200 ms | `HELLO_ACK.prebuffer_ms` / `SETUP.prebuffer_ms` |
| STATUS 周期 | 500 ms | 终端上报 |
| 保活超时 | 15 s | 无 PING/PONG/STATUS |
| 音频帧上限 | 64 KiB PCM | 单帧 |
| PayloadLen 上限 | 1 MiB | 超限断连 |
| CIFS 版本 | `vers=3.0` | 挂载默认，可降级 2.1/3.1.1 |