.DEFAULT_GOAL := help

.PHONY: help up down restart logs ps health test test-race vet fmt-check build run clean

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

test: ## Run unit and database integration tests
	go test ./...

test-race: ## Run tests with the race detector
	go test -race ./...

vet: ## Run go vet
	go vet ./...

fmt-check: ## Fail when Go files are not formatted
	@test -z "$$(gofmt -l .)" || (echo "Run gofmt -w ." && exit 1)

build: ## Build the server binary into bin/
	go build -trimpath -o bin/ledger-agent ./cmd/server

run: build ## Run the server using variables from ./.env
	@test -f .env || (echo "Create .env from .env.example first" && exit 1)
	@set -a; . ./.env; set +a; ./bin/ledger-agent

clean: ## Stop containers and delete the local database volume
	docker compose down --volumes --remove-orphans
