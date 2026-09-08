# AI Gateway

[English](README.md)

AI Gateway 是一个 Rust HTTP 网关，处理兼容 OpenAI Chat Completions 和
Responses、Anthropic Messages 以及 Gemini 的上游流量。它从 Redis 解析 API Key
身份和路由数据，执行分布式配额协调，将请求转发给已配置的 Provider，并将用量报告持久化后交付给外部用量端点。

## 包含的能力

- 从 Redis 解析 API Key 身份，并提供短生命周期的进程内缓存。
- 通过 Redis 协调 Workspace 和 API Key 级别的 RPM、TPM、并发和消费上限。
- 处理 OpenAI、Anthropic 和 Gemini 请求及流式响应。
- 当请求模型的 Redis 投影启用该能力，且 Redis Provider registry 中存在引用的 Provider 时，为三种协议提供托管 Web Search。
- 支持 Provider fallback、请求指标、OpenTelemetry 集成，以及独立监听器上的 Prometheus 指标。
- 通过可持久化的本地 usage outbox 向已配置的用量端点重试上报。

网关是更大系统中的一个组件。Redis 必须存有有效的身份和路由投影，且需要兼容的服务接收用量报告。本仓库不包含控制面、计费服务或生产部署。

## 运行要求

- `rust-toolchain.toml` 固定的 Rust 1.94.0。
- 在 Linux 上编译时需要 C++20 构建工具链、CMake 以及 Clang/libclang。
- 可访问的 Redis 实例。
- 兼容的用量上报端点。
- 稳定的网关实例 ID。

## 构建和本地启动

在仓库根目录构建网关：

```bash
cargo build --release --bin tclaw-gateway
```

提供必填运行配置后启动。请将示例地址替换为你运行的服务；用量端点必须接受网关的用量上报契约。

```bash
export REDIS_ADDR=127.0.0.1:6379
export PLATFORM_USAGE_REPORT_URL=http://127.0.0.1:18889/usage/report
export GATEWAY_INSTANCE_ID=local-gateway-1

cargo run --release --bin tclaw-gateway -- \
  --addr 127.0.0.1:8080 \
  --metrics.addr 127.0.0.1:9090
```

`REDIS_PASSWORD`、`REDIS_DB` 和 `REDIS_TLS` 分别配置 Redis 认证、数据库和 TLS。除非配置了另一种运行时 secret 来源，否则进程需要 `REDIS_ADDR`；同时还需要 `PLATFORM_USAGE_REPORT_URL` 和 `GATEWAY_INSTANCE_ID`。在编排环境中，`POD_NAME` 和 `POD_UID` 可以提供实例 ID。

代理监听器提供 `/health` 和 `/ready`。Prometheus 指标仅在
`http://<metrics-address>/metrics` 提供；代理监听器上不会暴露指标。

请求使用 `Authorization: Bearer <key>` 或 `X-API-Key: <key>`。只有当凭证及其 Provider 路由已投影到 Redis 后，请求才会成功。仓库测试展示了预期投影形状，但测试 fixture 不是生产预配 API。

## 容器镜像

使用公开的 Rust 和 Debian 基础镜像构建本地镜像：

```bash
docker build -t ai-gateway:local .
```

使用相同的必填配置运行，并挂载 usage outbox 的持久目录：

```bash
docker run --rm \
  -p 8080:8080 -p 9090:9090 \
  -e REDIS_ADDR=host.docker.internal:6379 \
  -e PLATFORM_USAGE_REPORT_URL=http://host.docker.internal:18889/usage/report \
  -e GATEWAY_INSTANCE_ID=local-gateway-1 \
  -v ai-gateway-data:/var/lib/ai-gateway \
  ai-gateway:local
```

镜像以非 root 用户运行 `tclaw-gateway` 二进制。命名卷会保留镜像中可写目录的所有权。Linux 主机请使用容器可访问的地址；`host.docker.internal` 示例主要适用于 Docker Desktop 环境。

## 测试和检查

```bash
python3 -B tools/test_open_source.py
python3 tools/check_open_source.py
cargo fmt --all -- --check
cargo clippy --workspace --all-targets --all-features -- -D warnings
cargo test --workspace --all-features
```

集成测试会使用容器，因此需要可用的 Docker daemon。开源检查器会检测源码注释中的中文字符，并确认必需文档同时具备英文和简体中文形式。检查器同时验证许可正文、包许可证及 commit 标题和正文。使用 `--base-ref <base-commit>` 检查新增提交；不指定时检查全部已有提交。字符检查仅辅助人工英文和翻译审查。

`tools/mock-llm-provider` 提供本地 mock 上游，用于协议和压测。请阅读其[双语说明](tools/mock-llm-provider/README.md)。

## 参与贡献

提交贡献前，请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [AGENTS.md](AGENTS.md)。

## 许可证

本项目采用 **GNU AGPL 第 3 版（仅此版本）**（`AGPL-3.0-only`）。
参见未修改的 [LICENSE 正文](LICENSE) 及[双语许可说明](LICENSING.md)。
第三方依赖保留各自许可证。
