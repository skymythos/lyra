# Observability examples / 可观测示例

## English

These files are optional examples for an existing Prometheus-compatible metrics backend, Grafana, and, if desired, an existing OTLP trace backend. The product does not start a monitoring service by default. No GreptimeDB or other new product dependency is required. The Collector example is an optional relay; send traces directly to an existing OTLP/HTTP backend when a relay is unnecessary.

### Scraping

`../prometheus.example.yaml` is the minimal standalone Prometheus configuration. `prometheus/scrape.yaml` also loads `alerts.yaml`. Choose one configuration; do not scrape the same instance with both. Replace the example target addresses and the rule-file path to match the Prometheus process and its mounts. The gateway job must retain `job="tclaw-gateway"` and `scrape_mode="pod"`: existing Control Plane queries use those selectors and metric-contract gauges. Discover each Gateway instance separately, retain a unique `instance` label, and do not combine per-instance and load-balanced scrapes in the same queries.

The Gateway serves `/metrics` on its metrics listener, separate from the proxy listener. The Control Plane serves `/metrics` on its **internal** HTTP listener. The optional Control Plane job in `scrape.yaml` is commented out; enable it only after the listener is reachable from Prometheus. Restrict access to the internal listener and its other internal APIs. Native configurations may bind to loopback; select a reachable address or run the scraper in the same network namespace. The current Helm template binds Gateway metrics to `127.0.0.1` and does not create a metrics Service. Scraping Pod IPs from outside the Pod therefore requires adapting the rendered Gateway configuration, discovery or service, and network policy; the chart defaults alone are insufficient. Helm's Control Plane internal listener binds to all interfaces, subject to network policy.

The dashboards select a Prometheus datasource through the `DS_PROMETHEUS` dashboard variable. Import each JSON file in `grafana/` into Grafana and select the datasource. The Control Plane dashboard uses the optional `lyra-control-plane` job. If the backend or job is not configured there is no `up` series; a discovered but unreachable endpoint has `up=0`; `up=1` means a successful scrape. The model-contract gauge indicates support on a scraped instance. Many counter and histogram label combinations are created lazily, so a missing series can mean no observations, an unsupported version, or a scraping problem. Do not treat missing data as zero. Rates require at least two samples and can miss the first event of a newly created series. Histogram quantiles are estimates and are less informative with few samples.

### What the dashboards measure

- `gateway-overview.json`: HTTP completions, body duration, admissions and finalized deliveries at the shared Gateway. Internal calls can be included.
- `model-performance.json`: finalized model-call outcomes, duration, the first non-empty body chunk, and observed token rates. The first chunk can be protocol metadata rather than meaningful output. These measurements do not isolate Lyra parent calls.
- `provider-health.json`: actual sends by protocol and coarse result, plus supply-route attempts by provider and status. Send metrics do not carry provider ID or a distinct 429; direct-route 429s cannot be isolated here. Retries are attempts, not parent requests.
- `lyra-execution.json`: shared Gateway context only. There is no exposed series distinguishing Lyra parent requests, child calls, execution concurrency, buffered bytes, retries, or degradation.
- `usage-settlement.json`: Gateway report submissions and token-observation telemetry. A successful report submission is not proof of ledger settlement; no exposed series here establishes pending pricing, expired reservations, settlement backlog, or reconciliation. Control Plane billing-consumer metric update methods are not wired into the current runtime, so their initialized values are intentionally excluded.
- `control-plane.json`: the optional scrape status and process metrics. Database connection wait and publish backlog are not exposed by these series.

These limitations mean the O3 mixed-traffic, first-effective-output, orchestration, and settlement acceptance cases cannot be established with the current metrics alone. The dashboards do not represent a production acceptance result.

### Alerts and traces

`prometheus/alerts.yaml` contains examples for failed or missing Gateway targets, a missing model contract on an up target, and observed Gateway usage-report submission failures. Enable missing-target alerts only where a Gateway scrape is expected. A failure counter is lazily created and a rate may miss its first event; an absent alert is not proof that delivery or settlement succeeded. Review durations and routing for the installation.

`otel/collector.yaml` is an optional OTLP/HTTP trace relay. Replace `http://trace-backend:4318` with an existing backend's OTLP/HTTP base endpoint, and configure transport security and authentication appropriate to that backend before use. The example has a bounded in-memory queue and retry interval, not durable trace storage. Export can drop spans during sustained failure. Metrics remain Prometheus pull metrics; the example relays traces only. The HTTP receiver listens on port 4318; restrict its access. If using this relay, an application file can specify:

```yaml
observability:
  otlp:
    traces_endpoint: "http://otel-collector:4318/v1/traces"
```

The Gateway needs the full `/v1/traces` endpoint. An omitted OTLP setting disables export. Review trace data and backend retention before enabling export; do not place credentials in these examples.

### Validation still required

After adapting the configuration, import all six dashboards against a temporary datasource and exercise real queries, scrape discovery, alert firing and recovery, and OTLP delivery in a suitable test environment. Check no-monitoring, metrics-only and optional trace-relay configurations, and confirm a monitoring outage does not interrupt inference, reporting or billing queries. These integration checks have not been performed by including these files.

## 中文

