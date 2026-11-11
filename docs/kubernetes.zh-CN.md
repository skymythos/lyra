# Kubernetes 部署

[English](kubernetes.md)

独立 Chart 位于 `deploy/helm/ai-gateway`，运行原生控制面/Console，以及同 Pod 的 Gateway 和 Lyra Engine。PostgreSQL 与 Redis 是运维方独立管理的外部依赖；Chart 不创建、重置或删除这两类存储。Skymythos 等客户端通过 URL 和版本化 integration API 接入，不把 AI Gateway 业务源码或迁移 SQL 复制进自己的 Chart。

## 发布制品与前置条件

从同一审核提交构建既有控制面、Gateway 镜像，并在本仓库根目录构建独立迁移镜像：

```sh
docker build -f deploy/migrations.Dockerfile -t ai-gateway-migrations:review .
helm package deploy/helm/ai-gateway --destination /tmp/ai-gateway-release
```

按自身发布流程发布制品后，在安装 values 中填写不可变镜像 digest。上述命令不发布镜像。迁移镜像携带本版权威初始 Schema 和增量 SQL，不是通用 PostgreSQL 初始化镜像。

安装前准备 Kubernetes 1.26+、Helm 3、实际执行 NetworkPolicy 的 CNI、StorageClass（或既有回执卷 PVC）、私网 PostgreSQL/Redis，以及 Console 和模型 API 的公开 HTTPS Ingress。Ingress 配置与证书由运维方管理；只路由控制面公开 Service 的 18888 和 Gateway Service 的 8080，内部 Service 的 18889、Redis 与 PostgreSQL 不得公开。

通过密钥管理系统在目标 namespace 中独立创建下列 Secret，不把明文放入命令行或提交的 YAML：

| 配置引用 | 必需 key |
| --- | --- |
| `existingSecret` | `jwt-secret`、`internal-api-token`、`encryption-key`、`gateway-callback-token`、`lyra-engine-token`、`lyra-gateway-token`、`lyra-delegation-key` |
| `postgresql.existingSecret` | `database-url`（可通过 `dsnKey` 修改） |
| `redis.existingSecret` | `redis-password`（可通过 `passwordKey` 修改） |
| `integration.existingSecret`，启用时 | `integration-token`（可通过 `tokenKey` 修改） |
| `oidc.existingSecret`，启用时 | `client-secret`（可通过 `clientSecretKey` 修改） |

运行时密钥格式与 Compose 安装的 `make init` 产物相同。升级时保留数据库 DSN、配置加密密钥及现有身份/凭据 Secret。Integration token、OIDC client secret 和用户的模型 API Key 用途不同，不得复用。

非敏感 values 示例（所有镜像引用均须替换为已发布 digest）：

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

存量受支持数据库先备份，再选择 `migration.enabled=true` 和 `migration.mode=upgrade`。本版仅运行 `003_platform_integration.sql`，不重跑初始 Schema。该迁移同时更新 creator 保护函数：本地 creator 仍受保护；已绑定的受管 creator 只允许在匹配的托管身份事务中同步角色和访问状态，仍禁止删除或移除账户，不重写既有账号与凭据记录。较旧版本可能有自身前置条件，包括既有 [Lyra 升级步骤](lyra.zh-CN.md#升级已有安装)。本运行器不替代这些流程，也不回放历史 Gateway outbox。

```sh
helm upgrade --install maas deploy/helm/ai-gateway -n maas \
  -f /secure/path/maas-values.yaml \
  --set migration.enabled=true --set migration.mode=initialize --wait
# For a later upgrade, after backup and migration review:
helm upgrade maas deploy/helm/ai-gateway -n maas \
  -f /secure/path/maas-values.yaml \
  --set migration.enabled=true --set migration.mode=upgrade --wait
```

迁移失败会阻止 Helm，不自动重试。检查保留的 Job 和 PostgreSQL 错误，不通过删数据或切换 initialize 解决。Schema 成功应用后，普通镜像升级可保持 `migration.enabled=false`。Helm 回滚只改变镜像，不回滚数据库结构；使用兼容现有 Schema 的应用版本，或独立审核后的恢复流程。

Engine 回执 PVC 标记 `helm.sh/resource-policy: keep`；既有 claim 不由 Chart 创建或接管。复用相同 release 名称、namespace、claim、PostgreSQL、Redis 和 Secret 引用，保留用户、身份绑定、API Key、余额、历史用量和未交付 Engine 回执。更换 Gateway 前先排空工作，Deployment 为共享单写卷使用 `Recreate`；不得通过删除保留卷解决升级错误。Secret 内容不写入 manifest 哈希；协调轮换后显式重启相关 Deployment，并验证新凭据。

## 验证

```sh
python3 deploy/helm/test-chart.py
python3 deploy/test-migrations.py
```

第一条仅渲染模板，需要 Helm 和 PyYAML。第二条使用本机已有的 `postgres:16-alpine` Docker 镜像，只创建并删除自己拥有的隔离数据库容器，检查拒绝重复初始化、可重复执行增量迁移，以及既有管理员、个人 API Key、平台设置和探针记录保留。可将 `AI_GATEWAY_MIGRATION_TEST_IMAGE` 指向本机已构建的迁移镜像，以验证打包后的运行器，而非源码挂载脚本。两者都不能证明 Kubernetes 调度、PVC 行为、Ingress TLS、真实 SSO 租户、供应商推理或存量安装升级成功；切流前仍须在目标环境验收。
