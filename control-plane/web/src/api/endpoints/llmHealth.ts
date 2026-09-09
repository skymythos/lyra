import { apiGet } from '../client'
import type { LlmCacheHealth, LlmHealth, LlmHealthRange } from '../types'

export type LlmHealthQueryInput = {
  workspace_id: string
  range: LlmHealthRange
  from?: string
  to?: string
  model?: string
}

export interface LlmHealthQueryOptions {
  signal?: AbortSignal
}

export async function usageLlmHealth(
  input: LlmHealthQueryInput,
  options: LlmHealthQueryOptions = {}
): Promise<LlmHealth> {
  return apiGet('/api/v1/usage/llm_health', input, {
    withWorkspace: false,
    cache: 'no-store',
    signal: options.signal
  })
}

// The control plane returns cache metrics with its health response, so callers
// must share a health query instead of issuing a second cache endpoint request.
export function toLlmCacheHealth(health: LlmHealth): LlmCacheHealth {
  return {
    ...health.cache,
    range: health.range,
    from: health.from,
    to: health.to,
    bucket_seconds: health.bucket_seconds,
    sampled_at: health.sampled_at
  }
}
