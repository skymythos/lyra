# Open-source publication documentation / 开源发布文档

## English

- [x] Compare both repositories' `main` and `origin/main` before the release change.
- [x] Verify the supply-reservation request path against the Gateway source.
- [x] Update paired READMEs to remove customer retail, wallet, and top-up wording.
- [x] Preserve legacy routing and frozen procurement-cost boundaries.
- [x] Complete release identity, open-source checks, commit, and push on `main`.

### Review

For `workspace_supply_enabled`, Gateway requires an authenticated reservation and uses only the returned request snapshot. The reservation identifies one inference call, freezes the provider offer cost, and is carried in the durable usage report. A missing or rejected reservation fails closed; Workspaces without the flag retain legacy routing behavior. The public console and supply-path contract have no customer retail price, wallet debit, recharge, payment, or subscription flow.

## 中文

- [x] 在发布改动前比对两个仓库的 `main` 与 `origin/main`。
- [x] 按 Gateway 源码核对供给预留请求路径。
- [x] 更新成对 README，移除用户零售、钱包和充值表述。
- [x] 保留既有路由及冻结采购成本边界。
- [x] 在 `main` 完成发布身份、开源检查、提交和推送。

### 验收

当 `workspace_supply_enabled` 启用时，Gateway 必须获得经过认证的预留，并且只使用返回的单请求快照。预留对应一次推理调用，冻结供应商报价成本，并随持久化用量报告传递。预留缺失或被拒绝时直接失败；未启用该标志的 Workspace 保留既有路由行为。公开控制台及供给路径的契约不包含用户零售价、钱包扣款、充值、支付或订阅流程。
