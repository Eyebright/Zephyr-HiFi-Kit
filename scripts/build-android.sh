#!/bin/sh
# Zephyr HiFi Kit — build the Android terminal APK on a Linux host.
#
# Cross-builds the Go c-shared core (libzatagent.so) with the NDK clang toolchain
# and the AAudio backend, places it in the app's jniLibs, then assembles the
# Kotlin shell with Gradle. Requires: Go, Android NDK (r26+), Android SDK,
# JDK 17, Gradle 8.7+ and Python 3 on PATH (the CI android job provisions these).
#
#   ANDROID_NDK_HOME=/opt/android-ndk ANDROID_HOME=/opt/android-sdk \
#     sh scripts/build-android.sh
#
# Signing: if KEYSTORE_FILE/KEYSTORE_PASSWORD/KEY_ALIAS/KEY_PASSWORD are set, a
# release keystore config is written and the APK is release-signed; otherwise the
# release build falls back to debug signing (still installable).
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

VERSION="${VERSION:-1.15}"
case "$VERSION" in
  [0-9]*) ;;
  *) echo "version must start with a digit" >&2; exit 1 ;;
esac
case "$VERSION" in
  *[!A-Za-z0-9._-]*|*..*) echo "unsafe version: $VERSION" >&2; exit 1 ;;
esac
DEST="$ROOT/release/Zephyr-HiFi-Kit-terminal-$VERSION.apk"
[ ! -e "$DEST" ] && [ ! -L "$DEST" ] || { echo "refusing existing output: $DEST" >&2; exit 1; }
ABIS="${ABIS:-arm64-v8a armeabi-v7a}"

if [ -x "$HOME/sdk/go/bin/go" ]; then
  export GOROOT="$HOME/sdk/go"
  export PATH="$GOROOT/bin:$PATH"
fi
command -v go >/dev/null 2>&1 || { echo "go toolchain not found" >&2; exit 1; }

case "$(uname -s)" in
  Linux) ;;
  *) echo "build-android.sh must run on Linux (NDK cross CGO)." >&2; exit 1 ;;
esac

NDK="${ANDROID_NDK_HOME:-${ANDROID_NDK:-${NDK_HOME:-}}}"
[ -n "$NDK" ] || { echo "set ANDROID_NDK_HOME to the NDK root" >&2; exit 1; }
HOST_TAG="linux-x86_64"
LLVM="$NDK/toolchains/llvm/prebuilt/$HOST_TAG/bin"
[ -d "$LLVM" ] || { echo "NDK LLVM toolchain not found at $LLVM" >&2; exit 1; }

JNILIBS="$ROOT/android/app/src/main/jniLibs"
export CGO_ENABLED=1 GO111MODULE=on GOFLAGS=-mod=mod GOOS=android

build_abi() {
  abi="$1"; goarch="$2"; cc="$3"
  [ -x "$LLVM/$cc" ] || { echo "!! missing NDK compiler $cc" >&2; return 1; }
  echo "== $abi: Go c-shared core (CC=$cc) =="
  out="$JNILIBS/$abi"
  mkdir -p "$out"
  ( cd "$ROOT/agent" && CGO_ENABLED=1 GOOS=android GOARCH="$goarch" CC="$LLVM/$cc" \
      go build -buildmode=c-shared -trimpath \
      -ldflags "-s -w -X hifihub/agent/internal/androidcore.Version=$VERSION -extldflags=-Wl,-soname,libzatagent.so" \
      -o "$out/libzatagent.so" ./cmd/hifihub-agent-android )
  # The generated header is not needed by the JNI shim (it declares the exports).
  rm -f "$out/libzatagent.h"
}

for abi in $ABIS; do
  case "$abi" in
    arm64-v8a)   build_abi arm64-v8a   arm64 aarch64-linux-android26-clang ;;
    armeabi-v7a) build_abi armeabi-v7a arm   armv7a-linux-androideabi26-clang ;;
    *) echo "unknown ABI '$abi'" >&2; exit 2 ;;
  esac
done

# Optional release signing.
if [ -n "${KEYSTORE_FILE:-}" ]; then
  echo "== writing release keystore config =="
  cat > "$ROOT/android/keystore.properties" <<EOF
storeFile=$KEYSTORE_FILE
storePassword=$KEYSTORE_PASSWORD
keyAlias=$KEY_ALIAS
keyPassword=$KEY_PASSWORD
EOF
fi

