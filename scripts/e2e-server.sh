#!/bin/sh
# Zephyr HiFi Kit — throwaway server for the Playwright suite in e2e/.
#
# Builds a host-native server, generates an ephemeral GPG signing key, starts the
# instance in ENFORCE mode on a private port and seeds it with everything the
# browser specs assert on: one authorized terminal, a scanned music source with a
# few tracks, and one playlist holding them. The instance keeps running until the
# test runner stops it; the temp dir, the keyring and the process are cleaned up
# on exit.
#
# The administrator password is never generated, stored or printed here: the
# runner injects it through E2E_ADMIN_PASSWORD and this script only forwards it
# to the setup call.
#
# Requires: go, gpg, curl.
set -eu

ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"
if [ -x "$HOME/sdk/go/bin/go" ]; then export GOROOT="$HOME/sdk/go"; export PATH="$GOROOT/bin:$PATH"; fi
export CGO_ENABLED=0 GO111MODULE=on GOFLAGS=-mod=mod

for tool in go gpg curl; do command -v "$tool" >/dev/null 2>&1 || { echo "e2e-server: missing $tool" >&2; exit 1; }; done

if [ -z "${E2E_ADMIN_PASSWORD:-}" ]; then
  echo "e2e-server: E2E_ADMIN_PASSWORD must be injected by the test runner" >&2
  exit 2
fi

PORT="${E2E_PORT:-18080}"
ADMIN_NAME="${E2E_ADMIN_NAME:-E2E Admin}"
NODE_ALIAS="${E2E_NODE_ALIAS:-E2E Terminal}"
PLAYLIST_NAME="${E2E_PLAYLIST_NAME:-E2E Mix}"
BASE="http://127.0.0.1:$PORT/api/v1"

EXE=""; case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) EXE=".exe";; esac
CONTROL="${E2E_CONTROL_DIR:?E2E_CONTROL_DIR must be injected by the test runner}"
if [ -n "$EXE" ]; then CONTROL=$(cygpath -u "$CONTROL"); fi
umask 077
mkdir "$CONTROL"
TMP=$(mktemp -d "$CONTROL/data.XXXXXX")
# On Windows/MSYS the native server needs a Windows-form data dir while MSYS gpg
# needs a POSIX GNUPGHOME; MSYS_NO_PATHCONV stops the double translation that
# would otherwise mangle the keyring path. On Linux both are plain POSIX.
if [ -n "$EXE" ]; then TMP=$(cygpath -u "$TMP"); TW=$(cygpath -m "$TMP"); else TW="$TMP"; fi
SRV=""

cleanup() {
  if [ -n "$SRV" ]; then
    kill "$SRV" 2>/dev/null || true
    wait "$SRV" 2>/dev/null || true
  fi
  GNUPGHOME="$TMP/gnupg" gpgconf --kill gpg-agent 2>/dev/null || true
  # Dump server logs for debugging before cleanup
  if [ -s "$TMP/server.log" ]; then
    echo "=== e2e-server.log (last 100 lines) ===" >&2
    tail -100 "$TMP/server.log" >&2
    echo "=== end e2e-server.log ===" >&2
  fi
  rm -rf "$TMP"
  rm -f "$CONTROL/stop"
  rmdir "$CONTROL"
}
trap cleanup EXIT
trap 'exit 0' INT TERM

die() {
  echo "e2e-server: $1" >&2
  [ -s "$TMP/server.log" ] && tail -40 "$TMP/server.log" >&2
  exit 1
}

jsonstr(){ printf '%s' "$1" | grep -o "\"$2\":\"[^\"]*\"" | head -1 | cut -d'"' -f4; }
jsonint(){ printf '%s' "$1" | grep -o "\"$2\":[0-9][0-9]*" | head -1 | cut -d: -f2; }
jsonbool(){ printf '%s' "$1" | grep -oE "\"$2\":(true|false)" | head -1 | cut -d: -f2; }
# req <method> <path> [json body] -> sets CODE and BODY
# The body travels over stdin, never argv: Git Bash hands non-ASCII argv to the
# native curl.exe through a lossy codepage conversion, so a UTF-8 path under a
# Cyrillic profile (C:\Users\мау) arrives mangled and /mounts rejects it. Raw
# stdin bytes bypass the conversion entirely.
req(){
  if [ "$#" -gt 2 ] && [ -n "$3" ]; then
    CODE=$(printf '%s' "$3" | curl -s -o "$TMP/resp" -w '%{http_code}' -b "$TMP/cookies" -c "$TMP/cookies" -H "Origin: http://127.0.0.1:$PORT" -H 'Content-Type: application/json' ${NODE_SECRET:+-H "X-Node-Secret: $NODE_SECRET"} --data-binary @- -X "$1" "$BASE$2")
  else
    CODE=$(curl -s -o "$TMP/resp" -w '%{http_code}' -b "$TMP/cookies" -c "$TMP/cookies" -H "Origin: http://127.0.0.1:$PORT" -H 'Content-Type: application/json' ${NODE_SECRET:+-H "X-Node-Secret: $NODE_SECRET"} -X "$1" "$BASE$2")
  fi
  BODY=$(cat "$TMP/resp")
}

