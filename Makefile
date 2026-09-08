.PHONY: build run test vet fmt generate check migrate
build:
	go build -trimpath -o bin/server ./cmd/server
run:
	go run ./cmd/server -conf configs
test:
	go test ./...
vet:
	go vet ./...
fmt:
	gofmt -w cmd internal pkg
generate:
	go run github.com/google/wire/cmd/wire@v0.7.0 ./cmd/server
	go mod tidy
check:
	python3 tools/check_open_source.py
	go vet ./...
	go test ./...
migrate:
	docker compose exec -T postgres psql -U controlplane -d controlplane -v ON_ERROR_STOP=1 < migrations/001_schema.sql
