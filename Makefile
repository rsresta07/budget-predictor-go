# Cross-platform OS detection
ifeq ($(OS),Windows_NT)
	BINARY := build/main.exe
	RM := rm -f
else
	BINARY := build/main
	RM := rm -f
endif

# Migrations are goose files in ./migration. The API applies them itself when it starts; the targets
# below are for doing it by hand. Connection settings come from DB_* in .env.
GOOSE ?= $(shell command -v goose 2>/dev/null || echo $(HOME)/go/bin/goose)
MIGRATION_DIR := migration
env_value = $(shell grep -E '^$(1)=' .env 2>/dev/null | head -n1 | cut -d= -f2-)
GOOSE_RUN = PGHOST='$(call env_value,DB_HOST)' PGPORT='$(call env_value,DB_PORT)' PGUSER='$(call env_value,DB_USER)' PGPASSWORD='$(call env_value,DB_PASSWORD)' PGDATABASE='$(call env_value,DB_NAME)' PGSSLMODE='$(or $(call env_value,DB_SSLMODE),prefer)' $(GOOSE) -dir $(MIGRATION_DIR) postgres ""
WEB_DIR := ../budget-predictor-next


# --------------------------------------------------
# Default
# --------------------------------------------------

.PHONY: all
all: build test lint


# --------------------------------------------------
# Configure
# --------------------------------------------------

.PHONY: configure
configure:
	@test -f .env || (cp .env.example .env && echo "created .env from .env.example - edit DB_*, JWT_SECRET and GOOGLE_CLIENT_ID")
	go mod download
	go mod tidy


# --------------------------------------------------
# Build
# --------------------------------------------------

.PHONY: build
build:
	@go build -o $(BINARY) .
	@echo "Build successful! Binary saved to $(BINARY)"


# --------------------------------------------------
# Tests
# --------------------------------------------------

.PHONY: test
test:
	go test ./...


# --------------------------------------------------
# Lint (go vet). Use lint.static for staticcheck if your install is built with Go 1.25+.
# --------------------------------------------------

.PHONY: lint
lint:
	go vet ./...


.PHONY: lint.static
lint.static:
	@command -v staticcheck >/dev/null 2>&1 || test -x "$(HOME)/go/bin/staticcheck" || (echo "staticcheck not installed" && exit 1)
	@(command -v staticcheck >/dev/null 2>&1 && staticcheck ./...) || "$(HOME)/go/bin/staticcheck" ./...


# --------------------------------------------------
# Database Migration (goose)
# --------------------------------------------------

.PHONY: migrate
migrate:
	@$(GOOSE_RUN) up


.PHONY: migration_down
migration_down:
	@$(GOOSE_RUN) down


.PHONY: migration_status
migration_status:
	@$(GOOSE_RUN) status


# --------------------------------------------------
# Migration Generator (numbered like the existing 0000N_ files)
# --------------------------------------------------

.PHONY: migration_generate
migration_generate:
	@test -n "$(name)" || (echo "usage: make migration_generate name=add_something" && exit 1)
	$(GOOSE) -dir $(MIGRATION_DIR) create -s $(name) sql


# --------------------------------------------------
# Clean
# --------------------------------------------------

.PHONY: clean
clean:
	$(RM) $(BINARY)
	$(RM) -r tmp/main


# --------------------------------------------------
# Run
# --------------------------------------------------

.PHONY: run
run:
	go run .


# --------------------------------------------------
# Development (live reload with air, else plain run)
# --------------------------------------------------

.PHONY: dev
dev:
	@if command -v air >/dev/null 2>&1; then \
		air; \
	elif [ -x "$(HOME)/go/bin/air" ]; then \
		"$(HOME)/go/bin/air"; \
	elif [ -x "$(HOME)/go/bin/air.exe" ]; then \
		"$(HOME)/go/bin/air.exe"; \
	else \
		go run .; \
	fi


# --------------------------------------------------
# Frontend (../budget-predictor-next)
# --------------------------------------------------

.PHONY: web.install
web.install:
	cd $(WEB_DIR) && npm install

.PHONY: web
web:
	cd $(WEB_DIR) && npm run dev

.PHONY: web.check
web.check:
	cd $(WEB_DIR) && npm run lint && npm run build