# Include the bilingual release instructions in the APK's assets, without
# touching the Android runtime/version configuration maintained separately.
DOCS="$ROOT/android/app/src/main/assets/release-docs/$VERSION"
[ ! -L "$DOCS" ] || { echo "refusing symlink output: $DOCS" >&2; exit 1; }
if [ -e "$DOCS" ]; then
  [ -d "$DOCS" ] && [ -z "$(find "$DOCS" -mindepth 1 -print -quit)" ] || {
    echo "refusing nonempty output: $DOCS" >&2; exit 1;
  }
fi
mkdir -p "$DOCS"
cp "$ROOT/README.md" "$ROOT/README.cn.md" "$ROOT/README.zh-Hant.md" "$ROOT/README.en.md" "$ROOT/INSTALL.md" "$ROOT/LICENSE" "$ROOT/NOTICE" "$ROOT/THIRD_PARTY_NOTICES.md" "$DOCS/"

echo "== assembling APK (Gradle) =="
command -v gradle >/dev/null 2>&1 || { echo "gradle not found on PATH" >&2; exit 1; }
( cd "$ROOT/android" && gradle --no-daemon "-PzephyrVersion=$VERSION" assembleRelease )

APK="$ROOT/android/app/build/outputs/apk/release/app-release.apk"
[ -f "$APK" ] || { echo "!! APK not produced at $APK" >&2; exit 1; }
mkdir -p "$ROOT/release"
cp "$APK" "$DEST"

SDK="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}"
[ -d "$SDK/build-tools" ] || { echo "!! set ANDROID_HOME to the Android SDK root" >&2; exit 1; }
APKSIGNER=$(find "$SDK/build-tools" -name apksigner -type f 2>/dev/null | sort -V | tail -n 1)
[ -n "$APKSIGNER" ] || { echo "!! apksigner not found under $SDK/build-tools" >&2; exit 1; }
CERTS=$("$APKSIGNER" verify --print-certs "$DEST")
# apksigner prints DN + SHA-256 + SHA-1 + MD5 lines per signer, so count the
# signer blocks themselves rather than every "Signer #" prefixed line.
SIGNERS=$(printf '%s\n' "$CERTS" | grep -Ec '^Signer #[0-9]+ certificate DN:' || true)
[ "$SIGNERS" = 1 ] || {
  echo "!! APK must have exactly one signer (found $SIGNERS)" >&2; exit 1
}
CERT_SHA256=$(printf '%s\n' "$CERTS" | sed -n 's/^Signer #1 certificate SHA-256 digest: //p')
[ -n "$CERT_SHA256" ] || { echo "!! unable to read APK signing certificate" >&2; exit 1; }
NOTES_FILE="$ROOT/release/android-$VERSION.notes.txt"
python3 - "$DEST" "$VERSION" "$CERT_SHA256" "$NOTES_FILE" "$ABIS" "$ROOT/release/android-update.json" <<'PY'
import hashlib
import json
import pathlib
import sys

apk = pathlib.Path(sys.argv[1])
version = sys.argv[2]
cert = sys.argv[3]
notes_file = pathlib.Path(sys.argv[4])
abis = sys.argv[5].split()
out = pathlib.Path(sys.argv[6])
parts = [int(p) for p in version.split(".")]
if len(parts) not in (2, 3) or any(p < 0 or p > 999 for p in parts):
    raise SystemExit("version must have two or three numeric parts in 0..999")
# Every part gets a 1000-wide slot, which is exactly how android/app/build.gradle.kts
# computes releaseVersionCode for the APK this manifest describes. The OTA client compares
# this number against the installed package's longVersionCode, so a manifest computed with a
# narrower slot than the APK never looks newer and silently stops offering updates.
# scripts/versioncode-audit.cjs pins all four copies of this formula.
code = parts[0] * 1_000_000 + parts[1] * 1_000 + (parts[2] if len(parts) == 3 else 0)
manifest = {
    "package_name": "hk.zephyr.terminal",
    "version_name": version,
    "version_code": code,
    "apk_name": apk.name,
    "size": apk.stat().st_size,
    "sha256": hashlib.sha256(apk.read_bytes()).hexdigest(),
    "signing_cert_sha256": cert.lower(),
    "abis": abis,
    "release_notes": notes_file.read_text(encoding="utf-8").strip() if notes_file.exists() else "",
}
out.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
PY

echo "== done: $DEST =="
echo "== update manifest: $ROOT/release/android-update.json =="
ls -la "$DEST" "$ROOT/release/android-update.json"