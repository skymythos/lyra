import { formatNumber } from '../../../lib/formatCurrency'
import type { PromptTokenBuckets } from '@/api/types'

export function usageCacheMetric(
  input: PromptTokenBuckets,
  lang: 'zh' | 'en'
): { value: string; description: string } {
  const cachedTokens = input.cached_tokens ?? 0
  const promptTokens =
    input.input_tokens +
    cachedTokens +
    (input.cache_write_5m_tokens ?? 0) +
    (input.cache_write_1h_tokens ?? 0)
  const cacheHitRatePercent = promptTokens > 0 ? (cachedTokens / promptTokens) * 100 : null
  return {
    value:
      cacheHitRatePercent == null
        ? '—'
        : `${new Intl.NumberFormat('en-US', { maximumFractionDigits: 2 }).format(cacheHitRatePercent)}%`,
    description:
      lang === 'zh'
        ? `${formatNumber(cachedTokens)} 缓存 Token`
        : `${formatNumber(cachedTokens)} cached tokens`
  }
}