这些文件是可选示例，供已有的 Prometheus 兼容指标后端、Grafana，以及按需使用的现有 OTLP 链路后端接入。产品默认不启动监控服务，无需 GreptimeDB 或其他新的产品依赖。Collector 示例是可选中继；不需要中继时，可直接向已有 OTLP/HTTP 后端发送链路。

### 指标抓取

`../prometheus.example.yaml` 是最小的独立 Prometheus 配置；`prometheus/scrape.yaml` 还会加载 `alerts.yaml`。两者选择其一，不要用两份配置重复抓取同一实例。根据 Prometheus 进程和挂载位置替换示例目标地址及规则文件路径。网关 job 必须保留 `job="tclaw-gateway"` 和 `scrape_mode="pod"`：现有控制面查询依赖这些选择器和指标契约 gauge。应分别发现每个 Gateway 实例并保留唯一的 `instance` 标签，不要在同一查询中混用逐实例抓取和负载均衡地址抓取。

Gateway 在独立的指标监听地址提供 `/metrics`，与代理监听地址分开。Control Plane 在**内部** HTTP 监听地址提供 `/metrics`。`scrape.yaml` 中可选的控制面 job 默认以注释形式提供；只有 Prometheus 可访问该监听地址后才启用。应限制对内部监听地址及其其他内部 API 的访问。本地配置可能绑定 loopback，需要选择可访问的地址或让采集器运行在同一网络命名空间。当前 Helm 模板将 Gateway 指标绑定到 `127.0.0.1`，且不创建指标 Service；从 Pod 外抓取 Pod IP 前，必须调整渲染后的 Gateway 配置、发现方式或 Service，以及网络策略，仅使用 chart 默认值无法外部抓取。Helm 中的 Control Plane 内部监听绑定所有网卡，仍受网络策略约束。

仪表盘通过 `DS_PROMETHEUS` 变量选择 Prometheus 数据源。将 `grafana/` 中六份 JSON 分别导入 Grafana 并选择数据源。控制面仪表盘使用可选的 `lyra-control-plane` job。后端或 job 未配置时没有 `up` 序列；目标已发现但不可达时 `up=0`；`up=1` 表示抓取成功。模型契约 gauge 表示被抓取实例支持该契约。许多计数器和直方图的标签组合按需创建，因此缺失序列可能意味着没有观测、版本不支持或抓取故障，不能当作零。速率至少需要两个样本，可能漏掉新建序列的首个事件。直方图分位数是估计值，样本少时参考价值较低。

### 仪表盘口径

- `gateway-overview.json`：共享 Gateway 的 HTTP 完成、响应体时长、准入和已终结交付，可能包含内部调用。
- `model-performance.json`：已终结模型调用的结果、时长、首个非空响应体数据块及观测到的 token 速率。首块可能是协议元数据，并非有效输出。这些指标不能单独识别 Lyra 父调用。
- `provider-health.json`：按协议和粗粒度结果统计的实际发送，以及按供应商和状态统计的供给路由尝试。发送指标没有供应商 ID 或单独的 429；不能在这里区分直连路由的 429。重试属于尝试次数，不是父请求数。
- `lyra-execution.json`：仅提供共享 Gateway 上下文。当前没有已暴露序列可区分 Lyra 父请求、子调用、执行并发、缓冲字节、重试或降级。
- `usage-settlement.json`：Gateway 报告提交和 token 观测遥测。报告提交成功不能证明账本已结算；现有序列不能证明待核价、过期预留、结算积压或对账状态。Control Plane 计费消费者指标的更新方法当前未接入运行时，因此刻意不使用其初始化值。
- `control-plane.json`：可选的抓取状态和进程指标。这些序列不暴露数据库连接等待或发布积压。

因此，仅凭当前指标无法完成 O3 中混合流量、首个有效输出、编排和结算的验收；仪表盘不代表生产验收结果。

### 告警与链路

`prometheus/alerts.yaml` 提供网关目标抓取失败或缺失、在线目标缺少模型契约，以及观测到网关用量报告提交失败的告警示例。仅在预期存在网关抓取目标时启用目标缺失告警。失败计数器按需创建，其速率可能漏掉首个事件；没有告警不能证明交付或结算成功。请按实际环境调整持续时间和告警路由。

`otel/collector.yaml` 是可选的 OTLP/HTTP 链路中继。使用前，将 `http://trace-backend:4318` 替换为现有后端的 OTLP/HTTP 基础端点，并按后端要求配置传输安全和身份验证。示例的内存队列和重试时间有界，不提供持久链路存储；持续故障时可能丢弃 span。指标仍由 Prometheus 拉取，示例只中继链路。HTTP 接收器监听 4318 端口，应限制其访问范围。使用此中继时，可在应用文件中设置：

```yaml
observability:
  otlp:
    traces_endpoint: "http://otel-collector:4318/v1/traces"
```

Gateway 需要完整的 `/v1/traces` 端点。省略 OTLP 配置即禁用导出。启用前应审查链路数据和后端保留策略，不要在这些示例中放入凭据。

### 仍需验证

按环境调整配置后，应使用临时数据源导入六份仪表盘，在适当的测试环境执行真实查询、抓取发现、告警触发与恢复，以及 OTLP 投递验证。还应检查无监控、仅指标和可选链路中继三种配置，并确认监控中断不影响推理、报告或账单查询。提供这些文件不代表上述集成检查已经完成。
