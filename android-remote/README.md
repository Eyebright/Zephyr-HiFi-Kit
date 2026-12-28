# android-remote —— Zephyr 遥控 APK

Capacitor 6 的安卓外壳，把**服务器控制台页**装进一个手机 App：加载 `internal/web/assets`
那套控制台首屏产物（经典脚本 + islands），或直连服务器的 `/` 页面。它与播放端点 APK
（仓库里的 `android-endpoint/`，包名 `hk.zephyr.streamendpoint` / applicationId
`hk.zephyr.connect`）**同机共存且互不干涉**——两者不合并、不共用工程、不共用签名密钥。

## 与端点 APK 的会话分工

系统里只能有一个"媒体身份"，那是端点的。遥控全程只当 **controller**：

| 能力 | 端点 APK | 遥控 APK（本工程） |
| --- | --- | --- |
| 创建/激活 `MediaSession` | 是（`PlaybackMediaSession.kt`，设备唯一会话主人） | **否**，一次都不 `setActive` |
| 队列 `Queue.Item` | 是 | **否**，不建队列 |
| `ACTION_MEDIA_BUTTON` receiver / `mediaPlayback` 前台服务 | 是 | **否**（声明它等于竞标按键，见 `AndroidManifest.xml` 注释） |
| 读会话 metadata（controller） | — | 是：`MediaControllerMirror` |
| 耳机/车机按键 | 直接播/停本地解码 | 转交同机会话，或转成服务器 `POST /api/v1/nodes/{id}/…` |
| 前台服务类型 | `mediaPlayback` | 无前台服务（跟随 Activity 前后台） |

无端点会话、或用户没授予"通知读取权限"时**静默降级**：WebView 页面本身就能控制播放，
镜像只是附加信息（`getSnapshot()` 回 `session.available=false` 带 `reason`）。

`android:usesCleartextTraffic="true"` 与端点一致——局域网服务器默认走 `http://`。

## 工程结构

```
android-remote/
├── package.json                # @capacitor/{core,cli,android} 锁 ^6（实测 6.2.4）
├── capacitor.config.json       # appId hk.zephyr.streamremote / appName "Zephyr 遥控" / webDir www
├── www/index.html              # 占位外壳（演示插件契约；正式构建会被下面两种模式覆盖）
├── .gitignore                  # node_modules / build / .gradle / local.properties / *.jks
└── android/                    # `npx cap add android` 生成，脚本本体改写成 Kotlin DSL
    ├── settings.gradle.kts     # 仍 apply 生成的 capacitor.settings.gradle（Groovy，勿改后缀）
    ├── build.gradle.kts        # AGP 8.5.2 + Kotlin 1.9.24（与 android-endpoint 同版本）
    ├── variables.gradle        # Capacitor 模板的 androidx 版本表（+ kotlin_version）
    └── app/
        ├── build.gradle.kts    # 版本码槽位段——scripts/versioncode-audit.cjs 的 gradle-remote 站
        └── src/main/java/hk/zephyr/streamremote/
            ├── MainActivity.kt             # 注册插件 + 把硬件媒体键递给插件
            ├── MediaSessionMirrorPlugin.kt # Capacitor 插件（镜像/转发的唯一原生入口）
            ├── MediaControllerMirror.kt    # MediaSession controller 角色（绝不建会话）
            ├── RemoteActionClient.kt       # 服务器播放动作 HTTP 客户端
            └── MirrorListenerService.kt    # 空壳通知监听（仅为 getActiveSessions 的身份凭证）
```

原生工程是 **Capacitor CLI 生成的**（`npm install` + `npx cap add android`），随后把
`settings.gradle` / `build.gradle` / `app/build.gradle` 三份 Groovy 脚本改写成 Kotlin DSL：
`android-endpoint` 全用 `.kts`，而审计门的锚定正则吃的正是
`val releaseVersionCode = versionParts[0] * 1_000_000 + versionParts[1] * 1_000 …`
这一 Kotlin 形状。Gradle wrapper 已删除（本机 `services.gradle.org` 解析不开），
构建统一用 `D:\android-tools\gradle\bin\gradle.bat`（8.7），与端点一致。

## 构建

```powershell
# 直连模式（推荐）：WebView 直接加载服务器控制台，同源、自带会话
powershell -ExecutionPolicy Bypass -File scripts\build-android-remote.ps1 `
    -ServerUrl http://192.168.1.20:8080

# 离线模式：把已构建好的控制台产物整份打进 www/，播放动作改走原生转发通道
powershell -ExecutionPolicy Bypass -File scripts\build-android-remote.ps1 `
    -ConsoleDir ..\internal\web\assets
```

