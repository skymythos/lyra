---
type: Architecture Decision
title: Workspace 供给管理与内嵌控制台
description: 固定 Workspace 模型供应商关系、采购账本和同端口 SPA 的实现边界。
status: stable
---

# Workspace supply and embedded console / Workspace 供给与内嵌控制台

[English](#english) · [中文](#中文)

## English

The open-source allocation decision below supersedes the customer retail billing references in this earlier supply design. Internal spending measures the frozen offer cost; it is not customer invoicing. Provider procurement balance remains a separate ledger.

The application serves a login page and a Workspace SPA on its existing public HTTP listener. The frontend has no server rendering or search optimization requirement. Existing session authentication, Workspace authorization and isolation remain authoritative. Gin handles HTTP; GORM remains the ORM. Explicit application composition replaces Kratos and Wire. Optional dependencies and configuration use Go functional options where useful.

A Workspace owns provider accounts and model definitions. Each model can have multiple provider offers; a provider account can serve multiple models. Credentials belong to provider accounts and are encrypted at rest. An offer fixes the upstream model identifier, protocol, priority, token limits, and USD purchase prices per million input, output and cached input tokens. Purchase prices are separate from customer billing prices.

Before sending an inference request, Control Plane selects an eligible provider by priority and reserves its conservative configured input/output cost under a database transaction. Insufficient available funds skip that provider; exhaustion rejects the request. The reservation freezes the account, offer and prices. A replayed reservation must not cause a second upstream execution. Actual usage settles idempotently against the reservation. The original design used a durable usage outbox. The current gateway uses [synchronous usage reporting](../operations/gateway-build-storage.md#synchronous-usage-reporting). Unknown execution outcomes retain their reservation for reconciliation; absence of usage is not proof of zero cost. Customer billing must not silently substitute purchase prices.

Provider credits and usage deductions have immutable ledger entries. Workspace management permission is required for provider/model configuration and credits. Internal reservation and settlement endpoints retain service authentication and validate the API key's Workspace ownership. Secrets never appear in public responses or logs. Deployment-managed upstream host restrictions also apply to Workspace providers.

The implementation passes Go and Rust tests, PostgreSQL transaction tests, and authenticated HTTP smoke with synthetic usage. The open-source console and supply path have no customer retail pricing, wallet debit, top-up, payment, or subscription flow. Unknown outcomes still require reconciliation. This evidence does not include live provider billing or a deployment.

## 中文

下方开源版额度决策取代此前供给设计中的用户零售计费说明。内部花费以冻结报价成本计量，不向用户开票收款；供应商采购余额仍是独立账本。

应用在现有公共 HTTP 监听端口托管登录页和 Workspace SPA，无需服务端渲染或搜索优化。现有会话认证、Workspace 授权与隔离仍是权威边界。HTTP 使用 Gin，ORM 保留 GORM；显式应用组装替代 Kratos 与 Wire，可选依赖及配置在适用处使用 Go functional options。

Workspace 拥有供应商账户和模型定义。每个模型可以关联多个供应商报价，一个供应商账户可以服务多个模型。凭据属于供应商账户并加密落库。报价配置上游模型标识、协议、优先级、Token 上限，以及按每百万 Token 计价的 USD 输入、输出和缓存输入采购价。采购价与用户收费价格分开。

推理请求发送前，控制面按优先级选择可用供应商，在数据库事务中按配置的输入/输出上界预留费用。可用余额不足则跳过该供应商，全部不足则拒绝调用。预留记录固定账户、报价和价格，重复预留不得导致第二次上游执行。实际用量按预留标识幂等结算。原设计使用持久化用量 outbox，当前网关采用[同步用量上报](../operations/gateway-build-storage.md#同步用量上报)。执行结果未知时保留预留额度等待对账，缺少用量不能证明费用为零。用户计费不得静默使用采购价替代。

供应商额度增加和调用扣款均记录不可变流水。供应商、模型配置及额度操作要求 Workspace 管理权限。内部预留和结算接口保留服务认证并验证 API Key 的 Workspace 归属。公开响应和日志不包含密钥。Workspace 供应商也遵守部署侧的上游域名限制。

实现已通过 Go 与 Rust 测试、PostgreSQL 事务测试，以及使用模拟用量的真实鉴权 HTTP 冒烟。开源控制台及供给路径不包含用户零售定价、钱包扣款、充值、支付或订阅流程。未知结果仍需对账。这些证据不包含真实供应商账单或部署。

## Fixed USD allocations / 固定 USD 额度

### English

Administrators and the Workspace creator allocate member and API key limits. Ordinary members cannot change allocations. Each Workspace membership has at most one non-deleted member key; independent Workspace keys have no member or user binding. New allocations default to zero; only administrators can explicitly select no limit.

The fixed periods are 1, 7 and 30 days, measured as 24, 168 and 720 hours from the persisted UTC allocation anchor. Editing a limit does not reset the anchor or usage. A member key consumes both member and key limits; a Workspace key consumes only its own limits. Admission reserves the worst-case frozen offer cost in all applicable period buckets and the separate provider ledger within one database transaction. Actual cost replaces reserved cost exactly once. Settlement after a reset belongs to the original reservation periods; unknown outcomes retain the reservation. These are USD spending ceilings, not Token count limits, user wallets or payments.

### 中文

管理员及 Workspace 创建者分配成员和 API Key 上限，普通成员不能修改。每个 Workspace 成员至多持有一把未删除的个人 Key；独立 Workspace Key 不绑定成员或用户。新额度默认 0，只有管理员可显式选择无限额。

固定周期为 1、7、30 天，即从持久化 UTC 额度锚点起计算 24、168、720 小时。调整上限不会重置锚点或用量。个人 Key 同时消耗成员与 Key 上限，独立 Workspace Key 仅消耗自身上限。准入在同一数据库事务中，按冻结报价的成本上界预留全部适用周期额度及独立供应商采购余额。实际成本幂等替换预留金额；跨周期完成的调用结算回原预留周期，未知结果保留预留。这些是美元花费上限，不是 Token 数量、用户钱包或支付流程。
