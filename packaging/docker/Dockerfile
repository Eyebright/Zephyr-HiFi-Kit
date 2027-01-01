# Zephyr HiFi Kit — NAS / container server image (audio-capable).
# Multi-stage: CGO libFLAC server build, then a slim runtime with gnupg for
# enforce-mode signature verification. No systemd/apt assumptions: the binary
# runs directly, all state lives in the /data volume.
# syntax=docker/dockerfile:1
FROM golang:1.27-bookworm AS build
ARG TARGETARCH
ARG VERSION=0.88
RUN apt-get update \
 && apt-get install -y --no-install-recommends pkg-config libflac-dev \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /src
# Local replace targets must exist before `go mod download` resolves them.
COPY third_party ./third_party/
COPY go.mod go.sum ./
COPY zat/go.mod ./zat/
RUN go mod download
# Explicit build inputs: never copy license-manager, local data or signing keys.
COPY cmd/hifihub-server ./cmd/hifihub-server/
COPY internal ./internal/
COPY zat ./zat/
RUN CGO_ENABLED=1 GOOS=linux GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-X hifihub/server/internal/metrics.Version=${VERSION}" -o /out/hifihub-server ./cmd/hifihub-server

FROM debian:bookworm-slim
LABEL org.opencontainers.image.source="https://github.com/Eyebright/Zephyr-HiFi-Kit" \
      org.opencontainers.image.title="Zephyr HiFi Kit"
# The AirPlay sidecar is pinned to one upstream release and verified by hash, the same pair recorded
# in packaging/cliairplay/{VERSION,SHA256SUMS}. The build fails closed on a mismatch or an unreachable
# download: an image with an unverified player binary is not an image anyone should deploy.
ARG TARGETARCH
ARG CLIAIRPLAY_VERSION=0.5.24
ARG CLIAIRPLAY_SHA256_X86_64=e853f12f76945fbee8ff060eeafab546933db74c921e9237454184b8a159b5be
ARG CLIAIRPLAY_SHA256_AARCH64=691183af1e10514d237c15405e0ca533dad1733c3588978e9b348d93595e8ef5
# ffmpeg is a declared install-time dependency of the image: DSD->PCM
# conversion and WebDAV online playback decode through it on every server.
RUN apt-get update \
 && apt-get install -y --no-install-recommends gnupg libflac12 curl ca-certificates ffmpeg \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --gid 1000 hifihub-server \
 && useradd --uid 1000 --gid 1000 --home-dir /data --shell /usr/sbin/nologin hifihub-server \
 && mkdir -p /data/dist /data/gnupg /mnt/zephyr \
 && chown -R hifihub-server:hifihub-server /data /mnt/zephyr
RUN set -eu; \
    case "${TARGETARCH:-$(dpkg --print-architecture)}" in \
      amd64) target=x86_64; sum="$CLIAIRPLAY_SHA256_X86_64" ;; \
      arm64) target=aarch64; sum="$CLIAIRPLAY_SHA256_AARCH64" ;; \
      *) echo "no cliairplay release asset for architecture ${TARGETARCH:-unknown}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL --retry 3 -o /tmp/cliairplay \
      "https://github.com/music-assistant/airplay-cli/releases/download/v${CLIAIRPLAY_VERSION}/cliairplay-linux-${target}"; \
    echo "${sum}  /tmp/cliairplay" | sha256sum --check; \
    install -m 0755 /tmp/cliairplay /usr/bin/cliairplay; \
    /usr/bin/cliairplay --check; \
    rm -f /tmp/cliairplay
COPY --from=build /out/hifihub-server /usr/bin/hifihub-server
# cliairplay is GPL-3.0 and ships as a separate process; its license text and its own component
# inventory travel with the binary, as upstream publishes them with every release.
COPY packaging/cliairplay/LICENSE /usr/share/doc/cliairplay/LICENSE
COPY packaging/cliairplay/THIRD_PARTY_NOTICES.md /usr/share/doc/cliairplay/THIRD_PARTY_NOTICES.md
COPY README.md README.cn.md README.en.md INSTALL.md LICENSE NOTICE THIRD_PARTY_NOTICES.md /usr/share/doc/Zephyr-HiFi-Kit/
# Self-upgrade replaces the binary and restarts a systemd unit; containers have
# neither, so image refresh is the upgrade path. Management dist must not
# converge an audio fleet to a non-audio agent; enable fleet only deliberately.
ENV HIFIHUB_LISTEN=0.0.0.0:8080 \
    HIFIHUB_DATA_DIR=/data \
    HIFIHUB_DIST_DIR=/data/dist \
    HIFIHUB_GPG_HOME=/data/gnupg \
    HIFIHUB_SIGNATURE_MODE=enforce \
    HIFIHUB_PLAY_GATE=true \
    HIFIHUB_UPDATE_SELF=false \
    HIFIHUB_UPDATE_AUTO=false \
    HIFIHUB_UPDATE_FLEET=false \
    HIFIHUB_MOUNT_DIR=/mnt/zephyr
VOLUME /data
# 7900 is the audio a DLNA renderer pulls; 8080 and 7800 are the console and the ZAT terminals.
EXPOSE 8080 7800 7900
USER hifihub-server
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/api/v1/health || exit 1
ENTRYPOINT ["/usr/bin/hifihub-server"]