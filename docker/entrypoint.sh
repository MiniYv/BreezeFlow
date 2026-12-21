#!/bin/sh
# Entrypoint: seed the config on first start, then run obrtd in the foreground.
set -eu

CONFIG_DIR="${CONFIG_DIR:-/opt/breezeflow/config}"
CONFIG="$CONFIG_DIR/obrt.json"

export OBRT_WEBUI_HOST="${OBRT_WEBUI_HOST:-0.0.0.0}"
export OBRT_WEBUI_PORT="${OBRT_WEBUI_PORT:-9420}"
export OBRT_WEBUI_TOKEN="${OBRT_WEBUI_TOKEN:-}"
export OBRT_LOG_LEVEL="${OBRT_LOG_LEVEL:-info}"
export OBRT_DATA_DIR="${OBRT_DATA_DIR:-/opt/breezeflow/data}"

DATA_DIR="$OBRT_DATA_DIR"
WEBUI_HOST="$OBRT_WEBUI_HOST"
WEBUI_PORT="$OBRT_WEBUI_PORT"
LOG_LEVEL="$OBRT_LOG_LEVEL"
export DATA_DIR WEBUI_HOST WEBUI_PORT LOG_LEVEL

mkdir -p "$DATA_DIR" "$CONFIG_DIR"

# The template is only a first-start fallback: later edits (panel, instance
# files, registry) live in the mounted config directory and must survive.
if [ ! -f "$CONFIG" ]; then
  envsubst < /opt/breezeflow/obrt.json.template > "$CONFIG"
fi

exec /opt/breezeflow/bin/obrtd -config "$CONFIG"
