# Continua Makefile
# ====================
# ONE generation command: `make generate`
# CI fails on drift after running generate

# Developer tools are Go tool dependencies with one modfile each under tools/
# (tools/<name>.mod). They stay out of the app's go.mod, so `go mod download` for the
# app does not fetch them, and each tool builds with its own upstream dependency
# versions. Go builds a tool on first use and caches it. To bump one:
#   GOWORK=off go get -modfile=tools/<name>.mod -tool <package>@<version>
# -modfile does not work in workspace mode, so `go tool` runs with GOWORK=off.
# sqlc output is version-stamped: another sqlc version dirties db/gen and engine/db/gen.
# SQLC_CGO=0 (the default) makes sqlc use its WebAssembly Postgres parser: same output,
# no C compiler, and no build failure against newer macOS SDKs. CI sets SQLC_CGO=1 for
# the native parser, because the WebAssembly one crashes now and then (#542).
# The CI lint job pins the same golangci-lint version in .github/workflows/ci.yml, and
# contracts/package.json runs oapi-codegen from tools/oapi-codegen.mod.
GO_TOOL = GOWORK=off go tool -modfile=$(CURDIR)/tools/$(1).mod $(1)
SQLC_CGO ?= 0
SQLC := CGO_ENABLED=$(SQLC_CGO) $(call GO_TOOL,sqlc)
MIGRATE := $(call GO_TOOL,migrate)
# golangci-lint itself must run in workspace mode (the root module imports engine
# through go.work), so build it with `go tool -n` and run the binary directly.
GOLANGCI_LINT = $(shell GOWORK=off go tool -n -modfile=$(CURDIR)/tools/golangci-lint.mod golangci-lint)
GO_BUILD_CACHE ?= /tmp/continua-go-build
# One golangci-lint cache per checkout: a cache shared by several worktrees reports
# issues with paths from the other worktrees.
GOLANGCI_LINT_CACHE ?= $(CURDIR)/.cache/golangci-lint
LINT_ENV := GOCACHE=$(GO_BUILD_CACHE) GOLANGCI_LINT_CACHE=$(GOLANGCI_LINT_CACHE)

# GoReleaser builds the release archives (.goreleaser.yaml). It is not a tools/*.mod tool,
# because it needs a newer Go than this repo: `go install` fetches the Go toolchain that
# its go.mod names. .github/workflows/release.yml pins the same version.
GORELEASER_VERSION := v2.20.6

# The -X flags of .goreleaser.yaml, so that `continua version` and GET /api/health name
# this build. VERSION is the nearest v* tag without its v, as GoReleaser writes it, or the
# commit when there is no tag. Set it on the command line to override it: make docker VERSION=1.2.3
VERSION := $(or $(patsubst v%,%,$(shell git describe --tags --match 'v*' --dirty --always)),dev)
COMMIT := $(or $(shell git rev-parse HEAD),unknown)
DATE := $(or $(shell TZ=UTC git log -1 --format=%cd --date=format-local:%Y-%m-%dT%H:%M:%SZ),unknown)
VERSION_LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: all setup generate build build-engine test test-go test-go-postgres test-js lint lint-go lint-js \
        dev-server dev-web clean help migrate migrate-down e2e e2e-sqlite test-web-ai \
        docs docs-dev docs-check measure measure-ai ai-eval ai-eval-smoke ai-gate release-snapshot docker

# Default target
all: generate build

# ============================================================================
# Setup
# ============================================================================

setup: ## Install all dependencies
	@echo "==> Installing Go dependencies..."
	go mod download
	cd engine && go mod download
	@echo "==> Installing Node.js dependencies..."
	pnpm install
	@echo "==> Installing Python SDK dependencies..."
	cd sdks/python && uv sync
	@echo "✅ Setup complete"

# ============================================================================
# Code Generation (ONE command to rule them all)
# ============================================================================

