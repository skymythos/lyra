# AI Gateway

[English](README.md)

AI Gateway 将 Rust 推理网关、Go 控制面和内嵌 React 控制台放在同一个仓库中，采用 **AGPL-3.0-only** 许可。

```text
gateway/                 Rust traffic handling, protocols and synchronous usage reporting
crates/lyra-engine/       Complete Rust Lyra orchestration engine library
control-plane/           Go identity, configuration, supply and settlement
  console/               React console embedded in the Go server
deploy/                  Compose deployment and local dependency overrides
scripts/                 Environment initialization, native development and smoke checks
tools/mock-llm-provider/  Local protocol test upstream
Cargo.toml               Shared Rust workspace and release profile
Makefile                 Product-wide build, test and deployment commands
```

PostgreSQL 归控制面所有。网关从 Redis 读取身份与路由投影，通过鉴权的内部接口预留额度和回报用量。每个完成的请求都等待用量报告确认后才会作为成功返回。保留组件边界及现有业务规则。

## 快速部署

安装 Docker、Compose v2 或更新版本、Make 和 Python 3.11 或更新版本。在仓库根目录运行：

```sh
make up
make smoke
```

第一条命令创建被 Git 忽略的 `.env`，或为已有文件补充缺失的 Lyra 配置而不轮换原有值；随后构建两个镜像，在空 PostgreSQL 卷上初始化 Schema，并等待五个服务健康。后续运行保留密钥和数据。首次镜像构建需要下载工具链与依赖，可能耗时数分钟。

- 控制台与管理 API：<http://127.0.0.1:18888>
- 推理网关：<http://127.0.0.1:8080>
- 状态、日志、停止：`make status`、`make logs`、`make down`。

端口默认绑定回环地址。部署不发布 PostgreSQL、Redis、控制面内部接口和指标端口。`make down` 保留命名卷。备份数据时一并妥善保存 `.env`，尤其是其中的加密密钥。

## 首次使用

服务全部健康后，打开控制台 <http://127.0.0.1:18888>，按下面路径走一遍；推理网关随后在 8080 端口对外服务。

