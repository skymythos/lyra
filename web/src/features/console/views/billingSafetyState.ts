export interface BalanceAlertInput {
  balanceUsd: number
  thresholdUsd: number
  estimatedDaysLeft: number | null
}

export interface BalanceAlertView {
  configured: boolean
  status: 'disabled' | 'below' | 'safe'
  differenceUsd: number
  estimatedDaysLeft: number | null
}

export function balanceAlertView(input: BalanceAlertInput): BalanceAlertView {
  const configured = Number.isFinite(input.thresholdUsd) && input.thresholdUsd > 0
  if (!configured) {
    return {
      configured: false,
      status: 'disabled',
      differenceUsd: 0,
      estimatedDaysLeft: input.estimatedDaysLeft
    }
  }

  const differenceUsd = Math.abs(input.balanceUsd - input.thresholdUsd)
  return {
    configured: true,
    status: input.balanceUsd < input.thresholdUsd ? 'below' : 'safe',
    differenceUsd,
    estimatedDaysLeft: input.estimatedDaysLeft
  }
}