generate: ## Generate ALL code (contracts, sqlc, API types)
	@echo "==> Generating contracts..."
	pnpm --filter @continua/contracts generate
	@echo "==> Generating the tool registry..."
	go run ./tools/toolgen contracts/openapi/openapi.bundle.yaml internal/tools/registry_gen.go
	@echo "==> Generating platform database code..."
	cd db/platform && $(SQLC) generate
	@echo "==> Generating engine database code..."
	cd engine/db && $(SQLC) generate
	@echo "==> Copying generated Go types..."
	@mkdir -p internal/api
	@if [ -f contracts/generated/go/server_gen.go ]; then \
		cp contracts/generated/go/server_gen.go internal/api/server_gen.go; \
	fi
	@echo "==> Generating Python SDK types..."
	@if [ -f contracts/openapi/openapi.bundle.yaml ]; then \
		cd sdks/python && uv run --with datamodel-code-generator python scripts/generate_types.py; \
	fi
	@echo "==> Copying OpenAPI bundle to docs-site..."
	@if [ -f contracts/openapi/openapi.bundle.yaml ]; then \
		cp contracts/openapi/openapi.bundle.yaml docs-site/api-reference/openapi.yaml; \
	fi
	@echo "✅ All code generated"

# ============================================================================
# Build
# ============================================================================

# build-server embeds internal/web/static at compile time, so the web UI must be
# built and copied first. The recipe keeps that order under `make -j` too.
build: build-web ## Build the web UI, then the server binary that embeds it
	@$(MAKE) --no-print-directory build-server

build-server: ## Build Go server binary
	@echo "==> Building continua server..."
	@mkdir -p bin
	go build -ldflags "$(VERSION_LDFLAGS)" -o bin/continua ./cmd/continua
	@echo "✅ Built bin/continua"

build-engine: ## Build engine binary
	@echo "==> Building continua-engine..."
	@mkdir -p bin
	cd engine && go build -o ../bin/continua-engine ./cmd/continua-engine
	@echo "✅ Built bin/continua-engine"

