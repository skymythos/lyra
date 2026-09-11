import { apiGet } from '../client'
import type { ObservabilityResponse } from '../types'

export type ObservabilityRange = '1h' | '1d' | '7d' | 'custom'

export function observability(input: {
  api_key_id?: string
  provider_id?: string
  model?: string
  range: ObservabilityRange
  from?: string
  to?: string
  signal?: AbortSignal
}): Promise<ObservabilityResponse> {
  return apiGet('/api/v1/usage/observability', input, {
        cache: 'no-store',
    signal: input.signal
  })
}
