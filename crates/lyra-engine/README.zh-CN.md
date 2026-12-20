# Lyra Engine

[English](README.md)

本仓库以 **AGPL-3.0-only** 开源完整的 Rust Lyra Engine。它提供多模型编排、OpenAI Chat Completions 与 Responses、Anthropic Messages、Auto schema v5、会话与取消处理，以及持久化执行报告。库中包含生产用 HTTP、Gateway、Platform、Redis 会话和报告适配器。

`tclaw-gateway` 使用一份 YAML。`mode: all` 在网关进程内直接执行编排，省去互调监听和服务令牌。分离部署使用 `mode: lyra-engine` 和 `--config /etc/lyra/engine.yaml`，与网关的 `remote` 配置配对。仅推理用 `mode: ai-gateway` 并省略 `remote`。

```sh
make init
make build-gateway
target/debug/tclaw-gateway --config .local/deployment/current/native/gateway.yaml --check-config
```

两种编排方式均通过 `control_plane.base_url` 读取版本、上报执行，分别使用 `engine.catalog_token_file` 和 `engine.report_token_file`。会话默认使用 `redis`。`engine.session_redis` 可指定独立会话库。`engine.report_dir` 需要独占可写的持久卷。详见[部署指南](../../context-kg/technical/operations/deployment.zh-CN.md)。

## 验证

```sh
cargo fmt --all -- --check
cargo clippy --locked -p lyra-engine --all-targets --all-features -- -D warnings
cargo test --locked -p lyra-engine --all-features
target/debug/tclaw-gateway --help
```

上述检查覆盖 Engine 的本地合同，不证明真实供应商调用、Platform 结算或部署验收。

两项 Redis 适配器测试默认跳过。仅使用临时隔离实例，测试会写入会话。将普通和 TLS 连接地址分别写入仓库根目录下 `.local/lyra-test/redis-url`、`.local/lyra-test/redis-tls-url`，将可信 CA 证书放到同目录的 `redis-ca.pem`。

```sh
cargo test --locked -p lyra-engine adapters::sessionredis::tests::real_redis -- --ignored --test-threads=1
```
