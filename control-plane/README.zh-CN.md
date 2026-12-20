# Gateway Control Plane

[English](README.md)

为 [Lyra](../README.zh-CN.md) 提供可自托管的 Go 控制面，采用 **AGPL-3.0-only** 许可。

管理由管理员开通的账号、用户、API Key、模型目录与访问权限、路由策略、金额预算、用量、结算、以及显式选择模型的普通 Chat 请求。PostgreSQL 保存权威状态；Redis 保存面向网关的 API Key 配置与失效通知。

控制面支持管理员配置 Lyra 组合与 Auto 模型、成员查看执行记录，并对每次底层供给调用正常结算。Engine 报告仅汇总执行，不重复收费，详见 [Lyra 指南](../context-kg/business/lyra.zh-CN.md)。VOHU 以及 RPM、TPM 和并发请求限流仍不属于本版本。金额预算与账号安全保护继续保留。

## 工作区对话

可以按厂商或渠道搜索模型。输入框会显示当前模型和渠道支持的思考档位，选择“自动”时沿用模型默认设置。Lyra 使用默认思考设置，支持文本和 UTF-8 文本文件。

点击 **+**、拖入文件或粘贴截图即可添加附件。文本和图片可预览，PDF 可下载。图片和 PDF 输入需要模型支持。每条消息最多添加 4 个文件，单个不超过 8 MiB，本次消息与随附历史中的文件合计不超过 12 MiB。Lyra 还要求整个请求序列化后不超过 8 MiB。

浏览器按用户将会话、设置和附件保存在 IndexedDB 中。发送时，当前消息和近期上下文会传给服务端处理。切换模型或渠道后，下一次请求会排除之前的附件。历史文本仍可能随请求发送，包括提及文件内容的回复。要排除全部历史上下文，请新建会话。

## 本地开发

推荐从大仓根目录执行 `make dev-control-plane` 或 `make dev`；`make up` 启动完整容器部署。以下旧的组件级 Compose 流程仅用于独立测试环境，勿与根部署共用端口。详见[根目录指南](../README.zh-CN.md)。

需要与 `go.mod` 匹配的 Go、Node.js 24+、Python 3、Docker Compose，并确保 15432、16379 端口可用。Compose 的凭据仅为本地开发示例，端口仅绑定回环地址。

