# CRN Makefile. Targets are thin wrappers around the canonical commands so the
# README stays short. Override DATABASE_URL etc. via env or a .env you source.

# Default local DSN matching docker-compose.yml (host port 5433 -> container 5432).
DATABASE_URL ?= postgres://crn:crn_dev_password@localhost:5433/crn?sslmode=disable
MIGRATIONS_DIR ?= migrations
# Port the backend listens on (matches CRN_LISTEN_ADDR's default :8080).
PORT ?= 8080

.PHONY: help build run stop restart agent-install agent-stop dashboard-install deploy vet tidy test migrate migrate-baseline db-up db-down fmt frontend-dev

help: ## Show this help.
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

build: ## Compile the Go backend to ./bin/crn-server.
	go build -o bin/crn-server ./cmd/server

run: ## Run the Go backend from source (auto-loads .env). Fast for dev; `go run` does NOT stamp the git revision (/healthz shows revision=unknown). Use `run-bin`/`restart` for a stamped build.
	@if [ -f .env ]; then set -a; . ./.env; set +a; else \
		echo "warning: no .env found — run: cp .env.example .env"; fi; \
	go run ./cmd/server

run-bin: build ## Run the compiled binary (auto-loads .env). `go build` stamps the git revision so boot log + /healthz report the real commit.
	@if [ -f .env ]; then set -a; . ./.env; set +a; else \
		echo "warning: no .env found — run: cp .env.example .env"; fi; \
	./bin/crn-server

stop: ## Stop the running backend (kills whatever listens on :$(PORT)).
	@if launchctl print gui/$$(id -u)/com.fitt.crn-server >/dev/null 2>&1; then \
		echo "CRN runs under launchd, which would start it again: use make agent-stop or make deploy"; exit 1; fi
	@pid=$$(lsof -nP -tiTCP:$(PORT) -sTCP:LISTEN 2>/dev/null); \
	if [ -n "$$pid" ]; then kill $$pid 2>/dev/null; sleep 1; \
		pid=$$(lsof -nP -tiTCP:$(PORT) -sTCP:LISTEN 2>/dev/null); \
		[ -n "$$pid" ] && kill -9 $$pid 2>/dev/null; echo "stopped :$(PORT)"; \
	else echo "nothing listening on :$(PORT)"; fi

restart: ## Stop any running backend, then rebuild + run a fresh binary (stamps git revision; picks up .env).
	@$(MAKE) stop
	@$(MAKE) run-bin

agent-install: build ## (build machine, at its screen) Hand CRN to launchd: it starts at login and again after a crash.
	@zsh deploy/macmini/install-agent.sh

agent-stop: ## (build machine) Stop CRN under launchd until the next login or agent-install.
	@launchctl bootout gui/$$(id -u)/com.fitt.crn-server && echo "stopped com.fitt.crn-server"

deploy: ## (build machine, ssh is fine) Pull dev, rebuild and restart CRN under launchd; refuses while a build runs.
	@zsh deploy/macmini/deploy.sh

vet: ## go vet the whole module.
	go vet ./...

tidy: ## Sync go.mod/go.sum.
	go mod tidy

test: ## Run Go tests (none yet — TODO).
	go test ./...

fmt: ## gofmt the tree.
	gofmt -l -w .

db-up: ## Start Postgres + Mongo via docker compose.
	docker compose up -d

db-down: ## Stop and remove the dev datastores (keeps volumes).
	docker compose down

migrate: ## Apply un-applied migrations/*.sql in order (tracked in schema_migrations).
	# The initdb mounts only run on a fresh volume, and old migrations are not
	# idempotent, so a plain "apply all" re-run errors. This tracks applied
	# versions in schema_migrations and applies only the ones not yet recorded.
	# NOTE: on a pre-existing DB, run `make migrate-baseline BASELINE_UPTO=<last
	# applied version, e.g. 0007>` ONCE first so already-applied migrations are
	# recorded and NEW ones (e.g. 0008) still get applied by this target.
	@docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U crn -d crn -qc \
		"CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());"
	@for f in $$(ls $(MIGRATIONS_DIR)/*.sql | sort); do \
		v=$$(basename $$f .sql); \
		if [ "$$(docker compose exec -T postgres psql -tAqc "SELECT 1 FROM schema_migrations WHERE version='$$v'" -U crn -d crn)" = "1" ]; then \
			echo "skip   $$v"; continue; fi; \
		echo "apply  $$v"; \
		docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U crn -d crn < $$f || exit 1; \
		docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U crn -d crn -qc "INSERT INTO schema_migrations(version) VALUES ('$$v');"; \
	done

BASELINE_UPTO ?=

migrate-baseline: ## Record migrations <= BASELINE_UPTO as applied WITHOUT running them (adopt existing DB). Usage: make migrate-baseline BASELINE_UPTO=0007
	@if [ -z "$(BASELINE_UPTO)" ]; then \
		echo "error: set BASELINE_UPTO to the last version already applied, e.g. make migrate-baseline BASELINE_UPTO=0007"; exit 1; fi
	@docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U crn -d crn -qc \
		"CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());"
	@for f in $$(ls $(MIGRATIONS_DIR)/*.sql | sort); do \
		v=$$(basename $$f .sql); \
		n=$${v%%_*}; \
		if [ "$$n" \> "$(BASELINE_UPTO)" ]; then echo "leave    $$v (> $(BASELINE_UPTO))"; continue; fi; \
		docker compose exec -T postgres psql -v ON_ERROR_STOP=1 -U crn -d crn -qc "INSERT INTO schema_migrations(version) VALUES ('$$v') ON CONFLICT DO NOTHING;"; \
		echo "baseline $$v"; \
	done

dashboard-install: ## (build machine) Build the dashboard and hand it to launchd: next start on :3000, at login and after a crash.
	@zsh deploy/macmini/install-dashboard.sh

frontend-dev: ## Run the Next.js dashboard dev server (development only; the build machine runs dashboard-install).
	cd frontend && npm install && npm run dev
