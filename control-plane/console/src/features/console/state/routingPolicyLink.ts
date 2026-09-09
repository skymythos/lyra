export const ROUTING_POLICY_QUERY_KEY = 'policy_id'

export function routingPolicyHref(policyId: string): string {
  const query = new URLSearchParams({ [ROUTING_POLICY_QUERY_KEY]: policyId })
  return `/workspace/routing?${query.toString()}`
}

export function routingPolicyIdFromSearch(search: string): string | null {
  const value = new URLSearchParams(search).get(ROUTING_POLICY_QUERY_KEY)?.trim()
  return value || null
}
