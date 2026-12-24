#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail
# shellcheck source=tests/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
require_command docker

printf 'Building server and CLI binaries in Docker...\n'
build_test_binaries

require_command jq
# Container-shell expressions intentionally expand after Docker starts.
# shellcheck disable=SC2016
timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network "$TEST_NETWORK" --name "$(new_container_name)" --memory=1g --cpus=1 \
  -v "$TEST_DIR/bin:/app:ro" -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" -e PROJECT_TMP_DIR="$PROJECT_TMP_DIR" -e PROJECT_ORG="$PROJECT_ORG" -e INTERNAL_NAME="$INTERNAL_NAME" alpine:latest sh -c \
  'apk add --no-cache bash curl file jq tor i2pd tzdata ca-certificates >/dev/null && /app/anime --version && /app/anime-cli --version && /app/anime --help >/dev/null && /app/anime-cli --help >/dev/null && mkdir -p "$PROJECT_TMP_DIR/runs" && rename_dir=$(mktemp -d "$PROJECT_TMP_DIR/runs/$INTERNAL_NAME-XXXXXX") && trap '\''rm -r -- "$rename_dir"'\'' EXIT && cp /app/anime "$rename_dir/anime-renamed" && cp /app/anime-cli "$rename_dir/anime-cli-renamed" && chmod +x "$rename_dir"/* && "$rename_dir/anime-renamed" --help | grep -F "anime-renamed" >/dev/null && "$rename_dir/anime-cli-renamed" --help | grep -F "anime-cli-renamed" >/dev/null && file /app/anime /app/anime-cli'
start_test_server
run_operator_auth_tests
run_overlay_smoke_tests
run_api_smoke_tests
# Container-shell expressions intentionally expand after Docker starts.
# shellcheck disable=SC2016
timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network "$TEST_NETWORK" --name "$(new_container_name)" --memory=1g --cpus=1 \
  -v "$TEST_DIR/bin:/app:ro" -v "$PROJECT_TMP_DIR:$PROJECT_TMP_DIR" -e PROJECT_TMP_DIR="$PROJECT_TMP_DIR" -e BASE_URL="http://$SERVER_CONTAINER:8080" -e API_TOKEN -e PROJECT_ORG="$PROJECT_ORG" -e INTERNAL_NAME="$INTERNAL_NAME" alpine:latest sh -c \
  'apk add --no-cache curl jq >/dev/null &&
  mkdir -p "$PROJECT_TMP_DIR/runs" &&
  CLI_TMP=$(mktemp -d "$PROJECT_TMP_DIR/runs/$INTERNAL_NAME-XXXXXX") &&
  trap "rm -r -- \$CLI_TMP" EXIT &&
  /app/anime-cli --server "$BASE_URL" --token "$API_TOKEN" --output json status | jq -e ".status == \"healthy\" or .status == \"degraded\"" >/dev/null &&
  /app/anime-cli --server "$BASE_URL" --token "$API_TOKEN" --output json random | jq -e ".data.anime and .data.quote and .data.character" >/dev/null &&
  /app/anime-cli --server "$BASE_URL" --token "$API_TOKEN" --output json list | jq -e ".data | type == \"array\" and length > 0" >/dev/null &&
  if /app/anime-cli --server "$BASE_URL/unknown-resource" --token "$API_TOKEN" --output json random >"$CLI_TMP/unknown-resource.txt" 2>&1; then exit 1; else grep -F "404" "$CLI_TMP/unknown-resource.txt" >/dev/null; fi'
printf 'PASS: Docker binary validation\n'
