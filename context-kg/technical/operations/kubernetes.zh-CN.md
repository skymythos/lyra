---
type: Operations Guide
title: Kubernetes 部署
description: 通过 Helm 安装 Lyra、检查就绪状态并执行数据库迁移。
tags: [kubernetes, helm, migrations]
---

# Kubernetes 部署

[English](kubernetes.md)

`deploy/helm/ai-gateway` 部署带内嵌控制台的控制面与数据面。PostgreSQL 和 Redis 由外部管理。客户端通过版本化 integration API 接入。

## 配置与部署布局

在 values 文件中设置 `layout`。新装默认 `all`，一个 Rust 进程内嵌 Engine。`split` 在同一 Pod 中分别运行 Gateway、Engine 两个容器，`gateway-only` 仅提供推理。旧版首次升级保持 `split`，后续升级在未指定布局时保留已记录的值。单独切换布局前排空已接收请求。

每个进程从 ConfigMap 获取一份带版本的 YAML，密钥从挂载文件读取。升级前将数据库曾覆盖的部署值迁到 `controlPlane.gatewayBaseURL`、`controlPlane.corsAllowedOrigins`、`controlPlane.llmGateway` 和 `controlPlane.modelCatalog`。后两项支持 `baseURL`、`existingSecret` 和 `apiKeySecretKey`（默认 `api-key`）。凭据独立于 values 存放。检查渲染文件，保留原 Secret 对象和 values 以便回退。

## 发布制品与前置条件

