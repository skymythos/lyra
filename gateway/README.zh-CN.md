# Lyra Gateway

[English](README.md)

Lyra Gateway 是一个 Rust HTTP 网关，处理兼容 OpenAI Chat Completions 和
Responses、Anthropic Messages 以及 Gemini 的上游流量。它从 Redis 解析 API Key
身份和路由数据，将请求转发给已配置的 Provider，并在确认请求成功前同步向配置的端点回报用量。

## 包含的能力

- 从 Redis 解析 API Key 身份，并提供短生命周期的进程内缓存。
- 从 Redis 获取 API Key 身份和路由投影，并执行适用的 USD 花费上限。
- 处理 OpenAI、Anthropic 和 Gemini 请求及流式响应。
- 当请求模型的 Redis 投影启用该能力，且 Redis Provider registry 中存在引用的 Provider 时，为三种协议提供托管 Web Search。
- 支持 Provider fallback、请求指标、OpenTelemetry 集成，以及独立监听器上的 Prometheus 指标。
- 同步交付单条报告并进行有界重试；没有本地 outbox 或后台送达。

网关是更大系统中的一个组件。Redis 必须存有有效的身份和路由投影，且需要兼容的服务接收用量报告。每条报告最多尝试三次，退避间隔为 200 ms 和 400 ms，总预算为 10 秒。只有服务返回 HTTP 成功、`recorded=true` 且 `request_id` 匹配时才确认报告；不要求 `settled=true`。配套控制面及其内嵌控制台位于 `control-plane/`，使用根目录 Makefile 和部署指南共同启动两个组件。

非流式响应会缓冲在内存中，最大 64 MiB，收到报告确认前不会作为成功返回。流式内容逐段转发；从首次终态提示起，网关最多暂存 4 MiB 或 1,024 帧尾部以收集最终用量，成功终帧或 EOF 要等待确认；上报失败时响应以错误结束且不标记为完成，已经转发的内容无法撤回。客户端断开后，网关会在进程内有界地排空上游并尝试上报。进程崩溃后没有本地持久恢复路径。上报失败不代表上游未执行推理或未产生费用。

## 运行要求

- `rust-toolchain.toml` 固定的 Rust 1.94.0。
- TLS 依赖需要原生 C 构建工具链和 CMake；仅独立的旧 outbox 转换工具需要 C++20 和 Clang/libclang。
- 可访问的 Redis 实例。
- 兼容的用量上报端点。
- 稳定的网关实例 ID。

Lyra 模型通过独立 Engine 处理 OpenAI Chat Completions、Responses 和 Anthropic Messages。每次底层调用均使用正常的供给预留及同步用量结算，Engine 报告不重复收费。详见 [Lyra 指南](../docs/lyra.zh-CN.md)。

## 构建和本地启动

在仓库根目录构建网关：

```bash
cargo build --release --bin tclaw-gateway
```

提供必填运行配置后启动。请将示例地址替换为你运行的服务；用量端点必须接受网关的用量上报契约。

```bash
export REDIS_ADDR=127.0.0.1:6379
export PLATFORM_USAGE_REPORT_URL=http://127.0.0.1:18889/inner/api/v1/gateway/usage/report
export GATEWAY_INSTANCE_ID=local-gateway-1

cargo run --release --bin tclaw-gateway -- \
  --addr 127.0.0.1:8080 \
  --metrics.addr 127.0.0.1:9090
```

`REDIS_PASSWORD`、`REDIS_DB` 和 `REDIS_TLS` 分别配置 Redis 认证、数据库和 TLS。除非配置了另一种运行时 secret 来源，否则进程需要 `REDIS_ADDR`；同时还需要 `PLATFORM_USAGE_REPORT_URL` 和 `GATEWAY_INSTANCE_ID`。在编排环境中，`POD_NAME` 和 `POD_UID` 可以提供实例 ID。

决策协议路由默认启用，网关允许 `/v1/decisions` 和 `/v1/systemone`，并在 `GET /v1/models` 中展示相应能力。API Key 快照还必须明确授权该模型、投影对应决策协议，且为该快照启用 Platform 供给。设置 `DECISION_ROUTING_ENABLED=false` 或传入 `--decision.routing-enabled=false` 可关闭该功能。

