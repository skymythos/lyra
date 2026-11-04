# Gateway Control Plane

[English](README.md)

为 [AI Gateway](https://github.com/apigo-labs/ai-gateway) 提供可自托管的 Go 控制面，采用 **AGPL-3.0-only** 许可。

管理由管理员开通的账号、用户、API Key、模型目录与访问权限、路由策略、金额预算、用量、结算、以及显式选择模型的普通 Chat 请求。PostgreSQL 保存权威状态；Redis 保存面向网关的 API Key 配置与失效通知。

控制面支持管理员配置 Lyra 组合与 Auto 模型、成员查看执行记录，并对每次底层供给调用正常结算。Engine 报告仅汇总执行，不重复收费，详见 [Lyra 指南](../docs/lyra.zh-CN.md)。VOHU 以及 RPM、TPM 和并发请求限流仍不属于本版本。金额预算与账号安全保护继续保留。

## 本地开发

推荐从大仓根目录执行 `make dev-control-plane` 或 `make dev`；`make up` 启动完整容器部署。以下旧的组件级 Compose 流程仅用于独立测试环境，勿与根部署共用端口。详见[根目录指南](../README.zh-CN.md)。

需要与 `go.mod` 匹配的 Go、Node.js 24+、Python 3、Docker Compose，并确保 15432、16379 端口可用。Compose 的凭据仅为本地开发示例，端口仅绑定回环地址。

```sh
docker compose up -d --wait
make migrate
cp .env-example .env-dev
```

生成独立密钥并写入 `.env-dev`。分别执行 `openssl rand -hex 32`，为 JWT 密钥、内部 API Token、配置加密密钥、网关回调 Token 生成不同的值。配置加密密钥必须恰好为 64 位十六进制字符。内部 Token 与网关回调 Token 应和网关配置保持一致。不要提交此文件。

```sh
make run
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` 将权威 Schema 应用到本地 Compose 数据库，面向全新安装，不是从已有商业版 Platform 数据库自动迁移的工具。 Schema 不包含示例数据及支付、订阅、充值、退款、发票、企业审批或账单导出表；法律文档、资讯、公告、折扣与邀请流程也已排除。单实例的用量统一写入普通表 `usage_records`，并归属到 `user_id`；日/月账单按平台时区汇总精确费用。Platform 不运行后台业务任务。保留密码认证、供应商采购、花费上限与用量结算。`configs/config.yaml` 支持 `${VARIABLE:default}` 环境变量替换。进程默认加载 `.env-dev`；`PLATFORM_ENV=production` 选择 `.env-pro` 并启用严格启动校验。进程中已有的环境变量优先。

公开监听端口默认为 18888。内部 API 默认使用独立的回环监听器；对外发布时应分别配置恰当的网络访问控制。`/healthz` 仅表示进程健康，不证明真实模型调用、邮件送达或采购结算成功。

## 集成边界

- **网关：** 配置共享 Redis、回调 Token 和 `PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL`。API Key 快照使用 `rl:apikey:{id}:cfg`，失效通知使用 `apikey:invalidate`。历史键前缀是通信契约，不代表保留请求限流。可通过内部上游提供方 API 配置提供方凭据；上游必须使用部署允许列表中的公共 HTTPS 主机。
- **模型目录：** 使用 `PLATFORM_DATA_MODEL_CATALOG_BASE_URL` 和 `PLATFORM_DATA_MODEL_CATALOG_API_KEY` 配置兼容 `GET /open/third/models` 的目录源。未配置时提供确定性的演示目录；列出的模型不表示已经配置真实上游。
- **运行时配置：** `system_configs` 表保存网关集成配置，敏感字段使用配置密钥加密。经过鉴权的内部管理接口负责更新与重载；定义见 `internal/server/http.go` 和 `internal/biz/system_config.go`。
- **费用控制：** 管理员为成员和 API Key 分配 USD 花费上限。开源控制台和供给路径记录用量并结算冻结的供应商采购成本；不提供用户钱包、充值、结账、发票、支付或订阅流程。供应商采购余额是独立账本。可选指标集成需要运营方提供配置，Compose 不启动它们。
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


## 内嵌平台控制台

管理员为成员和 API Key 分配以 USD 计量的固定 1、7、30 天花费上限，周期从 UTC 锚点开始。修改上限保留锚点、已用金额及预留。个人 Key 同时受用户与 Key 上限约束，每位用户至多拥有一把未删除的个人 Key。用户不能修改这些上限。

启动服务后访问 `http://127.0.0.1:18888/login`。现有公共监听端口同时提供 SPA 与 `/api/v1`，支持浏览器直接刷新 `/workspace`。界面保留原有 React Router、Tailwind 和共享组件体系，包含登录、平台概览、API Key、路由、健康、用量、日志、审计、成员、账单和个人资料页面。供应商账户、模型采购价格及余额流水沿用同一平台导航扩展。管理员创建账号；用户可登录和修改密码，不引入默认管理员账号密码。

接口健康与 Token 趋势需要配置监控数据源。尚未接入时，页面明确展示不可用状态并停止自动重试，不把缺失监控数据展示为零用量。

前端源码位于 `console/`。`make build` 自动安装锁文件依赖并先编译控制台，再编译 Go。构建后的 `console/dist/client` 资源嵌入 Go 二进制，运行时不需要 Node.js 进程；Dockerfile 先构建 SPA，再编译 Go。API 路径不会回退为 HTML。Gin、GORM 与显式应用组装替代 Kratos 和 Wire，可选组件使用 functional options。

供应商账户属于唯一的平台实例，可以服务多个模型。每个模型与供应商的报价关联独立配置上游模型名、权重、输入/输出上限，以及每百万输入、输出和缓存输入 Token 的 USD 价格。这些是采购成本，不是用户收费价格。凭据加密保存，公开接口只返回是否已配置。

增加供应商采购资金会记录幂等流水，不会发起付款。调用按优先级选择可用供应商，跳过余额不足的账户，按配置上界冻结成本预留费用，再在用量上报请求的事务内结算实际采购费，提交后才确认成功。网关同步等待单条用量报告响应；只有 Platform 返回 HTTP 成功、`recorded=true` 且 `request_id` 匹配后，才确认请求成功；不要求 `settled=true`。网关没有本地 outbox 或后台送达，进程崩溃后无法恢复未上报的请求。界面显示扣除预留后的**可用余额**；结算流水可能退回未使用的预留，这不是收入。结果未知时保留预留额度等待对账。需使用配套的 `ai-gateway` 构建：身份快照中的 `supply_enabled` 标志要求网关使用经过认证的 `/inner/api/v1/supply/reserve` 契约，并在用量报告中携带 `supply_reservation_id`。

本地供给路径的每份预留对应一次上游推理。该路径拒绝网关管理的多次调用 WebSearch；现有旧路径行为保留。单次推理中由供应商原生执行的工具仍由供应商负责。不得将供应商采购价格呈现为用户零售价格。