# le32 prints the four little-endian bytes of a decimal value as printf octal
# escapes, so a WAV header can be emitted without a binary-capable shell helper.
le32() {
  v=$1
  b0=$((v % 256)); v=$((v / 256))
  b1=$((v % 256)); v=$((v / 256))
  b2=$((v % 256)); v=$((v / 256))
  b3=$((v % 256))
  printf '\\%03o\\%03o\\%03o\\%03o' "$b0" "$b1" "$b2" "$b3"
}

# write_wav <path> <sample bytes>: 8 kHz mono 16-bit PCM silence, so the scanner
# reports a real codec, a duration and decodable=true instead of a placeholder.
write_wav() {
  out=$1; bytes=$2
  header="RIFF$(le32 $((bytes + 36)))WAVEfmt \020\000\000\000\001\000\001\000\100\037\000\000\200\076\000\000\002\000\020\000data$(le32 "$bytes")"
  # shellcheck disable=SC2059
  printf "$header" > "$out"
  dd if=/dev/zero bs="$bytes" count=1 2>/dev/null >> "$out"
}

echo "== build host server =="
go build -o "$TMP/hifihub-server$EXE" ./cmd/hifihub-server

echo "== ephemeral GPG trust root =="
export GNUPGHOME="$TMP/gnupg"; mkdir -p "$GNUPGHOME"; chmod 700 "$GNUPGHOME"
gpg --batch --pinentry-mode loopback --passphrase '' \
    --quick-generate-key "Zephyr E2E <e2e@zephyr.hk>" ed25519 sign never >/dev/null 2>&1
FPR=$(gpg --list-keys --with-colons | sed -n 's/^fpr:::::::::\([^:]*\):.*/\1/p' | head -1)
[ -n "$FPR" ] || die "ephemeral signing key generation failed"

if curl -s --connect-timeout 1 --max-time 2 "http://127.0.0.1:$PORT/" >/dev/null 2>&1; then
  echo "e2e-server: port $PORT is already in use; refusing to reuse an existing server" >&2
  exit 1
fi

echo "== seed music source =="
SRC="$TMP/music"; mkdir -p "$SRC"
write_wav "$SRC/Aurora.wav" 8000
write_wav "$SRC/Borealis.wav" 16000
write_wav "$SRC/Cirrus.wav" 24000

echo "== start server (enforce) on :$PORT =="
mkdir -p "$TMP/data" "$TMP/dist"
MSYS_NO_PATHCONV=1 HIFIHUB_LISTEN="127.0.0.1:$PORT" HIFIHUB_DATA_DIR="$TW/data" \
HIFIHUB_GPG_HOME="$TMP/gnupg" HIFIHUB_DIST_DIR="$TW/dist" \
HIFIHUB_SIGNATURE_MODE=enforce HIFIHUB_PLAY_GATE=true HIFIHUB_HTTPS=false \
HIFIHUB_PLAY_PAIRING=true HIFIHUB_LAN_ADMIN=false \
HIFIHUB_MDNS=false HIFIHUB_ENDPOINT_PUSH=false HIFIHUB_UPDATE_SELF=false HIFIHUB_AUTO_SCAN=false \
HIFIHUB_ZAT_ADDR="127.0.0.1:$((PORT + 1))" \
  "$TMP/hifihub-server$EXE" > "$TMP/server.log" 2>&1 &
SRV=$!

i=0; until curl -s "$BASE/health" >/dev/null 2>&1; do
  kill -0 "$SRV" 2>/dev/null || die "server exited during startup"
  i=$((i+1)); [ "$i" -gt 100 ] && die "server did not become healthy"
  sleep 0.2
done

