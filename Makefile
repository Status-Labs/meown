# Dev commands. Uses podman if present, else docker.
export PATH := $(PATH):/usr/local/go/bin:$(HOME)/.cargo/bin
CONTAINER := $(shell command -v podman || command -v docker)
DB_URL ?= postgres://meown:meown@localhost:55440/meown?sslmode=disable

.PHONY: db db-stop server web web-watch dev test e2e check size cli bot desktop-dev desktop nix-check agent-images agent-runner agent-test agent-e2e

db: ## Start Postgres on localhost:55440
	$(CONTAINER) start meown-db 2>/dev/null || $(CONTAINER) run -d --name meown-db \
		-e POSTGRES_USER=meown -e POSTGRES_PASSWORD=meown -e POSTGRES_DB=meown \
		-p 127.0.0.1:55440:5432 docker.io/library/postgres:17-alpine

db-stop:
	$(CONTAINER) stop meown-db

web: ## Release build of the web client, with precompressed assets
	cd web && trunk build --release
	gzip -kf9 web/dist/*.wasm web/dist/*.js web/dist/*.css
	@scripts/size.sh

size: ## Show the web client's gzipped size against its budget
	@scripts/size.sh

web-watch: ## Rebuild the web client on change
	cd web && trunk watch

server: ## Run the API, serving the built web client
	cd server && MEOWN_DATABASE_URL='$(DB_URL)' MEOWN_WEB_DIR=../web/dist MEOWN_WEBHOOK_ALLOW_PRIVATE=1 MEOWN_AUTH_PER_MINUTE=1000 go run ./cmd/meown-server

dev: db web server

cli: ## Build the command-line client into bin/meown
	cd server && go build -o ../bin/meown ./cmd/meown

bot: ## Start a demo bot fresh: make bot BOT=echo WS=werk CH="general random" (bots in bots/)
	@scripts/bot.sh "$(BOT)" "$(WS)" $(CH)

test:
	cd server && go vet ./... && MEOWN_TEST_DATABASE_URL='$(DB_URL)' go test ./...

e2e: ## Browser tests against a running server (uses Chrome); MEOWN_URL to point elsewhere
	cd e2e && npm install --silent && node run.mjs

check: ## Everything that must pass before a merge, on a throwaway server and database
	@scripts/check.sh

desktop-dev: web ## Run the desktop app (connects to http://127.0.0.1:8080 by default)
	cd desktop && cargo tauri dev

desktop: web ## Build desktop installers (.deb, .AppImage) into desktop/target/release/bundle
	cd desktop && cargo tauri build

agent-images: ## Build the AI agents' container images
	for a in opencode claude codex; do podman build --target $$a -t localhost/meown-agent-$$a -f agents/images/Containerfile agents || exit 1; done

agent-runner: ## Build the AI agent runner into bin/meown-runner
	cd agents && go build -o ../bin/meown-runner ./cmd/meown-runner

agent-test: ## Run the real agents in gVisor containers against a fake model; needs podman and agent-images
	runtime=$$(scripts/agent-gvisor.sh) && cd agents && MEOWN_AGENT_TEST=1 MEOWN_AGENT_RUNTIME=$$runtime go test -count=1 -parallel 3 -timeout 5m ./internal/runner

agent-e2e: db ## Real agents answering in a throwaway Meown server, with a fake model; needs agent-images
	scripts/agent-e2e.sh

nix-check: ## Nix builds and a VM test of a whole Meown server (needs KVM)
	nix flake check

