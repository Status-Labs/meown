#!/usr/bin/env bash
# Prints the gzipped size of the web client and fails if it is over budget.
set -euo pipefail
# 250 at M2; M3-M4 features took it to 292; M5 cut 19 KB and spent 9 KB on the
# instant-start cache; M7 slash commands and bot badges added 6 KB; the invite sign-up flow and notification clicks 3 KB;
# the AI agents dialog 18 KB; @name suggestions 4 KB; phone fixes under 1 KB; links and
# their previews 4 KB; past members and removed agents 4 KB;
# connected apps 6 KB; projects and tasks 53 KB;
# watching and stopping agents 15 KB; OpenKnow 8 KB. A nightly
# build-std release build is ~10% smaller (docs/ROADMAP.md, M5).
budget_kb=${WEB_BUDGET_KB:-408}
cd "$(dirname "$0")/../web/dist"
total=0
for f in *.wasm.gz *.js.gz *.css.gz; do
  b=$(stat -c %s "$f"); total=$((total + b))
  printf '  %-40s %6d KB\n' "${f%.gz}" $((b / 1024))
done
kb=$((total / 1024))
if (( kb > budget_kb )); then
  echo "web client is ${kb} KB gzipped, over the ${budget_kb} KB budget (WEB_BUDGET_KB)" >&2
  exit 1
fi
echo "web client: ${kb} KB gzipped (budget ${budget_kb} KB)"
