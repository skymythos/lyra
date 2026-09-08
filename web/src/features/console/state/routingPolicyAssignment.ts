export type RoutingAPIKeyScope = 'all' | 'selected'

export interface RoutingPolicyAssignmentState {
  scope: RoutingAPIKeyScope
  selectedApiKeyIds: string[]
}

export function changeRoutingAPIKeyScope(
  state: RoutingPolicyAssignmentState,
  scope: RoutingAPIKeyScope
): RoutingPolicyAssignmentState {
  if (scope === 'all') return { scope, selectedApiKeyIds: [] }
  return state.scope === scope ? state : { scope, selectedApiKeyIds: [] }
}

export function toggleRoutingAPIKey(
  state: RoutingPolicyAssignmentState,
  apiKeyId: string
): RoutingPolicyAssignmentState {
  if (state.scope !== 'selected' || !apiKeyId) return state
  const selected = new Set(state.selectedApiKeyIds)
  if (selected.has(apiKeyId)) selected.delete(apiKeyId)
  else selected.add(apiKeyId)
  return { scope: 'selected', selectedApiKeyIds: [...selected].sort() }
}

export function routingAssignmentPayload(state: RoutingPolicyAssignmentState, priority: number) {
  return {
    api_key_scope: state.scope,
    api_key_ids: state.scope === 'all' ? [] : [...state.selectedApiKeyIds].sort(),
    priority
  }
}

export interface SearchableRoutingAPIKey {
  id: string
  name: string
  requestPrefix: string
  ownerName: string
}

export function filterRoutingAPIKeys<T extends SearchableRoutingAPIKey>(
  apiKeys: T[],
  query: string
): T[] {
  const normalized = query.trim().toLocaleLowerCase()
  if (!normalized) return apiKeys
  return apiKeys.filter(apiKey =>
    `${apiKey.name} ${apiKey.requestPrefix} ${apiKey.ownerName}`
      .toLocaleLowerCase()
      .includes(normalized)
  )
}
