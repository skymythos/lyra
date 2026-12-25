---
type: Operations Guide
title: Docker Compose 发布附录
description: 各版本对应的 Compose 制品、配置、升级及排障说明。
tags: [deployment, docker-compose, https]
---

# Docker Compose 发布附录

[English](deployment.md)

请从 [GitHub Release](https://github.com/skymythos/lyra/releases) 指向的标签或提交查看本附录。安装流程见官网的 [Lyra 部署指南](https://skymythos.ai/zh/docs/lyra/deployment/)。Chart 和迁移镜像见 [Kubernetes 附录](kubernetes.zh-CN.md)。

## 发布制品与前置条件

安装包需要 Docker 和 Compose v2.20 或更高版本，镜像支持 Linux amd64 和 arm64。从同一个 Release 下载压缩包与 `SHA256SUMS`。在 Linux 上用 `sha256sum <压缩包>`，在 macOS 上用 `shasum -a 256 <压缩包>` 计算哈希，与对应校验值比较。Compose 通过 digest 固定 `ghcr.io/skymythos/lyra-control-plane` 和 `ghcr.io/skymythos/lyra-gateway` 镜像。Release 同时提供 `ghcr.io/skymythos/lyra-migrations` 镜像和 Helm 制品。

| 压缩包 | 布局 |
| --- | --- |
| `lyra-compose.tar.gz` | `all`，一个 Rust 进程内嵌 Engine |
| `lyra-compose-split.tar.gz` | `split`，Gateway 和 Engine 使用独立容器 |
| `lyra-compose-gateway-only.tar.gz` | `gateway-only`，仅含推理功能 |

所有安装包均包含控制面和控制台，解压目录名为压缩包名去掉 `.tar.gz`。Compose 安装包**仅支持全新安装**。所选布局应使用独立空数据库和新数据卷。存量安装按对应版本的升级流程操作。

## 配置与数据

- **文件和端口。** 安装包读取 `compose.yaml`、`control-plane.yaml` 和 `gateway.yaml`，`split` 还读取 `engine.yaml`。修改应用 YAML 后重建受影响的服务。控制台与 Gateway 分别绑定 `127.0.0.1:18888` 与 `127.0.0.1:8080`。PostgreSQL、Redis、内部 HTTP 和指标保留在部署网络。
- **项目名。** 默认 Compose 项目名来自解压目录名。后续启动时保留该项目名和生成的卷。查看或停止服务时使用相同的项目配置。
- **备份。** 一起备份配置及关联命名卷，包括 PostgreSQL、Redis、生成的凭据、`source-secrets`，以及 `all` 或 `split` 的 Engine 报告卷（`lyra-data`）。保留加密密钥，确保已保存的供应商凭据可读取。验证成套配置和卷可以一致恢复。用 `docker compose down` 停止服务并保留数据卷。
- **启动排障。** 在解压目录运行 `docker compose ps` 和 `docker compose logs`。若初始化发现已有数据或其他凭据但缺少 `source-secrets` 卷，从同一备份恢复配套的密钥源卷。重新启动应用服务前检查 PostgreSQL 与 Redis 就绪状态。

开放远程访问时，将控制台公开 HTTPS origin 写入 `console.site_url` 与 `server.public_http.cors_allowed_origins`，再重建控制面服务。数据库、Redis 与内部 API 保持私有。使用现有入口代理时，保留网关流式传输，并按实际拓扑配置可信代理 CIDR 和跳数。

### 可选的组合调用内容记录

默认关闭。使用 `all` 或 `split` 时，将运行引擎的配置文件中的 `engine.content_capture_ttl_seconds` 和控制面配置中的 `data.lyra_content_capture_ttl_seconds` 设为相同的整数，范围为 1 到 86400 秒。两个服务需要使用同一个 Redis 数据库。修改后重启两个服务。使用 Helm 时设置 [`engine.contentCaptureTTLSeconds`](kubernetes.zh-CN.md)。设为 0 后停止记录和读取正文，已有键按原定时间过期。

在**调用日志**中打开组合执行记录，选择节点即可查看 Lyra 发往网关的请求和公开回答文本。合成输入包含原始请求，并按传入合成模型的顺序列出成功的候选回答和来源链接。网关可能根据供应商协议调整请求。管理员可查看有权访问的记录，普通成员只能查看自己的调用。记录已过期、调用失败、快照超过 256 KiB 或存储不可用时，仍可查看费用和执行信息。

请将正文视为敏感数据。引擎会遮盖可识别的凭证和私密内容，可能同时隐藏派生回答以避免回显密钥。记录不含传输请求头和单独返回的模型推理过程。规则匹配无法识别自由文本中的所有秘密或个人信息。Redis 过期时间只限制在线读取，启用前请单独检查持久化文件和备份的访问权限与保留期限。

## 源码部署配置

源码启动流程见[贡献指南](../../../CONTRIBUTING.md#源码安装)。活动目录 `.local/deployment/current/` 包含 `native/`、`compose/` 与 `secrets/`。首次启动前用 `python3 scripts/init_env.py --layout split` 生成额外的 `engine.yaml`，或使用 `--layout gateway-only` 仅启用推理。重复初始化保留已选布局和凭据。每个进程启动时读取带版本的 YAML。不同工作副本使用不同的 Compose 项目名、宿主机端口和网关实例 ID。

鉴权的用量回报 URL 以 `/inner/api/v1/gateway/usage/report` 结尾，Gateway 通过该后缀推导预留接口地址。内部 HTTP 端口 `18889` 与指标端口 `9090` 留在部署网络。开发覆盖配置仅将数据存储端口绑定到回环地址。[控制面集成边界](../../../control-plane/README.zh-CN.md#集成边界)

源码 TLS 覆盖配置的 `compose/Caddyfile` 分别配置控制台和网关域名，并持久保存证书状态。生成新配置时支持 `--console-domain` 与 `--gateway-domain`。已有部署应同时更新 Caddyfile 和控制面的公开来源。拉取镜像、启动和停止时都使用相同的 `python3 scripts/dev.py compose --tls` 文件组合。在目标主机验证 DNS 和证书签发。[Caddy HTTPS 要求](https://caddyserver.com/docs/automatic-https)

## 源码部署：发布与升级

先备份 PostgreSQL、Redis、报告卷、密钥和活动配置，并保留现有 Compose 项目名与卷名。使用 `make images` 基于同一审核提交构建镜像，然后把发布 digest 填入 `compose/settings.yaml` 的 `images.control-plane` 和 `images.gateway`。

对于受支持的存量数据库，启动 PostgreSQL 后在仓库根目录运行 `make migrate-upgrade`，按顺序执行 003–012 迁移。其他部署方式使用相同 SQL 顺序。每次迁移使用独立事务，遇错立即停止。`001_schema.sql` 仅用于空库。回滚镜像时已应用的 Schema 仍然保留。

更新至使用供应预留 v2 的 Gateway 前，先迁移数据库并升级控制面。升级后的控制面在过渡期仍提供 v1，新版 Gateway 要求 v2。对于使用 TLS 覆盖配置和预构建镜像的源码部署，审查数据库升级后拉取固定的镜像，再执行 `python3 scripts/dev.py compose --tls up -d --no-build --wait --wait-timeout 180`。

### 旧版 Lyra Schema

较早的源码安装如果仍需 Lyra 增量 Schema，可用 `python3 scripts/upgrade_lyra.py` 预览 SQL，再以 `make upgrade-lyra` 执行。该操作补充缺失的 Lyra 表、索引和可空用量关联列，保留已有记录。源码部署的 `make up` 和 `make up-prebuilt` 在 PostgreSQL 启动后、应用启动前执行此步骤。此增量步骤与带编号的迁移序列分别执行。

### 转换旧版安装

保留原来的 `.env`、Compose 文件与镜像用于回退。将实际生效的 `llm_gateway`、`model_catalog`、`gateway_internal` 和 `web_security` 配置导出到私有文件。在仓库根目录构建两个二进制文件并生成候选配置。

```sh
make build
python3 scripts/upgrade_lyra.py --legacy-env .env --system-config /secure/effective-system-config.yaml
```

数据库无覆盖值时使用 `--confirm-no-system-overrides`。也可用 `--legacy-compose-config` 和 `--gateway-args-file` 提供实际生效的 Compose 设置和网关参数。将导出文件保密。审核候选配置、保持分离布局，再执行 `python3 scripts/upgrade_lyra.py --activate-candidate <candidate-directory>`。两个二进制校验配置后才切换。回退时成套恢复旧配置与旧镜像。

### 旧版 Gateway outbox

替换旧版 Gateway 前，用旧版本排空或核对待上报用量。当前 Gateway 使用同步回报。[独立 outbox 转换工具](gateway-build-storage.md#中文)用于历史版本之间的数据转换。对账完成前保留旧版数据。Engine 的 `lyra-data` 卷保存执行报告，更换进程时应保留。

## 验证

`make smoke` 检查两个监听器、内嵌控制台资源和未鉴权拒绝。供应商推理、用量结算和外部集成需要单独验证。[控制面的 Compose 测试环境](../../../control-plane/README.zh-CN.md#本地开发)和源码产品栈须使用独立的数据存储端口。
