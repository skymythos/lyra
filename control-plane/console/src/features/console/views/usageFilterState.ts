import type { TokenTrendPreset, TokenTrendRange } from '@/api/types'
import type { DateTimeRangeValue } from '@/features/console/components/dateTimeRange'

import { DEFAULT_MONITORING_TIME_RANGE } from '../../../lib/monitoringRefresh'

export type UsageGroup = 'member' | 'key' | 'model'

export const DEFAULT_USAGE_FILTERS = {
  apiKeyId: '',
  group: 'model',
  model: '',
  query: '',
  timeRangePreset: DEFAULT_MONITORING_TIME_RANGE
} as const satisfies {
  apiKeyId: string
  group: UsageGroup
  model: string
  query: string
  timeRangePreset: TokenTrendPreset
}

export function tokenTrendRequestForTimeRange(value: DateTimeRangeValue): {
  range: TokenTrendRange
  from?: string
  to?: string
} {
  return value.preset === 'custom'
    ? { range: 'custom', from: value.from, to: value.to }
    : { range: value.preset }
}