脚本顺序：工具链存在性检查 → `node scripts/versioncode-audit.cjs`（漂移即拒，不浪费一次构建）
→ `npm install` → 注入入口 → `npx cap sync android` → 写 `keystore.properties` →
`gradle -PzephyrVersion=<版本> assembleRelease` → `apksigner verify` + `aapt2 dump badging`
→ 产物 `D:\tmp\Zephyr-Remote-<版本>.apk`。

签名材料**不会现场生成**（遥控包一旦换证书，已装用户再也收不到覆盖升级）。构建环境需提供
`KEYSTORE_FILE` / `KEYSTORE_PASSWORD` / `KEY_ALIAS` / `KEY_PASSWORD`，或预先在
`D:\zhk-release-key\stream-remote.jks` 放好密钥——缺文件时脚本会停下并打印生成命令。

构建环境两处实测坑：

- 工程路径含非 ASCII 字符（用户名是西里尔/中文的工作树）时，AGP 在 apply plugin 阶段硬失败。
  构建脚本检测到这点才追加 `-Pandroid.overridePathCheck=true`，不写进提交的 `gradle.properties`
  ——否则别处的路径检查形同虚设。
- 安卓的 `java.net.CookieStore` 不是 JDK 那一套：libcore 有 `getCookies()` 全量入口、
  `add(URI, HttpCookie)` 单个塞入，却没有 JDK 的 `add(URI, Map)` / `getCookies(URI)`。
  `RemoteActionClient.kt` 按 libcore 形状写，换到别的平台移植时要留意。

## 插件 JS 契约

```js
const m = window.Capacitor.Plugins.MediaSessionMirror;
await m.configure({ base, node, deviceKey, preferredPackage, pollMs });
const snap = await m.getSnapshot();       // { server, session, authorized, hasTarget }
await m.transport({ action: "toggle" });  // play/pause/stop/next/prev/volumeUp/volumeDown
await m.forwardKey({ keycode: 87 });      // 原始 KEYCODE_MEDIA_* 一条通道
await m.pair(); await m.pairStatus();     // 离线壳需要一次管理员批准
m.addListener("session", s => …);         // 镜像变化（source: mediasession | server）
m.addListener("action", a => …);          // 一次转发落地，via: mediasession | server | hardware-key
```

服务器侧口径来源（只读参考，本说明不复制实现）：路由表 `internal/api/api.go`
（`/api/v1/nodes/{id}/pause|resume|stop|seek|volume`、`…/queue/next|prev`、
`GET /api/v1/nodes/{id}/play`），闸门与 cookie
（`internal/api/play_access.go`：`Origin` + `Sec-Fetch-Site` + 非 GET 必须
`application/json`，`zephyr_play_session` / `zephyr_play_pair` HttpOnly cookie），
载荷字段形状另见 `cmd/zephyr-remote/api.go` 的同源客户端。

## 版本码

`android/app/build.gradle.kts` 里的槽位段与端点逐字相同（每段 1000 宽、段值 0..999），
并由 `scripts/versioncode-audit.cjs` 的第三站 `gradle-remote` 钉在 CI 阻断门上：

```
android-endpoint/app/build.gradle.kts        → major*1000000 + minor*1000 + patch, parts 0..999
android-remote/android/app/build.gradle.kts  → major*1000000 + minor*1000 + patch, parts 0..999
internal/api/android_update.go               → major*1000000 + minor*1000 + patch, parts 0..999
version code: all 3 sites agree.
```

第二个 APK 若不进这道门，一旦有人改槽位，它自己那条升级路径会**静默**失效（APK 照样构建、
manifest 自洽、CI 全绿），正是端点线 1.0→1.07 踩过的坑。

## 待真机验收（工程做不到的部分）

- 与端点同机时锁屏/耳机按键**仍归端点**：需要一台装了 `hk.zephyr.connect` 的机器实测
  `MediaControllerMirror` 只读不抢（预期：遥控不出现"正在播放"条目）。
- 授予/不授予"通知读取权限"两条路径的降级表现（镜像可见 vs `reason=notification-access-required`）。
- 部分机型在没有活动会话时才把 `KEYCODE_MEDIA_*` 投给前台 Activity，另一些机型根本不投——
  需要实机确认按键覆盖率（投不到时页面按钮仍可用）。
- 遥控 APK 尚未接入 OTA：服务端只有 `android-endpoint-update.json` 一条清单通道
  （`internal/api/android_update.go` 只校验端点包），发布通道需要后续单独开工。
