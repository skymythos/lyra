export interface APIKeyDefaultLimitTemplate {
  dayLimitUsd?: number
  d7LimitUsd?: number
  d30LimitUsd?: number
}

export function toAPIKeyDefaultLimitTemplateInput(limits: APIKeyDefaultLimitTemplate) {
  return {
    day_limit_usd: limits.dayLimitUsd ?? null,
    d7_limit_usd: limits.d7LimitUsd ?? null,
    d30_limit_usd: limits.d30LimitUsd ?? null
  }
}
