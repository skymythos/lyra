# Lyra Engine

[English](README.md) · [Lyra 模型指南](https://skymythos.ai/zh/docs/lyra/lyra-models/)

本仓库以 **AGPL-3.0-only** 开源完整的 Rust Lyra Engine。它提供多模型编排、OpenAI Chat Completions 与 Responses、Anthropic Messages、Auto schema v5、会话与取消处理，以及持久化执行报告。库中包含生产用 HTTP、Gateway、Platform、Redis 会话和报告适配器。

`tclaw-gateway` 使用一份 YAML。`mode: all` 在网关进程内直接执行编排，省去互调监听和服务令牌。分离部署使用 `mode: lyra-engine` 和 `--config /etc/lyra/engine.yaml`，与网关的 `remote` 配置配对。仅推理用 `mode: ai-gateway` 并省略 `remote`。

```sh
make init
make build-gateway
target/debug/tclaw-gateway --config .local/deployment/current/native/gateway.yaml --check-config
```

两种编排方式均通过 `control_plane.base_url` 读取版本、上报执行，分别使用 `engine.catalog_token_file` 和 `engine.report_token_file`。会话默认使用 `redis`。`engine.session_redis` 可指定独立会话库。`engine.report_dir` 需要独占可写的持久卷。详见[部署附录](../../context-kg/technical/operations/deployment.zh-CN.md)。

## 请求与报告契约

- **定义。** 保存定义会发布新版本。组合模式每个接口最多四个候选和一个综合模型。Auto 在保存时记录供给候选，执行时跳过不可用的候选。目录发现要求 Lyra 模型获授权且底层供给可用。
- **原生工具。** 客户端工具轮要求综合模型原生支持所选协议。Responses 支持客户端函数，包括命名空间中的函数。组合模式不支持 Responses 的 `web_search` 等上游托管工具。工具续轮携带完整对话和原始工具调用 ID。Engine 将综合模型绑定到会话，读取 `X-Lyra-Session-ID`，也接受 Messages 的 `X-Claude-Code-Session-ID` 和 Responses 的 `Session-ID`。有状态的 Responses 查询和 `previous_response_id` 均不支持。
- **输出上限。** 组合模型将调用方指定的输出上限原样传给每个候选模型和合成模型，带工具的请求也遵循这一规则。调用方未指定时，网关对每个模型使用其选中供应商线路配置的最大输出 Token 数。`engine.composition_tool_candidate_max_output_tokens` 和 Helm 中的 `engine.compositionToolCandidateMaxOutputTokens` 均已弃用，仅为兼容旧配置而保留，不再生效。空白回答不计入有效候选数。首轮原生客户端工具调用时，非搜索候选中被截断或未完成的回答也不计入有效候选数。相关用量仍会上报。
- **结构化输出。** Responses 的严格结构化组合输出将候选建议与原始对话分离，并保留声明的 JSON Schema。若根对象只有一个字符串字段且没有工具，综合时可以提示直接填写该字段。包含 JSON 的字符串仍保持其类型。[跨协议 Schema 规则](../../context-kg/technical/contracts/model-catalog.zh-CN.md#文本转换契约)
- **用量。** 携带 `lyra.hard_cost_cap_usd` 的请求会在模型调用前被拒绝。每次子调用使用 Gateway 供给预留及同步用量回报。执行报告汇总关联的已结算用量，不另收费。费用为零也可能表示待结算。原生流读取中断或协议用量证据不完整时，可能留下待处理结算。
- **恢复。** Engine 在投递执行报告前将其持久化到 `engine.report_dir`，失败后从积压报告中重试。Compose 在该路径挂载 `lyra-data`。待报告送达或核对后再处置报告卷。Gateway 用量报告遵循独立的同步上报契约。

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
