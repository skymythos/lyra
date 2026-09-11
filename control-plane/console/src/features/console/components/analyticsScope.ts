export type AnalyticsScope = 'instance' | 'self' | 'user'

export interface AnalyticsScopeSelection {
  scope: AnalyticsScope
  userId: string
}

export function analyticsScopeQuery(selection: AnalyticsScopeSelection) {
  return {
    scope: selection.scope,
    user_id: selection.scope === 'user' ? selection.userId : undefined
  }
}
