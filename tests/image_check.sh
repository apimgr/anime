#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail
# shellcheck source=tests/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

if [[ $# -ne 1 ]]; then
  printf 'Usage: %s IMAGE\n' "${0##*/}" >&2
  exit 64
fi

require_command docker
require_command curl
require_command jq
image=$1
docker run --rm --no-healthcheck --name "$(new_container_name)" --memory=1g --cpus=1 \
  --entrypoint sh "$image" -c 'for c in bash curl tor i2pd tini; do command -v "$c" || exit 1; done'

SERVER_CONTAINER=$(new_container_name)
docker run --detach --rm --no-healthcheck --network "$TEST_NETWORK" --name "$SERVER_CONTAINER" \
  --memory=2g --cpus=1 --publish 172.17.0.1::80 "$image" >/dev/null
port=$(docker port "$SERVER_CONTAINER" 80/tcp | sed -n '1s/.*://p')
[[ "$port" =~ ^[0-9]+$ ]] || fail 'could not determine the image health-check port'
BASE_URL="http://172.17.0.1:$port"
network_available=1
if ! docker exec "$SERVER_CONTAINER" curl -q --noproxy '*' -fsS --connect-timeout 3 --max-time 5 https://check.torproject.org/ -o /dev/null; then
  network_available=0
fi

status=
for ((attempt = 0; attempt < ${TOR_WAIT:-180}; attempt++)); do
  response=$(curl -q --noproxy '*' -sS --max-time 5 -H 'Accept: application/json' "$BASE_URL/api/v1/server/healthz" 2>/dev/null || true)
  if [[ -n "$response" ]]; then
    if ! jq -e . >/dev/null 2>&1 <<<"$response"; then
      printf -v response_preview '%q' "${response:0:120}"
      fail "image health endpoint returned invalid JSON: $response_preview"
    fi
    status=$(jq -r '.features.tor.status // empty' <<<"$response")
    case "$status" in
      healthy)
        printf 'PASS: image Tor health is healthy\n'
        exit 0
        ;;
      error) fail 'image Tor health reported error' ;;
      starting | unavailable) ;;
      '') fail 'image health response omitted features.tor.status' ;;
      *) fail "image returned an invalid Tor health status: $status" ;;
    esac
  fi
  sleep 1
done

if [[ "${REQUIRE_OVERLAY:-0}" == 1 || "$network_available" == 1 ]]; then
  docker logs "$SERVER_CONTAINER" >&2 || true
  fail "image Tor did not become healthy within ${TOR_WAIT:-180}s"
fi
[[ "$status" == starting || "$status" == unavailable ]] || fail "image Tor did not reach a valid state: ${status:-no health response}"
printf 'SKIP: no outbound network; Tor remains %s after %ss\n' "$status" "${TOR_WAIT:-180}" >&2
