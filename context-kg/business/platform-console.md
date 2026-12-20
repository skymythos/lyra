---
type: Product Guide
title: Platform console / 平台控制台
description: Administrator and member access, usage and billing / 管理员与成员权限、用量和账单。
tags: [console, members, billing]
---

# Platform console / 平台控制台

[English](#english) · [中文](#中文)

## English

The console serves one platform instance. With local accounts, the sign-in page shows a one-time administrator initialization card that cannot be skipped or dismissed when no administrator exists. After initialization, administrators create members with a name, email and initial password. Local users sign in with a password and can change it from Profile. For optional OpenID Connect sign-in and managed accounts, see [platform integration](../technical/contracts/platform-integration.md).

There is no public registration, invitation acceptance, multi-factor authentication, password-recovery email, account linking or device-management flow in the native console.

Administrators manage members, fixed personal API keys, provider accounts, logical models, provider offers, routing, logs, audit entries, health, and usage. Members can use their own key, view their own logs, usage, and billing records, and update their own profile. Provider procurement credits are an administrator ledger for upstream operation; they are not customer wallets or payments.

`GET /api/v1/billing/records` accepts `period=day|month`, `from=YYYY-MM-DD`, and `to=YYYY-MM-DD`, with ordinary pagination. It returns periods aggregated in the configured platform IANA time zone. Each item has `period_start`, `period_end`, `timezone`, `requests`, `input_tokens`, `output_tokens`, `amount_usd` as a decimal string, and `currency` set to `USD`. Administrators receive platform-wide records; members receive only their own records.

The console has no top-up, payment, subscription, invoice, customer-balance, export, notification, privacy-export, or retention-policy UI. Logs and audit entries remain queryable; the product does not run background notification, retention, or export workers.

## 中文

控制台服务于一个平台实例。使用本地账号且系统尚无管理员时，登录页会呈现一次性的管理员初始化卡片，不可跳过或关闭。初始化后，管理员填写姓名、邮箱和初始密码创建成员。本地用户使用密码登录，并可在个人资料页修改密码。可选的 OpenID Connect 登录与受管账号配置见[平台集成](../technical/contracts/platform-integration.zh-CN.md)。

原生控制台不提供公开注册、邀请接受、多因素认证、密码找回邮件、账号绑定或设备管理。

管理员管理成员、固定个人 API Key、供应商账户、逻辑模型、供应商报价、路由、日志、审计记录、健康状态和用量。成员可使用自己的 Key，查看自己的日志、用量和账单记录，并更新个人资料。供应商采购额度是管理员用于上游运行的账本，不是客户钱包或支付功能。

`GET /api/v1/billing/records` 接受 `period=day|month`、`from=YYYY-MM-DD` 和 `to=YYYY-MM-DD`，并支持普通分页。记录按已配置的平台 IANA 时区聚合。每个条目包含 `period_start`、`period_end`、`timezone`、`requests`、`input_tokens`、`output_tokens`、十进制字符串 `amount_usd`，以及固定为 `USD` 的 `currency`。管理员读取全平台记录，成员只能读取自己的记录。

控制台没有充值、支付、订阅、发票、用户余额、导出、通知、隐私导出或留存策略界面。日志和审计记录仍可查询；产品不运行通知、留存清理或导出后台任务。
