# Lyra Engine

[简体中文](README.zh-CN.md) · [Lyra model guide](https://skymythos.ai/docs/lyra/lyra-models/)

The complete Rust Lyra Engine is included under **AGPL-3.0-only**. It provides multi-model orchestration, OpenAI Chat Completions and Responses, Anthropic Messages, Auto schema v5, session and cancellation handling, and durable execution reporting. Its production HTTP, Gateway, Platform, Redis session, and report adapters are present in the library.

`tclaw-gateway` reads one YAML file. `mode: all` embeds orchestration without internal service listeners or tokens. For a split deployment, use `mode: lyra-engine` and `--config /etc/lyra/engine.yaml`, paired with the Gateway's `remote` configuration. For inference alone, use `mode: ai-gateway` and omit `remote`.

```sh
make init
make build-gateway
target/debug/tclaw-gateway --config .local/deployment/current/native/gateway.yaml --check-config
```

Both layouts use `control_plane.base_url` for version lookups and execution reports, authenticated by `engine.catalog_token_file` and `engine.report_token_file` respectively. Sessions use `redis` by default or a dedicated `engine.session_redis`. Mount exclusive, writable persistent storage at `engine.report_dir`. See the [deployment appendix](../../context-kg/technical/operations/deployment.md).

## Request and reporting contracts

- **Definitions.** Saving a definition publishes a new version. Composition accepts up to four
  candidates and one synthesizer per API. Auto captures its supply candidates at save time and
  skips unavailable candidates at execution. Discovery requires authorization to the Lyra
  model and usable underlying supply.
- **Native tools.** Client tool turns require a native synthesizer for the selected protocol.
  Responses supports client functions, including namespaced functions. Provider-hosted
  Responses tools such as `web_search` are unsupported by Composition. Tool continuations
  carry the full conversation and original tool call IDs. The engine binds the synthesizer
  to the session. It reads `X-Lyra-Session-ID`, or `X-Claude-Code-Session-ID` for Messages
  and `Session-ID` for Responses. Stateful Responses lookup and `previous_response_id` are unsupported.
- **Output limits.** Composition forwards the caller's output limit unchanged to each
  candidate and the synthesizer, including on requests with tools. If the caller omits
  the limit, the gateway uses the maximum output tokens configured for each model's
  selected provider offer. The deprecated
  `engine.composition_tool_candidate_max_output_tokens` and Helm
  `engine.compositionToolCandidateMaxOutputTokens` settings are accepted for compatibility
  but have no effect. Empty suggestions are excluded from the valid candidate count. On the
  first native client-tool turn, truncated or incomplete non-search suggestions are also
  excluded. Their usage is still reported.
- **Structured output.** Strict Responses Composition keeps candidate notes separate from
  the original conversation and preserves the declared JSON Schema. For a tool-free object
  with a single string field, synthesis can be prompted to populate that field directly.
  Strings containing JSON retain their type. [Cross-protocol schema rules](../../context-kg/technical/contracts/model-catalog.md#text-conversion-contract)
- **Usage.** `lyra.hard_cost_cap_usd` is rejected before a model call. Each child attempt
  uses Gateway supply reservation and synchronous usage reporting. An execution report
  summarizes associated settled usage without an additional charge. A zero value can
  indicate pending settlement. Interrupted native streams and incomplete protocol usage
  evidence can leave settlement pending.
- **Recovery.** Engine persists execution reports in `engine.report_dir` before delivery
  and retries from the durable report backlog. Compose mounts `lyra-data` there. Keep the
  volume until outstanding reports have been delivered or reconciled. Gateway usage
  reports follow their separate synchronous contract.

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
