# Zephyr Stream Endpoint — Windows build of the Android service-version APK.
#
# Cross-builds the Go c-shared core (libzatagent.so) with the NDK clang wrappers
# for both ABIs, drops them into android-endpoint/app/src/main/jniLibs, then
# assembles and release-signs the APK with the locally installed Gradle 8.7.
# Finally it writes release/android-endpoint-update.json — the sidecar the server
# serves on /api/v1/android/endpoint/update; copy it and the APK into the server's
# dist directory together.
#
#   powershell -ExecutionPolicy Bypass -File scripts\build-android-endpoint.ps1
$ErrorActionPreference = "Stop"

$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$Project = Join-Path $Root "android-endpoint"
# Bump per release: the OTA client compares version_code against the installed
# package, so republishing the same number leaves devices saying "已是最新版本".
$Version = if ($env:VERSION) { $env:VERSION } else { "1.21.19" }

$Ndk = "D:\android-tools\android-sdk\ndk\26.3.11579264"
$Llvm = Join-Path $Ndk "toolchains\llvm\prebuilt\windows-x86_64\bin"
$Jdk = "D:\android-tools\jdk"
$Gradle = "D:\android-tools\gradle\bin\gradle.bat"
$Sdk = "D:\android-tools\android-sdk"
$KeyDir = "D:\zhk-release-key"
$Keystore = Join-Path $KeyDir "stream-endpoint.jks"
$KeyProps = Join-Path $Project "keystore.properties"

if (-not (Test-Path (Join-Path $Llvm "aarch64-linux-android26-clang.cmd"))) {
    throw "NDK clang not found under $Llvm"
}

# ---- 1. Go c-shared core + JNI shim, one pair per ABI -----------------------
# The shim (zat_jni.c) is compiled straight with the NDK clang wrappers; the SDK
# cmake binaries need api-ms-win-crt stubs this Windows build does not expose.
$Abis = @(
    @{ Name = "arm64-v8a";   GoArch = "arm64"; Cc = "aarch64-linux-android26-clang.cmd"; Shim = "aarch64-linux-android30-clang.cmd" },
    @{ Name = "armeabi-v7a"; GoArch = "arm";   Cc = "armv7a-linux-androideabi26-clang.cmd"; Shim = "armv7a-linux-androideabi30-clang.cmd" }
)
foreach ($abi in $Abis) {
    $dir = Join-Path $Project "app\src\main\jniLibs\$($abi.Name)"
    $out = Join-Path $dir "libzatagent.so"
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    Write-Host "== $($abi.Name): Go c-shared core (CC=$($abi.Cc)) =="
    Push-Location (Join-Path $Root "agent")
    $env:CGO_ENABLED = "1"
    $env:GOOS = "android"
    $env:GOARCH = $abi.GoArch
    $env:CC = Join-Path $Llvm $abi.Cc
    $env:GOFLAGS = "-mod=mod"
    & go build -buildmode=c-shared -trimpath `
        -ldflags "-s -w -X hifihub/agent/internal/androidcore.Version=$Version -extldflags=-Wl,-soname,libzatagent.so" `
        -o $out ./cmd/hifihub-agent-android
    $code = $LASTEXITCODE
    Remove-Item -Force (Join-Path $dir "libzatagent.h") -ErrorAction SilentlyContinue
    Pop-Location
    if ($code -ne 0) { throw "go c-shared build failed for $($abi.Name)" }

    Write-Host "== $($abi.Name): JNI shim (CC=$($abi.Shim)) =="
    & (Join-Path $Llvm $abi.Shim) -shared -O2 -fPIC `
        -o (Join-Path $dir "libzatjni.so") `
        (Join-Path $Project "app\src\main\cpp\zat_jni.c") `
        "-L$dir" -lzatagent -llog "-Wl,-soname,libzatjni.so"
    if ($LASTEXITCODE -ne 0) { throw "JNI shim build failed for $($abi.Name)" }
}

# ---- 2. Release signing -----------------------------------------------------
# 口令不进脚本：沿用 scripts/build-android.sh 的约定读环境变量
# KEYSTORE_FILE / KEYSTORE_PASSWORD / KEY_ALIAS / KEY_PASSWORD；没给就复用上一次的
# keystore.properties；再没有就用随机口令现生成一把，口令只落在被 gitignore 的
# keystore.properties 里。写死口令进仓库等于公开发布证书——任何人都能签出同证书的
# APK，覆盖升级所有终端。
if ($env:KEYSTORE_FILE) {
    $Keystore = $env:KEYSTORE_FILE
    $StorePass = $env:KEYSTORE_PASSWORD
    $KeyAlias = $env:KEY_ALIAS
    $KeyPass = $env:KEY_PASSWORD
    if (-not $StorePass -or -not $KeyAlias -or -not $KeyPass) {
        throw "KEYSTORE_FILE 已设置，但 KEYSTORE_PASSWORD / KEY_ALIAS / KEY_PASSWORD 缺失"
    }
} elseif (Test-Path $KeyProps) {
    $props = @{}
    foreach ($line in Get-Content $KeyProps) {
        if ($line -match '^([^=]+)=(.*)$') { $props[$matches[1]] = $matches[2] }
    }
    $Keystore = $props["storeFile"]
    $StorePass = $props["storePassword"]
    $KeyAlias = $props["keyAlias"]
    $KeyPass = $props["keyPassword"]
    if (-not $Keystore -or -not $StorePass -or -not $KeyAlias -or -not $KeyPass) {
        throw "$KeyProps 缺少 storeFile / storePassword / keyAlias / keyPassword"
    }
} else {
    New-Item -ItemType Directory -Force -Path $KeyDir | Out-Null
    $StorePass = -join ((1..48) | ForEach-Object { '{0:x}' -f (Get-Random -Maximum 16) })
    $KeyPass = $StorePass
    $KeyAlias = "stream-endpoint"
    Write-Host "== generating a fresh endpoint release keystore =="
    & (Join-Path $Jdk "bin\keytool.exe") -genkeypair -v -keystore $Keystore `
        -alias $KeyAlias -keyalg RSA -keysize 2048 -validity 10000 `
        -storepass $StorePass -keypass $KeyPass `
        -dname "CN=Zephyr Stream Endpoint, O=Zephyr HiFi Kit, C=HK"
    if ($LASTEXITCODE -ne 0) { throw "keytool failed" }
}
@"
storeFile=$($Keystore -replace '\\','/')
storePassword=$StorePass
keyAlias=$KeyAlias
keyPassword=$KeyPass
"@ | Set-Content -Encoding ascii $KeyProps

