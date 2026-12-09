# Every target the project will ever need is defined here, so later work
# fills in inputs rather than editing this file. Run `make help`.

SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c
.DEFAULT_GOAL := help

# Per-worktree settings (COMPOSE_PROJECT_NAME, ports, LOG_LEVEL, ...).
# Copy .env.example to .env. Variables are exported to every recipe, so
# docker compose, go test and cmd/api all see the same values.
-include .env
export

TOOLS      := go tool -modfile=tools/tools.mod
SQLC       := CGO_ENABLED=0 $(TOOLS) sqlc
OAPI       := $(TOOLS) oapi-codegen
CMDS       := $(patsubst cmd/%/main.go,%,$(wildcard cmd/*/main.go))
DIST       := dist
# Fixed timestamp for zip entries so dist/*.zip is byte-identical across builds.
ZIP_MTIME  := 198001010000

.PHONY: help
help: ## List targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# ---------------------------------------------------------------- generate

.PHONY: generate
generate: ## Regenerate everything: gen fmt → oapi-codegen → sqlc → gen dynamo
	go run ./tools/gen fmt
	$(OAPI) -config oapi-codegen.yaml api/openapi.yaml
	@# internal/gen/pg is saved first and put back if sqlc or sqlcorder fails,
	@# so a failed run never leaves broken generated code (<Query>Row types).
	@if compgen -G "db/queries/*.sql" >/dev/null; then \
		saved="$$(mktemp -d)"; trap 'rm -rf "$$saved"' EXIT; \
		if [ -d internal/gen/pg ]; then cp -Rp internal/gen/pg "$$saved/pg"; fi; \
		restore() { \
			rm -rf internal/gen/pg; \
			if [ -d "$$saved/pg" ]; then cp -Rp "$$saved/pg" internal/gen/pg; fi; \
			echo "make generate: $$1 failed. internal/gen/pg was restored to what it was before this run (nothing broken is left behind)." >&2; \
			echo "Fix $$2 as the message above says, then run make generate again." >&2; \
			exit 1; \
		}; \
		rm -f internal/gen/pg/*.sql.go; \
		echo "$(SQLC) generate"; $(SQLC) generate || restore sqlc "db/queries/*.sql (or db/migrations)"; \
		echo "go run ./tools/lint/sqlcorder"; go run ./tools/lint/sqlcorder || restore sqlcorder "the SELECT column order in db/queries/*.sql (docs/agents/postgres.md 「クエリを足す」)"; \
	else \
		echo "sqlc: skipped (no db/queries/*.sql yet)"; rm -rf internal/gen/pg; \
	fi
	go run ./tools/gen dynamo

# -------------------------------------------------------------------- lint

.PHONY: fmt
fmt: ## Format Go code (gofmt + goimports via golangci-lint fmt) and canonicalize the OpenAPI spec
	golangci-lint fmt ./...
	@if [ -f infra/go.mod ]; then echo "gofmt -w infra/*.go"; gofmt -w infra/*.go; fi
	go run ./tools/gen fmt

# tools/tools.mod is checked/tidied in a temporary copy: with -modfile, go
# would treat the repository root (go.mod) as the module and scan its code.
TIDY_TOOLS = tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	cp tools/tools.mod "$$tmp/go.mod"; cp tools/tools.sum "$$tmp/go.sum"

.PHONY: tidy
tidy: ## go mod tidy for go.mod, infra/go.mod and tools/tools.mod
	go mod tidy
	cd infra && go mod tidy
	@$(TIDY_TOOLS); echo "go mod tidy (tools/tools.mod)"; \
		(cd "$$tmp" && go mod tidy); cp "$$tmp/go.mod" tools/tools.mod; cp "$$tmp/go.sum" tools/tools.sum

.PHONY: lint
lint: ## go mod tidy check (all three modules) + golangci-lint (incl. depguard layer rules) + marker check + migration lint + keywaylint (custom analyzers) + dead service methods + nolint guard + infra vet
	go mod tidy -diff
	cd infra && go mod tidy -diff
	@$(TIDY_TOOLS); echo "go mod tidy -diff (tools/tools.mod)"; cd "$$tmp" && go mod tidy -diff
	golangci-lint run ./...
	go run ./tools/gen check
	go run ./tools/lint/migrationlint db/migrations
	GOFLAGS=-tags=contract go run ./tools/lint/keywaylint ./...
	go run ./tools/lint/deadservice ./...
	go run ./tools/lint/nolintguard .
	@if [ -f infra/go.mod ]; then echo "cd infra && go vet ./..."; cd infra && go vet ./...; fi

.PHONY: lint-selftest
lint-selftest: ## Prove every depguard rule fires on a violating file
	go run ./tools/lint/selftest

# -------------------------------------------------------------------- test

# Narrow a test run (make test / make test-contract) instead of calling go
# test by hand: RUN is go test's -run regexp, PKG the packages.
#   make test-contract RUN=TestBookService_LastCopy PKG=./internal/app/
#   make test RUN='^TestNote' PKG=./internal/service/
RUN ?=
PKG ?=
GO_TEST_RUN = $(if $(RUN),-run '$(RUN)')

.PHONY: test
test: ## Unit tests (+ infra/ stack tests when infra/node_modules exists). RUN=<regexp> PKG=<packages> narrow it (PKG skips infra/)
	go test $(strip $(GO_TEST_RUN) $(or $(PKG),./...))
	@if [ -n "$(PKG)" ]; then \
		echo "infra stack tests: skipped (PKG is set)"; \
	elif [ -d infra/node_modules ]; then \
		echo "cd infra && go test $(GO_TEST_RUN) ./..."; cd infra && go test $(GO_TEST_RUN) ./...; \
	else \
		echo "infra stack tests: SKIPPED (no infra/node_modules). Run make test-infra: it installs infra/node_modules (npm ci) and runs them. make test-infra and make ci always run them."; \
	fi

# The race detector is on: the contract tests are where goroutines meet
# a real database (concurrent services, the migration lock heartbeat).
.PHONY: test-contract
test-contract: ## Contract tests (-race) against this checkout's compose Postgres and DynamoDB Local. One test: make test-contract RUN=<regexp> [PKG=<packages>]
	docker compose up -d --wait
	go test -tags contract -race -count=1 -p 1 $(strip $(GO_TEST_RUN) $(or $(PKG),./internal/repository/... ./internal/app/...))

.PHONY: test-gen
test-gen: ## Generate throwaway resources, jobs and crons (pg and dynamo) in scratch copies; build, lint, test, test-contract them
	@# Own compose project and ports per copy; never touches this tree or `make dev`.
	go run ./tools/gen/testgen

.PHONY: test-remove-samples
test-remove-samples: infra-deps ## Run gen remove-samples in a scratch copy, then check the empty app and its first generated resources (make ci there); skips without samples
	go run ./tools/gen/testgen -remove-samples

.PHONY: test-rename-module
test-rename-module: ## Run gen rename-module in a scratch copy (then remove-samples and a second rename), check make generate, lint, lint-selftest, test there; skips outside the template
	go run ./tools/gen/testgen -rename-module

# ------------------------------------------------------------------- build

.PHONY: build
build: ## Build every cmd/* as linux/arm64 bootstrap and zip to dist/<name>.zip
	@rm -rf dist && mkdir -p dist
	@for name in $(CMDS); do \
		echo "build $$name → $(DIST)/$$name.zip"; \
		mkdir -p $(DIST)/$$name; \
		GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -trimpath -buildvcs=false \
			-ldflags="-s -w" -o $(DIST)/$$name/bootstrap ./cmd/$$name; \
		chmod 0755 $(DIST)/$$name/bootstrap; \
		touch -t $(ZIP_MTIME) $(DIST)/$$name/bootstrap; \
		(cd $(DIST)/$$name && zip -q -X -D ../$$name.zip bootstrap); \
	done

# --------------------------------------------------------------------- run

.PHONY: dev
dev: ## Start compose, migrate, and run cmd/api locally (http://localhost:$${API_PORT:-8080})
	docker compose up -d --wait
	go run ./cmd/migrate up
	go run ./cmd/api

.PHONY: migrate
migrate: ## Apply migrations to the local database
	docker compose up -d --wait
	go run ./cmd/migrate up

# ------------------------------------------------------------------- infra

.PHONY: infra-deps
infra-deps:
	@if [ ! -d infra/node_modules ]; then cd infra && npm ci --no-audit --no-fund; fi

# Stack selection, passed to CDK as context (infra/README.md):
#   make deploy STAGE=prod
#   make synth EPHEMERAL=true
#   make synth POSTGRES=neon NEON_SECRET=go-keyway/neon
STAGE       ?= dev
EPHEMERAL   ?= false
POSTGRES    ?= dsql
NEON_SECRET ?=
CDK_CONTEXT := -c stage=$(STAGE) -c ephemeral=$(EPHEMERAL) -c postgres=$(POSTGRES)$(if $(NEON_SECRET), -c neonSecret=$(NEON_SECRET))

.PHONY: test-infra
test-infra: infra-deps ## infra/ stack tests (synthesize and assert the template; needs Node)
	cd infra && go test ./...

.PHONY: synth
synth: build infra-deps ## cdk synth STAGE=dev EPHEMERAL=false POSTGRES=dsql (rebuilds dist/ first, so the template hashes the current code)
	cd infra && npx cdk synth --quiet $(CDK_CONTEXT)

.PHONY: deploy
deploy: build infra-deps ## Build, then cdk deploy STAGE=... (no approval prompt; outputs in infra/cdk-outputs-$(STAGE).json)
	cd infra && npx cdk deploy --require-approval never --outputs-file cdk-outputs-$(STAGE).json $(CDK_CONTEXT)

.PHONY: destroy
destroy: infra-deps ## cdk destroy STAGE=... (asks for confirmation; retained resources stay unless EPHEMERAL=true was deployed)
	@for name in $(CMDS); do [ -f $(DIST)/$$name.zip ] || { $(MAKE) build; break; }; done
	cd infra && npx cdk destroy $(CDK_CONTEXT)

# ---------------------------------------------------------------------- ci

.PHONY: ci
ci: ## Everything CI runs, in order
	$(MAKE) generate
	git diff --exit-code
	@untracked="$$(git ls-files --others --exclude-standard)"; \
		if [ -n "$$untracked" ]; then echo "untracked files after generate:"; echo "$$untracked"; exit 1; fi
	$(MAKE) lint
	$(MAKE) lint-selftest
	$(MAKE) infra-deps
	$(MAKE) test # runs the infra/ stack tests too, now that infra/node_modules exists
	$(MAKE) test-contract
	$(MAKE) test-gen
	$(MAKE) test-remove-samples
	$(MAKE) test-rename-module
	$(MAKE) build
	$(MAKE) synth
