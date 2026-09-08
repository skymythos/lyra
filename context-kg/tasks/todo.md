# Open-source control plane / 开源控制面

## English

- [x] Inspect source, destination and SSH configuration.
- [x] Remove all Lyra features and dependencies.
- [x] Remove request/token/concurrent-request limits across API, persistence and cache.
- [x] Add portable configuration, bilingual documentation and publication checks.
- [x] Configure repository identity and remote; run build, tests and audit.

### Review

- Lyra/VOHU production and test symbols are absent from `cmd/` and `internal/`.
- Ordinary Chat remains available with explicit models, attachments, protocol selection, and generic WebSearch tools.
- Formatting, `go test ./...`, `go vet ./...`, `go build ./...`, and the open-source check pass.
- Real PostgreSQL/Redis billing, wallet, refund and daily-settlement integration tests pass. Authenticated local smoke verifies workspace isolation, API-key budgets, Redis projection, and absent removed fields/routes/schema.
- A Linux image builds using verified public dependency files cached on the host. Direct container dependency download was interrupted after stalling; network-only reproducibility remains unverified.
- Email delivery and live provider/Stripe integration require external services and are not covered by the local smoke test.

### Lyra / VOHU removal workstream

- [x] Use CodeGraph to identify Lyra/VOHU entry points and cross-layer dependencies.
- [x] Remove Lyra/VOHU business, data, service, route, worker, and injection code.
- [x] Preserve and verify ordinary explicit-model Chat behavior.
- [x] Run focused tests and record remaining SQL/model integration work.

## 中文

- [x] 核对源代码、目标目录和 SSH 配置。
- [x] 删除所有 Lyra 功能和依赖。
- [x] 删除 API、持久化及缓存中的请求数、Token 和并发请求限流。
- [x] 添加可移植配置、双语文档和发布检查。
- [x] 配置仓库身份与远端，完成构建、测试和审查。

### 验收

- `cmd/` 与 `internal/` 中已无 Lyra/VOHU 生产或测试符号。
- 普通 Chat 继续支持显式模型、附件、协议选择和通用 WebSearch 工具。
- 格式检查、`go test ./...`、`go vet ./...`、`go build ./...` 和开源检查均通过。
- 真实 PostgreSQL/Redis 的计费、钱包、退款和日结集成测试通过；本地鉴权冒烟覆盖 Workspace 隔离、API Key 金额预算、Redis 投影及已移除字段、路由、Schema。
- 使用本机已校验的公共依赖缓存成功构建 Linux 镜像。容器直接下载依赖因阻塞而中断，纯网络构建尚未验证。
- 邮件送达、真实模型提供方及 Stripe 集成依赖外部服务，不属于本地冒烟验证范围。

### Lyra / VOHU 删除工作流

- [x] 使用 CodeGraph 定位 Lyra/VOHU 入口及跨层依赖。
- [x] 删除 Lyra/VOHU 业务、数据、服务、路由、Worker 和依赖注入代码。
- [x] 保留并验证普通显式模型 Chat 行为。
- [x] 运行局部测试并记录剩余 SQL/model 整合事项。
