# Zephyr 遥控 —— Windows 下构建 Capacitor 遥控 APK。
#
# 与 scripts/build-android-endpoint.ps1 同一套工具链口径（JDK / Gradle 8.7 / Android SDK 都在
# D:\android-tools 下），但工程本体不同：端点要 NDK 交叉编译 Go 内核，遥控只是把控制台网页
# 装进 Capacitor 6 的 WebView 壳，所以这里的步骤是 npm → cap sync → gradle assembleRelease。
#
#   powershell -ExecutionPolicy Bypass -File scripts\build-android-remote.ps1
#   # 直连服务器控制台（推荐，页面自己带会话与同源头）：
#   powershell -ExecutionPolicy Bypass -File scripts\build-android-remote.ps1 -ServerUrl http://192.168.1.20:8080
#   # 或把已构建好的控制台产物整份打进包里（离线壳，播放动作改走原生转发通道）：
#   powershell -ExecutionPolicy Bypass -File scripts\build-android-remote.ps1 -ConsoleDir ..\internal\web\assets
param(
    # 直连模式：把控制台页 URL 写进 capacitor.config.json 的 server.url。
    [string]$ServerUrl = "",
    # 离线模式：把已构建好的控制台产物目录整份拷进 www/（需含 index.html）。
    [string]$ConsoleDir = "",
    # 出 debug 包（自检用，不发布：debug 包与 release 签名不同，无法覆盖升级）。
    [switch]$Debug,
    # 已经手动 npm install 过时跳过依赖安装（离线构建机常用）。
    [switch]$SkipNpm
)
$ErrorActionPreference = "Stop"

$Root    = Split-Path -Parent $PSScriptRoot
$Project = Join-Path $Root "android-remote"
$Native  = Join-Path $Project "android"
$Version = if ($env:VERSION) { $env:VERSION } else { "1.0" }

$Jdk    = "D:\android-tools\jdk"
$Gradle = "D:\android-tools\gradle\bin\gradle.bat"
$Sdk    = "D:\android-tools\android-sdk"
$KeyDir = "D:\zhk-release-key"
$Keystore = Join-Path $KeyDir "stream-remote.jks"
$KeyProps = Join-Path $Native "keystore.properties"
$ConfigFile = Join-Path $Project "capacitor.config.json"

Write-Host "== Zephyr 遥控 $Version =="

# ---- 0. 工具链存在性（缺什么就说缺什么，不要让 gradle 用人话以外的方式报错）----
foreach ($probe in @(
    @{ Name = "JDK";        Path = (Join-Path $Jdk "bin\java.exe") },
    @{ Name = "Gradle";     Path = $Gradle },
    @{ Name = "Android SDK"; Path = (Join-Path $Sdk "platforms\android-34") },
    @{ Name = "npm 工程";    Path = (Join-Path $Project "package.json") }
)) {
    if (-not (Test-Path $probe.Path)) { throw "$($probe.Name) 未就绪：$($probe.Path)" }
}
if (-not (Get-Command npx.cmd -ErrorAction SilentlyContinue) -and -not (Get-Command npx -ErrorAction SilentlyContinue)) {
    throw "找不到 npx：Capacitor CLI 是构建遥控 APK 的前提"
}

# ---- 1. 版本码门禁先跑：公式漂了就别浪费一次构建 ----
Push-Location $Root
node scripts/versioncode-audit.cjs
$audit = $LASTEXITCODE
Pop-Location
if ($audit -ne 0) { throw "versioncode-audit 未通过（见上方 gradle-remote 站点名），拒绝出包" }

# ---- 2. npm 依赖（@capacitor/{core,cli,android} 锁 6.x）----
if (-not $SkipNpm -and -not (Test-Path (Join-Path $Project "node_modules\@capacitor\android"))) {
    Write-Host "== npm install =="
    Push-Location $Project
    npm install --no-audit --no-fund --loglevel=error
    $code = $LASTEXITCODE
    Pop-Location
    if ($code -ne 0) { throw "npm install 失败" }
}

# ---- 3. 网页入口：三选一，优先级 ServerUrl > ConsoleDir > 占位页 ----
# ServerUrl 写进 capacitor.config.json 的 server.url：WebView 直接加载服务器控制台页，
# 同源、带 zephyr_play_session cookie，连原生配对都省了（原生仍镜像 WebView cookie）。
# ConsoleDir 把控制台首屏产物拷进 www/，做出随包离线的壳；此时网页侧调用是跨源的，
# 播放动作由 MediaSessionMirror 插件以原生 HTTP 通道发出（见 RemoteActionClient.kt）。
# PowerShell 变量名大小写不敏感，故路径用 $ConfigFile、对象用 $cfg，避免互相覆盖。
$cfg = Get-Content $ConfigFile -Raw | ConvertFrom-Json
if ($ServerUrl) {
    Write-Host "== 入口 = 直连控制台 $ServerUrl =="
    if (-not $cfg.server) { $cfg | Add-Member -NotePropertyName server -NotePropertyValue ([pscustomobject]@{}) }
    $cfg.server | Add-Member -NotePropertyName url -NotePropertyValue $ServerUrl -Force
} elseif ($ConsoleDir) {
    $src = if ([IO.Path]::IsPathRooted($ConsoleDir)) { $ConsoleDir } else { Join-Path $Root $ConsoleDir }
    if (-not (Test-Path (Join-Path $src "index.html"))) { throw "ConsoleDir 里没有 index.html：$src" }
    Write-Host "== 入口 = 随包产物 $src =="
    Get-ChildItem (Join-Path $Project "www") -Exclude "README.md" | Remove-Item -Recurse -Force
    Copy-Item (Join-Path $src "*") (Join-Path $Project "www") -Recurse -Force
    if ($cfg.server) { $cfg.server | Add-Member -NotePropertyName url -NotePropertyValue "" -Force }
} else {
    Write-Host "== 入口 = www/ 占位外壳（未指定 -ServerUrl / -ConsoleDir）=="
}
# 无 BOM 的 UTF-8：Capacitor CLI 直接 JSON.parse 这个文件，PowerShell 5.1 的
# Set-Content -Encoding utf8 会写 BOM 把它炸掉。
[IO.File]::WriteAllText($ConfigFile, ($cfg | ConvertTo-Json -Depth 10), (New-Object Text.UTF8Encoding($false)))