跨协议文本流式转换默认启用：当模型公开协议和上游协议需要转换时，支持 Responses 转 Messages、Responses 转 Chat Completions，以及 Messages 转 Chat Completions。原生流式请求不需要此设置。Messages 转 Chat Completions 会先缓冲上游输出，再交付转换后的流；转换流不会自动重试其他供应商。设置 `TEXT_STREAM_CONVERSION_ENABLED=false` 或传入 `--protocol.text-stream-conversion-enabled=false` 可关闭转换。

代理监听器提供 `/health` 和 `/ready`。Prometheus 指标仅在
`http://<metrics-address>/metrics` 提供；代理监听器上不会暴露指标。

请求使用 `Authorization: Bearer <key>` 或 `X-API-Key: <key>`。只有当凭证及其 Provider 路由已投影到 Redis 后，请求才会成功。仓库测试展示了预期投影形状，但测试 fixture 不是生产预配 API。

## 构建模式与存储升级

quick profile、可选 AWS 构建及旧版 outbox 转换维护说明见
[网关构建与存储](../docs/gateway-build-storage.md#中文)。

## 容器镜像

使用公开的 Rust 和 Debian 基础镜像构建本地镜像：

```bash
docker build -f gateway/Dockerfile -t ai-gateway:local .
```

使用相同的必填配置运行：

```bash
docker run --rm \
  -p 8080:8080 -p 9090:9090 \
  -e REDIS_ADDR=host.docker.internal:6379 \
  -e PLATFORM_USAGE_REPORT_URL=http://host.docker.internal:18889/inner/api/v1/gateway/usage/report \
  -e GATEWAY_INSTANCE_ID=local-gateway-1 \
  ai-gateway:local
```

镜像以非 root 用户运行 `tclaw-gateway` 二进制。Linux 主机请使用容器可访问的地址；`host.docker.internal` 示例主要适用于 Docker Desktop 环境。

## 测试和检查

```bash
python3 -B tools/test_open_source.py
python3 tools/check_open_source.py
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --all-features -- -D warnings
cargo test --workspace --all-features
```

集成测试会使用容器，因此需要可用的 Docker daemon。开源检查器会检测源码注释中的中文字符，并确认必需文档同时具备英文和简体中文形式。检查器同时验证许可正文、包许可证及 commit 标题和正文。使用 `--base-ref <base-commit>` 检查新增提交；不指定时检查全部已有提交。字符检查仅辅助人工英文和翻译审查。

`tools/mock-llm-provider` 提供本地 mock 上游，用于协议和压测。请阅读其[双语说明](../tools/mock-llm-provider/README.md)。

## 参与贡献

提交贡献前，请先阅读 [CONTRIBUTING.md](../CONTRIBUTING.md) 和 [AGENTS.md](../AGENTS.md)。

## 许可证

本项目采用 **GNU AGPL 第 3 版（仅此版本）**（`AGPL-3.0-only`）。
参见未修改的 [LICENSE 正文](../LICENSE) 及[双语许可说明](../LICENSING.md)。
第三方依赖保留各自许可证。


## Workspace 供应商账户

配套控制面可管理 Workspace 模型报价和供应商余额。可信 API Key 快照中的 `supply_enabled=true` 时，网关必须先通过鉴权接口预留供应商额度，再执行推理。网关从已配置的标准用量报告地址推导 `/inner/api/v1/supply/reserve`，保留源站与路径前缀。预留缺失或被拒绝时直接拒绝调用，已启用的 Workspace 不会回退到旧上游。

控制面按优先级、协议和可用余额选择供应商并固定采购价格。网关仅在本次请求的快照上使用返回的目标和上游模型名，限制供应商输出，并在用量报告中携带 `supply_reservation_id`。控制面负责用量规范化、金额结算与对账。重复预留不会触发第二次执行；结果未知时保留预留额度等待对账。

每份预留当前对应一次推理调用。此路径不使用网关管理的多次调用 WebSearch 或旧模型回退链；供应商选择在执行前由控制面完成。未启用该标志的 Workspace 保留既有路由行为。此功能需要配套的控制面与网关版本。开源契约不包含用户零售价、钱包扣款、充值、支付或订阅流程。

供给请求要求 UUID 请求标识（不传 `X-Request-ID` 时由网关生成）。准入以 JSON 请求体字节数作为保守输入上界，因此较大请求可能在预留供应商采购余额或适用 USD 额度前被拒绝。
