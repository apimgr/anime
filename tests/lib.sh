#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail

PROJECT_DIR=$(git -C "$(dirname "${BASH_SOURCE[0]}")/.." rev-parse --show-toplevel)
PROJECT_REMOTE=$(git -C "$PROJECT_DIR" remote get-url origin 2>/dev/null || true)
PROJECT_NAME=$(sed -n 's/^project_name:[[:space:]]*//p' "$PROJECT_DIR/IDEA.md" | head -n1)
PROJECT_NAME=${PROJECT_NAME:-${PROJECT_REMOTE##*/}}
PROJECT_NAME=${PROJECT_NAME%.git}
PROJECT_NAME=${PROJECT_NAME:-$(basename "$PROJECT_DIR")}
PROJECT_ORG=$(sed -n 's/^project_org:[[:space:]]*//p' "$PROJECT_DIR/IDEA.md" | head -n1)
PROJECT_ORG=${PROJECT_ORG:-$(printf '%s\n' "$PROJECT_REMOTE" | sed -nE 's|.*/([^/]+)/[^/]+(\.git)?$|\1|p')}
PROJECT_ORG=${PROJECT_ORG:-$(basename "$(dirname "$PROJECT_DIR")")}
INTERNAL_NAME=$(sed -n 's/^internal_name:[[:space:]]*//p' "$PROJECT_DIR/IDEA.md" | head -n1)
INTERNAL_ORG=$(sed -n 's/^internal_org:[[:space:]]*//p' "$PROJECT_DIR/IDEA.md" | head -n1)
INTERNAL_NAME=${INTERNAL_NAME:-$PROJECT_NAME}
INTERNAL_ORG=${INTERNAL_ORG:-$PROJECT_ORG}
PROJECT_TMP_DIR=${PROJECT_TMP_DIR:-${TMPDIR:-$HOME/.local/tmp}/$PROJECT_ORG/$INTERNAL_NAME}
GO_CACHE=${GO_CACHE:-"$PROJECT_TMP_DIR/go/mod"}
GO_BUILD=${GO_BUILD:-"$PROJECT_TMP_DIR/go/build"}
mkdir -p "$PROJECT_TMP_DIR/runs"
TEST_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/$INTERNAL_NAME-XXXXXX")
SERVER_CONTAINER=
TEST_NETWORK="${TEST_NETWORK:-${PROJECT_NAME}-test-net-${BASHPID:-$$}}"
TEST_NETWORK_CREATED=0

new_container_name() {
  local suffix
  suffix=$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')
  printf '%s-%s' "$PROJECT_NAME" "$suffix"
}

cleanup_test_environment() {
  local exit_status=$?
  if [[ -n "$SERVER_CONTAINER" ]]; then
    docker rm -f "$SERVER_CONTAINER" >/dev/null 2>&1 || true
  fi
  for container in ${EXTRA_CONTAINERS:-}; do
    docker rm -f "$container" >/dev/null 2>&1 || true
  done
  if [[ -n "${INCUS_INSTANCE:-}" ]]; then
    incus delete --force "$INCUS_INSTANCE" >/dev/null 2>&1 || true
  fi
  if ((TEST_NETWORK_CREATED)); then
    docker network rm "$TEST_NETWORK" >/dev/null 2>&1 || true
  fi
  if [[ -d "$TEST_DIR" ]]; then
    rm -r -- "$TEST_DIR" || printf 'Failed to remove test directory: %s\n' "$TEST_DIR" >&2
  fi
  return "$exit_status"
}
trap cleanup_test_environment EXIT INT TERM

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

require_command() {
  if ! command -v "$1" >/dev/null 2>&1; then
    printf 'ERROR: required command is missing: %s\n' "$1" >&2
    exit 69
  fi
  if [[ "$1" == docker && "$TEST_NETWORK_CREATED" == 0 ]]; then
    if ! docker network inspect "$TEST_NETWORK" >/dev/null 2>&1; then
      docker network create --driver bridge "$TEST_NETWORK" >/dev/null
      TEST_NETWORK_CREATED=1
    fi
  fi
}

build_test_binaries() {
  require_command docker
  mkdir -p "$TEST_DIR/bin" "$GO_CACHE" "$GO_BUILD"
  timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network "$TEST_NETWORK" --name "$(new_container_name)" \
    --memory=4g --cpus=2 \
    -v "$PROJECT_DIR:/app" -v "$TEST_DIR/bin:/out" \
    -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
    -v "$GO_BUILD:/usr/local/share/go/cache" \
    -w /app -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
    casjaysdev/go:latest sh -c \
    'go build -buildvcs=false -gcflags "all=-N -l" -o /out/anime ./src && go build -buildvcs=false -gcflags "all=-N -l" -o /out/anime-cli ./src/client'
}

start_test_server() {
  local port=${1:-$((62000 + RANDOM % 3000))}
  require_command docker
  mkdir -p "$TEST_DIR/config" "$TEST_DIR/data" "$TEST_DIR/logs" "$TEST_DIR/cache" "$TEST_DIR/backup"
  if [[ ! -f "$TEST_DIR/config/server.yml" ]]; then
    cat >"$TEST_DIR/config/server.yml" <<'EOF'
server:
  tor:
    expose: true
  i2p:
    expose: true
scheduler:
  tasks:
    geoip_update:
      enabled: false
    blocklist_update:
      enabled: false
    cve_update:
      enabled: false
EOF
  fi
  SERVER_CONTAINER=$(new_container_name)
  docker run -d --no-healthcheck --network "$TEST_NETWORK" --name "$SERVER_CONTAINER" --memory=8g --cpus=2 \
    --publish "172.17.0.1:$port:8080" \
    --volume "$TEST_DIR/bin:/state/bin:ro" \
    --volume "$TEST_DIR/config:/state/config" \
    --volume "$TEST_DIR/data:/state/data" \
    --volume "$TEST_DIR/cache:/state/cache" \
    --volume "$TEST_DIR/logs:/state/logs" \
    --volume "$TEST_DIR/backup:/state/backup" \
    alpine:latest /bin/sh -c \
    'apk add --no-cache bash curl file jq tor i2pd tzdata ca-certificates >/dev/null && exec /state/bin/anime --debug --address 0.0.0.0 --port 8080 --config /state/config --data /state/data --cache /state/cache --log /state/logs --backup /state/backup' >/dev/null
  BASE_URL="http://172.17.0.1:$port"
  export BASE_URL
  for _ in {1..45}; do
    if curl -q -fsS "$BASE_URL/api/v1/server/healthz" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  docker logs "$SERVER_CONTAINER" 2>&1 | sed -E 's/(adm|own)_[A-Za-z0-9_-]{32}/\1_xxxxx/g' >&2 || true
  fail 'server did not become healthy'
}

run_operator_auth_tests() {
  local route=/debug/routes status operator_token primary_token linked_token response
  operator_token=$(docker exec "$SERVER_CONTAINER" sh -c 'awk "/^server:/{inside=1; next} inside && /^[^[:space:]]/{exit} inside && /^[[:space:]]+token:[[:space:]]*/{sub(/^[[:space:]]+token:[[:space:]]*/, \"\"); print; exit}" /state/config/secrets.yml')
  if [[ "$operator_token" != adm_* ]]; then
    docker exec "$SERVER_CONTAINER" sh -c 'ls -ldn /state /state/config; ls -ln /state/config; if [ -f /state/config/secrets.yml ] && grep -Eq "^[[:space:]]+token:[[:space:]]+adm_" /state/config/secrets.yml; then echo "operator token key and prefix are present"; else echo "operator token key or prefix is missing"; fi' >&2 || true
    fail 'operator token was not generated in secrets.yml'
  fi
  primary_token=$(curl -q -fsS --max-time 10 -H 'Accept: application/json' -H 'Content-Type: application/json' -d '{}' "$BASE_URL/api/v1/server/preferences/tokens/primary" | jq -er '.data.owner_token') || fail 'primary owner token could not be issued for auth checks'
  response=$(curl -q -fsS --max-time 10 -X POST -H "Authorization: Bearer $primary_token" -H 'Accept: application/json' -H 'Content-Type: application/json' -d '{"name":"integration-linked"}' "$BASE_URL/api/v1/server/preferences/tokens") || fail 'linked owner token could not be issued for auth checks'
  linked_token=$(printf '%s' "$response" | jq -er '.data.token') || fail 'linked owner token response was invalid'
  API_TOKEN=$linked_token
  export API_TOKEN

  status=$(curl -q -sS --max-time 10 -o /dev/null -w '%{http_code}' "$BASE_URL$route") || fail "$route request failed without credentials"
  [[ "$status" == 401 ]] || fail "$route without credentials returned HTTP $status, expected 401"
  status=$(curl -q -sS --max-time 10 -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer invalid-token' "$BASE_URL$route") || fail "$route request failed with an invalid token"
  [[ "$status" == 401 ]] || fail "$route with invalid token returned HTTP $status, expected 401"
  for token in "$primary_token" "$linked_token"; do
    status=$(curl -q -sS --max-time 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" "$BASE_URL$route") || fail "$route request failed with an owner token"
    [[ "$status" == 403 ]] || fail "$route with owner token returned HTTP $status, expected 403"
  done
  status=$(curl -q -sS --max-time 10 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $operator_token" "$BASE_URL$route") || fail "$route request failed with the operator token"
  [[ "$status" == 200 ]] || fail "$route with operator token returned HTTP $status, expected 200"
  status=$(curl -q -sS --max-time 10 -o /dev/null -w '%{http_code}' --get --data-urlencode "token=$operator_token" "$BASE_URL$route") || fail "$route query-token request failed"
  [[ "$status" == 401 ]] || fail "$route with query token returned HTTP $status, expected 401"
  printf 'PASS: operator-token checks on %s (HTTP statuses only)\n' "$route"
}

run_overlay_smoke_tests() {
  local response status hostname
  response=$(curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/server/healthz") || fail 'overlay health request failed'
  [[ "$(printf '%s' "$response" | jq -r '.features.tor.enabled')" == true ]] || fail 'Tor was not enabled when its binary was available'
  [[ "$(printf '%s' "$response" | jq -r '.features.i2p.enabled')" == true ]] || fail 'I2P was not enabled by the application-container default'
  for entry in 'tor:300' 'i2p:600'; do
    local feature=${entry%%:*} wait_seconds=${entry#*:} deadline=$((SECONDS + ${entry#*:}))
    while ((SECONDS < deadline)); do
      response=$(curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/server/healthz") || fail "${feature} health request failed"
      status=$(printf '%s' "$response" | jq -r ".features.${feature}.status")
      [[ "$status" == healthy ]] && break
      sleep 1
    done
    if printf '%s' "$response" | grep -Eq '/(etc|var|home|config|data)/'; then
      fail "${feature} health response exposes a filesystem path"
    fi
    if [[ "$status" == healthy ]]; then
      hostname=$(printf '%s' "$response" | jq -r ".features.${feature}.hostname")
      if [[ "$feature" == tor ]]; then
        [[ "$hostname" =~ ^[a-z2-7]{56}\.onion$ ]] || fail 'Tor did not publish a v3 onion hostname'
      else
        [[ "$hostname" =~ ^[a-z2-7]{52}\.b32\.i2p$ ]] || fail 'I2P did not publish a b32 hostname'
      fi
      [[ "$(printf '%s' "$response" | jq -r ".checks.${feature}")" == ok ]] || fail "${feature} health check did not become ok"
    elif [[ "${REQUIRE_OVERLAY:-0}" == 1 ]]; then
      fail "${feature} did not become healthy within ${wait_seconds}s"
    else
      [[ "$status" == starting || "$status" == unavailable ]] || fail "${feature} returned invalid status '$status'"
      printf 'SKIP: %s did not bootstrap within %ss; outbound network may be unavailable\n' "$feature" "$wait_seconds" >&2
    fi
  done
}

assert_status() {
  local expected=$1 path=$2 actual
  actual=$(curl -q -sS -o "$TEST_DIR/response" -w '%{http_code}' "$BASE_URL$path") || true
  [[ "$actual" == "$expected" ]] || fail "$path returned HTTP $actual, expected $expected"
}

run_api_smoke_tests() {
  require_command curl
  local response
  response=$(curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/random") || fail 'random quote JSON endpoint failed'
  printf '%s' "$response" | jq -e '.data.anime and .data.quote and .data.character' >/dev/null || fail 'random quote response is missing required fields'
  response=$(curl -q -fsS -H 'Accept: text/plain' "$BASE_URL/api/v1/random") || fail 'random quote text negotiation failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'random quote text negotiation returned empty content'
  response=$(curl -q -fsS "$BASE_URL/api/v1/random.txt") || fail 'random quote .txt endpoint failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'random quote .txt endpoint returned empty content'
  curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/quotes" | jq -e '.data | type == "array" and length > 0' >/dev/null || fail 'quote collection JSON endpoint failed'
  response=$(curl -q -fsS -H 'Accept: text/plain' "$BASE_URL/api/v1/quotes") || fail 'quote collection text negotiation failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'quote collection text negotiation returned empty content'
  response=$(curl -q -fsS "$BASE_URL/api/v1/quotes.txt") || fail 'quote collection .txt endpoint failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'quote collection .txt endpoint returned empty content'
  response=$(curl -q -fsS "$BASE_URL/robots.txt") || fail 'robots.txt request failed'
  [[ "$response" == *'User-agent'* ]] || fail 'robots.txt is invalid'
  response=$(curl -q -fsS "$BASE_URL/.well-known/security.txt") || fail 'security.txt request failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'security.txt is empty'
  curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/server/healthz" | jq -e '(.status == "healthy") or (.status == "degraded")' >/dev/null || fail 'health JSON endpoint failed'
  response=$(curl -q -fsS "$BASE_URL/api/v1/server/healthz.txt") || fail 'health text endpoint request failed'
  [[ "$response" == *'status: healthy'* || "$response" == *'status: degraded'* ]] || fail 'health text endpoint failed'
  curl -q -fsS -H 'Accept: application/json' "$BASE_URL/api/v1/stats" | jq -e . >/dev/null || fail 'stats JSON endpoint failed'
  response=$(curl -q -fsS "$BASE_URL/api/v1/stats.txt") || fail 'stats text endpoint request failed'
  [[ "$response" =~ [^[:space:]] ]] || fail 'stats text endpoint returned empty content'
  local html plain
  html=$(curl -q -fsS -H 'Accept: text/html' "$BASE_URL/") || fail 'home HTML request failed'
  [[ "$html" == *'<!DOCTYPE html'* ]] || fail 'home page did not return server-rendered HTML'
  plain=$(curl -q -fsS -H 'Accept: text/plain' "$BASE_URL/") || fail 'home text request failed'
  [[ "$plain" != *'<html'* ]] || fail 'home text negotiation returned HTML'
  printf 'PASS: API, text, health, and frontend smoke tests\n'
}
