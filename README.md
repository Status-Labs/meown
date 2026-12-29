# Meown

Fast, simple, self-hosted chat: DMs, workspaces and channels, custom bots, and an API made for
scripts and AI agents. Web, desktop (Linux) and command-line clients.

Meown is young: expect rough edges and breaking changes. See the [plan](docs/PLAN.md) and
[roadmap](docs/ROADMAP.md).

## Layout
- `server/`: Go API (REST + WebSocket events), Postgres
- `web/`: Rust + Leptos web client (WASM), built with Trunk
- `desktop/`: Tauri 2 shell around the same web UI (native notifications, remembers window size)
- `bots/`: demo bots in plain Python, started with `make bot`
- `agents/`: runs AI agents in containers (prototype; see `agents/README.md`)
- `site/`: the public website, https://meown.io (plain HTML; `nix build .#meown-site`)
- `nix/`, `flake.nix`: Nix packages, a NixOS module for the server and web client, and its VM test

## Run locally
Needs Go, Rust with the `wasm32-unknown-unknown` target, `trunk` (`cargo install trunk --locked`), and podman or docker.

```sh
make db       # Postgres on localhost:55440
make web      # release build of the web client
make server   # API + web app on http://localhost:8080
```
Use `make web-watch` in a second terminal to rebuild the UI as you edit.

The UI is dark unless you pick Light under Profile. Its colors, fonts and corners are the tokens at
the top of `web/style.css`, shared with the other Status Labs apps; use those, never raw values.

Server settings (environment): `MEOWN_DATABASE_URL`, `MEOWN_ADDR` (`:8080`), `MEOWN_WEB_DIR`,
`MEOWN_DATA_DIR` (`data`: uploaded files, and the secret that signs download links unless
`MEOWN_SECRET` is set; keep both across restarts), `MEOWN_WEBHOOK_ALLOW_PRIVATE=1` (let bot
webhooks reach localhost and private networks; `make server` sets it, leave it off on a public server).

### Desktop app
Needs the Tauri CLI (`cargo install tauri-cli --version '^2' --locked`) and, on Linux:
```sh
sudo apt install -y libwebkit2gtk-4.1-dev libsoup-3.0-dev libgtk-3-dev librsvg2-dev libayatana-appindicator3-dev build-essential pkg-config
```
With the server running (`make server`):
```sh
make desktop-dev   # run the app; the sign-in screen has a Server field (default http://127.0.0.1:8080)
make desktop       # build .deb and .AppImage into desktop/target/release/bundle/
```
The desktop app is the web UI plus a small shell (`desktop/src`):
- **Tray icon** with a red dot and tooltip count when there are unread messages (and a launcher
  badge where the desktop supports one). Closing the window keeps Meown in the tray so
  notifications keep coming; quit from the tray menu or with Ctrl+Q. Without a system tray,
  closing quits.
- **Native notifications** through the standard web Notification API.
- **Invite links**: `meown://invite/<code>` opens the app (or the running one) at the join screen.
  The .deb registers the scheme; an AppImage registers itself when first run.
- **One instance**: launching again focuses the running window.
- **Links and downloads** open in the system browser.
- **Updates**: the app looks for a newer GitHub release when it starts and every 4 hours, and offers
  to install it. Updates must be signed with the key whose public half is in `desktop/tauri.conf.json`.
  The "Desktop release" workflow builds, signs and publishes them. A fork needs its own key
  (`cargo tauri signer generate`) and endpoint.

The shell's glue in the page is `desktop/src/desktop.js`, so the web bundle carries no desktop
code; `e2e/desktop.mjs` tests it against the real UI with the Tauri bridge stubbed.

