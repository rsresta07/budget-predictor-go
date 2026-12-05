# Cross-platform OS detection
ifeq ($(OS),Windows_NT)
	BINARY := build/main.exe
	RM := rm -f
else
	BINARY := build/main
	RM := rm -f
endif

# Migrations are goose files in ./migration. The connection string is read from
# .env (DATABASE_URL), or from the environment if it is already set.
GOOSE ?= $(shell command -v goose 2>/dev/null || echo $(HOME)/go/bin/goose)
MIGRATION_DIR := migration
DB_URL = $(or $(DATABASE_URL),$(shell grep -E '^DATABASE_URL=' .env 2>/dev/null | head -n1 | cut -d= -f2-))
# goose talks to Postgres over a unix socket unless a host is given, while the API uses TCP.
# Add the same host the API uses when the URL does not name one.
GOOSE_URL = $(if $(findstring host=,$(DB_URL)),$(DB_URL),$(if $(findstring ://,$(DB_URL)),$(DB_URL),$(DB_URL) host=127.0.0.1))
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
	@test -f .env || (cp .env.example .env && echo "created .env from .env.example - edit DATABASE_URL and JWT_SECRET")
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
	@test -n "$(DB_URL)" || (echo "DATABASE_URL is not set (put it in .env)" && exit 1)
	$(GOOSE) -dir $(MIGRATION_DIR) postgres "$(GOOSE_URL)" up


.PHONY: migration_down
migration_down:
	@test -n "$(DB_URL)" || (echo "DATABASE_URL is not set (put it in .env)" && exit 1)
	$(GOOSE) -dir $(MIGRATION_DIR) postgres "$(GOOSE_URL)" down


.PHONY: migration_status
migration_status:
	@test -n "$(DB_URL)" || (echo "DATABASE_URL is not set (put it in .env)" && exit 1)
	$(GOOSE) -dir $(MIGRATION_DIR) postgres "$(GOOSE_URL)" status


# --------------------------------------------------
# Migration Generator (numbered like the existing 0000N_ files)
# --------------------------------------------------

.PHONY: migration_generate
migration_generate:
	@test -n "$(name)" || (echo "usage: make migration_generate name=add_something" && exit 1)
	$(GOOSE) -dir $(MIGRATION_DIR) create -s $(name) sql


# --------------------------------------------------
# Seeder: the default user is created on startup from
# SEED_USER_EMAIL / SEED_USER_PASSWORD in .env (skipped when unset).
# --------------------------------------------------

.PHONY: seeder
seeder: run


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
