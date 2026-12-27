#!/usr/bin/env bash
# Everything that must pass before a merge: Go vet and tests, the desktop shell's tests, the
# web build and its size budget, and the browser tests against a throwaway server and database.
#
#   scripts/check.sh [server] [agents] [desktop] [web]     default: all four
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin:$HOME/.cargo/bin"
container=$(command -v podman || command -v docker)
db_url=${DB_URL:-postgres://meown:meown@localhost:55440/meown?sslmode=disable}
port=${CHECK_PORT:-8091}
tmp=$(mktemp -d)
cleanup() { [[ -n ${pid:-} ]] && kill "$pid" 2>/dev/null; rm -rf "$tmp"; }
trap cleanup EXIT

check_server() {
  echo "== go vet + tests"
  (cd server && go vet ./... && MEOWN_TEST_DATABASE_URL="$db_url" go test ./...)
}

check_agents() {
  echo "== agent runner: go vet + tests" # `make agent-test` also runs the agents themselves
  (cd agents && go vet ./... && go test ./...)
}

check_desktop() {
  echo "== desktop shell tests"
  mkdir -p web/dist # the shell embeds the web build; its tests don't need one
  (cd desktop && cargo test --quiet)
}

check_web() {
  echo "== web build"
  make -s web >/dev/null
  scripts/size.sh

  echo "== browser tests"
  $container exec meown-db psql -q -U meown -d meown \
    -c 'DROP DATABASE IF EXISTS meown_check WITH (FORCE)' -c 'CREATE DATABASE meown_check' >/dev/null
  (cd server && go build -o "$tmp/meown-server" ./cmd/meown-server)
  MEOWN_DATABASE_URL="${db_url/\/meown\?/\/meown_check?}" MEOWN_ADDR="127.0.0.1:$port" \
    MEOWN_WEB_DIR=web/dist MEOWN_DATA_DIR="$tmp/data" MEOWN_WEBHOOK_ALLOW_PRIVATE=1 MEOWN_AUTH_PER_MINUTE=100000 \
    MEOWN_RUNNER_TOKEN=browser-tests-runner-token-0123456789 "$tmp/meown-server" >"$tmp/server.log" 2>&1 &
  pid=$!
  for _ in $(seq 50); do curl -sf "http://127.0.0.1:$port/healthz" >/dev/null && break; sleep 0.1; done
  (cd e2e && npm install --silent && MEOWN_URL="http://127.0.0.1:$port" node run.mjs) || { echo "server log:"; tail -20 "$tmp/server.log"; exit 1; }
}

parts=("$@")
[[ $# -gt 0 ]] || parts=(server agents desktop web)
for part in "${parts[@]}"; do
  case $part in
    server|agents|desktop|web) "check_$part" ;;
    *) echo "usage: scripts/check.sh [server] [agents] [desktop] [web]" >&2; exit 2 ;;
  esac
done
echo "== passed: ${parts[*]}"
