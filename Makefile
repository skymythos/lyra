.DEFAULT_GOAL := help
PYTHON ?= python3
COMPOSE = docker compose --env-file .env -f deploy/compose.yaml

.PHONY: help doctor init build build-gateway build-control-plane build-console release verify verify-gateway verify-control-plane check images up down logs status smoke deps dev dev-control-plane dev-gateway dev-console

help:
	@printf '%s\n' 'make doctor       Check native build tools and Docker' 'make build        Build console, Go server and Rust gateway locally' 'make verify       Run frontend, Go, Rust and repository checks (requires Docker)' 'make dev          Run native services and Vite with containerized dependencies' 'make up           Build images and start the complete Compose deployment' 'make smoke        Verify the running deployment and embedded console' 'make down         Stop Compose services; retain persistent volumes'

doctor:
	$(PYTHON) scripts/dev.py doctor

init:
	$(PYTHON) scripts/init_env.py

build: build-control-plane build-gateway

build-console:
	$(MAKE) -C control-plane build-console

build-control-plane:
	$(MAKE) -C control-plane build

build-gateway:
	cargo build --workspace --bins --locked

release: build-control-plane
	cargo build --release --locked -p ai-gateway --bin tclaw-gateway

verify: check verify-control-plane verify-gateway

check:
	$(PYTHON) -B tools/test_open_source.py
	$(PYTHON) tools/check_open_source.py
	$(PYTHON) -m unittest discover -s scripts -p 'test_*.py'

verify-control-plane:
	$(MAKE) -C control-plane check

verify-gateway:
	cargo fmt --all -- --check
	cargo clippy --workspace --all-targets --all-features --locked -- -D warnings
	cargo test --workspace --all-features --locked

images: init
	$(COMPOSE) build

up: init
	$(COMPOSE) up -d --build --wait --wait-timeout 180

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs --tail=100 -f

status:
	$(COMPOSE) ps

smoke:
	$(PYTHON) scripts/smoke.py

deps: init
	$(COMPOSE) -f deploy/compose.dev.yaml up -d --wait postgres redis

dev: deps build
	$(PYTHON) scripts/dev.py all

dev-control-plane: deps build-control-plane
	$(PYTHON) scripts/dev.py control-plane

dev-gateway: deps build-gateway
	$(PYTHON) scripts/dev.py gateway

dev-console: init build-console
	$(PYTHON) scripts/dev.py console
