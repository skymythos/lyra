# Lyra Gateway

[简体中文](README.zh-CN.md)

The Lyra gateway is a Rust HTTP gateway for OpenAI Chat Completions and Responses,
Anthropic Messages, and Gemini-compatible provider traffic. It resolves API-key
identity and routing data from Redis, forwards requests to the configured
provider, and synchronously reports usage to the configured endpoint before
confirming request success.

## What is included

- API-key identity resolution from Redis and a short-lived in-process cache.
- API-key identity and routing projections from Redis, with applicable USD
  spending-limit enforcement.
- OpenAI, Anthropic, and Gemini request and streaming response handling.
- Managed web search for all three protocols when the requested model's Redis
  projection enables it and the referenced provider is present in the Redis
  provider registry.
- Lyra model dispatch to an embedded or separate Engine for OpenAI Chat Completions, Responses, and Anthropic Messages. Each underlying call uses normal supply reservation and synchronous usage settlement; Engine reports do not charge again. See the [Lyra Engine reference](../crates/lyra-engine/README.md#request-and-reporting-contracts).
- Provider fallback, request metrics, OpenTelemetry integration, and Prometheus
  metrics on a separate listener.
- Synchronous single-report delivery with bounded retries; no local outbox or
  background report delivery.

The gateway is one component of a larger system. Redis must contain valid
identity and routing projections, and a compatible service must receive usage
reports. Each report is attempted at most three times with 200 ms and 400 ms
backoffs within a 10 second total budget. The report is accepted only when the
service returns HTTP success, `recorded=true`, and the matching `request_id`;
`settled=true` is not required. The matching control plane and its embedded
console are in `control-plane/`.
Use the root Makefile and deployment guide to run both components together.

Non-streaming responses are buffered in memory up to 64 MiB and are not returned
successfully before report acknowledgement. Streaming chunks are forwarded as
they arrive. From the first terminal hint, the gateway holds up to 4 MiB or
1,024 tail frames while collecting final usage; the success terminal frame or EOF
waits for acknowledgement. If reporting fails, the response ends with an error and is not marked complete;
already forwarded chunks cannot be recalled. After a client disconnect, the
gateway makes a bounded in-process effort to drain upstream and report usage.
A process crash has no local durable recovery path. A report failure does not
prove that upstream inference was not executed or charged.

## Requirements

- Rust 1.94.0, as pinned by `rust-toolchain.toml`.
- A native C toolchain and CMake for the TLS dependency. Only the standalone
  legacy outbox converter requires C++20 and Clang/libclang.
- A reachable Redis instance.
- A compatible usage-report endpoint.
- An instance prefix in the configuration file. Startup appends a unique identifier.

## Build and local startup

```sh
make init
make build-gateway
target/debug/tclaw-gateway --config .local/deployment/current/native/gateway.yaml --check-config
```

Run from the repository root. Start the native data plane with `make dev-gateway`. Use `gateway.listen` for the listener, `redis` for identity and quota storage, and `control_plane` for authenticated callbacks.

For local tests, set `gateway.listen` or `observability.metrics_listen` to `127.0.0.1:0` to let the OS assign a port. At info level, the gateway logs `listener` and `bound_addr` after binding. Port zero is only accepted on loopback addresses for these two listeners.

Decision protocol routing is enabled by default, allowing
`/v1/decisions` and `/v1/systemone` and advertising their capabilities in
`GET /v1/models`. The API key snapshot must explicitly authorize the model and
project its decision protocol, and Platform supply must be enabled for that
snapshot. Set `gateway.decision_routing_enabled: false` to disable it.

Cross-protocol text streaming is enabled by default for Responses to Messages,
Responses to Chat Completions, and Messages to Chat Completions when the
model's exposed and upstream protocols require conversion. Native streaming
does not require this setting. Messages to Chat Completions buffers the
upstream output before delivering the converted stream. Converted streams
do not retry another supplier. Set `gateway.text_stream_conversion_enabled: false` to disable conversion.

The proxy listener exposes `/health` and `/ready`. Prometheus metrics are only
served at `http://<metrics-address>/metrics`; they are deliberately unavailable
on the proxy listener.

Requests use `Authorization: Bearer <key>` or `X-API-Key: <key>`. A request can
only succeed after its credential and provider route have been projected into
Redis. The repository's tests show the expected projection shape, but test
fixtures are not a production provisioning API.

## Build modes and storage upgrades

See [builds and storage](../context-kg/technical/operations/gateway-build-storage.md#english) for the quick profile and legacy outbox conversion.

## Container image

Use `make images` and mount the YAML and read-only credentials for each process as described in the [deployment guide](../context-kg/technical/operations/deployment.md).

## Testing and checks

```bash
python3 -B tools/test_open_source.py
python3 tools/check_open_source.py
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --all-features -- -D warnings
cargo test --workspace --all-features
```

The integration tests use containers and therefore need a working Docker
daemon. The open-source check detects Chinese characters in source comments and
verifies paired documentation, the official license, package license metadata,
and commit subjects and bodies. Use `--base-ref <base-commit>` to check a change
range; without it, all existing commits are checked. Character checks supplement
manual review of English prose and translation equivalence.

`tools/mock-llm-provider` provides a local mock upstream for protocol and load
tests. See its [bilingual guide](../tools/mock-llm-provider/README.md).

## Contributing

Read [CONTRIBUTING.md](../CONTRIBUTING.md) and [AGENTS.md](../AGENTS.md) before
opening a contribution.

## License

This project is licensed under **GNU AGPL version 3 only** (`AGPL-3.0-only`).
See the unmodified [LICENSE](../LICENSE) and the [bilingual licensing guide](../LICENSING.md).
Third-party dependencies retain their respective licenses.


## Workspace provider accounts

The matching Control Plane can manage Workspace model offers and provider balances. When the trusted API-key snapshot has `supply_enabled=true`, Gateway requires an authenticated supply reservation before executing inference. It derives `/inner/api/v1/supply/reserve` from the configured standard usage-report endpoint, preserving its origin and path prefix. Missing or rejected reservations fail closed; Gateway never falls back to the legacy upstream for an enabled Workspace.

Control Plane chooses a compatible provider by priority and available funds, and freezes its purchase prices. Gateway uses the returned target and upstream model only on that request's snapshot, bounds the provider's output, and includes `supply_reservation_id` in the usage report. Control Plane owns normalization, monetary settlement and reconciliation. A replayed reservation cannot trigger another execution. Unknown outcomes retain reserved funds for reconciliation.

Each reservation currently covers one inference call. Gateway-managed multi-call WebSearch and legacy model fallback chains are not used on this path; supplier selection occurs in Control Plane before execution. Existing Workspaces without the feature flag retain their legacy routing behavior. Use matching Control Plane and Gateway releases for this feature. The open-source contract has no customer retail price, wallet debit, recharge, payment, or subscription flow.

Supply requests require UUID request IDs (omit `X-Request-ID` to let Gateway generate one). Admission uses the JSON body byte length as a conservative input bound, so large requests can be rejected before any provider procurement balance or applicable USD allocation is reserved.
