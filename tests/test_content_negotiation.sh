#!/usr/bin/env bash
# @@License : WTFPL

set -Eeuo pipefail
# shellcheck source=tests/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

require_command curl
require_command jq
build_test_binaries
start_test_server

check_response() {
  local route=$1 accept=$2 expected_type=$3 kind=$4 status content_type
  status=$(curl -q -sS -L -D "$TEST_DIR/headers" -o "$TEST_DIR/response" -w '%{http_code}' \
    -H "Accept: $accept" "$BASE_URL$route") || fail "request failed: $route (Accept: $accept)"
  [[ "$status" == 200 ]] || fail "$route returned HTTP $status for Accept: $accept"
  content_type=$(sed -n 's/^[Cc]ontent-[Tt]ype: *//p' "$TEST_DIR/headers" | tail -n 1 | tr -d '\r')
  [[ "$content_type" == "$expected_type"* ]] || fail "$route returned Content-Type '$content_type' for Accept: $accept"
  case "$kind" in
    html)
      grep -qi '<!doctype html' "$TEST_DIR/response" || fail "$route did not render HTML"
      ;;
    plain)
      if grep -Eqi '<html|<!doctype' "$TEST_DIR/response"; then
        fail "$route returned HTML for Accept: text/plain"
      fi
      [[ -s "$TEST_DIR/response" ]] || fail "$route returned an empty text response"
      ;;
    json)
      jq -e . "$TEST_DIR/response" >/dev/null || fail "$route returned invalid JSON"
      ;;
  esac
}

check_fixed_route() {
  local route=$1 expected_type=$2 status content_type
  status=$(curl -q -sS -D "$TEST_DIR/headers" -o "$TEST_DIR/response" -w '%{http_code}' "$BASE_URL$route") || fail "request failed: $route"
  [[ "$status" == 200 ]] || fail "$route returned HTTP $status"
  content_type=$(sed -n 's/^[Cc]ontent-[Tt]ype: *//p' "$TEST_DIR/headers" | tail -n 1 | tr -d '\r')
  [[ "$content_type" == "$expected_type"* ]] || fail "$route returned Content-Type '$content_type', expected $expected_type"
  [[ -s "$TEST_DIR/response" ]] || fail "$route returned an empty response"
}

frontend_routes=(
  "/"
  "/quotes"
  "/server"
  "/server/about"
  "/server/help"
  "/server/help/mcp"
  "/server/healthz"
  "/server/preferences"
  "/server/preferences/tokens"
  "/server/preferences/sync"
  "/server/security"
  "/server/security/policy"
  "/server/security/thanks"
  "/server/contact"
  "/server/privacy"
  "/server/terms"
  "/server/dpo"
  "/server/docs/swagger"
  "/server/docs/graphql"
)

for route in "${frontend_routes[@]}"; do
  check_response "$route" 'text/html' 'text/html' html
  check_response "$route" 'text/plain' 'text/plain' plain
done

# State-changing, credential-gated, and binary routes are not content-negotiation
# cases; the public autodiscover metadata route is included below.
api_routes=(
  "/api"
  "/api/v1"
  "/api/autodiscover"
  "/api/healthz"
  "/api/swagger"
  "/api/graphql?query=%7BrandomQuote%7Bquote%7D%7D"
  "/api/v1/random"
  "/api/v1/quotes"
  "/api/v1/stats"
  "/api/v1/server/healthz"
  "/api/v1/server/preferences"
  "/api/v1/server/preferences/sync"
  "/api/v1/server/about"
  "/api/v1/server/help"
  "/api/v1/server/help/mcp"
  "/api/v1/server/privacy"
  "/api/v1/server/terms"
  "/api/v1/server/dpo"
  "/api/v1/server/security"
  "/api/v1/server/security/policy"
  "/api/v1/server/security/thanks"
  "/api/v1/server/contact"
  "/api/v1/server/swagger"
  "/api/v1/server/graphql?query=%7BrandomQuote%7Bquote%7D%7D"
)

for route in "${api_routes[@]}"; do
  check_response "$route" 'application/json' 'application/json' json
  check_response "$route" 'text/plain' 'text/plain' plain
done

fixed_routes=(
  "/robots.txt|text/plain"
  "/.well-known/security.txt|text/plain"
  "/.well-known/llms.txt|text/plain"
  "/llms.txt|text/plain"
  "/sitemap.xml|application/xml"
  "/feed.xml|application/atom+xml"
  "/rss.xml|application/rss+xml"
  "/manifest.json|application/manifest+json"
  "/sw.js|application/javascript"
  "/locales/en.json|application/json"
  "/api/v1/random.txt|text/plain"
  "/api/v1/quotes.txt|text/plain"
  "/api/v1/server/healthz.txt|text/plain"
  "/api/v1/stats.txt|text/plain"
)

for entry in "${fixed_routes[@]}"; do
  check_fixed_route "${entry%%|*}" "${entry#*|}"
done

printf 'PASS: public page and API content negotiation\n'
