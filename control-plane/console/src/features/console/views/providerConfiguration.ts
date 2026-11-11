import type { ProviderBaseURLs, ProviderProtocolFamily, WorkspaceSupplyProvider } from '@/api/endpoints/workspaceSupply'

export const providerEndpointFields: ReadonlyArray<{ key: ProviderProtocolFamily; label: string }> = [
  { key: 'openai', label: 'OpenAI Base URL' },
  { key: 'anthropic', label: 'Anthropic Base URL' },
  { key: 'gemini', label: 'Gemini Base URL' },
  { key: 'typesafe', label: 'TypeSafe SystemOne Base URL' }
]

export function normalizeProviderBaseURLs(values: ProviderBaseURLs): ProviderBaseURLs {
  return Object.fromEntries(providerEndpointFields.flatMap(({ key }) => {
    const value = values[key]?.trim()
    return value ? [[key, value]] : []
  }))
}

export function providerBaseURLs(provider: Pick<WorkspaceSupplyProvider, 'base_urls' | 'base_url' | 'protocol'>): ProviderBaseURLs {
  if (provider.base_urls !== undefined) return normalizeProviderBaseURLs(provider.base_urls)
  return normalizeProviderBaseURLs({ [provider.protocol]: provider.base_url })
}
