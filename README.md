# Lyra

[简体中文](README.zh-CN.md)

Lyra combines a Rust inference gateway and a Go control plane with an
embedded React console in one repository. It is licensed under **AGPL-3.0-only**.

```text
gateway/                 Rust traffic handling, protocols and synchronous usage reporting
crates/lyra-engine/       Complete Rust Lyra orchestration engine library
control-plane/           Go identity, configuration, supply and settlement
  console/               React console embedded in the Go server
deploy/                  Compose deployment and local dependency overrides
scripts/                 File configuration, native development and smoke checks
tools/mock-llm-provider/  Local protocol test upstream
Cargo.toml               Shared Rust workspace and release profile
Makefile                 Product-wide build, test and deployment commands
```

PostgreSQL belongs to the control plane. The gateway reads identity and routing
projections from Redis and calls authenticated internal reservation and usage
APIs. Each completed request awaits its usage-report acknowledgement before it
is reported as successful. Component boundaries and existing business rules remain intact.

## Quick deployment

Install Docker with Compose v2 or newer, Make, and Python 3.11 or newer with PyYAML 6. From
this repository root:

```sh
make up
make smoke
```

`make up` initializes private configuration under `.local/deployment/current/`, builds the images, initializes an empty PostgreSQL volume and waits for service readiness. Existing values are preserved. For a legacy `.env` installation, [convert the configuration](docs/deployment.md) before upgrading.

- Console and management API: <http://127.0.0.1:18888>
- Inference gateway: <http://127.0.0.1:8080>
- Status, logs, stop: `make status`, `make logs`, `make down`.

Ports bind to loopback by default. PostgreSQL, Redis, internal control APIs and
metrics are not published by the deployment. `make down` preserves named volumes.
Keep the active configuration directory and its secrets with your protected backups.

## First use

With the stack healthy, open the console at <http://127.0.0.1:18888> and walk
this path once; the inference gateway then serves traffic on port 8080.

1. **Create the administrator.** While no administrator exists, the sign-in
   page shows a one-time initialization card that cannot be skipped; sign in
   right after it completes. The console ships without default credentials.
2. **Add a provider.** Open Providers and create one from a preset template
   (OpenAI, Anthropic, Gemini, DeepSeek, Kimi, GLM, StepFun, SiliconFlow,
   OpenRouter or a custom URL) and paste the provider's API key. Templates
   whose upstream exposes a balance API show a refresh button that reads the
   upstream balance and syncs the recorded value after one confirmation.
   Record procurement funds with Top up: a provider's offers only join
   routing while its balance is above zero.
3. **Import models.** From the provider detail, fetch the upstream catalog
   and import the models to serve; each import binds an offer with
   procurement prices. Bound models appear under Global models.
4. **Copy your API key.** Every member receives a fixed personal key
   (`sk-apg-...`) at creation, including the bootstrap administrator, and the
   plaintext is visible only to its owner. Open API Keys and copy yours.
5. **Call the gateway.** Point any OpenAI-compatible client at port 8080, or
   test directly:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-apg-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"your-model","messages":[{"role":"user","content":"Hello"}]}'
