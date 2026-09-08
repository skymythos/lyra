export type AnalyticsScope = 'workspace' | 'self' | 'member'

export interface AnalyticsScopeSelection {
  scope: AnalyticsScope
  memberId: string
}

export function analyticsScopeQuery(selection: AnalyticsScopeSelection) {
  return {
    scope: selection.scope,
    member_id: selection.scope === 'member' ? selection.memberId : undefined
  }
}
