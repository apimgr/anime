#!/usr/bin/env bash
set -euo pipefail

APP_BIN="/usr/local/bin/anime"
export TZ="${TZ:-America/New_York}"
export CONFIG_DIR="${CONFIG_DIR:-/config/anime}"
export DATA_DIR="${DATA_DIR:-/data/anime}"

exec "$APP_BIN" --address "${LISTEN:-0.0.0.0}" --port "${PORT:-80}" "$@"