```

Anthropic-compatible clients use `/v1/messages` with the same key. The
[platform console guide](docs/platform-console.md#english) describes members,
logical models, provider bindings, spending limits, usage records, billing
periods and monitoring in detail.

Use `GET /v1/models` with the same key to discover authorized models. Each
entry includes protocol capabilities and enabled gateway tools. Catalog metadata,
when available, adds capacity, input/output modalities, billing units, exact price
JSON and time-based prices. `owned_by` identifies the configured model
manufacturer (the imported model manufacturer takes precedence over the catalog
family), or `unknown` when unavailable; it does not identify
the procurement provider selected for a request. Capacity fields with unknown or
zero values are omitted. Metadata is projected through Redis API-key snapshots
and never expands model authorization. Older snapshots without metadata still
return the authorized list; refresh the control-plane snapshots to populate the
additional details.

The canonical PostgreSQL schema is for a fresh installation and contains no sample
accounts or payment, subscription, refund, or invoice definitions. Legal
documents, news, announcements, pricing discounts, and invitation workflows are
excluded. One ordinary `usage_records` table stores usage for the single instance, attributed
to `user_id` and API key. Password authentication, provider procurement, spending
limits, and usage settlement remain. The schema does not
migrate an existing commercial database.

Email delivery requires an external dispatcher. See the
[deployment guide](docs/deployment.md) for server, TLS, upgrade and Kubernetes guidance.

## Native development

Use Go 1.26.10 (the module minimum is recorded in `control-plane/go.mod`), Rust
1.94.0, Node.js 24+, Python 3.11+, Make, and a native C toolchain with CMake.
Only the standalone legacy outbox converter requires C++20 and Clang/libclang. The Rust toolchain is pinned at the root. Docker is needed for
dependencies and container-backed tests, but not for `make build` itself.

```sh
make doctor
make build
make dev
```

`make build` compiles the console before embedding it into
`control-plane/bin/server`, and builds `target/debug/tclaw-gateway` and the Rust
test tools. `make release` builds the optimized gateway. Each language retains
its native lockfile; there is one Go module, one npm package and the main Rust workspace.
The legacy outbox converter has an isolated Rust workspace and lockfile so normal
builds do not compile RocksDB. See [gateway build and storage](docs/gateway-build-storage.md#english).

`make dev` starts PostgreSQL and Redis in containers and runs the Go server,
Rust data plane and Vite on the host. Vite serves <http://127.0.0.1:5173> and proxies
API calls to the Go server. Ctrl-C stops only the development processes; the
dependency containers remain available. Stop the full container deployment
before native development to free the application ports.

Use `make dev-control-plane`, `make dev-gateway`, `python3 scripts/dev.py lyra-engine`, or `make dev-console` for a single
component. Go and Rust changes require a process restart; Vite reloads frontend
changes. Set ports in `.local/deployment/current/native/` and Compose bindings in `compose/settings.yaml`. Give separate checkouts distinct project names and host ports.

## Lyra models

Fresh installations run Gateway and Lyra Engine in one Rust process (`mode: all`). To run the two services separately, initialize a new installation with `python3 scripts/init_env.py --layout split`. Select `--layout gateway-only` for inference alone. Administrators can create composition and Auto models from configured supply in the console; authorized members can select them in Chat or invoke `lyra/<slug>` through OpenAI Chat Completions, Responses or Anthropic Messages. Each underlying model call uses normal Gateway reservation and usage settlement; the Engine report summarizes execution and does not charge again.

See the [Lyra guide](docs/lyra.md) for setup, authorization, reporting and upgrades, and the [Engine reference](crates/lyra-engine/README.md) for configuration and tests. These capabilities do not by themselves establish real-provider or deployment acceptance.

## Observability

Use the [OTLP collector, Prometheus configuration and six Grafana dashboards](deploy/observability/README.md#english) with an existing backend. The deployment starts no monitoring services. Configure the trace endpoint through `observability.otlp.traces_endpoint` in each application file.

## Verification

```sh
make verify
make up
make smoke
```

Verification runs frontend lint/tests/type checking, Go formatting/vet/tests,
Rust formatting/Clippy/tests, and repository checks. Rust integration tests need
a working Docker daemon. It also runs `make verify-usage-settlement`, which uses
isolated PostgreSQL/Redis, real services and a mock provider to verify lost
acknowledgements and idempotent settlement. Service-specific integration tests may require their
own fixtures; a health check does not prove provider calls or settlement.

Component guides: [Gateway](gateway/README.md),
[Control plane](control-plane/README.md),
[Mock upstream](tools/mock-llm-provider/README.md).
Contribution rules are in [CONTRIBUTING.md](CONTRIBUTING.md) and [AGENTS.md](AGENTS.md).
Preserve the unmodified [LICENSE](LICENSE); see [LICENSING.md](LICENSING.md).