组件示例读取 [`configs/config.yaml`](configs/config.yaml)。启动独立安装前生成一次本地凭据文件，重启时继续使用。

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
curl --fail http://127.0.0.1:18888/healthz
```

`make migrate` 将权威 Schema 应用到本地 Compose 数据库，面向全新安装，不是从已有商业版 Platform 数据库自动迁移的工具。 Schema 不包含示例数据及支付、订阅、充值、退款、发票、企业审批或账单导出表；法律文档、资讯、公告、折扣与邀请流程也已排除。单实例的用量统一写入普通表 `usage_records`，并归属到 `user_id`；日/月账单按平台时区汇总精确费用。Platform 不运行后台业务任务。保留密码认证、供应商采购、花费上限与用量结算。

公开监听端口默认为 18888。内部 API 默认使用独立的回环监听器；对外发布时应分别配置恰当的网络访问控制。`/healthz` 仅表示进程健康，不证明真实模型调用、邮件送达或采购结算成功。

## 部署配置

服务默认读取 `/etc/lyra/control-plane.yaml` 下的版本 1 YAML。使用 `--config` 指定文件。兼容选项 `-conf` 也接受包含 `config.yaml` 的目录。重启前使用 `server --config /path/to/control-plane.yaml --check-config` 验证。检查读取同目录的两份字典和密钥文件，相对路径以主文件目录为准，期间不监听端口、不连接存储。容器在 `/etc/lyra` 自带两份字典。

显式设置 `environment`。省略时使用默认校验策略。使用相应的 `*_file` 字段引用凭据，PostgreSQL DSN 文件提供含主机、用户名和数据库名的完整连接串。密钥文件需允许服务账号读取，其他用户不可访问，例如权限 `0600` 或 `0440`。内部 API Token 和网关回调 Token 与网关部署保持一致，配置加密密钥必须为 64 位十六进制字符。

在 `server` 配置 CORS 与可信代理，在 `log` 配置应用日志，在 `data.prometheus` 配置 Prometheus 查询地址。通过 `observability.otlp.traces_endpoint` 启用追踪导出。可选平台集成和 OIDC 分别用 `integration` 和 `oidc` 配置。身份提供方若使用回环 HTTP，须指定本地环境并显式启用 `oidc.allow_http`。

## 集成边界

- **网关：** 配置共享 Redis、回调 Token 和 `data.gateway_internal.base_url`。API Key 快照使用 `rl:apikey:{id}:cfg`，失效通知使用 `apikey:invalidate`。历史键前缀是通信契约，不代表保留请求限流。可通过内部上游提供方 API 配置提供方凭据；上游必须使用部署允许列表中的公共 HTTPS 主机。
- **模型目录：** 使用 `data.model_catalog.base_url` 和 `data.model_catalog.api_key_file` 配置兼容 `GET /open/third/models` 的目录源。未配置时提供确定性的演示目录；列出的模型不表示已经配置真实上游。
- **运行时配置。** `system_configs` 保存 Chat 默认模型、登录允许列表和 WebSearch 集成。内部管理接口将外部网关、模型目录、内部网关地址和 CORS 标为文件管理、只读。升级前将这四项当前生效值迁入 YAML，保留原数据库记录用于回退。
- **费用控制：** 管理员为成员和 API Key 分配 USD 花费上限。开源控制台和供给路径记录用量并结算冻结的供应商采购成本；不提供用户钱包、充值、结账、发票、支付或订阅流程。供应商采购余额是独立账本。可选指标集成需要运营方提供配置，Compose 不启动它们。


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

通过 `console.site_url` 和 `console.turnstile_site_key` 配置控制台的公开站点元数据和验证组件。浏览器从同源的 `/api/v1/console/config` 读取这两个字段。大仓的 Vite 开发环境使用 `.local/deployment/current/native/console.dev.json`。控制面独立开发时，可在 `console/console.dev.json` 中设置 `platformProxyTarget`、`port`、`apiDelayMs` 或 `apiDelayMatch`。需要以 Go 监听器作为开发环境的单一访问入口时，将 `console.dev_proxy_url` 设置为 Vite 的回环地址。

接口健康与 Token 趋势需要配置监控数据源。尚未接入时，页面明确展示不可用状态并停止自动重试，不把缺失监控数据展示为零用量。

前端源码位于 `console/`。`make build` 自动安装锁文件依赖并先编译控制台，再编译 Go。构建后的 `console/dist/client` 资源嵌入 Go 二进制，运行时不需要 Node.js 进程；Dockerfile 先构建 SPA，再编译 Go。API 路径不会回退为 HTML。Gin、GORM 与显式应用组装替代 Kratos 和 Wire，可选组件使用 functional options。

供应商账户属于唯一的平台实例，可以服务多个模型。每个模型与供应商的报价关联独立配置上游模型名、权重、输入/输出上限，以及每百万输入、输出和缓存输入 Token 的 USD 价格。这些是采购成本，不是用户收费价格。凭据加密保存，公开接口只返回是否已配置。

增加供应商采购资金会记录幂等流水，不会发起付款。调用按优先级选择可用供应商，跳过余额不足的账户，按配置上界冻结成本预留费用，再在用量上报请求的事务内结算实际采购费，提交后才确认成功。网关同步等待单条用量报告响应；只有 Platform 返回 HTTP 成功、`recorded=true` 且 `request_id` 匹配后，才确认请求成功；不要求 `settled=true`。网关没有本地 outbox 或后台送达，进程崩溃后无法恢复未上报的请求。界面显示扣除预留后的**可用余额**；结算流水可能退回未使用的预留，这不是收入。结果未知时保留预留额度等待对账。需使用配套的 `ai-gateway` 构建：身份快照中的 `supply_enabled` 标志要求网关使用经过认证的 `/inner/api/v1/supply/reserve` 契约，并在用量报告中携带 `supply_reservation_id`。

本地供给路径的每份预留对应一次上游推理。该路径拒绝网关管理的多次调用 WebSearch；现有旧路径行为保留。单次推理中由供应商原生执行的工具仍由供应商负责。不得将供应商采购价格呈现为用户零售价格。