1. **创建管理员**。系统尚无管理员时，登录页会呈现一次性的初始化卡片，不可跳过；完成后即可登录。控制台不提供默认凭据。
2. **添加供应商**。打开供应商管理，从预置模板（OpenAI、Anthropic、Gemini、DeepSeek、Kimi、GLM、StepFun、SiliconFlow、OpenRouter 或自定义地址）创建并粘贴供应商的 API Key。上游提供余额查询接口的模板会显示刷新按钮，可读取上游余额并一次确认同步到登记值。通过充值登记采购资金：供应商余额大于零时，其报价才会进入选路。
3. **导入模型**。在供应商详情里拉取上游目录并导入要对外服务的模型；每次导入都会以采购价绑定一份报价。绑定完成的模型会出现在全局模型中。
4. **复制你的 API Key**。每位成员（包括初始化管理员）创建时都会自动获得一把固定个人 Key（`sk-apg-...`），明文仅本人可见。打开 API 密钥页复制你的 Key。
5. **调用网关**。把任意 OpenAI 兼容客户端指向 8080 端口，或直接测试：

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-apg-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"your-model","messages":[{"role":"user","content":"Hello"}]}'
```

Anthropic 兼容客户端使用同一把 Key 访问 `/v1/messages`。[平台控制台指南](docs/platform-console.md#中文)详细介绍成员、逻辑模型与供应商绑定、花费上限、用量记录、日月账单与监控。

使用同一把 Key 调用 `GET /v1/models`，可发现已授权模型。每项包含协议能力和已启用的网关工具；目录元数据可用时，还返回容量、输入输出模态、计价单位、价格 JSON 原文和分时价格。`owned_by` 表示配置的模型厂商（导入模型的厂商信息优先于目录厂商分类），缺失时为 `unknown`，不表示某次请求选中的采购供应商。未知或为零的容量字段省略。元数据通过 Redis API Key 快照投影，不扩大模型授权范围。旧快照缺少元数据时仍可返回授权列表；刷新控制面快照后即可填充新增详情。

唯一的 PostgreSQL Schema 用于全新安装，不包含示例账号及支付、订阅、退款或发票定义；法律文档、资讯、公告、价格折扣与邀请流程也已排除。单实例的用量统一写入 `usage_records`，并归属到 `user_id` 与 API Key。保留密码认证、供应商采购、花费上限与用量结算，不负责迁移已有商业版数据库。

邮件投递需要外部投递器。服务器部署、TLS、升级与 Kubernetes 方案见[部署指南](docs/deployment.zh-CN.md)。

## 本地开发

使用 Go 1.26.10（模块最低版本记录在 `control-plane/go.mod`）、Rust 1.94.0、Node.js 24+、Python 3.11+、Make，以及原生 C 工具链与 CMake。仅独立的旧 outbox 转换工具需要 C++20 和 Clang/libclang。Rust 工具链固定在根目录。依赖服务和容器测试需要 Docker，`make build` 本身无需 Docker。

```sh
make doctor
make build
make dev
```

`make build` 先编译控制台，再将其嵌入 `control-plane/bin/server`，并构建 `target/debug/tclaw-gateway` 及 Rust 测试工具。`make release` 构建优化后的网关。各语言保留原生锁文件；仓库包含一个 Go module、一个 npm package 和主 Rust workspace。旧 outbox 转换工具使用隔离的 Rust workspace 和锁文件，因此普通构建不编译 RocksDB。参见[网关构建与存储](docs/gateway-build-storage.md#中文)。

`make dev` 在容器中启动 PostgreSQL 与 Redis，在宿主机运行 Go 服务、Rust 网关、Lyra Engine 和 Vite。Vite 提供 <http://127.0.0.1:5173>，并将 API 请求代理到 Go 服务。Ctrl-C 仅停止开发进程，依赖容器继续保留。切换到本地开发前先停止完整容器部署，释放应用端口。

使用 `make dev-control-plane`、`make dev-gateway`、`python3 scripts/dev.py lyra-engine` 或 `make dev-console` 单独开发组件。Go 和 Rust 改动后需要重启进程，Vite 自动刷新前端。通过生成的 `.env` 调整端口；多个独立工作副本需要使用不同的 Compose 项目名、端口和网关实例 ID。

## Lyra 模型

Compose 默认使用共享 Rust 镜像启动独立 Lyra Engine。管理员可在控制台基于已有供给创建组合及 Auto 模型；获授权成员可在 Chat 选择模型，或通过 OpenAI Chat Completions、Responses 和 Anthropic Messages 调用 `lyra/<slug>`。每次底层模型调用均走网关正常的预留与用量结算；Engine 报告仅汇总执行，不重复收费。本版本不开放 `AI_GATEWAY_MODE=combined`。

设置、授权、报告与升级见 [Lyra 指南](docs/lyra.zh-CN.md)，配置与测试见 [Engine 参考](crates/lyra-engine/README.zh-CN.md)。这些能力本身不代表真实供应商调用或部署验收已经完成。

## 验证

```sh
make verify
make up
make smoke
```

验证包含前端 lint、测试与类型检查，Go 格式、vet 与测试，Rust 格式、Clippy 与测试，以及仓库检查。Rust 集成测试需要可用的 Docker。验证还会运行 `make verify-usage-settlement`，使用独立 PostgreSQL/Redis、真实服务和模拟供应商检查确认丢失与幂等结算。组件专用集成测试可能需要独立夹具；健康检查不能证明真实供应商调用或结算成功。

组件文档：[网关](gateway/README.zh-CN.md)、[控制面](control-plane/README.zh-CN.md)、[模拟上游](tools/mock-llm-provider/README.md)。贡献规则见 [CONTRIBUTING.md](CONTRIBUTING.md) 和 [AGENTS.md](AGENTS.md)。保留未修改的 [LICENSE](LICENSE)，许可说明见 [LICENSING.md](LICENSING.md)。
