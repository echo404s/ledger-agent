.DEFAULT_GOAL := help
CONFIG ?= configs/dev/config.yaml
TEST_DATABASE_URL ?= postgres://ledger:ledger_local_password@127.0.0.1:5432/ledger?sslmode=disable

.PHONY: help up down restart logs ps health vet fmt-check build test-domain test-ledger migrate-up migrate-down test-env-up test-env-down run clean

help: ## Show available targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  %-14s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

up: ## Build and start the full stack, waiting for health checks
	docker compose up --build -d --wait

down: ## Stop the stack without deleting database data
	docker compose down

restart: ## Rebuild and restart the stack
	docker compose up --build -d --force-recreate --wait

logs: ## Follow service logs
	docker compose logs -f --tail=100

ps: ## Show service status and health
	docker compose ps

health: ## Call the application health endpoint
	curl --fail --silent --show-error http://127.0.0.1:$${APP_PORT:-8080}/healthz
	@echo

vet: ## Run go vet
	go vet ./...

fmt-check: ## Fail when Go files are not formatted
	@test -z "$$(gofmt -l .)" || (echo "Run gofmt -w ." && exit 1)

test-domain: ## Run the requested amount and timezone unit tests
	go test -race ./internal/money ./internal/biztime

test-ledger: ## Run PostgreSQL ledger acceptance tests using TEST_DATABASE_URL
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go test -race ./internal/dao -v

build: ## Build server and migration binaries into bin/
	go build -trimpath -o bin/ledger-agent ./cmd/server
	go build -trimpath -o bin/ledger-migrate ./cmd/migrate
	go build -trimpath -o bin/ledger-bootstrap ./cmd/bootstrap

migrate-up: ## Apply all pending migrations using CONFIG
	go run ./cmd/migrate -config $(CONFIG) -direction up

migrate-down: ## Roll back one migration using CONFIG
	go run ./cmd/migrate -config $(CONFIG) -direction down -steps 1

test-env-up: ## Deploy the isolated test environment on port 8081
	docker compose -f compose.test.yaml up --build -d --wait

test-env-down: ## Stop the isolated test environment, preserving its volume
	docker compose -f compose.test.yaml down

run: build ## Run the server with CONFIG (default: configs/dev/config.yaml)
	./bin/ledger-agent -config $(CONFIG)

clean: ## Stop containers and delete the local database volume
	docker compose down --volumes --remove-orphans
