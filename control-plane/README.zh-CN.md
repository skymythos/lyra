# Gateway Control Plane

[English](README.md)

为 [AI Gateway](https://github.com/apigo-labs/ai-gateway) 提供可自托管的 Go 控制面，采用 **AGPL-3.0-only** 许可。

管理账号、个人与企业 Workspace、成员、API Key、模型目录与访问权限、路由策略、金额预算、用量、计费、通知，以及显式选择模型的普通 Chat 请求。PostgreSQL 保存权威状态；Redis 保存面向网关的 API Key 配置与失效通知。

开源版不包含 Lyra/VOHU 编排、官方模式、自定义组合、执行计费，以及 RPM、TPM 和并发请求限流。金额预算与账号安全保护继续保留。不存在重新开启已移除功能的隐藏开关。

## 本地开发

推荐从大仓根目录执行 `make dev-control-plane` 或 `make dev`；`make up` 启动完整容器部署。以下旧的组件级 Compose 流程仅用于独立测试环境，勿与根部署共用端口。详见[根目录指南](../README.zh-CN.md)。

需要与 `go.mod` 匹配的 Go、Node.js 24+、Python 3、Docker Compose，并确保 15432、16379 端口可用。Compose 的凭据仅为本地开发示例，端口仅绑定回环地址。

```sh
docker compose up -d --wait
make migrate
cp .env-example .env-dev
```

生成独立密钥并写入 `.env-dev`。分别执行 `openssl rand -hex 32`，为 JWT 密钥、内部 API Token、MFA 加密密钥、配置加密密钥、网关回调 Token 生成不同的值。MFA 与配置密钥必须恰好为 64 位十六进制字符。内部 Token 与网关回调 Token 应和网关配置保持一致。不要提交此文件。

```sh
make run
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` 将权威 Schema 应用到本地 Compose 数据库，面向全新安装，不是从已有商业版 Platform 数据库自动迁移的工具。`configs/config.yaml` 支持 `${VARIABLE:default}` 环境变量替换。进程默认加载 `.env-dev`；`PLATFORM_ENV=production` 选择 `.env-pro` 并启用严格启动校验。进程中已有的环境变量优先。

公开监听端口默认为 18888。内部 API 默认使用独立的回环监听器；对外发布时应分别配置恰当的网络访问控制。`/healthz` 仅表示进程健康，不证明真实模型调用、邮件送达或采购结算成功。

## 集成边界

- **网关：** 配置共享 Redis、回调 Token 和 `PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL`。API Key 快照使用 `rl:apikey:{id}:cfg`，失效通知使用 `apikey:invalidate`。历史键前缀是通信契约，不代表保留请求限流。可通过内部上游提供方 API 配置提供方凭据；上游必须使用部署允许列表中的公共 HTTPS 主机。
- **模型目录：** 使用 `PLATFORM_DATA_MODEL_CATALOG_BASE_URL` 和 `PLATFORM_DATA_MODEL_CATALOG_API_KEY` 配置兼容 `GET /open/third/models` 的目录源。未配置时提供确定性的演示目录；列出的模型不表示已经配置真实上游。
- **运行时配置：** `system_configs` 表保存 Stripe、OAuth、邮件、网关等集成配置，敏感字段使用配置密钥加密。经过鉴权的内部管理接口负责更新与重载；定义见 `internal/server/http.go` 和 `internal/biz/system_config.go`。
- **邮件与外部通知：** 本服务向 `event_outbox` 发布加密的 `mail.delivery` 和通知事件，需要独立且兼容的投递器完成送达。仅运行本仓库无法发送注册验证码、邀请及密码恢复邮件。浏览器验证码请求还需要 `TURNSTILE_SECRET` 和匹配的 Turnstile 客户端。本仓库不包含生产投递器凭据或部署文件。
- **费用控制：** 管理员为成员和 API Key 分配 USD 花费上限。开源控制台和供给路径记录用量并结算冻结的供应商采购成本；不提供用户钱包、充值、结账、发票、支付或订阅流程。供应商采购余额是独立账本。可选的指标和通知集成需要运营方提供配置，Compose 不启动它们。
- **密钥：** 所有部署环境均可使用环境变量或挂载 YAML。设置 `PLATFORM_BOOTSTRAP_SECRET_ID` 才启用 AWS Secrets Manager；Kubernetes 和生产环境不强制依赖它。

仓库包含 Gin/GORM 后端与内嵌 React SPA；模型推理引擎及外部通知投递器是独立服务。

## 验证与贡献

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

执行 `make migrate` 后，`python3 tools/run_local_smoke.py` 会启动临时服务、完成测试并停止服务。也可以使用 `python3 tools/smoke_test.py` 在一次性 Compose 环境中验证已启动的本地服务，以 Redis 验证码夹具代替邮件投递，会创建测试账号与 API Key。带 `integration` 构建标签的集成测试需要明确配置服务；部分其它测试在缺少环境变量时会跳过。贡献规则见 [CONTRIBUTING.md](CONTRIBUTING.md)。中英文文档须保持等价，代码注释和提交信息使用英文。

## 许可

参阅未修改的 [LICENSE](LICENSE) 和 [LICENSING.md](LICENSING.md)。第三方依赖保留各自的许可证。


## 内嵌 Workspace 控制台

管理员为成员和 API Key 分配以 USD 计量的固定 1、7、30 天花费上限，周期从 UTC 锚点开始。修改上限保留锚点、已用金额及预留。个人 Key 同时受成员与 Key 上限约束，每位 Workspace 成员至多拥有一把未删除的个人 Key；独立 Workspace Key 不绑定成员，只执行自身上限。成员不能修改这些上限。

启动服务后访问 `http://127.0.0.1:18888/login`。现有公共监听端口同时提供 SPA 与 `/api/v1`，支持浏览器直接刷新 `/workspace`。界面保留原有 React Router、Tailwind 和共享组件体系，包含登录、Workspace 概览、API Key、路由、健康、用量、日志、审计、企业、账单、邀请和个人资料页面。供应商账户、模型采购价格及余额流水沿用同一 Workspace 导航扩展。沿用现有账号创建、会话与 MFA 规则，不引入默认管理员账号密码。

接口健康与 Token 趋势需要配置监控数据源。尚未接入时，页面明确展示不可用状态并停止自动重试，不把缺失监控数据展示为零用量。

前端源码位于 `console/`。`make build` 自动安装锁文件依赖并先编译控制台，再编译 Go。构建后的 `console/dist/client` 资源嵌入 Go 二进制，运行时不需要 Node.js 进程；Dockerfile 先构建 SPA，再编译 Go。API 路径不会回退为 HTML。Gin、GORM 与显式应用组装替代 Kratos 和 Wire，可选组件使用 functional options。

供应商账户属于 Workspace，可以服务多个模型。每个模型与供应商的报价关联独立配置上游模型名、优先级、输入/输出上限，以及每百万输入、输出和缓存输入 Token 的 USD 价格。这些是采购成本，不是用户收费价格。添加供应商前，通过 `PLATFORM_DATA_PROVIDER_UPSTREAM_ALLOWED_HOSTS` 配置部署允许的公共 HTTPS 域名。凭据加密保存，公开接口只返回是否已配置。

增加供应商采购资金会记录幂等流水，不会发起付款。调用按优先级选择可用供应商，跳过余额不足的账户，按配置上界冻结成本预留费用，再通过持久化用量 outbox 结算实际采购费。界面显示扣除预留后的**可用余额**；结算流水可能退回未使用的预留，这不是收入。结果未知时保留预留额度等待对账。需使用配套的 `ai-gateway` 构建：身份快照中的 `workspace_supply_enabled` 标志要求网关使用经过认证的 `/inner/api/v1/workspace-supply/reserve` 契约，并在用量报告中携带 `supply_reservation_id`。

本地供给路径的每份预留对应一次上游推理。该路径拒绝网关管理的多次调用 WebSearch；现有旧路径行为保留。单次推理中由供应商原生执行的工具仍由供应商负责。不得将供应商采购价格呈现为用户零售价格。