# ---- 3. Gradle assembleRelease ---------------------------------------------
Write-Host "== assembling APK (Gradle) =="
$env:JAVA_HOME = $Jdk
$env:ANDROID_HOME = $Sdk
& $Gradle -p $Project --no-daemon "-PzephyrVersion=$Version" assembleRelease
if ($LASTEXITCODE -ne 0) { throw "gradle assembleRelease failed" }

# ---- 4. Verify and deliver ---------------------------------------------------
$Apk = Join-Path $Project "app\build\outputs\apk\release\app-release.apk"
if (-not (Test-Path $Apk)) { throw "APK not produced at $Apk" }
$BuildTools = Get-ChildItem (Join-Path $Sdk "build-tools") | Sort-Object Name | Select-Object -Last 1
$Certs = & (Join-Path $BuildTools.FullName "apksigner.bat") verify --print-certs $Apk
if ($LASTEXITCODE -ne 0) { throw "apksigner verify failed" }
# The OTA client refuses an offer whose signing certificate differs from the one
# already installed, so a multi-signer APK (or an unreadable digest) must fail here
# rather than produce a manifest no device can accept.
$Signers = @($Certs | Select-String -Pattern '^Signer #\d+ certificate DN:').Count
if ($Signers -ne 1) { throw "APK must have exactly one signer (found $Signers)" }
$CertLine = $Certs | Select-String -Pattern '^Signer #1 certificate SHA-256 digest: ([0-9a-fA-F]{64})'
if (-not $CertLine) { throw "unable to read APK signing certificate" }
$CertSHA256 = $CertLine.Matches[0].Groups[1].Value.ToLowerInvariant()
& (Join-Path $BuildTools.FullName "aapt2.exe") dump badging $Apk | Select-String -Pattern "package:|sdkVersion|targetSdk|native-code|application-label"

# Both the APK and its manifest go out under the endpoint product name: one dist
# directory carries the terminal APK too, and the server validates that the name
# matches the version and belongs to this channel's prefix.
$Dest = "D:\tmp\Zephyr-Connect-Endpoint-$Version.apk"
Copy-Item $Apk $Dest -Force
$Manifest = Join-Path $Root "release\android-endpoint-update.json"
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Manifest) | Out-Null

$Parts = $Version.Split('.')
if ($Parts.Count -lt 2 -or $Parts.Count -gt 3 -or
    @($Parts | Where-Object { $_ -notmatch '^[0-9]+$' -or [int]$_ -gt 999 }).Count) {
    throw "version must have two or three numeric parts in 0..999"
}
# Every part gets a 1000-wide slot, exactly as releaseVersionCode in
# android-endpoint/app/build.gradle.kts computes the code baked into this APK. A
# narrower slot here makes the offer look older than the installed package and the
# endpoint stops reporting updates. scripts/versioncode-audit.cjs pins all copies.
$Code = [int]$Parts[0] * 1000000 + [int]$Parts[1] * 1000 + $(if ($Parts.Count -eq 3) { [int]$Parts[2] } else { 0 })
$NotesFile = Join-Path $Root "release\android-endpoint-$Version.notes.txt"
@{
    package_name         = "hk.zephyr.connect"
    version_name         = $Version
    version_code         = $Code
    apk_name             = Split-Path -Leaf $Dest
    size                 = (Get-Item $Dest).Length
    sha256               = (Get-FileHash -Algorithm SHA256 -Path $Dest).Hash.ToLowerInvariant()
    signing_cert_sha256  = $CertSHA256
    abis                 = @("arm64-v8a", "armeabi-v7a")
    release_notes        = if (Test-Path $NotesFile) { (Get-Content -Raw -Encoding UTF8 $NotesFile).Trim() } else { "" }
} | ConvertTo-Json | ForEach-Object {
    # No BOM: the server decodes this with encoding/json, which rejects one.
    [System.IO.File]::WriteAllText($Manifest, $_ + [Environment]::NewLine, (New-Object System.Text.UTF8Encoding($false)))
}

Write-Host "== done: $Dest =="
Get-Item $Dest | Select-Object FullName, Length
Write-Host "== update manifest: $Manifest =="
Get-Content $Manifest
