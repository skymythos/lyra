# 网关控制面

[English](README.md) · [Lyra 控制台与账单指南](https://skymythos.ai/zh/docs/lyra/console-and-billing/)

[Lyra](../README.zh-CN.md) 的 Go 控制面管理身份、模型访问权限、路由、用量及结算。PostgreSQL 保存权威状态，Redis 向 Gateway 提供 API Key 投影和失效通知。React 控制台内嵌于 Go 服务。

## 本地开发

在仓库根目录使用 `make dev-control-plane` 或 `make dev`。完整开发环境见[贡献指南](../CONTRIBUTING.md#仓库与本地开发)。

一次性组件测试环境在 `control-plane/` 中运行。需要与 `go.mod` 一致的 Go、Node.js 24+、Python 3 和 Docker Compose，并预留回环端口 15432 和 16379。[示例配置](configs/config.yaml)

```sh
docker compose up -d --wait
make migrate
umask 077
mkdir -p configs/secrets
for name in jwt internal-api config-encryption gateway-callback; do
  test -e "configs/secrets/$name" || openssl rand -hex 32 > "configs/secrets/$name"
done
test -e configs/secrets/postgres-dsn || printf '%s\n' \
  'postgres://controlplane:controlplane@127.0.0.1:15432/controlplane?sslmode=disable' \
  > configs/secrets/postgres-dsn
make run
```

启动后从另一终端执行 `curl --fail http://127.0.0.1:18888/healthz` 验证进程。`make migrate` 将 [001_schema.sql](migrations/001_schema.sql) 应用于全新的测试数据库。本地测试环境重启时保留凭据文件。存量安装见[发布附录](../context-kg/technical/operations/deployment.zh-CN.md)。

## 部署配置

服务默认读取 `/etc/lyra/control-plane.yaml` 中的 version 1 YAML。`--config` 指定文件，旧版 `-conf` 也接受包含 `config.yaml` 的目录。用 `server --config /path/to/control-plane.yaml --check-config` 校验文件和密钥，无需打开监听器或连接存储。相对路径以配置文件目录为准，两份字典也从该目录读取。

按目标环境设置 `environment`。通过相应的 `*_file` 字段提供完整 PostgreSQL DSN。凭据文件只允许服务账号读取，可按部署需要使用 `0600` 或 `0440` 权限。配置加密密钥为 64 位十六进制字符。内部 API 和网关回调 Token 须与 Gateway 部署一致。

CORS 与可信代理在 `server` 中配置，应用日志配置位于 `log`。Prometheus 查询地址使用 `data.prometheus`，链路导出使用 `observability.otlp.traces_endpoint`。[可观测性示例](../deploy/observability/README.md#中文)

## 集成边界

- **Gateway。** 两个服务共用 Redis。内部 Gateway 地址使用 `data.gateway_internal.base_url`。API Key 快照使用 `rl:apikey:{id}:cfg`，失效通知使用 `apikey:invalidate`。`rl` 前缀用于保持通信兼容。内部上游供应商 API 接受部署允许列表中的公共 HTTPS 主机。
- **目录源。** `data.model_catalog.base_url` 与 `data.model_catalog.api_key_file` 指向兼容 `GET /open/third/models` 的目录源。未配置时，演示目录为本地测试提供确定的元数据。访问供应商需单独配置供给。
- **运行时设置。** `system_configs` 保存 Chat 默认模型、登录允许列表和 WebSearch 集成。外部网关、模型目录、内部网关 URL 与 CORS 由文件管理，在内部管理 API 中只读。升级时将其实际生效值迁入 YAML，并保留原设置用于回退。
- **身份。** `integration` 与 `oidc` 分别配置成员分配和单点登录契约。[平台集成技术说明](../context-kg/technical/contracts/platform-integration.zh-CN.md)

## 内嵌控制台

Gin 公开监听器同时提供 React SPA 和 `/api/v1`。浏览器刷新 `/workspace` 会加载 SPA，API 路径保持 API 响应。应用通过 GORM 和 functional options 组装可选服务。

前端源码位于 `console/`。`make build` 安装锁定依赖并先构建 SPA，再编译 Go。Dockerfile 采用相同构建顺序。Go 二进制内嵌 `console/dist/client`，Node.js 仅在构建或 Vite 开发中使用。

浏览器通过 `/api/v1/console/config` 读取 `console.site_url` 与 `console.turnstile_site_key`。仓库根目录的 Vite 开发流程使用 `.local/deployment/current/native/console.dev.json`。单独开发时，Vite 读取可选的 `console/console.dev.json` 字段 `platformProxyTarget`、`port`、`apiDelayMs` 和 `apiDelayMatch`。如果以 Go 监听器作为统一入口，将 `console.dev_proxy_url` 设为 Vite 回环地址。

Workspace Chat 将对话和文件保存在按用户隔离的 IndexedDB 中。切换模型或渠道后，下次请求省略之前的附件，并保留可用的文本上下文。Chat 每条消息最多允许 4 个附件、每个文件最多 8 MiB、当前附件与纳入的历史附件共用 12 MiB 额度。Lyra 模型接受文本，序列化请求上限为 8 MiB。

## 用量与账单

`GET /api/v1/billing/records` 接受 `period=day|month`、格式为 `YYYY-MM-DD` 的 `from` 与 `to`，以及 `page`、`page_size`。记录按平台 IANA 时区聚合。每条记录包含 `period_start`、`period_end`、`timezone`、`requests`、`input_tokens`、`output_tokens`、十进制字符串 `amount_usd` 与 `currency: USD`。管理员读取全平台记录，成员读取自己的记录。

成员与 API Key 的花费上限采用以 UTC 为锚点的固定 1、7 和 30 天周期。修改上限保留锚点、已花金额及预留。每位用户最多有一把未删除的个人 Key，同时受成员和 Key 上限约束。

报价关联定义上游模型名、权重、token 限额和采购价格。供应商入资创建幂等账本流水。供给预留冻结成本上限，报告提交事务按实际用量完成结算。调用结果未知时，保留预留等待对账。可用余额已扣除所有冻结预留。

当前 Gateway 在快照启用 `supply_enabled` 时使用已鉴权的 `/inner/api/v1/supply/reserve-v2`，并在用量报告中携带 `supply_reservation_id`。本地供给每份预留对应一次上游推理。该路径禁用 Gateway 管理的多次调用 WebSearch，供应商原生工具在上游推理中执行。Gateway 仅在收到 HTTP 成功响应、`recorded=true` 且 `request_id` 匹配后确认请求。结算状态单独记录在 `settled`。[控制面与 Gateway 升级顺序](../context-kg/technical/operations/deployment.zh-CN.md#源码部署发布与升级)

## 验证与贡献

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

完成 `make migrate` 后，`python3 tools/run_local_smoke.py` 会启动、检查并停止临时服务。`python3 tools/smoke_test.py` 可用 Redis 验证夹具检查一次性 Compose 栈中已运行的服务。两者都可能创建测试账号与 Key。带 `integration` 标签的测试需要相应的依赖服务与配置。贡献规则见[组件贡献指南](CONTRIBUTING.md#中文)。

## 许可

[AGPL-3.0-only](LICENSE) · [许可说明](LICENSING.md#中文)
