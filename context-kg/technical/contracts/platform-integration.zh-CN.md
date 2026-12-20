---
type: API Contract
title: 平台集成与受管成员自动分配
description: OpenID Connect 与受管成员分配的版本契约。
tags: [oidc, provisioning, openapi]
---

# 平台身份与自动分配

[English](platform-integration.md)

配置步骤见官网的[平台集成指南](https://skymythos.ai/zh/docs/lyra/platform-integration/)。[OpenAPI 规范](integration.openapi.yaml)及下述行为适用于当前源码版本。Lyra 和 OpenID Connect 身份提供方各自管理数据库、JWT 签名 Secret 和浏览器 Cookie。供应商、模型、成员、项目与 Key 由原生控制台管理。

## 配置契约

成员分配从 `control-plane.yaml` 读取 `integration.installation_id`、`integration.issuer` 和 `integration.token_file`。Token 至少 32 字节。它只授权该 installation 和 issuer 的五种集成操作，不授权内部管理端点或模型推理。模型请求仍须使用个人或项目 API Key。两项功能均可省略。仅配置 `integration` 时可单独启用后台分配。账号和 Key 由显式操作创建。

原生单点登录读取 `oidc.issuer`、`oidc.client_id`、`oidc.client_secret_file`（至少 32 字节）以及 `oidc.redirect_url`。启用 OIDC 必须同时配置 `integration`，且二者的 issuer 完全一致。身份提供方注册的回调 URL 须完全一致，路径以 `/api/v1/auth/oidc/callback` 结尾，并支持授权码流程、`openid profile email` scope、client-secret Basic 认证、PKCE S256、RS256 和 `platform_role`（`admin` 或 `member`）claim。Workspace 角色不能提升为平台管理员。默认要求 HTTPS；本地环境中的 `oidc.allow_http: true` 仅为显式本地测试允许 loopback HTTP。发现文档中的授权、Token 和 JWKS 端点不能降级为任意 HTTP，后台通道也拒绝重定向。

原生登录页提供“使用平台账号登录”。授权码交换验证 state、绑定浏览器的 HttpOnly Cookie、issuer、audience、签名、过期时间、authorized party 与 nonce。PKCE verifier 和 nonce 存入 Redis 中有效五分钟的一次性事务。回调成功后建立既有原生服务端会话并跳转控制台，access token 和 refresh token 均不进入 URL。如果身份提供方本身使用飞书等外部登录，上游登录由其自身会话和授权恢复流程负责，本集成无需了解该外部身份提供方。

## 成员分配行为

成员 ensure 接收稳定的 `issuer`、`subject` 与相同的 `external_id`，以及当前邮箱、姓名、平台角色和访问状态。身份按 issuer 和 subject 绑定，不按邮箱绑定。邮箱冲突会拒绝自动分配，不会收编本地账号。新受管账号没有本地密码，复用既有唯一默认个人 Key。“先分配后登录”和“先登录后分配”解析为同一成员。空数据库只允许受信的活跃管理员初始化，普通 SSO 成员不能抢占。首位受管管理员会初始化原生平台设置，无需单独设置本地密码。

`/api/v1/integrations/*` 端点通过独立的 `X-Platform-Authorization` header 鉴权。能力协商声明 `version: v1`、`catalog_version: ai-gateway.v1` 和精确操作名。成员与凭据 ensure 支持幂等，并对并发分配串行化。凭据交付解密已保存的现有 Key，使响应丢失后可重试而不轮换。禁止把后台交付的明文记入日志、公开发布、放入 URL 或暴露给浏览器。响应使用 `Cache-Control: no-store`。已禁用的 Key 保持禁用；原生管理员显式轮换与 ensure 是不同操作。

`platform-credential/ensure` 要求本 installation 已有活跃受管管理员，并创建或复用 installation 独占项目。其默认项目 Key 独立于所有管理员个人 Key。停用成员会撤销其原生会话并禁用个人 Key；既有 access token 也会通过当前会话、账号检查立即被拒绝。installation 的项目 Key 不受个人停用影响。恢复会复用同一身份和个人 Key；停用前由人工禁用的 Key 保持禁用。本地初始管理员保护继续生效。只有受信身份同步明确标记的事务才可更新已绑定受管初始管理员的角色和访问状态，删除和移除账号仍被禁止。

PostgreSQL 变更提交后，才确认 Redis 投影传播。投影失败返回 HTTP 503，不能宣称同步全部完成；重复相同 ensure 会修复已提交的身份和 Key。Redis 故障期间，已缓存的模型凭据可能在传播成功前继续可用；基于 PostgreSQL 的原生会话撤销立即生效。运维须监控失败的自动分配并重试，不能把数据库提交当作所有 Gateway 缓存均已收敛的证明。

## Schema

全新安装使用 [001_schema.sql](../../../control-plane/migrations/001_schema.sql)。存量安装在升级序列中执行增量迁移 [003_platform_integration.sql](../../../control-plane/migrations/003_platform_integration.sql)，新增身份与项目绑定，更新初始管理员保护函数，并保留既有账号、Secret 和用量。[Compose](../operations/deployment.zh-CN.md#源码部署发布与升级) 和 [Helm](../operations/kubernetes.zh-CN.md#显式初始化与升级) 附录说明升级入口及需要保留的数据。
