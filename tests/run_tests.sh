#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail
SCRIPT_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
if ! command -v docker >/dev/null 2>&1; then
  printf 'ERROR: docker not found: every test script builds with Docker\n' >&2
  printf 'Install Docker: https://docker.com/\n' >&2
  exit 69
fi
exec "$SCRIPT_DIR/docker.sh" "$@"
