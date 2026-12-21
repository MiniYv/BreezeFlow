#!/bin/bash
# Build a distributable archive: binaries, launch scripts and runtime pieces.
# Source trees never enter the archive; the frontend bundle is compiled into the
# binary by go:embed, so the web sources stay out too.
#
#   ./scripts/package.sh            -> dist/breezeflow-<version>-linux-amd64.tar.gz
#
# Run it from the repository root or let it resolve the root itself.
set -eu
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
GO_BIN="${BF_GO_BIN:-go}"

# Version precedence: $BF_VERSION, then the VERSION file, then the runtime
# config (config/obrt.json first, legacy root obrt.json last).
# git describe is never used: it yields names like v1.6-win-session-2-g88cd91d3,
# which nobody wants on a download page.
VERSION="${BF_VERSION:-}"
if [ -z "$VERSION" ] && [ -f VERSION ]; then
  VERSION="$(head -1 VERSION | tr -d '[:space:]')"
fi
if [ -z "$VERSION" ]; then
  for cfg in config/obrt.json obrt.json; do
    [ -f "$cfg" ] || continue
    VERSION="$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$cfg" 2>/dev/null | head -1)"
    # The break must stay inside an if: a bare "&& break" returns 1 under set -e.
    if [ -n "$VERSION" ]; then break; fi
  done
fi
VERSION="${VERSION:-0.0.0}"
if [ -n "${BF_GOARCH:-}" ]; then ARCH="$BF_GOARCH"; else ARCH="$($GO_BIN env GOARCH)"; fi
if [ -n "${BF_GOOS:-}" ]; then OS="$BF_GOOS"; else OS="$($GO_BIN env GOOS)"; fi
NAME="breezeflow-${VERSION}-${OS}-${ARCH}"
DIST_ROOT="${BF_DIST_ROOT:-$ROOT/dist}"
OUT="$DIST_ROOT/$NAME"

echo "[1/4] frontend bundle"
if [ "${BF_SKIP_WEB:-0}" = "1" ]; then
  echo "  skipped by BF_SKIP_WEB=1, using the committed bundle"
elif [ -d web/node_modules ]; then
  ( cd web && npm run build >/dev/null )
  echo "  bundle embedded"
else
  echo "  web/node_modules missing, using the committed bundle"
fi

echo "[2/4] binary"
if [ -e "$OUT" ] || [ -e "$DIST_ROOT/$NAME.tar.gz" ]; then
  echo "release already exists: $NAME (refusing to overwrite)" >&2
  exit 2
fi
mkdir -p "$OUT/bin" "$OUT/data"
export PATH="/usr/local/go/bin:$PATH"
export GOCACHE="${GOCACHE:-$ROOT/.build/gocache}"
export GOMODCACHE="${GOMODCACHE:-$ROOT/.build/gomod}"
export GOFLAGS=-mod=mod
echo "[docs] generating docs/api.md from the action registry"
"$GO_BIN" run ./cmd/genapidocs
# The version baked in here is what the panel and the OneBot version query
# report, so it must match the archive name. Generated configs leave the
# version empty, keeping this value in effect.
if [ -n "${BF_PREBUILT:-}" ]; then
  cp "$BF_PREBUILT" "$OUT/bin/obrtd"
  echo "  bin/obrtd from explicit BF_PREBUILT"
else
  GOOS="$OS" GOARCH="$ARCH" CGO_ENABLED="${CGO_ENABLED:-0}" "$GO_BIN" build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/bin/obrtd" ./cmd/obrtd
fi
echo "  bin/obrtd $(du -h "$OUT/bin/obrtd" | cut -f1)"
if [ "$OS" = "linux" ]; then
  command -v file >/dev/null 2>&1 || { echo "file is required to validate Linux architecture" >&2; exit 1; }
  case "$ARCH" in amd64) expected='ELF 64-bit.*x86-64';; arm64) expected='ELF 64-bit.*ARM aarch64';; *) expected='ELF 64-bit';; esac
  file "$OUT/bin/obrtd" | grep -E "$expected" >/dev/null || { echo "wrong Linux binary architecture: $(file "$OUT/bin/obrtd")" >&2; exit 1; }
  echo "  architecture ok: $(file "$OUT/bin/obrtd")"
