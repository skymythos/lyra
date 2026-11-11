# 部署

[English](deployment.md)

所有命令均在仓库根目录执行。同一份 Go 和 Rust 源码生成两个可独立部署的镜像，控制台嵌入 Go 镜像。

Kubernetes 部署见[独立 Helm Chart 与显式迁移镜像](kubernetes.zh-CN.md)。

## 本地体验

需要 Docker、Compose v2+、Make 和 Python 3.11+。这种方式无需在宿主机安装 Go、Rust 或 Node.js。

```sh
make up
make smoke
make status
```

`make up` 在 `.env` 不存在时创建它，或补充缺失的 Lyra 配置而不轮换已有值；随后构建镜像，启动 PostgreSQL 与 Redis，并等待控制面、Lyra Engine 和网关就绪。Compose 使用健康状态约束启动顺序；PostgreSQL 仅在数据卷为空时执行 `control-plane/migrations/001_schema.sql`。该初始化钩子不会自动升级已有数据库。[Compose 启动顺序](https://docs.docker.com/compose/how-tos/startup-order/)

控制面的公开入口是 `127.0.0.1:18888`，网关入口是 `127.0.0.1:8080`。只有开发覆盖配置发布数据库端口，且仅绑定回环地址。内部 HTTP `18889` 与网关指标 `9090` 留在部署网络内。鉴权的用量回报 URL 包含完整 `/inner/api/v1/gateway/usage/report` 路径；网关通过这个后缀推导预留接口地址。

PostgreSQL、Redis AOF 和 Lyra Engine 报告 outbox 使用持久命名卷。网关用量报告采用同步方式，不使用本地持久队列或送达目录。`make down` 停止容器并保留数据。备份时妥善保存 `.env`：替换加密密钥可能导致已保存的凭据无法解密。需要保留数据时不要执行 `docker compose down -v`。不同工作副本需要不同的 Compose 项目名、宿主机端口和网关实例 ID。

## 单机 HTTPS 部署

先验证本地部署。在服务器上执行 `make init` 生成 `.env`，写入两个由你管理的域名：

```dotenv
CONSOLE_DOMAIN=console.example.com
GATEWAY_DOMAIN=gateway.example.com
```

将 DNS 指向服务器，开放 80/443 端口。保留 `BIND_ADDR=127.0.0.1`，由 Caddy 提供公开入口，然后执行：

```sh
docker compose --env-file .env \
  -f deploy/compose.yaml -f deploy/compose.tls.yaml \
  up -d --build --wait --wait-timeout 180
```

Caddy 分别代理控制台与网关，及时刷新网关响应而不缓冲，并持久保存证书状态。自动公共 TLS 需要正确的 DNS、可访问的验证端口和持久证书存储。域名所有权与证书签发必须在目标服务器验证，本地容器冒烟不覆盖公共 ACME。[Caddy HTTPS 要求](https://caddyserver.com/docs/automatic-https)、[反向代理流式响应](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

已有入口代理时可以复用它，分别转发两个公开监听器。依赖转发的客户端 IP 前，按实际网络拓扑配置可信代理 CIDR 和跳数；基础部署保留服务的保守默认值。内部 API 与 Redis 必须保持私有访问。

这一步启动软件，第三方集成需另行配置。沿用现有注册流程创建账号，按需接入 Turnstile 和外部邮件投递器，并配置允许的公共 HTTPS 供应商、采购资金及 API Key。监控可选，但需要数据源。部署不创建默认管理员、真实供应商凭据或邮件投递器。详见[控制面集成边界](../control-plane/README.zh-CN.md#集成边界)。

## 可复现发布与升级

在 CI 中使用 `make images` 从同一提交构建两个镜像，发布到你自己的镜像仓库，并将服务器 `.env` 中的 `CONTROL_PLANE_IMAGE` 和 `GATEWAY_IMAGE` 设为不可变 digest 引用。也可以固定 `POSTGRES_IMAGE`、`REDIS_IMAGE` 和 `CADDY_IMAGE`。镜像发布是独立的发布操作，本地构建不会发布镜像。

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.tls.yaml pull
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.tls.yaml \
  up -d --no-build --wait --wait-timeout 180
make smoke
```

升级前备份 PostgreSQL、Redis 数据和 Lyra 报告卷并保留密钥。运行 `make init` 补充缺失的 Lyra 设置，不轮换已有值；参见 [Lyra 升级指南](lyra.zh-CN.md#升级已有安装)。独立执行经过审查的数据库升级；权威初始化 Schema 不承担增量迁移。替换旧版网关前，先用旧版本排空待上报用量或人工核对。新版不会读取旧队列，也不会自动迁移和补报其中的数据。替换实例期间保持新旧协议兼容。回滚镜像 digest 不会回滚数据库 Schema。停止或升级 TLS 部署时使用相同的 Compose 文件组合。[Compose 单机部署](https://docs.docker.com/compose/how-tos/production/)

使用 Compose 时，备份 PostgreSQL 并启动现有数据库后，在仓库根目录运行 `make migrate-upgrade`，按顺序执行 003–012 迁移。每个迁移独立事务，遇错立即停止。其他部署方式应按相同顺序执行这些 SQL 文件。

使用供应预留 v2 契约前，先执行 003–012 迁移并升级控制面，再升级 Gateway。新版 Gateway 要求 v2 预留接口，不会回退到旧接口；旧版 Gateway 仍可使用已升级控制面的 v1 接口。

## 旧版网关 outbox 维护

当前网关不使用或读取 outbox。[网关构建与存储](gateway-build-storage.md#中文)
中的独立转换工具仅用于旧版本间的历史数据转换，不属于当前版本升级流程。待上报记录排空或人工核对前，请保留旧卷和数据；不要假定新版网关会重放它们。

## Kubernetes 路径

后续部署层可以复用这两个镜像。控制面使用 Deployment 与 ClusterIP Service，为 `18889` 设置独立内部 Service，通过 Ingress 或 Gateway API HTTPRoute 暴露控制台和网关。密钥由 Secret 或现有密钥控制器注入；PostgreSQL 与 Redis 使用托管服务或独立运维。

Lyra Engine 作为独立内部服务运行，其报告 outbox 需要持久存储；参见 [Lyra 指南](lyra.zh-CN.md)。网关用量送达不需要每实例持久卷。配置健康和就绪探针、优雅退出及内部 API 的私有访问。报告采用进程内有界重试；进程崩溃后没有本地队列可恢复。通过受控的全新安装 Job 初始化 Schema，数据库升级由单独审查的 Job 执行。存储、入口和可用性策略依赖具体集群；本仓库交付可执行的 Compose 配置及这份 Kubernetes 设计，不包含已验证的 Helm Chart。

## 检查覆盖范围

- `make build`：从源码完成控制台、Go 和 Rust 的本地编译。
- `make verify`：执行原有单元、集成检查及仓库规范检查；Rust 容器测试需要 Docker。
- `make smoke`：两个服务的监听器、嵌入的 HTML/JS/CSS 与未鉴权拒绝，不调用收费上游或验证邮件送达。
- `control-plane/compose.yaml`：仅为已有的一次性控制面冒烟工具保留。产品部署使用 `deploy/compose.yaml`；两个环境不能同时占用相同的数据库端口。
