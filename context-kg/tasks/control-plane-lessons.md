---
type: Task Notes
title: Control plane lessons / 控制面经验
description: Console navigation, spending limits and publication / 控制台导航、花费上限与发布经验。
tags: [control-plane, console, lessons]
status: draft
---

# Publication lessons / 发布经验

## English

- Keep local endpoints, namespaces, deployment identifiers, and rollout history out of publishable documentation. Retain portable domain decisions and explicitly bound evidence instead.

## 中文

- 本地端点、namespace、部署标识和发布历史不能写入可发布文档；应保留可移植的领域决策，并明确证据边界。

## Preserve the existing product / 保留现有产品体系

- English: When a user requests hosting existing login and Workspace pages, preserve the original framework, visual system, navigation, and supported page families. Do not interpret the scope as authorization to replace the existing product with a minimal new console. Add domain changes within existing components, and verify the full page inventory before implementation.
- 中文：用户要求托管现有登录和 Workspace 页面时，必须保留原框架、视觉体系、导航及受支持的页面族。不能把页面范围理解为授权重做精简控制台；领域改动应嵌入既有组件，实施前逐页核对完整清单。

## Open-source navigation boundary / 开源版导航边界

- English: Preserving the original visual system does not mean copying the commercial website product navigation. The open-source console uses Workspace navigation only; remove the website product bar and its mobile counterpart while retaining account, locale and theme controls.
- 中文：沿用原站视觉体系不等于复制商业官网产品导航。开源控制台只保留 Workspace 导航；官网产品顶栏及移动端对应入口应移除，账号、语言和主题操作仍须可用。

## Open-source funding boundary / 开源版资金边界

- English: An open-source deployment has no user top-up, checkout, Stripe invoice, payment, or subscription flow. Keep usage and recorded monetary costs visible, while administrators control limits through the domain contract. Supplier balance entry represents an upstream procurement account and must not be presented as user funding.
- 中文：开源部署没有用户充值、结账、Stripe 发票、支付或订阅流程。仍应展示用量和已记录金额；管理员通过领域契约控制限额。供应商余额录入代表上游采购账户，不能呈现为用户充值。

## Allocation instead of top-up / 管理员分配替代充值

- English: The open-source console does not sell credit or expose user top-ups. Administrators allocate member and API key spending ceilings; members cannot modify allocations. Member-owned keys and keys without a member binding are separate ownership cases. Preserve supplier procurement balance accounting separately from user-facing funding flows.
- 中文：开源控制台不售卖额度，也不提供用户充值。管理员分配成员和 API Key 花费上限，成员不可修改；个人 Key 与不绑定成员的 Key 是不同归属场景。供应商采购账户的余额核算与用户充值流程分别处理。