echo "== seed administrator =="
req POST /settings/setup "{\"password\":\"$E2E_ADMIN_PASSWORD\",\"display_name\":\"$ADMIN_NAME\"}"
[ "$CODE" = "201" ] || die "administrator setup failed ($CODE): $BODY"
# Setup leaves the first-run guide on step 2, which would render above every view
# the specs drive. Finish it so the console is in its normal, configured state.
req PATCH /settings/onboarding '{"step":3,"complete":true}'
[ "$CODE" = "200" ] || die "completing onboarding failed ($CODE): $BODY"
req GET /settings/profile ""
[ "$(jsonbool "$BODY" onboarding_complete)" = "true" ] || die "onboarding is still open: $BODY"

echo "== seed library =="
req POST /mounts "{\"kind\":\"local\",\"path\":\"$TW/music\",\"share\":\"E2E\"}"
case "$CODE" in 200|201) ;; *) die "add music source failed ($CODE): $BODY";; esac
MOUNT=$(jsonstr "$BODY" id)
[ -n "$MOUNT" ] || die "music source id missing: $BODY"
req POST "/mounts/$MOUNT/mount" ""
[ "$CODE" = "200" ] || die "mount music source failed ($CODE): $BODY"
req POST "/mounts/$MOUNT/scan" ""
[ "$CODE" = "202" ] || die "start scan failed ($CODE): $BODY"
i=0
while :; do
  req GET "/mounts/$MOUNT/scan/progress" ""
  [ "$(jsonstr "$BODY" phase)" = "done" ] && break
  i=$((i+1)); [ "$i" -gt 150 ] && die "library scan did not finish: $BODY"
  sleep 0.2
done
req GET /tracks ""
TRACKS=$(printf '%s' "$BODY" | grep -o '"id":"trk-[^"]*"' | cut -d'"' -f4)
COUNT=$(printf '%s\n' "$TRACKS" | grep -c 'trk-')
[ "$COUNT" -ge 3 ] || die "expected at least 3 scanned tracks, got $COUNT: $BODY"

echo "== seed terminal =="
req POST /nodes/token '{"ttl_seconds":1800}'
[ "$CODE" = "201" ] || die "issue node token failed ($CODE): $BODY"
TOKEN=$(jsonstr "$BODY" token)
req POST /nodes/register "{\"token\":\"$TOKEN\",\"alias\":\"$NODE_ALIAS\",\"arch\":\"amd64\",\"distro\":\"Debian\",\"kernel\":\"6.x\",\"machine_id\":\"e2e-machine\"}"
[ "$CODE" = "201" ] || die "register terminal failed ($CODE): $BODY"
NODE=$(jsonstr "$BODY" node_id)
NODE_SECRET=$(jsonstr "$BODY" secret)
[ -n "$NODE" ] || die "terminal id missing: $BODY"
req POST "/nodes/$NODE/authorize" ""
[ "$CODE" = "200" ] || die "authorize terminal failed ($CODE): $BODY"
req GET "/nodes/$NODE" ""
[ "$(jsonbool "$BODY" authorized)" = "true" ] || die "seeded terminal is not authorized: $BODY"
req POST "/nodes/$NODE/heartbeat" '{"playing":false}'
[ "$CODE" = "200" ] || die "terminal heartbeat failed ($CODE): $BODY"

# The playlist is created last on purpose: the specs wait for it before they
# start, so its presence proves every earlier seed step already landed.
echo "== seed playlist =="
req POST /playlists "{\"name\":\"$PLAYLIST_NAME\"}"
[ "$CODE" = "201" ] || die "create playlist failed ($CODE): $BODY"
PLAYLIST=$(jsonstr "$BODY" id)
[ -n "$PLAYLIST" ] || die "playlist id missing: $BODY"
ITEMS=$(printf '%s\n' "$TRACKS" | head -3 | sed 's/.*/"&"/' | paste -sd, -)
req POST "/playlists/$PLAYLIST/items" "{\"track_ids\":[$ITEMS]}"
[ "$CODE" = "200" ] || die "add playlist items failed ($CODE): $BODY"
req GET "/playlists/$PLAYLIST" ""
[ "$(jsonint "$BODY" count)" = "3" ] || die "playlist does not hold 3 tracks: $BODY"

echo "e2e-server: ready on http://127.0.0.1:$PORT — $COUNT tracks, playlist $PLAYLIST, terminal $NODE"
# The stop-file handshake runs traps before Playwright's forceful Windows teardown.
while [ ! -f "$CONTROL/stop" ]; do
  kill -0 "$SRV" 2>/dev/null || die "server exited during the test run"
  sleep 0.2
done
