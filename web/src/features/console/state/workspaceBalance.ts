import { formatUsd, formatUsdExact } from '../../../lib/formatCurrency'

export interface WorkspaceBalanceSnapshot {
  workspaceBalanceUsd: number
  billingBalanceUsd: number
  billingBalanceUsdExact?: string
}

export function resolveWorkspaceBalance(
  canViewBilling: boolean,
  snapshot: WorkspaceBalanceSnapshot
): { amountUsd: number; display: string } {
  const amountUsd = canViewBilling ? snapshot.billingBalanceUsd : 0
  const display = canViewBilling
    ? (formatUsdExact(snapshot.billingBalanceUsdExact) ?? formatUsd(amountUsd))
    : formatUsd(0)

  return {
    amountUsd,
    display
  }
}
