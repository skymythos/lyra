.DEFAULT_GOAL := build
CONFIG ?= configs/config.yaml
.PHONY: build build-console run test vet fmt check migrate

console/node_modules/.package-lock.json: console/package.json console/package-lock.json console/patches/tdesign-react+1.18.6.patch console/scripts/verify-tdesign-focus-patch.mjs
	cd console && npm ci

build-console: console/node_modules/.package-lock.json
	cd console && npm run build

build: build-console
	go build -trimpath -o bin/server ./cmd/server
run: build
	./bin/server --config "$(CONFIG)"
test: build-console
	go test ./...
vet: build-console
	go vet ./...
fmt:
	gofmt -w cmd internal pkg console/assets.go
check: build-console
	python3 tools/check_open_source.py
	cd console && npm run lint && npm test
	test -z "$$(gofmt -l cmd internal pkg console/assets.go)"
	go vet ./...
	go test ./...
migrate:
	docker compose exec -T postgres psql -U controlplane -d controlplane -v ON_ERROR_STOP=1 < migrations/001_schema.sql
