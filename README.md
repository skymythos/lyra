# AI Gateway

[简体中文](README.zh-CN.md)

AI Gateway combines a Rust inference gateway and a Go control plane with an
embedded React console in one repository. It is licensed under **AGPL-3.0-only**.

```text
gateway/                 Rust traffic handling, protocols and durable usage delivery
control-plane/           Go identity, configuration, supply and settlement
  console/               React console embedded in the Go server
deploy/                  Compose deployment and local dependency overrides
scripts/                 Environment initialization, native development and smoke checks
tools/mock-llm-provider/  Local protocol test upstream
Cargo.toml               Shared Rust workspace and release profile
Makefile                 Product-wide build, test and deployment commands
```

PostgreSQL belongs to the control plane. The gateway reads identity and routing
projections from Redis and calls authenticated internal reservation and usage
APIs. Component boundaries and existing business rules remain intact.

The [platform console guide](docs/platform-console.md#english) describes fixed personal
keys, logical models and provider bindings, usage records, billing periods, and monitoring.

## Quick deployment

Install Docker with Compose v2 or newer, Make, and Python 3.11 or newer. From
this repository root:

```sh
make up
make smoke
```

The first command generates an ignored `.env` once, builds both images, initializes
the schema on an empty PostgreSQL volume, and waits for all four services to become
healthy. Later runs preserve secrets and data. The first image build downloads
toolchains and dependencies and can take several minutes.

The canonical PostgreSQL schema is for a fresh installation and contains no sample
accounts or payment, subscription, top-up, refund, or invoice definitions. Legal
documents, news, announcements, pricing discounts, and invitation workflows are
excluded. One ordinary `usage_records` table stores usage for the single instance, attributed
to `user_id` and API key. Password authentication, provider procurement, spending limits, and usage settlement remain. The schema does not
migrate an existing commercial database.

- Console and management API: <http://127.0.0.1:18888>
- Inference gateway: <http://127.0.0.1:8080>
- Status, logs, stop: `make status`, `make logs`, `make down`.

Ports bind to loopback by default. PostgreSQL, Redis, internal control APIs and
metrics are not published by the deployment. `make down` preserves named volumes.
Keep `.env`, especially its encryption keys, together with your backups.

The smoke check covers process health, generated console assets, and authentication
rejection. To make real model calls, provision accounts, keys and an allowed HTTPS
provider with procurement funds. Email delivery requires an external dispatcher;
the console does not ship with default administrator credentials. See the
[deployment guide](docs/deployment.md) for server, TLS, upgrade and Kubernetes guidance.

## Native development

Use Go 1.26.5 (the module minimum is recorded in `control-plane/go.mod`), Rust
1.94.0, Node.js 24+, Python 3.11+, Make, and a C++20 toolchain with CMake and
Clang/libclang. The Rust toolchain is pinned at the root. Docker is needed for
dependencies and container-backed tests, but not for `make build` itself.

```sh
make doctor
make build
make dev
```

`make build` compiles the console before embedding it into
`control-plane/bin/server`, and builds `target/debug/tclaw-gateway` and the Rust
test tools. `make release` builds the optimized gateway. Each language retains
its native lockfile; there is one Go module, one npm package and one Rust workspace.

`make dev` starts PostgreSQL and Redis in containers and runs the Go server,
Rust gateway and Vite on the host. Vite serves <http://127.0.0.1:5173> and proxies
API calls to the Go server. Ctrl-C stops only the development processes; the
dependency containers and the gateway local usage-delivery queue remain available. Stop the full container
deployment before native development to free the application ports.

Use `make dev-control-plane`, `make dev-gateway` or `make dev-console` for a single
component. Go and Rust changes require a process restart; Vite reloads frontend
changes. Edit the generated `.env` to change ports. Separate checkouts need distinct
Compose project names, ports and gateway instance IDs.

## Verification

```sh
make verify
make up
make smoke
```

Verification runs frontend lint/tests/type checking, Go formatting/vet/tests,
Rust formatting/Clippy/tests, and repository checks. Rust integration tests need
a working Docker daemon. Service-specific integration tests may require their
own fixtures; a health check does not prove provider calls or settlement.

Component guides: [Gateway](gateway/README.md),
[Control plane](control-plane/README.md),
[Mock upstream](tools/mock-llm-provider/README.md).
Contribution rules are in [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).
Preserve the unmodified [LICENSE](LICENSE); see [LICENSING.md](LICENSING.md).
