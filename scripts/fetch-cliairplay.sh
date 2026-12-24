#!/bin/sh
# Pins the AirPlay sidecar into a staging directory: fetches the two Linux cliairplay release
# binaries named in packaging/cliairplay/SHA256SUMS and verifies every one of them before anything
# is allowed to copy them into a release bundle.
#
#   sh scripts/fetch-cliairplay.sh                       # bin/cliairplay/<pinned version>
#   sh scripts/fetch-cliairplay.sh /tmp/sidecars         # explicit destination
#   CLIAIRPLAY_SRC=/srv/mirrors/cliairplay sh scripts/fetch-cliairplay.sh   # offline build
#
# The build fails closed rather than shipping an unverified sidecar: no download tool, a dead URL,
# a truncated asset, or a file whose hash is not the pinned one all stop here. That is the point of
# the pin — a server that later refuses to run the binary (airplay.Probe checks `--check` against
# airplay.MinVersion at runtime) is a visible fault, while a swapped binary is a silent one.
#
# Bumping the pin:
#   1. read the release's own manifest:
#      https://github.com/music-assistant/airplay-cli/releases/download/v<X.Y.Z>/SHA256SUMS
#   2. copy its two `cliairplay-linux-*` lines over packaging/cliairplay/SHA256SUMS,
#   3. put <X.Y.Z> in packaging/cliairplay/VERSION,
#   4. re-download LICENSE and THIRD_PARTY_NOTICES.md from the same tag into the same directory,
#   5. raise airplay.MinVersion only if the server starts relying on a newer sidecar contract —
#      internal/airplay asserts the pinned version and that minimum agree.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
PIN_DIR="$ROOT/packaging/cliairplay"
UPSTREAM="https://github.com/music-assistant/airplay-cli/releases/download"

log() { printf '\033[1;36m[cliairplay]\033[0m %s\n' "$*"; }
die() { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; exit 1; }

[ -f "$PIN_DIR/VERSION" ] || die "missing pin: $PIN_DIR/VERSION"
[ -s "$PIN_DIR/SHA256SUMS" ] || die "missing pin: $PIN_DIR/SHA256SUMS"
VERSION=$(tr -d ' \t\r\n' < "$PIN_DIR/VERSION")
case "$VERSION" in
  [0-9]*.[0-9]*.[0-9]*) ;;
  *) die "pinned version does not look like a release tag: $VERSION" ;;
esac

DEST=${1:-"$ROOT/bin/cliairplay/$VERSION"}
[ "$#" -le 1 ] || die "usage: $0 [dest-dir]"
case "$DEST" in
  /*) ;;
  *) DEST="$PWD/$DEST" ;;
esac

for name in LICENSE THIRD_PARTY_NOTICES.md; do
  [ -s "$PIN_DIR/$name" ] || die "the pin does not carry the upstream $name"
done

command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required to verify the pinned binaries"
FETCH=""
if command -v curl >/dev/null 2>&1; then
  FETCH=curl
elif command -v wget >/dev/null 2>&1; then
  FETCH=wget
else
  die "neither curl nor wget is available; set CLIAIRPLAY_SRC to a directory holding the pinned files"
fi

verify_one() {
  file=$1; want=$2
  [ -f "$file" ] || return 1
  got=$(sha256sum "$file" | cut -d' ' -f1)
  [ "$got" = "$want" ]
}

mkdir -p "$DEST"
log "pinned cliairplay $VERSION -> $DEST"

while read -r want name; do
  [ -n "$name" ] || continue
  # A CRLF checkout of the pin leaves the carriage return on the last field, which curl
  # reads as a malformed path. VERSION above is already stripped the same way.
  name=$(printf '%s' "$name" | tr -d '\r')
  case "$name" in
    cliairplay-linux-*) ;;
    *) die "unexpected asset in the pin: $name (only the Linux sidecars are distributed)" ;;
  esac
  case "$want" in
    *[!a-fA-F0-9]*|"") die "malformed hash for $name in $PIN_DIR/SHA256SUMS" ;;
  esac
  [ "${#want}" -eq 64 ] || die "hash for $name is not 64 hex characters"

  if [ -f "$DEST/$name" ] && verify_one "$DEST/$name" "$want"; then
    log "verified from cache: $name"
    continue
  fi
  if [ -n "${CLIAIRPLAY_SRC:-}" ] && [ -f "$CLIAIRPLAY_SRC/$name" ]; then
    cp "$CLIAIRPLAY_SRC/$name" "$DEST/$name.part"
    log "copied from CLIAIRPLAY_SRC: $name"
  else
    log "downloading $name (v$VERSION)"
    url="$UPSTREAM/v$VERSION/$name"
    if [ "$FETCH" = curl ]; then
      curl -fsSL --retry 3 --connect-timeout 20 -o "$DEST/$name.part" "$url" ||
        die "download failed: $url"
    else
      wget -q -tries=3 -O "$DEST/$name.part" "$url" || die "download failed: $url"
    fi
  fi
  verify_one "$DEST/$name.part" "$want" "$name" ||
    die "checksum mismatch for $name: the file is not the pinned cliairplay $VERSION"
  chmod 0755 "$DEST/$name.part"
  mv -f "$DEST/$name.part" "$DEST/$name"
  log "verified: $name"
done < "$PIN_DIR/SHA256SUMS"

# The GPL text and the upstream component inventory ship beside the binary, in the release bundle and
# in /usr/share/doc, so a distributed binary arrives with its license and its own notices.
cp "$PIN_DIR/LICENSE" "$DEST/LICENSE"
cp "$PIN_DIR/THIRD_PARTY_NOTICES.md" "$DEST/THIRD_PARTY_NOTICES.md"
cp "$PIN_DIR/SHA256SUMS" "$DEST/SHA256SUMS"
printf '%s\n' "$VERSION" > "$DEST/VERSION"
log "staged upstream LICENSE and THIRD_PARTY_NOTICES.md"
log "done"
