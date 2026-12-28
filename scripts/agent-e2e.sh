#!/usr/bin/env bash
# Starts a throwaway Meown server, an agent runner and a fake model provider, then has real
# agents work for a user (scripts/agent-e2e.mjs). Needs `make db` and `make agent-images`.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin"
runtime=$(scripts/agent-gvisor.sh)
tmp=$(mktemp -d)
port=${CHECK_PORT:-8092}
pids=()
cleanup() {
  status=$?
  for ((i = ${#pids[@]} - 1; i >= 0; i--)); do # the runner first, while it can still reach the server
    kill "${pids[i]}" 2>/dev/null && wait "${pids[i]}" || true
  done
  [[ $status -eq 0 ]] || tail -n 30 "$tmp"/*.log
  echo "logs and files: $tmp"
}
trap cleanup EXIT
(cd server && go build -o "$tmp/meown-server" ./cmd/meown-server)
(cd agents && go build -o "$tmp" ./cmd/meown-runner ./cmd/fake-model)
podman exec meown-db psql -q -U meown -d meown \
  -c 'DROP DATABASE IF EXISTS meown_agent_check WITH (FORCE)' -c 'CREATE DATABASE meown_agent_check' >/dev/null
export MEOWN_RUNNER_TOKEN=local-check-runner-token-0123456789
MEOWN_DATABASE_URL="postgres://meown:meown@localhost:55440/meown_agent_check?sslmode=disable" MEOWN_ADDR="127.0.0.1:$port" \
  MEOWN_DATA_DIR="$tmp/data" MEOWN_AUTH_PER_MINUTE=1000 MEOWN_WEBHOOK_ALLOW_PRIVATE=1 "$tmp/meown-server" >"$tmp/server.log" 2>&1 &
pids+=($!)
"$tmp/fake-model" -key fake-key-0123456789 >"$tmp/model.log" 2>&1 &
pids+=($!)
for _ in $(seq 50); do curl -sf "http://127.0.0.1:$port/healthz" >/dev/null && break; sleep 0.1; done
MEOWN_URL="http://127.0.0.1:$port" "$tmp/meown-runner" serve -dir "$tmp/tasks" -runtime "$runtime" -max 4 \
  -base-url http://127.0.0.1:8898 >"$tmp/runner.log" 2>&1 &
pids+=($!)
MEOWN_URL="http://127.0.0.1:$port" timeout 240 node scripts/agent-e2e.mjs