# ---- 4. cap sync：拷 web 产物到 assets/public + 重写 cordova 插件模块 ----
Write-Host "== npx cap sync android =="
Push-Location $Project
npx cap sync android
$code = $LASTEXITCODE
Pop-Location
if ($code -ne 0) { throw "cap sync android 失败" }

# ---- 5. 签名材料 ----
# 口令不进脚本、不进仓库：沿用端点的约定读环境变量
# KEYSTORE_FILE / KEYSTORE_PASSWORD / KEY_ALIAS / KEY_PASSWORD。
# 与端点不同的是这里**不会**现场生成密钥：遥控包一旦换证书，已装用户就再也收不到
# 覆盖升级，所以密钥必须事先由发布流程妥善保管。缺就停下来给一条可复制的命令。
if ($env:KEYSTORE_FILE) {
    $Keystore = $env:KEYSTORE_FILE
}
if (-not (Test-Path $Keystore)) {
    throw @"
找不到遥控发布密钥：$Keystore
请先生成（有效期 10000 天，口令请存入密码管理器，勿写进任何文件）：
  "$Jdk\bin\keytool.exe" -genkeypair -v -keystore "$Keystore" -alias stream-remote `
      -keyalg RSA -keysize 2048 -validity 10000 `
      -dname "CN=Zephyr Stream Remote, O=Zephyr HiFi Kit, C=HK"
或把已有密钥路径与口令交给构建环境：KEYSTORE_FILE / KEYSTORE_PASSWORD / KEY_ALIAS / KEY_PASSWORD
"@
}
if (-not $env:KEYSTORE_PASSWORD -or -not $env:KEY_PASSWORD) {
    throw "KEYSTORE_PASSWORD / KEY_PASSWORD 未设置：口令不落盘，请从密码管理器注入构建环境"
}
$KeyAlias = if ($env:KEY_ALIAS) { $env:KEY_ALIAS } else { "stream-remote" }
@"
storeFile=$(($Keystore -replace '\\','/'))
storePassword=$env:KEYSTORE_PASSWORD
keyAlias=$KeyAlias
keyPassword=$env:KEY_PASSWORD
"@ | Set-Content -Encoding ascii $KeyProps

# ---- 6. SDK 路径与 Gradle 组装 ----
"sdk.dir=$(($Sdk -replace '\\','/'))" | Set-Content -Encoding ascii (Join-Path $Native "local.properties")
$env:JAVA_HOME = $Jdk
$env:ANDROID_HOME = $Sdk
$env:ANDROID_SDK_ROOT = $Sdk
Write-Host "== gradle assembleRelease =="
$Task = if ($Debug) { "assembleDebug" } else { "assembleRelease" }
# 工程路径含非 ASCII 字符时（比如用户名是西里尔字母/中文的工作树），AGP 在 apply plugin 阶段
# 就硬失败——老 AAPT2 在 Windows 上啃不动这类路径。这里只在真的踩到时追加豁免开关：
# 这是构建机的环境差异，不该常驻写进提交的 gradle.properties（否则别处路径检查就形同虚设）。
$GradleArgs = @("-p", $Native, "--no-daemon", "-PzephyrVersion=$Version")
if ($Native -match "[^\x00-\x7F]") {
    Write-Host "工程路径含非 ASCII 字符：$Native，追加 -Pandroid.overridePathCheck=true"
    $GradleArgs += "-Pandroid.overridePathCheck=true"
}
$GradleArgs += $Task
& $Gradle @GradleArgs
if ($LASTEXITCODE -ne 0) { throw "gradle $Task 失败" }

# ---- 7. 复核与交付 ----
$Flavour = if ($Debug) { "debug" } else { "release" }
$Apk = Join-Path $Native "app\build\outputs\apk\$Flavour\app-$Flavour.apk"
if (-not (Test-Path $Apk)) { throw "未产出 APK：$Apk" }
$BuildTools = Get-ChildItem (Join-Path $Sdk "build-tools") | Sort-Object Name | Select-Object -Last 1
& (Join-Path $BuildTools.FullName "apksigner.bat") verify --print-certs $Apk
if ($LASTEXITCODE -ne 0) { throw "apksigner verify 失败" }
& (Join-Path $BuildTools.FullName "aapt2.exe") dump badging $Apk |
    Select-String -Pattern "package:|sdkVersion|targetSdk|application-label"
# 包名必须与端点不同：同机共存靠的就是两个独立 applicationId。
$Dest = "D:\tmp\Zephyr-Remote-$Version.apk"
New-Item -ItemType Directory -Force -Path (Split-Path $Dest) | Out-Null
Copy-Item $Apk $Dest -Force
Write-Host "== 完成：$Dest =="
Get-Item $Dest | Select-Object FullName, Length