fi

echo "[3/4] runtime pieces"
# Linux releases use the two-SO layout: pure-C injection SO + standalone goq core.
if [ "$OS" = "linux" ]; then
  proxy=""
  if [ -n "${BF_INJECT:-}" ]; then proxy="$BF_INJECT"; fi
  if [ -z "$proxy" ] && [ -n "${BF_BRIDGE:-}" ]; then proxy="$BF_BRIDGE"; fi
  for cand in \
    "$ROOT/build/breeze-linux-$ARCH.so" \
    "$ROOT/native/prebuilt/linux-$ARCH/breeze-linux-$ARCH.so" \
    "$ROOT/bin/breeze-linux-$ARCH.so"; do
    if [ -z "$proxy" ] && [ -f "$cand" ]; then proxy="$cand"; fi
  done
  goq=""
  if [ -n "${BF_GOQ_CORE:-}" ]; then goq="$BF_GOQ_CORE"; fi
  for cand in \
    "$ROOT/build/breeze_goq-$ARCH.so" \
    "$ROOT/build/breeze_goq.so" \
    "$ROOT/native/prebuilt/linux-$ARCH/breeze_goq.so" \
    "$ROOT/bin/breeze_goq.so"; do
    if [ -z "$goq" ] && [ -f "$cand" ]; then goq="$cand"; fi
  done
  if [ -z "$proxy" ]; then
    echo "Linux release requires the pure-C injection SO breeze-linux-$ARCH.so; refusing incomplete package" >&2
    exit 1
  fi
  if [ -z "$goq" ]; then
    echo "Linux release requires the goq core breeze_goq.so; refusing incomplete package" >&2
    exit 1
  fi
  case "$ARCH" in
    amd64) expected='ELF 64-bit.*x86-64' ;;
    arm64) expected='ELF 64-bit.*ARM aarch64' ;;
    *) expected='ELF 64-bit' ;;
  esac
  proxy_info=$(file "$proxy")
  goq_info=$(file "$goq")
  echo "$proxy_info" | grep -E "$expected" >/dev/null || { echo "wrong injection SO architecture: $proxy_info" >&2; exit 1; }
  echo "$goq_info" | grep -E "$expected" >/dev/null || { echo "wrong goq core architecture: $goq_info" >&2; exit 1; }
  cp "$proxy" "$OUT/bin/breeze-linux-$ARCH.so"
  cp "$goq" "$OUT/bin/breeze_goq.so"
  chmod +x "$OUT/bin/breeze-linux-$ARCH.so" "$OUT/bin/breeze_goq.so"
  echo "  injection SO ok: $proxy_info"
  echo "  goq core ok: $goq_info"
elif [ -f "$ROOT/bin/breeze.so" ]; then
  cp "$ROOT/bin/breeze.so" "$OUT/bin/breeze.so"
elif [ -f "$ROOT/breeze.so" ]; then
  cp "$ROOT/breeze.so" "$OUT/bin/breeze.so"
fi
cp "$ROOT/start.sh" "$OUT/start.sh"
chmod +x "$OUT/start.sh" "$OUT/bin/obrtd"

# Runtime config files (config/obrt.json, permissions.json, cache.json) are
# generated on first start by the daemon; the archive ships no JSON template.

if [ -f "$ROOT/README.md" ]; then
  cp "$ROOT/README.md" "$OUT/README.md"
fi

if [ -f "$ROOT/docs/上手指南.md" ]; then
  cp "$ROOT/docs/上手指南.md" "$OUT/上手指南.md"
  echo "  上手指南.md"
fi

# One line, so a user can tell which build they unpacked without starting it.
printf '%s\n' "${VERSION}" > "$OUT/VERSION"

echo "[4/4] archive"
( cd "$DIST_ROOT" && tar czf "$NAME.tar.gz" "$NAME" )
echo
echo "  $DIST_ROOT/$NAME.tar.gz  $(du -h "$DIST_ROOT/$NAME.tar.gz" | cut -f1)"
echo "  contents:"
( cd "$OUT" && find . -type f | sed 's|^|    |' )