# Mock LLM Provider

[English](#english) · [中文](#中文)

## English

This Rust mock upstream is for gateway protocol and load tests. It never calls
a real model and supports OpenAI Chat Completions (`/v1/chat/completions`),
OpenAI Responses (`/v1/responses`), Anthropic Messages (`/v1/messages`), and
Gemini `generateContent` and `streamGenerateContent` paths. Each protocol
supports JSON and SSE responses, usage data, and terminal stream frames.

Start it from the repository root:

```bash
cargo run -p mock-llm-provider -- --addr :18080
```

To simulate streaming latency and output length:

```bash
cargo run -p mock-llm-provider -- \
  --addr :18080 \
  --first-token-delay 800ms \
  --token-interval 20ms \
  --output-tokens 128
```

| Option | Default | Meaning |
| --- | ---: | --- |
| `--addr` | `:18080` | HTTP listener address |
| `--first-token-delay` | `0s` | Wait before the first content token |
| `--token-interval` | `0s` | Wait between content tokens |
| `--output-tokens` | `1` | Positive number of generated tokens |

The mock accepts request bodies up to 4 MiB. `/healthz` returns its health and
`/debug/stats` exposes request, response, error, and concurrency counters. It
does not validate an upstream API key. Use a non-empty test value and never
place a real credential in test fixtures.

Build its local container image from the repository root:

```bash
docker build -f tools/mock-llm-provider/Dockerfile -t ai-gateway-mock-llm-provider:local .
docker run --rm -p 18080:18080 ai-gateway-mock-llm-provider:local
```

The container is a static binary in a `scratch` image and runs as UID/GID
`10001`. It is a development and test tool; deploying it to a shared
environment requires separate infrastructure, security, and operational review.

Example streaming request:

```bash
curl -N http://127.0.0.1:18080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"gateway-benchmark-mock","messages":[{"role":"user","content":"hello"}],"stream":true}'
```

## 中文

这个 Rust mock 上游用于网关协议和压测。它不会调用真实模型，支持 OpenAI Chat Completions（`/v1/chat/completions`）、OpenAI Responses（`/v1/responses`）、Anthropic Messages（`/v1/messages`）以及 Gemini 的 `generateContent` 和 `streamGenerateContent` 路径。每种协议都支持 JSON 和 SSE 响应、用量数据及流式终止帧。

在仓库根目录启动：

```bash
cargo run -p mock-llm-provider -- --addr :18080
```

模拟流式延迟和输出长度：

```bash
cargo run -p mock-llm-provider -- \
  --addr :18080 \
  --first-token-delay 800ms \
  --token-interval 20ms \
  --output-tokens 128
```

| 参数 | 默认值 | 含义 |
| --- | ---: | --- |
| `--addr` | `:18080` | HTTP 监听地址 |
| `--first-token-delay` | `0s` | 首个内容 token 前的等待时间 |
| `--token-interval` | `0s` | 内容 token 之间的等待时间 |
| `--output-tokens` | `1` | 必须为正数的生成 token 数 |

mock 接受最大 4 MiB 的请求体。`/healthz` 返回健康状态，`/debug/stats` 提供请求、响应、错误和并发计数。它不校验上游 API Key。请使用非空测试值，且不要在测试 fixture 中放置真实凭证。

在仓库根目录构建本地容器镜像：

```bash
docker build -f tools/mock-llm-provider/Dockerfile -t ai-gateway-mock-llm-provider:local .
docker run --rm -p 18080:18080 ai-gateway-mock-llm-provider:local
```

容器是 `scratch` 镜像中的静态二进制，并以 UID/GID `10001` 运行。它是开发和测试工具；部署到共享环境前需要独立完成基础设施、安全和运维审查。

流式请求示例：

```bash
curl -N http://127.0.0.1:18080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"model":"gateway-benchmark-mock","messages":[{"role":"user","content":"hello"}],"stream":true}'
```
