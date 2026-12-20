---
type: Task Plan
title: Control plane publication / 控制面开源发布文档整理
description: Original release checklist and verification scope / 早期发布清单与验证范围。
tags: [control-plane, release, review]
status: stable
---

# Control plane publication / 控制面开源发布

## English

- [x] Compare both repositories' `main` and `origin/main` before the release change.
- [x] Confirm the source contract for fixed USD allocations, API-key ownership, and frozen provider procurement cost.
- [x] Replace customer retail, wallet, and top-up wording with the open-source allocation contract in paired READMEs.
- [x] Move local preview and historical deployment details to ignored local handoff records.
- [x] Preserve portable domain decisions and verification boundaries in Context-KG.
- [x] Complete release identity, open-source checks, commit, and push on `main`.

### Review

The open-source console and supply path have no customer wallet, recharge, payment, invoice, or subscription flow. Administrators allocate member and API-key USD ceilings. Every member has at most one personal key per Workspace; independent Workspace keys have no member binding. Fixed 1/7/30-day periods begin at a persisted UTC anchor, and a limit change retains that anchor, usage, and reservations.

Admission reserves the worst-case frozen provider-offer cost in applicable allocation buckets and the separate provider procurement ledger. Settlement replaces that reservation exactly once; unknown outcomes remain reserved for reconciliation. Workspaces without the supply flag keep legacy routing behavior. Source-test evidence covers the implementation; it does not establish live provider billing or deployment behavior.

## 中文

- [x] 在发布改动前比对两个仓库的 `main` 与 `origin/main`。
- [x] 核对固定 USD 额度、API Key 归属及冻结供应商采购成本的源码契约。
- [x] 在成对 README 中以开源额度契约替换用户零售、钱包和充值表述。
- [x] 将本地预览和历史部署细节移至已忽略的本地交接记录。
- [x] 在 Context-KG 保留可发布的领域决策与验证边界。
- [x] 在 `main` 完成发布身份、开源检查、提交和推送。

### 验收

开源控制台和供给路径不提供用户钱包、充值、支付、发票或订阅流程。管理员为成员和 API Key 分配 USD 上限。每个成员在每个 Workspace 至多有一把个人 Key；独立 Workspace Key 不绑定成员。固定 1/7/30 天周期从持久化 UTC 锚点开始；改额保留该锚点、已用金额和预留。

准入会在适用的额度桶及独立供应商采购账本中预留冻结报价的最坏成本。结算只会一次性替换该预留；结果未知时保持预留以供对账。未启用供给标志的 Workspace 保留既有路由行为。源码测试证据覆盖实现，不证明真实供应商账单或部署行为。