从同一个 [GitHub Release](https://github.com/skymythos/lyra/releases) 下载 `ai-gateway-<version>.tgz`、`images.yaml` 和 `SHA256SUMS`，安装前用 `SHA256SUMS` 校验下载文件。Chart 包与镜像覆盖文件属于同一版本。`images.yaml` 将控制面、Gateway 和迁移镜像固定到 GHCR digest。将其与发布文件一起保留，并在每次 Helm 命令中放在其他 values 文件之后，以保持镜像一致。

如需自行构建，从同一审核提交构建控制面和 Gateway 镜像，并在本仓库根目录构建独立迁移镜像、打包 Chart。

```sh
docker build -f deploy/migrations.Dockerfile -t ai-gateway-migrations:review .
helm package deploy/helm/ai-gateway --destination /tmp/ai-gateway-release
```

按自身发布流程发布镜像后，在安装 values 中填写不可变镜像 digest。迁移镜像携带初始 Schema 和增量 SQL，不是通用 PostgreSQL 初始化镜像。上述源码构建和打包命令不会发布镜像。

安装前准备 Kubernetes 1.26+、Helm 3 或 4、实际执行 NetworkPolicy 的 CNI、StorageClass（或既有回执卷 PVC）、私网 PostgreSQL/Redis，以及 Console 和模型 API 的公开 HTTPS Ingress。Ingress 配置与证书由运维方管理。创建首位管理员前，只允许安装者访问控制台。只路由控制面公开 Service 的 18888 和 Gateway Service 的 8080，内部 Service 的 18889、Redis 与 PostgreSQL 不得公开。

通过密钥管理系统在目标 namespace 中独立创建下列 Secret，不把明文放入命令行或提交的 YAML：

| 配置引用 | 必需 key |
| --- | --- |
| `existingSecret` | `jwt-secret`、`internal-api-token`、`encryption-key`、`gateway-callback-token`、`lyra-engine-token`、`lyra-gateway-token`、`lyra-delegation-key` |
| `postgresql.existingSecret` | `database-url`（可通过 `dsnKey` 修改） |
| `redis.existingSecret` | `redis-password`（可通过 `passwordKey` 修改） |
| `integration.existingSecret`，启用时 | `integration-token`（可通过 `tokenKey` 修改） |
| `oidc.existingSecret`，启用时 | `client-secret`（可通过 `clientSecretKey` 修改） |

运行时密钥格式与源码 Compose 安装的 `make init` 产物相同。升级时保留数据库 DSN、配置加密密钥及现有身份/凭据 Secret。Integration token、OIDC client secret 和用户的模型 API Key 用途不同，不得复用。

## 全新安装

确认当前集群和目标命名空间。以下示例使用已创建的 `lyra` 命名空间、独立空数据库和默认 StorageClass。先在该命名空间创建上表前三个 Secret。七个运行时密钥分别使用 32 字节安全随机数，编码为 64 个小写十六进制字符。将以下内容保存为 `values.yaml`，替换控制台地址和 Redis 地址。若 Redis 使用 TLS，在 `redis` 下添加 `tls: true`。

```yaml
existingSecret: gateway-runtime
consoleOrigin: https://console.example.test
postgresql:
  existingSecret: gateway-database
redis:
  address: redis:6379
  existingSecret: gateway-redis
```

将 `VERSION` 替换为所下载的 Chart 版本。仅在确认目标数据库为空时执行。

```sh
helm install lyra ./ai-gateway-VERSION.tgz -n lyra \
  -f values.yaml -f images.yaml \
  --set migration.enabled=true --set migration.mode=initialize --wait
kubectl -n lyra get pods,svc,pvc
```

确认两个应用 Pod 均为 Ready，报告 PVC 为 Bound。通过控制台 HTTPS 地址检查 `/healthz`，通过网关地址检查 `/ready`，均应返回 HTTP 200。未携带密钥访问网关 `/v1/models` 应返回 401。创建首位管理员后再向团队开放控制台。按 [README](../../../README.zh-CN.md#接入应用) 发起一次 API 请求并核对用量。

### 可选配置

非敏感 values 示例（使用配套 Release 的 `images.yaml` 时可省略 `images`，否则须将示例引用替换为已发布 digest）。

```yaml
images:
  controlPlane: registry.example/control-plane@sha256:REPLACE
  gateway: registry.example/gateway@sha256:REPLACE
  migrations: registry.example/migrations@sha256:REPLACE
existingSecret: gateway-runtime
consoleOrigin: https://maas.example.test
postgresql:
  existingSecret: gateway-database
redis:
  address: redis.example.test:6379
  existingSecret: gateway-redis
  tls: true
persistence:
  existingClaim: gateway-reports
integration:
  enabled: true
  installationID: platform-example
  issuer: https://identity.example.test/oidc
  existingSecret: gateway-integration
oidc:
  enabled: true
  issuer: https://identity.example.test/oidc
  clientID: maas
  redirectURL: https://maas.example.test/api/v1/auth/oidc/callback
  existingSecret: gateway-oidc
```

OIDC 与 integration 默认关闭，分别显式启用。在身份提供方精确注册上述回调 URI；两项都启用时 issuer 必须一致。Kubernetes Chart 要求 HTTPS，本地 HTTP 协议测试在此生产 Chart 之外使用应用的显式开关。原生登录页承担 SSO；Chart 不预建管理员，也不替客户端选择模型网关。

## 显式初始化与升级

迁移默认关闭。**全新空数据库**显式配置 `migration.enabled=true` 和 `migration.mode=initialize`，pre-install Job 从迁移镜像运行 `001_schema.sql`。运行器获取数据库 advisory lock，在初始 Schema 写入前拒绝已有 public 表的数据库。

存量受支持数据库先备份，再选择 `migration.enabled=true` 和 `migration.mode=upgrade`。运行器按顺序执行 003–012 迁移，不重跑初始 Schema。003 迁移同时更新 creator 保护函数：本地 creator 仍受保护。已绑定的受管 creator 只允许在匹配的托管身份事务中同步角色和访问状态，仍禁止删除或移除账户，不重写既有账号与凭据记录。较旧版本可能有自身前置条件，包括既有 [Lyra 升级步骤](../../business/lyra.zh-CN.md#升级已有安装)。本运行器不替代这些流程，也不回放历史 Gateway outbox。

对于受支持的存量数据库，仅在备份并审查迁移后执行这一独立命令：

```sh
helm upgrade lyra ./ai-gateway-VERSION.tgz -n lyra \
  -f values.yaml -f images.yaml \
  --set migration.enabled=true --set migration.mode=upgrade --wait
```

源码构建时可将 Chart 路径改为 `deploy/helm/ai-gateway`，并在 values 文件中自行提供不可变镜像引用。

迁移失败会阻止 Helm，迁移 SQL 不会自动重试。若新 Pod 首次连接数据库被拒绝，先从同一命名空间确认网络和数据库就绪，再检查迁移是否已写入数据。检查保留的 Job 和 PostgreSQL 错误，不通过删数据或切换 initialize 解决。Schema 成功应用后，普通镜像升级可保持 `migration.enabled=false`。Helm 回滚只改变镜像，不回滚数据库结构；使用兼容现有 Schema 的应用版本，或独立审核后的恢复流程。

Engine 报告 PVC 标记 `helm.sh/resource-policy: keep`，既有 claim 由原运维方管理。复用原 release、命名空间、卷、数据库、Redis 与 Secret 引用，保留用户、身份绑定、API Key、余额、历史用量和未交付报告。更换网关前排空请求，Deployment 对单写卷使用 `Recreate`。不要删除保留卷来处理升级故障。更新 Secret 后修改 values 中的 `secretRevision`，触发相关工作负载重启并验证凭据。

## 验证

```sh
python3 deploy/helm/test-chart.py
python3 deploy/test-migrations.py
```

第一条仅渲染模板，需要 Helm 和 PyYAML。第二条使用本机已有的 `postgres:16-alpine` 镜像，仅创建并删除自己的隔离数据库容器，检查重复初始化拒绝、增量迁移幂等，以及管理员、个人 API Key、平台设置和探针记录保留。默认构建迁移镜像，也可以传入 `--config tests.yaml` 并在文件中用 `migration_image` 指定已有本地镜像。两者均不验证 Kubernetes 调度、PVC、Ingress TLS、真实 SSO、推理和存量升级，切流前还须在目标环境验收。
