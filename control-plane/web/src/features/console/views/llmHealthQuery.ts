import type { LlmHealthRange } from '@/api/types'
import type { DateTimeRangeValue } from '@/features/console/components/dateTimeRange'

type LlmHealthRangeQuery = {
  range: LlmHealthRange
  from: string
  to: string
}

export function llmHealthRangeQuery(value: DateTimeRangeValue): LlmHealthRangeQuery {
  const range: LlmHealthRange =
    value.preset === '1h'
      ? '1h'
      : value.preset === '1d'
        ? '24h'
        : value.preset === '7d'
          ? '7d'
          : 'custom'

  return {
    range,
    from: value.from,
    to: value.to
  }
}