build-web: ## Build web UI
	@echo "==> Building web UI..."
	pnpm --filter web build
	@echo "==> Copying web assets to internal/web/static..."
	@rm -rf internal/web/static/*
	@cp -r web/dist/* internal/web/static/ 2>/dev/null || mkdir -p internal/web/static
	@touch internal/web/static/.gitkeep
	@echo "✅ Web UI built"

# Run the installed binary, not `go run`: `go run` passes its toolchain (the newer Go that
# GoReleaser needs) on to the builds, which must use the toolchain in go.mod.
release-snapshot: ## Build every release archive and the checksum file into dist/ with GoReleaser; publishes nothing
	GOBIN=$(CURDIR)/bin go install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
	bin/goreleaser release --snapshot --clean

docker: build-web ## Build the Docker image `continua` (deploy/docker/Dockerfile) for this machine's CPU
	@mkdir -p bin/docker
	GOOS=linux CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(VERSION_LDFLAGS)" -o bin/docker/continua ./cmd/continua
	docker build -f deploy/docker/Dockerfile -t continua bin/docker

# ============================================================================
# Testing
# ============================================================================

test: test-go test-js ## Run all tests

# The race detector watches all code except SQLite itself, which modernc.org translates from C to Go.
# Watching that too takes most of the time of a run, and finds no race of ours. The CI workflow has the
# same flags.
RACE_FLAGS := -race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc=-race=false

test-go: ## Run Go tests (the store, ingest and API suites on SQLite; tests that need Postgres skip)
	@echo "==> Running Go tests..."
	go test -v $(RACE_FLAGS) -timeout 20m ./...
	cd engine && go test -v -race ./...

# The local database that test-go-postgres uses. The tests apply the migrations.
TEST_DATABASE_URL ?= postgres://continua:continua@localhost:5432/continua_test?sslmode=disable

test-go-postgres: ## Run the Go tests on Postgres at TEST_DATABASE_URL, the tests that need it included
	@echo "==> Running Go tests on Postgres..."
	CONTINUA_TEST_STORE=postgres TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -v $(RACE_FLAGS) -timeout 20m ./...
	cd engine && TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -v -race ./...

test-js: ## Run JavaScript/TypeScript tests
	@echo "==> Running JS tests..."
	pnpm test

test-integration: ## Run integration tests (requires running database)
	@echo "==> Running integration tests..."
	go test -v -tags=integration ./...

test-all: test test-integration ## Run all tests including integration

e2e: ## Run E2E tests (requires running server and database)
	@echo "==> Running E2E tests..."
	cd sdks/python && uv run python examples/e2e_demo.py

e2e-sqlite: ## Build continua, start it with no DATABASE_URL in a temp CONTINUA_HOME, and send a trace with the Python SDK
	go build -o bin/continua ./cmd/continua
	cd sdks/python && CONTINUA_BIN="$(CURDIR)/bin/continua" uv run pytest tests/test_local_server_e2e.py -v

test-web-ai: build-web ## Run web/e2e-ai: the console in a real server whose AI model is scripted
	go build -tags aifake -o bin/continua-aifake ./cmd/continua
	CONTINUA_BIN="$(CURDIR)/bin/continua-aifake" pnpm --filter web test:e2e:ai

measure: ## Measure startup, idle cost and a 5,000-span ingest (SQLite; MEASURE_STORE=postgres for Postgres, see scripts/measure)
	go run ./scripts/measure

measure-ai: ## Measure with the AI preview on: idle memory and SQL before and after the first AI use, and ingest with semantic search on (see scripts/measure)
	MEASURE_AI=1 go run ./scripts/measure

# The AI release gate (#625): scripts/aieval/README.md
ai-eval: ## Ask the AI eval questions of the model that CONTINUA_AI_PROVIDER and CONTINUA_AI_MODEL name; the key comes from the environment or the keychain
	go run ./scripts/aieval $(AI_EVAL_FLAGS)

ai-eval-smoke: ## Run the AI eval harness against the scripted model of an aifake build, as CI does
	go build -tags aifake -o bin/continua-aifake ./cmd/continua
	go run ./scripts/aieval -bin bin/continua-aifake -smoke

ai-gate: ## Run the owner's part of the AI release gate: the eval on a hosted model, Ollama and Claude Code, and the resource check
	./scripts/ai-gate.sh

# ============================================================================
# Linting
# ============================================================================

lint: lint-go lint-js ## Run all linters

lint-go: ## Run Go linters
	@echo "==> Linting Go code..."
	$(LINT_ENV) $(GOLANGCI_LINT) run ./...
	cd engine && $(LINT_ENV) $(GOLANGCI_LINT) run ./...

lint-js: ## Run JavaScript/TypeScript linters
	@echo "==> Linting JS/TS code..."
	pnpm lint

lint-fix: ## Fix linting issues
	@echo "==> Fixing Go lint issues..."
	$(LINT_ENV) $(GOLANGCI_LINT) run --fix ./...
	cd engine && $(LINT_ENV) $(GOLANGCI_LINT) run --fix ./...
	@echo "==> Fixing JS/TS lint issues..."
	pnpm lint:fix

type-check: ## Run TypeScript type checking
	pnpm type-check

# ============================================================================
# Development
# ============================================================================

dev-server: ## Start Go server with hot reload
	@echo "==> Starting Go server with air..."
	$(HOME)/go/bin/air

dev-web: ## Start web UI development server
	@echo "==> Starting web UI dev server..."
	pnpm dev:web

# ============================================================================
# Database Migrations
# ============================================================================

migrate: ## Apply platform migrations (serve also applies them at start)
	@echo "==> Running migrations..."
	go run ./cmd/continua migrate up

migrate-down: ## Rollback last migration (Postgres, DATABASE_URL)
	@echo "==> Rolling back migration..."
	go run ./cmd/continua migrate down 1

migrate-create: ## Create a new migration (usage: make migrate-create name=add_users)
	@echo "==> Creating migration..."
	$(MIGRATE) create -ext sql -dir db/platform/migrations/postgres -seq $(name)

# ============================================================================
# Cleanup
# ============================================================================

clean: ## Clean build artifacts
	@echo "==> Cleaning..."
	rm -rf bin/ tmp/ coverage.out coverage.html
	rm -rf web/dist/
	rm -rf internal/web/static/*
	touch internal/web/static/.gitkeep
	pnpm clean
	@echo "✅ Cleaned"

clean-all: clean ## Clean everything including dependencies
	rm -rf node_modules/
	rm -rf contracts/node_modules/
	rm -rf web/node_modules/
	rm -rf sdks/python/.venv/

# ============================================================================
# Docs (Mintlify)
# ============================================================================

docs-dev: ## Run Mintlify docs preview at http://localhost:3000
	cd docs-site && mint dev

docs-check: ## Validate docs site for broken links
	cd docs-site && mint broken-links

docs: docs-check ## Validate docs site (alias for docs-check)

# ============================================================================
# CI
# ============================================================================

ci-check: ## Check that generated code is in sync
	@echo "==> Checking generated code..."
	@./scripts/check-generated.sh

ci: generate lint test ## Run full CI pipeline locally

# ============================================================================
# Help
# ============================================================================

help: ## Show this help
	@echo "Continua Makefile"
	@echo ""
	@echo "Usage: make [target]"
	@echo ""
	@echo "Targets:"
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | sort | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}'
