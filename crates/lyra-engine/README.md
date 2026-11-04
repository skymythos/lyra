# Lyra Engine

[简体中文](README.zh-CN.md)

The complete Rust Lyra Engine is included under **AGPL-3.0-only**. It provides multi-model orchestration, OpenAI Chat Completions and Responses, Anthropic Messages, Auto schema v5, session and cancellation handling, and durable execution reporting. Its production HTTP, Gateway, Platform, Redis session, and report adapters are present in the library.

The Engine is a Rust workspace member, not a second product binary. `tclaw-gateway` selects `gateway` (the default) or `engine` through `AI_GATEWAY_MODE`. With integration configured, it registers `/v1/chat/completions`, `/v1/responses`, `/v1/messages`, and `/internal/v1/executions:run`. Embedding entry points include `lyra_engine::engine`, `lyra_engine::server::router`, and `lyra_engine::run(LaunchMode::Engine)`.

```sh
cargo build --locked -p ai-gateway --bin tclaw-gateway
AI_GATEWAY_MODE=engine target/debug/tclaw-gateway --addr=127.0.0.1:8082
```

Without integration settings, the process exposes `/health` and drain controls, but `/ready` returns HTTP 503 and execution routes are not registered. Product Compose starts a separate Engine service and connects the bundled Gateway and control plane. `AI_GATEWAY_MODE=combined` is unavailable. See the [Lyra guide](../../docs/lyra.md) for setup and upgrades.

To execute with compatible external services, configure all six integration settings together:

| Setting | Role |
| --- | --- |
| `GATEWAY_INTERNAL_URL` | Root URL of the trusted Gateway model-call listener |
| `LYRA_GATEWAY_TOKEN` | Bearer token for delegated Gateway calls |
| `LYRA_ENGINE_TOKEN` | Token accepted by the Engine execution endpoint |
| `PLATFORM_INTERNAL_URL` | Root URL of the Platform snapshot service |
| `LYRA_PLATFORM_TOKEN` | `X-Platform-Authorization` token for versioned snapshots |
| `LYRA_EXECUTION_REPORT_TOKEN` | Bearer token for execution reports |

The snapshot adapter calls `POST /inner/api/v1/admin/lyra_modes/version/get`. The report URL defaults to `PLATFORM_INTERNAL_URL` plus `/inner/api/v1/gateway/lyra/executions`; set `LYRA_EXECUTION_REPORT_URL` to override it. Give `LYRA_REPORT_OUTBOX_DIR` durable, writable storage. `LYRA_SESSION_REDIS_ADDR`, `LYRA_SESSION_REDIS_PASSWORD`, `LYRA_SESSION_REDIS_DB`, and `LYRA_SESSION_REDIS_TLS` configure the optional Redis session store. Engine execution reports persist in its outbox for replay; they are distinct from the bundled Gateway's synchronous per-request usage reports. The bundled control plane manages definitions and settles each underlying Gateway call; the Engine does not calculate prices or charge again.

## Verification

```sh
cargo fmt --all -- --check
cargo clippy --locked -p lyra-engine --all-targets --all-features -- -D warnings
cargo test --locked -p lyra-engine --all-features
AI_GATEWAY_MODE=engine target/debug/tclaw-gateway --help
```

These checks cover local Engine contracts. They do not establish a real provider call, Platform settlement, or deployment acceptance.

The two real Redis tests are ignored by default. Use isolated, disposable Redis instances; the tests write session records. Set `LYRA_ADAPTER_TEST_REDIS` to a Redis URL, `LYRA_ADAPTER_TEST_REDIS_TLS` to a TLS Redis URL, and `LYRA_ADAPTER_TEST_REDIS_CA` to its trusted PEM certificate file, then run:

```sh
cargo test --locked -p lyra-engine adapters::sessionredis::tests::real_redis -- --ignored --test-threads=1
```
