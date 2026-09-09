import type { UsageGuards } from '@/api/types'

export type BudgetDraftResult =
  | { ok: true; value: number | null }
  | { ok: false; reason: 'invalid' | 'non_positive' | 'precision' }

export type BudgetSettingsDraftResult =
  | {
      ok: true
      monthlyBudgetUsd: number | null
    }
  | {
      ok: false
      field: 'budget'
      reason: 'invalid' | 'non_positive' | 'precision'
    }

export interface BudgetMonitoringView {
  configured: boolean
  percent: number
  remaining: number
  estimatedDays: number | null
  notificationStage: 'below_80' | 'reached_80' | 'reached_100'
}

export function parseBudgetDraft(value: string): BudgetDraftResult {
  const normalized = value.trim()
  if (!normalized) return { ok: true, value: null }
  if (!/^\d+(?:\.\d{1,2})?$/.test(normalized)) {
    return { ok: false, reason: normalized.includes('.') ? 'precision' : 'invalid' }
  }
  const amount = Number(normalized)
  if (!Number.isFinite(amount)) return { ok: false, reason: 'invalid' }
  if (amount <= 0) return { ok: false, reason: 'non_positive' }
  return { ok: true, value: amount }
}

export function parseBudgetSettingsDraft(input: { budget: string }): BudgetSettingsDraftResult {
  const budget = parseBudgetDraft(input.budget)
  if (!budget.ok) return { ...budget, field: 'budget' }
  return {
    ok: true,
    monthlyBudgetUsd: budget.value
  }
}

export function budgetMonitoringView(guards: UsageGuards | undefined): BudgetMonitoringView {
  const budget = guards?.monthly_budget_usd
  const spend = guards?.month_spend_usd ?? 0
  const configured = budget != null && budget > 0
  const rawPercent = configured ? (spend / budget) * 100 : 0
  return {
    configured,
    percent: Number.isFinite(rawPercent) ? Math.min(100, Math.max(0, rawPercent)) : 0,
    remaining: configured ? Math.max(budget - spend, 0) : 0,
    estimatedDays: configured ? (guards?.estimated_days_to_budget_exhaust ?? null) : null,
    notificationStage:
      configured && rawPercent >= 100
        ? 'reached_100'
        : configured && rawPercent >= 80
          ? 'reached_80'
          : 'below_80'
  }
}
