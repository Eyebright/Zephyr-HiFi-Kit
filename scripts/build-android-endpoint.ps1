# Zephyr Stream Endpoint — Windows build of the Android service-version APK.
#
# Cross-builds the Go c-shared core (libzatagent.so) with the NDK clang wrappers
# for both ABIs, drops them into android-endpoint/app/src/main/jniLibs, then
# assembles and release-signs the APK with the locally installed Gradle 8.7.
# Nothing here touches the terminal app under android/ or the release branches.
#
#   powershell -ExecutionPolicy Bypass -File scripts\build-android-endpoint.ps1
$ErrorActionPreference = "Stop"

$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$Project = Join-Path $Root "android-endpoint"
$Version = if ($env:VERSION) { $env:VERSION } else { "1.15" }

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
& (Join-Path $BuildTools.FullName "apksigner.bat") verify --print-certs $Apk
if ($LASTEXITCODE -ne 0) { throw "apksigner verify failed" }
& (Join-Path $BuildTools.FullName "aapt2.exe") dump badging $Apk | Select-String -Pattern "package:|sdkVersion|targetSdk|native-code|application-label"
$Dest = "D:\tmp\Zephyr-Connect-$Version.apk"
Copy-Item $Apk $Dest -Force
Write-Host "== done: $Dest =="
Get-Item $Dest | Select-Object FullName, Length
