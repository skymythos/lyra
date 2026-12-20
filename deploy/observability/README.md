# Observability examples / 可观测性示例

[English](#english) · [中文](#中文)

## English

These examples assume an existing Prometheus-compatible metrics backend and Grafana.
The product starts without a monitoring service. See the
[Lyra deployment guide](https://skymythos.ai/docs/lyra/deployment/) for deployment.

### Metrics and dashboards

- [Minimal scrape](../prometheus.example.yaml) defines the Gateway job.
  [Scrape with alert rules](prometheus/scrape.yaml) includes [example alerts](prometheus/alerts.yaml).
  Use one of these files per target and adjust the target addresses and rule-file path.
- Gateway serves `/metrics` on its separate metrics listener. The control plane queries
  Gateway metrics with `job="tclaw-gateway"` and `scrape_mode="pod"`. Preserve these labels
  and scrape each Gateway separately with a unique `instance`. Helm binds Gateway metrics to
  loopback, so a scraper outside the Pod needs a reachable listener and matching network
  policy and discovery configuration.
- The optional `lyra-control-plane` job scrapes the internal HTTP listener, which also
  carries internal APIs. Limit access to the intended network. Dashboards use
  `DS_PROMETHEUS` for the Prometheus datasource.
- No `up` series means no observed target. An unreachable discovered target has `up=0`.
  Counters and histograms may be created on first use, so missing series and sparse
  histograms need to be interpreted alongside target readiness and contract gauges.

| Dashboard | Measurement scope |
| --- | --- |
| [Gateway overview](grafana/gateway-overview.json) | HTTP completions, response body duration, admissions and finalized deliveries. Internal calls can be included. |
| [Model performance](grafana/model-performance.json) | Finalized model calls, duration, first non-empty chunk and observed token rates. The first chunk can carry protocol metadata. |
| [Provider health](grafana/provider-health.json) | Upstream sends by protocol and coarse result, plus separate supply-route attempts by provider and status. Direct-route sends lack provider IDs and separate 429 counts. |
| [Lyra execution](grafana/lyra-execution.json) | Shared Gateway context. Parent versus child calls, concurrency, buffered bytes, retries and degradation cannot be isolated. |
| [Usage settlement](grafana/usage-settlement.json) | Gateway report submissions and token observations. Ledger settlement and reconciliation require separate evidence. |
| [Control plane](grafana/control-plane.json) | Optional scrape status and process metrics. Database connection wait and publish backlog require separate evidence. |

### Alerts and traces

The alert rules cover failed or missing Gateway targets, a missing model contract on an up
target and observed report submission failures. Enable missing-target alerts only where a Gateway
scrape is expected. Failure counters are created on demand, and rates require multiple samples.

[OTLP Collector](otel/collector.yaml) is an optional HTTP trace relay with a bounded queue and
retry window. Its receiver is on port 4318. Use an existing trace backend with appropriate transport
security and authentication. The Gateway configuration key `observability.otlp.traces_endpoint`
takes the full `/v1/traces` URL. With the example relay it is
`http://otel-collector:4318/v1/traces`. Leaving the key unset disables export.

For operational validation, exercise actual queries, discovery, alert recovery and trace
delivery in the target environment. Check separately that a monitoring outage leaves inference,
report delivery and billing queries available.

## 中文

这些示例面向已有 Prometheus 兼容指标后端和 Grafana 的环境。产品启动时无需监控服务。部署步骤见官网的 [Lyra 部署指南](https://skymythos.ai/zh/docs/lyra/deployment/)。

### 指标与仪表盘

- [最小抓取配置](../prometheus.example.yaml)定义 Gateway job。[带告警的抓取配置](prometheus/scrape.yaml)会加载[告警示例](prometheus/alerts.yaml)。同一目标使用一份配置，并按环境调整目标地址和规则文件路径。
- Gateway 在独立的指标监听器上提供 `/metrics`。控制面查询依赖 `job="tclaw-gateway"` 与 `scrape_mode="pod"`。保留这两个标签，逐实例抓取并使用唯一的 `instance`。Helm 将 Gateway 指标绑定到回环地址，Pod 外的采集器需要可访问的监听器、配套网络策略和发现配置。
- 可选的 `lyra-control-plane` job 抓取同时提供内部 API 的 HTTP 监听器。将访问限制在预期网络内。示例仪表盘通过 `DS_PROMETHEUS` 选择 Prometheus 数据源。
- 没有 `up` 序列表示没有观测到抓取目标。已发现但不可达的目标显示 `up=0`。计数器和直方图可能在首次有数据时才创建，解读缺失序列或稀疏直方图时应结合目标就绪状态和契约 gauge。

| 仪表盘 | 指标口径 |
| --- | --- |
| [Gateway 概览](grafana/gateway-overview.json) | HTTP 完成数、响应体时长、准入和已终结交付，可能包含内部调用。 |
| [模型性能](grafana/model-performance.json) | 已终结模型调用、时长、首个非空数据块和观测到的 token 速率。首块可能是协议元数据。 |
| [供应商健康](grafana/provider-health.json) | 按协议和粗粒度结果统计实际发起的上游请求，分别按供应商和状态统计供给路由尝试。直连请求指标缺少供应商 ID 和独立的 429 计数。 |
| [Lyra 执行](grafana/lyra-execution.json) | 共享 Gateway 上下文。无法单独区分父调用与子调用、并发、缓冲字节、重试或降级。 |
| [用量结算](grafana/usage-settlement.json) | Gateway 报告提交和 token 观测。账本结算和对账须单独取证。 |
| [控制面](grafana/control-plane.json) | 可选抓取状态和进程指标。数据库连接等待与发布积压须单独取证。 |

### 告警与链路

告警范围包括 Gateway 目标抓取失败或缺失、在线目标缺少模型契约，以及观测到报告提交失败。仅在预期存在 Gateway 抓取目标时启用目标缺失告警。失败计数器按需创建，速率依赖多个样本。

[OTLP Collector](otel/collector.yaml) 是可选的 HTTP 链路中继，队列和重试时间有界，接收端口为 4318。接入现有链路后端时，根据部署要求配置传输安全与身份验证。Gateway 的 `observability.otlp.traces_endpoint` 需要完整的 `/v1/traces` 地址。使用示例中继时为 `http://otel-collector:4318/v1/traces`。省略该项即关闭导出。

运维验收须在目标环境验证查询、抓取发现、告警恢复和链路投递。单独验证监控中断时推理、报告投递及账单查询仍可用。
