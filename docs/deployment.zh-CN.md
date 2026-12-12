# 部署

[English](deployment.md)

所有命令均在仓库根目录执行。同一份 Go 和 Rust 源码生成两个可独立部署的镜像，控制台嵌入 Go 镜像。

Kubernetes 部署见[独立 Helm Chart 与显式迁移镜像](kubernetes.zh-CN.md)。

## 本地体验

需要 Docker、Compose v2+、Make、Python 3.11+ 和 PyYAML 6。容器内提供应用构建工具链。

```sh
make up
make smoke
make status
```

新装时 `make up` 准备 `.local/deployment/current/`、构建镜像并等待依赖就绪。空 PostgreSQL 卷会执行 `001_schema.sql`。已有数据库须单独审查升级步骤，旧配置在首次启动前转换。

每个进程读取一份带版本的 YAML。当前目录下有 `native/`、`compose/` 两套配置及独立的 `secrets/`。控制面读取 `control-plane.yaml`。新装的 `gateway.yaml` 默认由一个 Rust 进程运行 Gateway 和 Engine（`mode: all`）。需要分离时，首次启动前执行 `python3 scripts/init_env.py --layout split`，会额外生成 `engine.yaml`。仅推理选择 `--layout gateway-only`。重复初始化会保留已有布局和凭据。修改文件后重启相关服务，应用环境变量无法覆盖文件。

控制面的公开入口是 `127.0.0.1:18888`，网关入口是 `127.0.0.1:8080`。只有开发覆盖配置发布数据库端口，且仅绑定回环地址。内部 HTTP `18889` 与网关指标 `9090` 留在部署网络内。鉴权的用量回报 URL 包含完整 `/inner/api/v1/gateway/usage/report` 路径；网关通过这个后缀推导预留接口地址。

PostgreSQL、Redis AOF 和 Engine 报告使用持久命名卷。网关用量同步回报，无本地持久队列。`make down` 保留卷。安全备份当前目录和密钥文件，替换加密密钥可能导致已保存的凭据无法解密。需要保留数据时禁止执行 `docker compose down -v`。不同工作副本使用不同的项目名、端口和实例 ID。

## 单机 HTTPS 部署

将两个域名指向服务器，开放 80 和 443 端口，应用端口保持回环绑定。新装执行以下命令。已有文件配置的部署先编辑 `compose/Caddyfile` 和 `compose/control-plane.yaml` 的公开来源，再执行第二条命令。

```sh
python3 scripts/init_env.py --console-domain console.example.com --gateway-domain gateway.example.com
python3 scripts/dev.py compose --tls up -d --build --wait --wait-timeout 180
```

Caddy 分别代理控制台与网关，及时刷新网关响应而不缓冲，并持久保存证书状态。自动公共 TLS 需要正确的 DNS、可访问的验证端口和持久证书存储。域名所有权与证书签发必须在目标服务器验证，本地容器冒烟不覆盖公共 ACME。[Caddy HTTPS 要求](https://caddyserver.com/docs/automatic-https)、[反向代理流式响应](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

已有入口代理时可以复用它，分别转发两个公开监听器。依赖转发的客户端 IP 前，按实际网络拓扑配置可信代理 CIDR 和跳数；基础部署保留服务的保守默认值。内部 API 与 Redis 必须保持私有访问。

这一步启动软件，第三方集成需另行配置。沿用现有注册流程创建账号，按需接入 Turnstile 和外部邮件投递器，并配置允许的公共 HTTPS 供应商、采购资金及 API Key。监控可选，但需要数据源。部署不创建默认管理员、真实供应商凭据或邮件投递器。详见[控制面集成边界](../control-plane/README.zh-CN.md#集成边界)。

## 可复现发布与升级

先备份 PostgreSQL、Redis、报告卷、密钥和旧部署文件。保留 Compose 项目名和卷名。使用 `make images` 基于同一提交构建镜像，发布后在 `compose/settings.yaml` 的 `images.control-plane` 和 `images.gateway` 固定 digest。

### 转换旧版安装

保留原来的 `.env`、Compose 文件与镜像用于回退。将实际生效的 `llm_gateway`、`model_catalog`、`gateway_internal` 和 `web_security` 配置导出到私有文件。准备好本机构建工具后，从仓库根目录生成候选配置。

```sh
make build
python3 scripts/upgrade_lyra.py --legacy-env .env --system-config /secure/effective-system-config.yaml
```

数据库无覆盖值时，将 `--system-config …` 替换为 `--confirm-no-system-overrides`。如有自定义 Compose 生效配置或网关参数，通过 `--legacy-compose-config` 和 `--gateway-args-file` 提供。所有导出文件须保密。检查候选内容，保持分离布局，执行 `python3 scripts/upgrade_lyra.py --activate-candidate <candidate-directory>`。两个二进制校验配置后再切换当前目录链接。新进程忽略旧环境变量。回退时成套恢复旧配置与旧镜像。

已使用预构建镜像的 HTTPS 部署，审查数据库升级后执行以下命令。

```sh
python3 scripts/dev.py compose --tls pull
python3 scripts/dev.py compose --tls up -d --no-build --wait --wait-timeout 180
make smoke
```

独立执行经过审查的数据库升级，初始化 Schema 仅适用于新库。替换旧版网关前，用旧版本排空待上报用量或人工核对。新版不会读取旧队列或自动补报。替换期间保持协议兼容。回滚镜像不会回滚数据库。停止或升级 TLS 部署时使用相同的 Compose 文件组合。[Compose 单机部署](https://docs.docker.com/compose/how-tos/production/)

使用 Compose 时，备份 PostgreSQL 并启动现有数据库后，在仓库根目录运行 `make migrate-upgrade`，按顺序执行 003–012 迁移。每个迁移独立事务，遇错立即停止。其他部署方式应按相同顺序执行这些 SQL 文件。

使用供应预留 v2 契约前，先执行 003–012 迁移并升级控制面，再升级 Gateway。新版 Gateway 要求 v2 预留接口，不会回退到旧接口；旧版 Gateway 仍可使用已升级控制面的 v1 接口。

## 旧版网关 outbox 维护

当前网关不使用或读取 outbox。[网关构建与存储](gateway-build-storage.md#中文)
中的独立转换工具仅用于旧版本间的历史数据转换，不属于当前版本升级流程。待上报记录排空或人工核对前，请保留旧卷和数据；不要假定新版网关会重放它们。

## Kubernetes

使用 [Helm Chart 和显式迁移任务](kubernetes.zh-CN.md)。复用已有数据库、Redis、凭据和报告卷。替换卷的写入进程前先排空已接收请求。

## 检查覆盖范围

- `make build`：从源码完成控制台、Go 和 Rust 的本地编译。
- `make verify`：执行原有单元、集成检查及仓库规范检查；Rust 容器测试需要 Docker。
- `make smoke`：两个服务的监听器、嵌入的 HTML/JS/CSS 与未鉴权拒绝，不调用收费上游或验证邮件送达。
- `control-plane/compose.yaml`：仅为已有的一次性控制面冒烟工具保留。产品部署使用 `deploy/compose.yaml`；两个环境不能同时占用相同的数据库端口。
