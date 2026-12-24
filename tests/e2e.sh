#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail
# shellcheck source=tests/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
require_command docker
E2E_TEST_ARGS=(-tags e2e -count=1)
if [[ -n "${E2E_RUN:-}" ]]; then
  E2E_TEST_ARGS+=(-run "$E2E_RUN")
fi

build_test_binaries
timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network "$TEST_NETWORK" --name "$(new_container_name)" --memory=1g --cpus=1 \
  -v "$TEST_DIR/bin:/app:ro" alpine:latest /app/anime --version
mkdir -p "$TEST_DIR/config"
cat >"$TEST_DIR/config/server.yml" <<'EOF'
server:
  tor:
    expose: true
  i2p:
    expose: true
  rate_limit:
    read:
      requests: 1000000
      window: 60
    write:
      requests: 1000000
      window: 60
    health:
      requests: 1000000
      window: 60
    strict:
      requests: 1000000
      window: 900
    auth_failures:
      requests: 1000000
      window: 900
    global_burst: 2000000
  scheduler:
    enabled: false
EOF
start_test_server

SERVER_IP=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$SERVER_CONTAINER")
[[ -n "$SERVER_IP" ]] || fail 'could not resolve test server address'
CHROME_CONTAINER=$(new_container_name)
CHROME_PORT=$((62000 + RANDOM % 3000))
docker run -d --no-healthcheck --name "$CHROME_CONTAINER" --network "$TEST_NETWORK" --memory=2g --cpus=2 \
  --add-host "anime.localhost:$SERVER_IP" \
  --publish "172.17.0.1:$CHROME_PORT:9222" --entrypoint /bin/bash chromedp/headless-shell:latest \
  -c "socat TCP4-LISTEN:9222,fork TCP4:127.0.0.1:9223 & exec /headless-shell/headless-shell --no-sandbox --use-gl=angle --use-angle=swiftshader --remote-debugging-address=0.0.0.0 --remote-debugging-port=9223 --host-resolver-rules='MAP anime.localhost $SERVER_IP'" >/dev/null
export EXTRA_CONTAINERS=$CHROME_CONTAINER
for _ in {1..30}; do
  if curl -q -fsS "http://172.17.0.1:$CHROME_PORT/json/version" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
if ! curl -q -fsS "http://172.17.0.1:$CHROME_PORT/json/version" >/dev/null; then
  docker logs "$CHROME_CONTAINER" >&2 || true
  fail 'headless Chromium did not become ready'
fi
CHROME_IP=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$CHROME_CONTAINER")
[[ -n "$SERVER_IP" && -n "$CHROME_IP" ]] || fail 'could not resolve test container network addresses'

timeout -k 30 "${DOCKER_TIMEOUT:-3600}" docker run --rm --no-healthcheck --network "$TEST_NETWORK" --name "$(new_container_name)" --add-host "anime.localhost:$SERVER_IP" --memory=4g --cpus=2 \
  -v "$PROJECT_DIR:/app:ro" \
  -v "$TEST_DIR/config:/test-config:ro" \
  -v "$GO_CACHE:/usr/local/share/go/pkg/mod" \
  -v "$GO_BUILD:/usr/local/share/go/cache" \
  -w /app -e GOFLAGS=-buildvcs=false \
  -e E2E_BASE_URL="http://$SERVER_IP:8080" -e E2E_BROWSER_URL="http://anime.localhost:8080" -e E2E_CHROME_URL="ws://$CHROME_IP:9222" -e E2E_CONFIG_DIR=/test-config \
  casjaysdev/go:latest go test "${E2E_TEST_ARGS[@]}" ./tests/e2e/...