## CLI
`make cli` builds `bin/meown`, a client for people, scripts and AI agents:
```sh
bin/meown login -server http://127.0.0.1:8080   # prompts for username and password
bin/meown ls                                     # conversations with unread counts
bin/meown read '#general' -n 20                  # <conv> is an id, @username or #channel
bin/meown send @bob "on my way" -file plan.pdf   # text "-" reads stdin
bin/meown tail                                   # print new messages as they arrive
bin/meown search launch plan
bin/meown token create my-agent -read-only       # an API token for a script or agent
bin/meown bot create Acme helper -webhook https://bot.example/hook -command "deploy: Ship it"
bin/meown bot add helper '#general'               # bots only see channels they're added to
bin/meown mcp                                    # MCP server on stdio (see below)
```
Every command takes `-json`. `MEOWN_SERVER` and `MEOWN_TOKEN` override the saved login
(kept in `~/.config/meown/config.json`, mode 0600).

## For AI agents
- The full API is described at `GET /api/v1/openapi.json` (OpenAPI 3.1), generated from the
  same route table and Go types the server runs, so it can't drift.
- Use an API token (`meown token create <name>`, or `POST /api/v1/tokens` with a session):
  scope `read` allows GET requests only; `write` allows everything else except managing tokens.
- Sends are idempotent with `client_id`; errors are `{"error": {"code", "message"}}` with stable codes.
- Live events: `GET /api/v1/events?token=…` (WebSocket), or `meown tail -json` for one JSON event per line.
- MCP: `meown mcp` serves tools `whoami`, `list_conversations`, `read_messages`, `send_message` and
  `search_messages` over stdio, as the saved login or `MEOWN_TOKEN`. For Claude Code:
  `claude mcp add meown -e MEOWN_SERVER=http://127.0.0.1:8080 -e MEOWN_TOKEN=mwk_… -- /path/to/bin/meown mcp`

