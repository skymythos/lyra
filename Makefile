.DEFAULT_GOAL := help
PYTHON ?= python3
COMPOSE = $(PYTHON) scripts/dev.py compose

.PHONY: help doctor init build build-gateway build-gateway-quick build-control-plane build-console release verify verify-gateway verify-usage-settlement verify-outbox-migration verify-control-plane check images up up-prebuilt down logs status smoke deps dev dev-control-plane dev-gateway dev-console

help:
	@printf '%s\n' 'make doctor       Check native build tools and Docker' 'make build        Build console, Go server and Rust gateway locally' 'make build-gateway-quick Build the Rust gateway with the quick profile' 'make verify       Run frontend, Go, Rust and repository checks (requires Docker)' 'make verify-outbox-migration Check the standalone usage outbox migration tool' 'make dev          Run native services and Vite with containerized dependencies' 'make up           Build images and start the complete Compose deployment' 'make smoke        Verify the running deployment and embedded console' 'make down         Stop Compose services; retain persistent volumes'
	@printf '%s\n' 'make verify-usage-settlement Build both services and test real PostgreSQL settlement with lost acknowledgements'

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

build-gateway-quick:
	cargo build --profile quick --locked -p ai-gateway --bin tclaw-gateway

release: build-control-plane
	cargo build --release --locked -p ai-gateway --bin tclaw-gateway

verify: check verify-control-plane verify-gateway verify-usage-settlement verify-lyra

check:
	$(PYTHON) -B tools/test_open_source.py
	$(PYTHON) tools/check_open_source.py
	$(PYTHON) -m unittest discover -s scripts -p 'test_*.py'

.PHONY: verify-deployment
verify-deployment:
	$(PYTHON) deploy/helm/test-chart.py
	$(PYTHON) deploy/test-migrations.py

verify-control-plane:
	$(MAKE) -C control-plane check

.PHONY: coverage coverage-rust coverage-control-plane
coverage: coverage-rust coverage-control-plane

coverage-rust:
	mkdir -p target/coverage
	cargo llvm-cov --workspace --all-features --locked --lcov --output-path target/coverage/rust.info
	$(PYTHON) scripts/coverage_reports.py rust target/coverage/rust.info target/coverage/reports

coverage-control-plane: build-console
	mkdir -p target/coverage
	cd control-plane && go test -coverprofile=../target/coverage/go.out ./cmd/... ./internal/... ./pkg/... ./console
	$(PYTHON) scripts/coverage_reports.py go target/coverage/go.out target/coverage/reports
	cd control-plane/console && npm run test:coverage
	$(PYTHON) scripts/coverage_reports.py console target/coverage/console/lcov.info target/coverage/reports

verify-gateway:
	cargo fmt --all -- --check
	cargo clippy --workspace --all-targets --all-features --locked -- -D warnings
	cargo test --workspace --all-features --locked
	cargo build --locked -p ai-gateway --bin tclaw-gateway --no-default-features
	cargo clippy --workspace --all-targets --no-default-features --locked -- -D warnings
	cargo test --workspace --no-default-features --locked

verify-usage-settlement: build-control-plane build-gateway
	$(PYTHON) scripts/test_usage_settlement_e2e.py

.PHONY: verify-lyra dev-lyra
verify-lyra: build-control-plane build-gateway
	$(PYTHON) scripts/test_lyra_e2e.py

dev-lyra: deps build-gateway
	$(PYTHON) scripts/dev.py lyra-engine

verify-outbox-migration:
	cargo fmt --manifest-path tools/usage-outbox-migrate/Cargo.toml -- --check
	cargo clippy --manifest-path tools/usage-outbox-migrate/Cargo.toml --all-targets --locked -- -D warnings
	cargo test --manifest-path tools/usage-outbox-migrate/Cargo.toml --locked

images: init
	$(COMPOSE) build

up: init
	$(COMPOSE) up -d --wait postgres redis
	$(PYTHON) scripts/upgrade_lyra.py --apply
	$(COMPOSE) up -d --build --wait --wait-timeout 180

up-prebuilt: init
	$(COMPOSE) up -d --wait postgres redis
	$(PYTHON) scripts/upgrade_lyra.py --apply
	$(COMPOSE) up -d --no-build --wait --wait-timeout 180

.PHONY: upgrade-lyra migrate-upgrade
upgrade-lyra: init
	$(COMPOSE) up -d --wait postgres
	$(PYTHON) scripts/upgrade_lyra.py --apply

# Each migration is atomic and the sequence stops on the first failure.
migrate-upgrade:
	@set -e; for pattern in 003 004 005 006 007 008 009 010 011 012; do \
	  set -- control-plane/migrations/$${pattern}_*.sql; \
	  test -f "$$1" && test "$$#" -eq 1 || { echo "Expected exactly one migration for $$pattern" >&2; exit 1; }; \
	  echo "Applying $$1"; \
		  if [ "$$pattern" = 003 ]; then \
	    $(COMPOSE) exec -T postgres psql -U controlplane -d controlplane -v ON_ERROR_STOP=1 < "$$1"; \
	  else \
	    $(COMPOSE) exec -T postgres psql -U controlplane -d controlplane -v ON_ERROR_STOP=1 --single-transaction < "$$1"; \
	  fi; \
	done

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs --tail=100 -f

status:
	$(COMPOSE) ps

smoke:
	$(PYTHON) scripts/smoke.py

deps: init
	$(COMPOSE) --dev-deps up -d --wait postgres redis

dev: deps build
	$(PYTHON) scripts/dev.py all

dev-control-plane: deps build-control-plane
	$(PYTHON) scripts/dev.py control-plane

dev-gateway: deps build-gateway
	$(PYTHON) scripts/dev.py gateway

dev-console: init build-console
	$(PYTHON) scripts/dev.py console
