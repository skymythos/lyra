import type { TokenTrendPoint } from '../../../api/types'
import {
  clientTimeZone,
  formatTrendAxisTimestamp,
  formatTrendTimestamp
} from '../../../lib/trendPresentation'

export const TOKEN_TREND_SERIES = [
  { key: 'total_tokens', zh: '总 Token', en: 'Total tokens' },
  { key: 'input_tokens', zh: '输入', en: 'Input' },
  { key: 'cached_input_tokens', zh: '缓存读取', en: 'Cached input' },
  { key: 'cache_write_5m_tokens', zh: '缓存写入 5 分钟', en: 'Cache write 5m' },
  { key: 'cache_write_1h_tokens', zh: '缓存写入 1 小时', en: 'Cache write 1h' },
  { key: 'output_tokens', zh: '输出', en: 'Output' },
  { key: 'reasoning_tokens', zh: '推理', en: 'Reasoning' }
] as const

export type TokenTrendSeriesKey = (typeof TOKEN_TREND_SERIES)[number]['key']

export function formatTokenCount(value: number): string {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 }).format(value)
}

export function tokenTrendPoints(
  points: TokenTrendPoint[],
  locale: 'zh' | 'en',
  timeLabel: string,
  timeZone: string = clientTimeZone()
) {
  return points.map((point, index) => {
    const title = formatTrendTimestamp(point.ts, locale, timeZone)
    return {
      key: `${point.ts}-${index}`,
      title,
      xLabel: formatTrendAxisTimestamp(point.ts, locale, timeZone),
      values: {
        total_tokens: point.total_tokens,
        input_tokens: point.input_tokens,
        cached_input_tokens: point.cached_input_tokens,
        cache_write_5m_tokens: point.cache_write_5m_tokens,
        cache_write_1h_tokens: point.cache_write_1h_tokens,
        output_tokens: point.output_tokens,
        reasoning_tokens: point.reasoning_tokens
      },
      details: [{ label: timeLabel, value: title }]
    }
  })
}
