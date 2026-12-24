# Meown — High-Level Plan

## Goal
A fast, simple chat app: DMs with friends, invite business partners, channels, custom bots. One backend; web, desktop and CLI clients; an API that AI agents can use easily.

## Principles
- Speed first: every interaction should feel instant
- Simple by default: add complexity only when it clearly improves the user experience
- One API for everyone: web, desktop, CLI, bots and AI agents all use the same public API

## Core features (v1)
- Accounts: sign up, log in, profile
- Direct messages and group DMs with friends
- Workspaces with invite links (for business partners) and roles (owner, member, guest)
- Channels inside workspaces: public/private, text messages, file attachments
- Custom bots: bot accounts with API tokens, outgoing webhooks, slash commands

## Tech stack (recommended)
- Server: Go, a single binary with a REST API and a WebSocket gateway for real-time events
- Database: Postgres (users, workspaces, channels, messages, bots)
- Real-time fan-out: in-process at first, Postgres LISTEN/NOTIFY when we run more than one instance
- Storage: S3-compatible object storage (e.g. Tigris) for attachments and avatars, via presigned URLs
- Web client: Rust + Leptos (WASM), so the UI is written once in Rust (decided, see below)
- Desktop: Tauri (Rust) wrapping the same Leptos UI, adds notifications and tray
  - Fallback: Electron, if Tauri's system webviews (especially on Linux) cause real problems. The UI is a plain web build, so switching is cheap
- CLI: Go, sharing the API client with the server repo

## Performance and snappy UI
- Optimistic updates: messages appear the moment you hit send
- Local cache of recent messages (IndexedDB on web, SQLite on desktop) so the app opens instantly
- Virtualized message lists, so long channels stay smooth
- Cursor-based pagination and indexed queries, aiming for p95 API latency under 50 ms
- Small WASM bundle, no heavy UI framework, keyboard shortcuts for everything
- Clean, minimal visual design with fast, subtle transitions

## Why Rust for the UI
- Decision: Rust (Leptos) over TypeScript, because speed and low resource use matter most
- Fine-grained reactivity with no virtual DOM: only what changed is updated
- Low memory and CPU use, so it stays quick on modest laptops and with many chats open
- One UI codebase shared by web and desktop (Tauri)
- Caveats we accept, and how we handle them:
  - First download of the WASM file: keep it small (wasm-opt, size budget in CI), cache it with a service worker so later loads are instant
  - Smaller ecosystem: build our own small set of components instead of a big UI library
  - Some browser APIs need JS glue: keep it in a few thin wrappers

## API for AI agents
- OpenAPI spec generated from the server, the source of truth for every client
- Predictable REST resources, consistent JSON errors, idempotency keys on writes
- Scoped API tokens for bots and agents
- An MCP server exposing chat actions (read channels, post messages, search) as tools
- Event stream over WebSocket, plus webhooks for agents that can't hold a connection

## CLI
- `meown login`, `meown send #channel "msg"`, `meown tail #channel`, `meown bot create`
- Output as JSON with `--json`, so scripts and agents can parse it

## Infra
- Docker Compose for local dev (API, Postgres, MinIO for storage)
- Deploy: one container for the API, managed Postgres, managed object storage
- CI: GitHub Actions to lint, test, build the server image, CLI binaries and desktop installers

## Repo layout
- /server (Go), /cli (Go), /web (Leptos), /desktop (Tauri), /docs

## Milestones
1. Auth + DMs over WebSocket, web client with optimistic UI (done 2026-12-16; list virtualization and local message cache still to do)
2. Workspaces, invites, channels (done 2026-12-18)
3. Attachments + storage
4. API tokens, OpenAPI spec, CLI
5. Bots (webhooks, slash commands) + MCP server
6. Desktop app packaging

## Open questions
- Voice/video: out of scope for v1?
