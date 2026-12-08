# AirPlay 侧车设计文档

## 概述

AirPlay 侧车是一个独立进程，作为 AirPlay 接收器运行，将接收到的音频流注入 ZAT 服务端，使 Apple 设备（iPhone、Mac、iPad）能够流式播放到 Zephyr HiFi 系统。

## 架构

```
┌─────────────────┐
│  AirPlay 客户端  │
│  (iPhone/Mac)   │
└────────┬────────┘
         │ mDNS 发现
         │ RTSP/RTP 音频流
         ▼
┌─────────────────┐
│  AirPlay 侧车   │
│  (独立进程)      │
│                 │
│  - mDNS 广播    │
│  - RTSP 会话    │
│  - RTP 接收     │
│  - ALAC/AAC 解码│
│  - PCM 输出     │
└────────┬────────┘
         │ Unix 套接字 / TCP
         │ ZAT 协议（作为源）
         ▼
┌─────────────────┐
│   ZAT 服务端    │
│  (hifihub-server)│
└────────┬────────┘
         │ ZAT 协议
         ▼
┌─────────────────┐
│   ZAT 终端      │
│  (树莓派/安卓)  │
└─────────────────┘
```

## 组件

### 1. mDNS/DNS-SD 广播

侧车通过 mDNS 广播自身为 AirPlay 接收器：

- 服务类型：`_airplay._tcp` 和 `_raop._tcp`
- 服务名称：`Zephyr HiFi` 或用户自定义
- TXT 记录：
  - `tp=UDP` — 传输协议
  - `sm=false` — 不支持镜像
  - `sv=false` — 不支持幻灯片
  - `da=true` — 支持音频
  - `sr=44100` — 采样率
  - `ss=16` — 采样位深
  - `cn=0` — 配置编号
  - `ch=2` — 声道数
  - `vf=1` — 固件版本
  - `pk=` — 公钥（用于加密，可选）

### 2. RTSP 会话管理

AirPlay 使用 RTSP 进行会话控制：

- `ANNOUNCE` — 客户端描述音频流（SDP）
- `SETUP` — 协商 RTP 传输参数
- `RECORD` — 开始流式传输
- `FLUSH` — 清空缓冲
- `TEARDOWN` — 结束会话

侧车解析 SDP 获取编解码器、采样率、声道数等参数。

### 3. RTP 音频接收

音频数据通过 RTP 传输：

- 控制端口：RTCP 包（同步、时间戳）
- 数据端口：音频 RTP 包
- 定时端口：时间同步（可选）

RTP 包负载：
- ALAC（Apple Lossless）— 默认
- AAC-LC — 备选
- PCM — 未压缩（罕见）

### 4. 音频解码

侧车需要将 ALAC/AAC 解码为 PCM：

**方案 A：FFmpeg/libav**
- 优点：成熟、支持多种格式
- 缺点：依赖外部库、体积较大

**方案 B：独立 ALAC 解码器**
- 优点：轻量、无外部依赖
- 缺点：仅支持 ALAC

**推荐：方案 A**，因为项目已有 FFmpeg 集成（用于音乐库解码）。

### 5. ZAT 源集成

解码后的 PCM 通过 ZAT 协议注入服务端：

**方案 A：作为本地源**
- 侧车通过 Unix 套接字连接服务端
- 使用 ZAT 协议的子集（仅源→终端方向）
- 服务端将侧车视为特殊终端，但音频流反向

**方案 B：虚拟播放队列**
- 侧车将 PCM 写入临时文件或命名管道
- 服务端将其视为普通音源，通过现有解码管线读取
- 优点：复用现有管线；缺点：延迟较高

**方案 C：直接 ALSA 环回**
- 侧车写入 ALSA loopback 设备
- 服务端从 loopback 捕获
- 优点：简单；缺点：Linux 特有、配置复杂

**推荐：方案 A**，最灵活且延迟最低。

## 协议细节

### AirPlay 2 vs AirPlay 1

- **AirPlay 1**：单播、RTSP/RTP、ALAC/AAC
- **AirPlay 2**：多播、支持多房间同步、更复杂的加密