## Bots
A workspace owner creates a bot (`meown bot create`, or `POST /api/v1/workspaces/{id}/bots`) and gets
its API token and webhook secret once. Bots are members of the workspace that, like guests, only see
channels they're added to, and can DM only the workspace's owners and members. A bot can:
- act through the API with its token, like any user (shown with a BOT tag);
- receive `message.created` events at its webhook for every message in its conversations (not
  messages from bots, so bots can't loop), retried twice on failure;
- answer slash commands: typing `/echo hi` in a conversation the bot is in POSTs
  `{"type": "command", "command": "echo", "text": "hi", "user": {…}, "conversation_id": …}` to its
  webhook and waits up to 5 s; answering `{"text": "…"}` posts that as the bot.

Webhook requests carry `X-Meown-Timestamp` and `X-Meown-Signature: v1=<hex HMAC-SHA256 of
"<timestamp>.<body>" keyed by the webhook secret>`; check both and reject old timestamps.

### Demo bots
`bots/` has small example bots in plain Python (no dependencies) and a helper, `bots/meownbot.py`.
`make bot` registers one in a workspace you own (or updates it and issues new credentials if it
already exists), adds it to channels, and runs it in the foreground:
```sh
make bot BOT=echo WS=werk CH=general            # /echo, /roll 2d6
make bot BOT=cat WS=werk CH="general random"    # reacts 🐱 to cats, answers "ping"
make bot BOT=remind WS=werk CH=general          # /remind 10m stretch
```
See `bots/README.md` for writing a new one.

## API (v1)
All JSON. Auth with `Authorization: Bearer <token>`: a session token, or an API token (`mwk_…`).
Errors: `{"error":{"code","message"}}`. The machine-readable version is `/api/v1/openapi.json`.

| Method | Path | Notes |
| --- | --- | --- |
| POST | /api/v1/auth/signup | `{username, password, display_name?}` → `{token, user}` |
| POST | /api/v1/auth/login | `{username, password}` → `{token, user}` |
| POST | /api/v1/auth/logout | |
| GET | /api/v1/me | |
| GET | /api/v1/users?q= | username prefix search |
| GET | /api/v1/conversations | newest activity first, with members, last message, `unread_count` and `last_read_id` |
| POST | /api/v1/dms | `{username}` → the DM (created if needed) |
| GET | /api/v1/conversations/{id}/messages | `?before=` / `?after=` (catch-up) / `?around=` (jump to a message), `limit` ≤ 200 |
| POST | /api/v1/conversations/{id}/messages | `{body, client_id?, attachment_ids?, reply_to_id?}`; body may be empty with attachments (≤ 10); retries with the same `client_id` are safe |
| POST | /api/v1/conversations/{id}/files?name= | raw file body, ≤ 25 MB → attachment `{id, name, content_type, size, width?, height?, url, thumb_url?}`; send it with a message within a day |
| GET | /api/v1/files/{id}/{o\|t}/{name}?exp=&sig= | signed download link from an attachment's `url` / `thumb_url`; no token needed |
| PATCH | /api/v1/messages/{id} | `{body}`; author only; sets `edited_at` |
| DELETE | /api/v1/messages/{id} | author, or the workspace owner in channels; files are deleted too |
| PUT / DELETE | /api/v1/messages/{id}/reactions/{emoji} | add / remove your reaction; messages carry `reactions: [{emoji, user_ids}]` |
| POST | /api/v1/conversations/{id}/read | `{message_id}`; read position shared by your devices |
| POST | /api/v1/conversations/{id}/typing | tell the others you're typing (send at most every 3 s) |
| GET | /api/v1/presence | `{online: [user_id]}` among people you share a conversation with |
| GET | /api/v1/search?q=&conversation_id= | messages you can read; words match by prefix; newest first, 30 max |
| GET / POST | /api/v1/tokens | API tokens (session only); `{name, scopes?}` → `{…, token}` shown once |
| DELETE | /api/v1/tokens/{id} | revoke |
| GET | /api/v1/openapi.json | this API, as OpenAPI 3.1 |
| PATCH | /api/v1/me | `{display_name}` |
| PUT / DELETE | /api/v1/me/avatar | raw image body (≤ 10 MB) → user with `avatar` key; cropped to 256 px |
| GET | /api/v1/avatars/{key} | avatar image |
| GET | /api/v1/workspaces | yours, with your `role` (owner, member, guest, bot) |
| POST | /api/v1/workspaces | `{name}`; creates `#general` |
| GET | /api/v1/workspaces/{id}/members | owners and members only |
| DELETE | /api/v1/workspaces/{id}/members/{user_id} | owner removes anyone (revokes a guest); anyone can remove themselves |
| POST | /api/v1/workspaces/{id}/channels | `{name, private}`; public channels include every non-guest member |
| POST | /api/v1/conversations/{id}/members | `{username}`; add a workspace person to a channel |
| POST | /api/v1/workspaces/{id}/invites | owner; `{role: "member"}` or `{role: "guest", channel_ids}`; valid 7 days |
| DELETE | /api/v1/workspaces/{id}/invites/{code} | revoke |
| GET | /api/v1/invites/{code} | preview |
| POST | /api/v1/invites/{code}/accept | join; links look like `/invite/{code}` |
| GET / POST | /api/v1/workspaces/{id}/bots | list; owner creates `{username, display_name?, webhook_url?, commands?}` → bot + `token` + `webhook_secret` (once) |
| PATCH / DELETE | /api/v1/bots/{id} | owner changes `{display_name?, webhook_url?, commands?}`, or removes the bot (its messages stay) |
| POST | /api/v1/bots/{id}/credentials | owner revokes the bot's tokens; new token and webhook secret |
| GET / POST | /api/v1/conversations/{id}/commands | slash commands here; run `{command, text}` → `{message}` (the bot's reply, if any) |
| GET / POST | /api/v1/workspaces/{id}/agents | AI agents: list; owner creates `{username, display_name?, agent, provider, model, api_key, instructions?, time_limit_minutes?}` |
| GET / PUT / DELETE | /api/v1/workspaces/{id}/openknow | owner connects [OpenKnow](https://github.com/Status-Labs/openknow), where agents with `openknow: true` save their sessions: `{url, token?, readers: [email], team}` |
| PUT / DELETE | /api/v1/agents/{id} | owner changes an agent (`api_key` optional), or removes it |
| GET | /api/v1/events | WebSocket, `?token=`; events `message.created`, `conversation.created`, `conversation.updated`, `workspace.joined`, `workspace.left`, `user.updated`, `agent.steps`, `message.updated`, `message.deleted`, `conversation.read`, `typing`, `presence` |

## Server settings
Environment variables for `meown-server` (the NixOS module sets these from `services.meown.*`):

| Variable | Default | Meaning |
| --- | --- | --- |
| `MEOWN_DATABASE_URL` | local dev DB | Postgres URL |
| `MEOWN_ADDR` | `:8080` | Listen address |
| `MEOWN_WEB_DIR` | none | Built web client to serve at `/` |
| `MEOWN_DATA_DIR` | `data` | Uploaded files (when not on S3) and the link-signing secret |
| `MEOWN_SECRET` | generated into the data dir | Signs file links and encrypts AI agents' API keys; keep it stable |
| `MEOWN_SIGNUP` | `open` | `open`, `invite` (needs an invite link) or `closed`; make the first account with `meown-server adduser` |
| `MEOWN_TRUST_PROXY` | off | `1` behind Caddy/nginx: client address from `X-Forwarded-For` (for rate limits) |
| `MEOWN_AUTH_PER_MINUTE` | `10` | Sign-in and sign-up attempts per address per minute |
| `MEOWN_S3_BUCKET` | none | Store files in this bucket (Tigris by default) instead of on disk |
| `MEOWN_S3_ENDPOINT`, `MEOWN_S3_REGION`, `MEOWN_S3_PREFIX`, `MEOWN_S3_PATH_STYLE` | `https://t3.storage.dev`, `auto`, none, off | Bucket details |
| `MEOWN_S3_ACCESS_KEY_ID`, `MEOWN_S3_SECRET_ACCESS_KEY` | `AWS_*` equivalents | Bucket keys |
| `MEOWN_RUNNER_TOKEN` | none | Turns on AI agents: the token their runner uses, at least 32 characters ([agents/README.md](agents/README.md)) |
| `MEOWN_WEBHOOK_ALLOW_PRIVATE` | off | Let bot webhooks and link previews reach private addresses (local dev only) |
| `MEOWN_LINK_PREVIEWS` | on | `0` keeps the server from opening links in messages to preview them |

`/healthz` answers if the process is up; `/readyz` also checks the database and reports the version.

## Deploy on NixOS
Add the flake as an input (`meown.url = "github:Status-Labs/meown"`) and import its module:
```nix
{
  imports = [ inputs.meown.nixosModules.meown ];
  services.meown = {
    enable = true;
    domain = "chat.example.com"; # served by Caddy with automatic HTTPS
  };
}
```
This runs Postgres on the same machine and keeps files in `/var/lib/meown`. Sign-up needs an
invite, so create the first account with `sudo meown-admin adduser <name>`. For hosted Postgres,
S3 storage and secrets, see the options in [nix/module.nix](nix/module.nix).

On other systems, run `meown-server` with the settings above behind a reverse proxy with HTTPS.

Files are stored by date and conversation. [docs/STORAGE.md](docs/STORAGE.md) describes the layout
and how to query it with DuckDB.

## Tests
```sh
make check  # everything before a merge: Go tests, web build + size budget, browser tests
            # (spins up its own server on :8091 and a throwaway database; needs `make db`)
make test   # Go API tests only
make e2e    # browser tests against an already running server (MEOWN_URL to point elsewhere)
make size   # gzipped web client size vs. its budget (WEB_BUDGET_KB, default 315)
make nix-check  # Nix builds and a VM test of a whole server (needs KVM)
```

## Contributing
See [CONTRIBUTING.md](CONTRIBUTING.md). Report security problems privately: [SECURITY.md](SECURITY.md).

## License
[AGPL-3.0](LICENSE). If you run a modified Meown for other people, you must offer them its source.
