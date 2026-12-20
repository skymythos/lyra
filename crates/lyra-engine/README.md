# Lyra Engine

[简体中文](README.zh-CN.md)

The complete Rust Lyra Engine is included under **AGPL-3.0-only**. It provides multi-model orchestration, OpenAI Chat Completions and Responses, Anthropic Messages, Auto schema v5, session and cancellation handling, and durable execution reporting. Its production HTTP, Gateway, Platform, Redis session, and report adapters are present in the library.

`tclaw-gateway` reads one YAML file. `mode: all` embeds orchestration without internal service listeners or tokens. For a split deployment, use `mode: lyra-engine` and `--config /etc/lyra/engine.yaml`, paired with the Gateway's `remote` configuration. For inference alone, use `mode: ai-gateway` and omit `remote`.

```sh
make init
make build-gateway
target/debug/tclaw-gateway --config .local/deployment/current/native/gateway.yaml --check-config
```

Both layouts use `control_plane.base_url` for version lookups and execution reports, authenticated by `engine.catalog_token_file` and `engine.report_token_file` respectively. Sessions use `redis` by default or a dedicated `engine.session_redis`. Mount exclusive, writable persistent storage at `engine.report_dir`. See [deployment](../../context-kg/technical/operations/deployment.md).

## Verification

```sh
cargo fmt --all -- --check
cargo clippy --locked -p lyra-engine --all-targets --all-features -- -D warnings
cargo test --locked -p lyra-engine --all-features
target/debug/tclaw-gateway --help
```

These checks cover local Engine contracts. They do not establish a real provider call, Platform settlement, or deployment acceptance.

Two Redis adapter tests are skipped by default. Use disposable instances because the tests write sessions. Put the plain and TLS connection URLs in `.local/lyra-test/redis-url` and `.local/lyra-test/redis-tls-url` under the repository root and the trusted CA certificate in `redis-ca.pem` in the same directory.

```sh
cargo test --locked -p lyra-engine adapters::sessionredis::tests::real_redis -- --ignored --test-threads=1
```
