# Meown roadmap

What has been built, why, and what is left.

## M2.5 Guardrails (done 2026-12-18)
- [x] Bundle size check in `make web` (budget: 250 KB gzipped)
- [x] One `make check` that runs everything on a throwaway server and database
- [x] Leptos `erase_components`: bundle 240 → 225 KB gzipped

## M3 Attachments (done 2026-12-18)
- [x] Storage interface with a local-disk backend now (Tigris via S3 API at deploy; decided 2026-12-18)
- [x] Upload with progress, drag-and-drop and paste; images show inline with a size-capped preview
- [x] Access checked per conversation; 25 MB limit; avatars use the same path
- [x] Signed, expiring download links (same model as presigned S3 URLs); server-made thumbnails, EXIF-rotated
- [x] Profile dialog: photo and display name, updated live for everyone
- Follow-ups: desktop app should open downloads in the system browser (M8); uploads are read into memory (fine at 25 MB)

## M4 Messages that feel complete (done 2026-12-18)
- [x] Edit (↑ edits your last message), delete (owners moderate channels), quick emoji reactions, replies (quote, not threads)
- [x] Typing indicator and online presence
- [x] Read state synced across devices (unread clears everywhere, survives reload)
- [x] Search with Postgres full-text (prefix words), scoped to what you can see; jump to the result
- [x] After a reconnect, the latest page is re-synced so missed edits and deletes show up
- Follow-ups: full emoji picker; edits/deletes older than the latest page aren't re-synced after a reconnect

## M5 Speed pass (done 2026-12-18)
- [x] Long lists: off-screen rows use `content-visibility: auto` (browser-native virtualization, no JS);
  a live message lands in ~15 ms with 1200 rows mounted
- [x] Local cache: last chats and 50 messages each in localStorage; reload shows the last chat in ~30 ms,
  even offline, then syncs; cleared on sign-out
- [x] Bundle: 292 → 274 KB gzipped by parsing events without serde's tagged-enum buffering and a
  non-generic HTTP path; the cache spent 9 KB of that back (283 KB, budget 285 KB)
- Option for deployment: a nightly `-Zbuild-std` + `panic=immediate-abort` release build measured
  ~10% smaller (WASM 266 → 240 KB). Costs: nightly toolchain in CI, and release panics lose their messages.
- Not done: lazy-loading dialogs (Trunk has no code splitting for Leptos yet)

## M6 API for agents + CLI (done 2026-12-18)
- [x] Scoped API tokens (`read` = GET only, `write` = the rest); tokens can't mint tokens; last-used tracking
- [x] OpenAPI 3.1 at /api/v1/openapi.json, generated from the route table and Go types; a test checks
  every route is described and every schema reference resolves
- [x] Go CLI (`meown`, `make cli`) with `-json`: login (password or token), ls, read, send (files, stdin,
  replies), tail, search, token list/create/revoke; tested end to end against the real API
- Follow-ups: token management in the web UI; CLI commands for workspaces and invites

## M7 Bots + MCP (done 2026-12-18)
- [x] Bot accounts owned by a workspace (role `bot`: sees only channels it's added to; DMs only the
  workspace's people; can't log in with a password); token and webhook secret shown once, resettable
- [x] Outgoing webhooks: `message.created` for the bot's conversations, HMAC-signed, retried, never
  for bot-authored messages (no loops); private addresses blocked unless MEOWN_WEBHOOK_ALLOW_PRIVATE=1,
  checked at dial time
- [x] Slash commands: registered per bot, `/` picker in the composer (Tab completes), synchronous
  reply posted as the bot, errors shown by the composer; BOT tag on messages and member lists
- [x] `meown mcp`: MCP server on stdio with whoami/list_conversations/read_messages/send_message/
  search_messages, using the CLI login or MEOWN_TOKEN; `meown bot` commands
- Web bundle budget 285 → 290 KB (slash commands + bot tags: 6 KB)
- Follow-ups: bot management UI in the web app (CLI/API only for now); webhook events for edits,
  deletes and reactions; ephemeral (only-you) command replies

## M8 Desktop polish (done 2026-12-18)
- [x] Tray icon with an unread dot and count tooltip (+ launcher badge where supported); close keeps
  running in the tray when there is one; tray menu Open/Quit; Ctrl+Q quits. The tray library is
  probed first so a desktop without it still runs (closing then quits)
- [x] Native notifications (the notification plugin backs the web Notification API the UI already uses)
- [x] `meown://invite/<code>` deep links, single instance (a second launch hands its link over)
- [x] Links and downloads open in the system browser
- [x] Desktop glue as an injected script (no web bundle cost), tested in e2e/desktop.mjs; shell unit tests
- [x] Linux .deb (3 MB) and AppImage (85 MB) build with `make desktop` (Mac/Windows signing deferred to infra)
- [x] Clicking a notification opens its conversation, on the web too (2026-12-24)
- Follow-ups: "Open in desktop app" on web invite pages

## D1 Deployment (done 2026-12-23)
- [x] Server settings: Tigris/S3 file storage, signup modes, sign-in rate limits, `/readyz`,
  `meown-server adduser`
- [x] Nix packages for the server, CLI and web client; NixOS module with systemd sandboxing
- [x] A VM test of a whole server (`nix/vm-test.nix`); hosted Postgres option
- [x] CI: tests, desktop shell, browser tests, Nix builds and VM test
- Follow-ups: an OCI image; release builds of the desktop app

## Out of scope for now
- Voice/video, threads, E2E encryption
