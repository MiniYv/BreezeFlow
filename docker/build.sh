#!/usr/bin/env bash
# Build the BreezeFlow daemon image from prebuilt release artifacts.
#
#   ./build.sh <release-dir>          release-dir must contain bin/obrtd
#   ARCH=amd64|arm64 ./build.sh ...   override binary architecture detection
#   TAG=0.4.0 APT_MIRROR=mirrors.aliyun.com ./build.sh ...
set -euo pipefail
cd "$(dirname "$0")"

REL="${1:-}"
if [ -z "$REL" ]; then
  echo "usage: ./build.sh <release-dir>" >&2
  exit 2
fi
REL="$(realpath -e -- "$REL" 2>/dev/null || true)"
if [ -z "$REL" ] || [ ! -f "$REL/bin/obrtd" ]; then
  echo "missing bin/obrtd in ${1:-}" >&2
  exit 1
fi
case "$REL" in
  "$PWD/release"|"$PWD/release/"*)
    echo "release-dir must be outside docker/release" >&2
    exit 1
    ;;
esac

TAG="${TAG:-latest}"
APT_MIRROR="${APT_MIRROR:-}"
BASE_IMAGE="${BASE_IMAGE:-debian:12-slim}"
ARCH="${ARCH:-}"
if [ -z "$ARCH" ]; then
  # ELF e_machine at offset 18 (little endian): 3e 00 = x86-64, b7 00 = aarch64.
  EM="$(od -An -t x1 -j 18 -N 2 "$REL/bin/obrtd" | tr -d ' \n')"
  case "$EM" in
    3e00) ARCH=amd64 ;;
    b700) ARCH=arm64 ;;
    *)
      echo "cannot detect binary architecture (e_machine=$EM); set ARCH=amd64 or ARCH=arm64" >&2
      exit 1
      ;;
  esac
fi
case "$ARCH" in
  amd64|arm64) ;;
  *)
    echo "unsupported ARCH=$ARCH (expected amd64 or arm64)" >&2
    exit 2
    ;;
esac

# Stage only the files the daemon image needs; never ship local config/data.
rm -rf release
mkdir -p release/bin
cp -f "$REL/bin/obrtd" release/bin/obrtd
chmod +x release/bin/obrtd
if [ -f "$REL/start.sh" ]; then
  cp -f "$REL/start.sh" release/start.sh
  chmod +x release/start.sh
fi

echo "[build] arch=$ARCH tag=$TAG base=$BASE_IMAGE"
# Cross-architecture builds need buildx with binfmt (qemu) registered on the host.
# DOCKER_NETWORK=host is useful when the default bridge has no outbound network.
NET_ARGS=()
if [ -n "${DOCKER_NETWORK:-}" ]; then
  NET_ARGS+=(--network "$DOCKER_NETWORK")
fi
docker build \
  --platform "linux/$ARCH" \
  "${NET_ARGS[@]}" \
  --build-arg APT_MIRROR="$APT_MIRROR" \
  --build-arg BASE_IMAGE="$BASE_IMAGE" \
  -t "breezeflow:$TAG" \
  -t "breezeflow:latest" .
echo "built breezeflow:$TAG + breezeflow:latest (linux/$ARCH)"