**推荐：先实现 AirPlay 1**，覆盖 90% 用例。AirPlay 2 可作为未来增强。

### 加密

AirPlay 支持可选加密：
- RSA 密钥对用于会话密钥交换
- AES-CTR 用于音频加密

**初版可跳过加密**，仅支持未加密流（大多数家庭网络可接受）。

### 时间同步

AirPlay 使用 RTP 控制包进行时间同步：
- 客户端发送时间戳
- 服务端响应
- 用于同步多扬声器播放

侧车可忽略时间同步（单房间场景），或转发给 ZAT 服务端用于多房间同步。

## 配置

侧车配置文件（`airplay.yaml`）：

```yaml
# AirPlay 侧车配置
name: "Zephyr HiFi"          # AirPlay 显示名称
port: 5000                    # RTSP 监听端口
password: ""                  # 可选密码
encryption: false             # 是否启用加密

# ZAT 服务端连接
zat:
  address: "127.0.0.1:9090"   # 服务端地址
  secret: "..."               # 认证密钥

# 音频参数
audio:
  sample_rate: 44100          # 默认采样率
  bit_depth: 16               # 位深
  channels: 2                 # 声道数
  buffer_ms: 100              # 接收缓冲

# 日志
log:
  level: "info"               # debug/info/warn/error
  file: "/var/log/airplay.log"
```

## 部署

### 独立进程

侧车作为独立 systemd 服务运行：

```ini
[Unit]
Description=AirPlay Sidecar for Zephyr HiFi
After=network.target

[Service]
ExecStart=/usr/local/bin/airplay-sidecar -config /etc/airplay.yaml
Restart=always
User=airplay

[Install]
WantedBy=multi-user.target
```

### 与服务端集成

服务端启动时检查侧车是否运行：
- 如果运行，注册为本地源
- 如果未运行，跳过（不影响其他功能）

## 实现路线

### 阶段 1：基础 AirPlay 1 接收（MVP）

- mDNS 广播
- RTSP 会话（ANNOUNCE/SETUP/RECORD/TEARDOWN）
- RTP 接收（未加密）
- ALAC 解码（通过 FFmpeg）
- PCM 输出到 stdout/文件

### 阶段 2：ZAT 集成

- 实现 ZAT 源协议子集
- 通过 Unix 套接字连接服务端
- 动态注册为音源

### 阶段 3：增强

- 加密支持（RSA + AES-CTR）
- AirPlay 2 多房间同步
- 音量控制同步
- 封面艺术显示

## 技术栈

- **语言**：Go（与主项目一致）
- **mDNS**：`github.com/grandcat/zeroconf` 或 `github.com/miekg/dns`
- **RTSP**：自实现（协议简单）或 `github.com/deepch/rtspsrv`
- **ALAC/AAC 解码**：FFmpeg CGO 绑定
- **ZAT 协议**：复用 `hifihub/zat` 包

## 风险与挑战

1. **AirPlay 协议文档不完整**：依赖逆向工程和开源实现参考
2. **FFmpeg 依赖**：增加二进制体积和构建复杂性
3. **延迟**：AirPlay 固有延迟（~2 秒）可能影响用户体验
4. **加密**：未加密流在企业/公共网络可能不可接受
5. **多房间同步**：AirPlay 2 协议复杂，实现成本高

## 替代方案

### 使用现有开源实现

- **shairport-sync**：成熟的 AirPlay 接收器，支持 ALSA 输出
- **upmpdcli**：UPnP/DLNA 渲染器，已用于本项目

**评估**：
- shairport-sync 可直接使用，通过 ALSA loopback 注入 ZAT
- 优点：无需自行实现；缺点：额外依赖、集成复杂

**推荐**：先评估 shairport-sync + ALSA loopback 方案，如果延迟和集成可接受，直接使用；否则自行实现轻量侧车。

## 结论

AirPlay 侧车为 Zephyr HiFi 系统增加 Apple 设备支持，扩展用户群体。建议分阶段实现，先完成 AirPlay 1 基础功能，再逐步增强。技术风险可控，主要挑战在于协议细节和延迟优化。
