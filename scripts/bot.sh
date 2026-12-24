#!/usr/bin/env bash
# Start a demo bot from bots/ fresh: register it in a workspace (or update it if it already
# exists), issue new credentials, add it to channels, then run it in the foreground.
#
#   scripts/bot.sh <bot> <workspace> [channel...]     e.g. scripts/bot.sh echo werk general
#
# Uses your saved `meown login` (or MEOWN_SERVER / MEOWN_TOKEN); you must own the workspace.
# The server must allow private webhooks (MEOWN_WEBHOOK_ALLOW_PRIVATE=1, as `make server` does).
# PORT picks the port the bot listens on (default: a free one).
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin"

bots() { ls bots/*.py | xargs -n1 basename | sed 's/\.py$//' | grep -vx meownbot | tr '\n' ' '; }
if [[ $# -lt 2 || -z $1 || -z $2 ]]; then
  echo "usage: scripts/bot.sh <bot> <workspace> [channel...]"
  echo "bots: $(bots)"
  exit 2
fi
name=$1 ws=$2
shift 2
src=bots/$name.py
[[ -f $src && $name != meownbot ]] || { echo "no bot '$name' (have: $(bots))"; exit 2; }
command -v jq >/dev/null || { echo "needs jq"; exit 1; }
# Build to a temp name and rename, so starting several bots at once doesn't race.
(cd server && go build -o "../bin/.meown.$$" ./cmd/meown) && mv -f "bin/.meown.$$" bin/meown
meown() { bin/meown "$@"; }

server=$(meown whoami | sed 's/.* on //')
manifest=$(cd bots && python3 "$name.py" --manifest)
user=$(jq -r .username <<<"$manifest")
display=$(jq -r .display_name <<<"$manifest")
mapfile -t cmds < <(jq -r '.commands[] | "-command\n\(.command):\(.description)"' <<<"$manifest")
[[ ${#cmds[@]} -gt 0 ]] || cmds=(-no-commands)
port=${PORT:-$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')}
hook=http://127.0.0.1:$port

id=$(meown bot list "$ws" -json | jq -r --arg u "$user" '.bots[] | select(.username == $u) | .id')
if [[ -n $id ]]; then
  echo "Updating @$user in $ws and issuing new credentials"
  meown bot update "$id" -name "$display" -webhook "$hook" "${cmds[@]}" >/dev/null
  creds=$(meown bot reset "$id" -json)
else
  echo "Creating @$user in $ws"
  [[ ${cmds[0]} == -no-commands ]] && cmds=()
  creds=$(meown bot create "$ws" "$user" -name "$display" -webhook "$hook" "${cmds[@]}" -json)
fi
for ch in "$@"; do
  [[ $ch == \#* ]] || ch="#$ch"
  [[ $ch == */* ]] || ch="$ws/$ch"
  meown bot add "$user" "$ch"
done

MEOWN_SERVER=$server MEOWN_BOT_PORT=$port \
  MEOWN_BOT_TOKEN=$(jq -r .token <<<"$creds") MEOWN_WEBHOOK_SECRET=$(jq -r .webhook_secret <<<"$creds") \
  PYTHONPATH=bots exec python3 -u "$src"
