# Gateway Control Plane

[English](README.md)

为 [AI Gateway](https://github.com/apigo-labs/ai-gateway) 提供可自托管的 Go 控制面，采用 **AGPL-3.0-only** 许可。

管理账号、个人与企业 Workspace、成员、API Key、模型目录与访问权限、路由策略、金额预算、用量、计费、通知，以及显式选择模型的普通 Chat 请求。PostgreSQL 保存权威状态；Redis 保存面向网关的 API Key 配置与失效通知。

开源版不包含 Lyra/VOHU 编排、官方模式、自定义组合、执行计费，以及 RPM、TPM 和并发请求限流。金额预算与账号安全保护继续保留。不存在重新开启已移除功能的隐藏开关。

## 本地开发

需要与 `go.mod` 匹配的 Go、Python 3、Docker Compose，并确保 15432、16379 端口可用。Compose 的凭据仅为本地开发示例，端口仅绑定回环地址。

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

公开监听端口默认为 18888。内部 API 和 Stripe Webhook 默认仅监听回环地址的 18889、18890 端口；对外发布时应分别配置恰当的网络访问控制。`/healthz` 仅表示进程健康，不证明真实模型调用、邮件送达或账单结算成功。

## 集成边界

- **网关：** 配置共享 Redis、回调 Token 和 `PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL`。API Key 快照使用 `rl:apikey:{id}:cfg`，失效通知使用 `apikey:invalidate`。历史键前缀是通信契约，不代表保留请求限流。可通过内部上游提供方 API 配置提供方凭据；访问私有网络时须明确配置允许的上游主机。
- **模型目录：** 使用 `PLATFORM_DATA_MODEL_CATALOG_BASE_URL` 和 `PLATFORM_DATA_MODEL_CATALOG_API_KEY` 配置兼容 `GET /open/third/models` 的目录源。未配置时提供确定性的演示目录；列出的模型不表示已经配置真实上游。
- **运行时配置：** `system_configs` 表保存 Stripe、OAuth、邮件、网关等集成配置，敏感字段使用配置密钥加密。经过鉴权的内部管理接口负责更新与重载；定义见 `internal/server/http.go` 和 `internal/biz/system_config.go`。
- **邮件与外部通知：** 本服务向 `event_outbox` 发布加密的 `mail.delivery` 和通知事件，需要独立且兼容的投递器完成送达。仅运行本仓库无法发送注册验证码、邀请及密码恢复邮件。浏览器验证码请求还需要 `TURNSTILE_SECRET` 和匹配的 Turnstile 客户端。本仓库不包含生产投递器凭据或部署文件。
- **计费：** 保留金额预算、钱包准入、用量记账和结算。Stripe、对象存储、指标后端及可选的 `billing.finalized` AMQPS 消费者，需要运营方提供配置；Compose 不启动这些外部服务。
- **密钥：** 所有部署环境均可使用环境变量或挂载 YAML。设置 `PLATFORM_BOOTSTRAP_SECRET_ID` 才启用 AWS Secrets Manager；Kubernetes 和生产环境不强制依赖它。

仓库包含后端服务，不包含浏览器界面、模型推理引擎或外部通知投递器。

## 验证与贡献

```sh
make build
make check
test -z "$(gofmt -l cmd internal pkg)"
```

执行 `make migrate` 后，`python3 tools/run_local_smoke.py` 会启动临时服务、完成测试并停止服务。也可以使用 `python3 tools/smoke_test.py` 在一次性 Compose 环境中验证已启动的本地服务，以 Redis 验证码夹具代替邮件投递，会创建测试账号与 API Key。带 `integration` 构建标签的集成测试需要明确配置服务；部分其它测试在缺少环境变量时会跳过。贡献规则见 [CONTRIBUTING.md](CONTRIBUTING.md)。中英文文档须保持等价，代码注释和提交信息使用英文。

## 许可

参阅未修改的 [LICENSE](LICENSE) 和 [LICENSING.md](LICENSING.md)。第三方依赖保留各自的许可证。
