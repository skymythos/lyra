# Lyra Engine

[English](README.md)

本仓库以 **AGPL-3.0-only** 开源完整的 Rust Lyra Engine。它提供多模型编排、OpenAI Chat Completions 与 Responses、Anthropic Messages、Auto schema v5、会话与取消处理，以及持久化执行报告。库中包含生产用 HTTP、Gateway、Platform、Redis 会话和报告适配器。

Engine 是 Rust workspace 成员，不是第二个产品二进制。`tclaw-gateway` 通过 `AI_GATEWAY_MODE` 选择 `gateway`（默认）或 `engine`。配置完整集成后，会注册 `/v1/chat/completions`、`/v1/responses`、`/v1/messages` 和 `/internal/v1/executions:run`。嵌入式入口包括 `lyra_engine::engine`、`lyra_engine::server::router` 和 `lyra_engine::run(LaunchMode::Engine)`。

```sh
cargo build --locked -p ai-gateway --bin tclaw-gateway
AI_GATEWAY_MODE=engine target/debug/tclaw-gateway --addr=127.0.0.1:8082
```

未配置集成时，进程提供 `/health` 和排空接口，但 `/ready` 返回 HTTP 503，执行路由不注册。产品 Compose 默认运行独立 Engine 服务，并接通附带的 Gateway 与控制面；`AI_GATEWAY_MODE=combined` 不开放。设置和升级见 [Lyra 指南](../../docs/lyra.zh-CN.md)。

若要配合兼容的外部服务执行任务，须同时配置以下六项集成设置：

| 设置 | 用途 |
| --- | --- |
| `GATEWAY_INTERNAL_URL` | 受信 Gateway 模型调用监听器的根 URL |
| `LYRA_GATEWAY_TOKEN` | 受委托 Gateway 调用的 Bearer token |
| `LYRA_ENGINE_TOKEN` | Engine 执行入口接受的 token |
| `PLATFORM_INTERNAL_URL` | Platform 快照服务的根 URL |
| `LYRA_PLATFORM_TOKEN` | 获取版本快照的 `X-Platform-Authorization` token |
| `LYRA_EXECUTION_REPORT_TOKEN` | 执行报告的 Bearer token |

快照适配器调用 `POST /inner/api/v1/admin/lyra_modes/version/get`。报告 URL 默认由 `PLATFORM_INTERNAL_URL` 加 `/inner/api/v1/gateway/lyra/executions` 组成，可用 `LYRA_EXECUTION_REPORT_URL` 覆盖。`LYRA_REPORT_OUTBOX_DIR` 应指向可持久写入的存储。`LYRA_SESSION_REDIS_ADDR`、`LYRA_SESSION_REDIS_PASSWORD`、`LYRA_SESSION_REDIS_DB`、`LYRA_SESSION_REDIS_TLS` 配置可选的 Redis 会话存储。Engine 执行报告持久写入自己的 outbox 并可重放，区别于附带 Gateway 逐请求同步上报的 usage。附带控制面管理定义并结算每次底层 Gateway 调用；Engine 不计算价格，也不重复收费。

## 验证

```sh
cargo fmt --all -- --check
cargo clippy --locked -p lyra-engine --all-targets --all-features -- -D warnings
cargo test --locked -p lyra-engine --all-features
AI_GATEWAY_MODE=engine target/debug/tclaw-gateway --help
```

上述检查覆盖 Engine 的本地合同，不证明真实供应商调用、Platform 结算或部署验收。

两项真实 Redis 测试默认忽略。请使用隔离的临时 Redis 实例，测试会写入会话记录。将 `LYRA_ADAPTER_TEST_REDIS` 设为 Redis URL，`LYRA_ADAPTER_TEST_REDIS_TLS` 设为 TLS Redis URL，`LYRA_ADAPTER_TEST_REDIS_CA` 设为受信 PEM 证书文件，然后运行：

```sh
cargo test --locked -p lyra-engine adapters::sessionredis::tests::real_redis -- --ignored --test-threads=1
```
