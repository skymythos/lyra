import './BillingBreakdownPanel.styles.css'

import type { LogBillingBreakdown, LogBillingItem } from '@/api/types'
import { Text } from '@/components/ui/display'
import { useI18n } from '@/i18n/I18nProvider'
import { formatNumber } from '@/lib/formatCurrency'
import { formatDetailedUsd } from '@/lib/llmRequestLogFormatting'
import {
  formatPriceTimeRange,
  formatPriceTimeRangeName,
  formatPriceWeekdays
} from '@/lib/timeRangePricing'

const BILLING_ITEM_LABELS: Record<string, { zh: string; en: string }> = {
  input_tokens: { zh: '输入 Token', en: 'Input tokens' },
  output_tokens: { zh: '输出 Token', en: 'Output tokens' },
  cached_input_tokens: { zh: '缓存读取', en: 'Cache read' },
  reasoning_tokens: { zh: '推理 / 思考 Token', en: 'Reasoning tokens' },
  input: { zh: '输入 Token', en: 'Input tokens' },
  output: { zh: '输出 Token', en: 'Output tokens' },
  cached_input: { zh: '缓存读取', en: 'Cache read' },
  reasoning: { zh: '推理 / 思考 Token', en: 'Reasoning tokens' },
  cache_write_5m: { zh: '缓存写入（5 分钟）', en: 'Cache write (5m)' },
  cache_write_1h: { zh: '缓存写入（1 小时）', en: 'Cache write (1h)' },
  cache_write_30m: { zh: '缓存写入（30 分钟）', en: 'Cache write (30m)' },
  cache_write_12h: { zh: '缓存写入（12 小时）', en: 'Cache write (12h)' },
  cache_write: { zh: '缓存写入', en: 'Cache write' },
  grounding: { zh: '联网搜索', en: 'Web search' },
  web_search: { zh: '联网搜索', en: 'Web search' }
}

const COMPACT_BILLING_ZH_LABELS: Record<string, string> = {
  input_tokens: '输入',
  output_tokens: '输出',
  reasoning_tokens: '推理',
  input: '输入',
  output: '输出',
  reasoning: '推理'
}

function billingItemLabel(
  itemId: string,
  compact: boolean,
  copy: (zh: string, en: string) => string
) {
  const label = BILLING_ITEM_LABELS[itemId]
  if (!label) return itemId
  return copy(compact ? (COMPACT_BILLING_ZH_LABELS[itemId] ?? label.zh) : label.zh, label.en)
}

function billingQuantityText(item: LogBillingItem, copy: (zh: string, en: string) => string) {
  const unit = item.unit === 'calls' ? copy('次调用', 'calls') : copy('Token', 'tokens')
  return `${formatNumber(item.quantity)} ${unit}`
}

function billingPriceUnitText(item: LogBillingItem, copy: (zh: string, en: string) => string) {
  if (item.price_unit === '1K_calls') return copy('/ 1,000 次调用', '/ 1K calls')
  if (item.price_unit === '1M_tokens' || (item.unit === 'tokens' && !item.price_unit)) {
    return copy('/ 100 万 Token', '/ 1M tokens')
  }
  return item.price_unit ? `/ ${item.price_unit}` : `/${item.unit}`
}

function billingRateText(item: LogBillingItem, copy: (zh: string, en: string) => string) {
  const rate = item.unit_price_usd ?? item.unit_price_usd_per_1m ?? 0
  const exact = item.unit_price_usd_exact ?? item.unit_price_usd_per_1m_exact
  return `${formatDetailedUsd(rate, exact)} ${billingPriceUnitText(item, copy)}`
}

export function BillingBreakdownPanel({
  billing,
  lyraChild,
  pending,
  compact = false
}: {
  billing: LogBillingBreakdown | null
  lyraChild: boolean
  pending: boolean
  compact?: boolean
}) {
  const { copy, locale } = useI18n()
  const hasItems = Boolean(billing?.items?.length)
  const settlement = billing?.mode === 'lyra_settlement'
  return (
    <section
      className={`request-detail-billing${compact ? ' request-detail-billing--compact' : ''}`}
      aria-label={copy('计费明细', 'Billing breakdown')}>
      {!compact && (
        <div className="request-detail-section-heading">
          <Text size={300} weight="semibold">
            {copy('计费明细', 'Billing breakdown')}
          </Text>
          {billing && (
            <Text size={200} className="request-detail-muted">
              {settlement
                ? copy(
                    '按本次结算单价计算，金额单位为美元。',
                    'Amounts in USD at the rates used for this settlement.'
                  )
                : copy(
                    '结算时保存的价格快照，不按当前目录重新计价。',
                    'Prices were captured at settlement and do not follow later catalog changes.'
                  )}
            </Text>
          )}
        </div>
      )}
      {billing?.price_time_range ? (
        <p className="request-detail-rate-note">
          {copy('命中分时价格：', 'Matched time-based price: ')}
          {formatPriceTimeRangeName(billing.price_time_range.name, locale)} ·{' '}
          {formatPriceWeekdays(billing.price_time_range.weekdays ?? [], locale)} ·{' '}
          {formatPriceTimeRange({
            startMinute: billing.price_time_range.start_minute,
            endMinute: billing.price_time_range.end_minute,
            timeZone: `${billing.price_time_range.time_zone}${billing.price_time_range.utc_offset ? ` (${billing.price_time_range.utc_offset})` : ''}`,
            locale
          })}
        </p>
      ) : null}
      {hasItems && billing && settlement ? (
        <div className="request-settlement-viewport">
          <table className="request-settlement">
            <thead>
              <tr>
                <th scope="col">{copy('计费项', 'Item')}</th>
                <th scope="col">{copy('Token 数', 'Tokens')}</th>
                <th scope="col">{copy('单价 / 百万 Token', 'Rate / 1M tokens')}</th>
                <th scope="col">{copy('金额', 'Amount')}</th>
              </tr>
            </thead>
            <tbody>
              {billing.items.map(item => (
                <tr key={item.item_id}>
                  <th scope="row">{billingItemLabel(item.item_id, compact, copy)}</th>
                  <td>{formatNumber(item.quantity)}</td>
                  <td>
                    {formatDetailedUsd(
                      item.unit_price_usd_per_1m ?? 0,
                      item.unit_price_usd_per_1m_exact
                    )}
                  </td>
                  <td>{formatDetailedUsd(item.cost_usd, item.cost_usd_exact)}</td>
                </tr>
              ))}
            </tbody>
            <tfoot>
              <tr>
                <th scope="row" colSpan={3}>
                  {copy('实际扣费', 'Actual charge')}
                </th>
                <td>
                  {formatDetailedUsd(billing.charged_cost_usd, billing.charged_cost_usd_exact)}
                </td>
              </tr>
            </tfoot>
          </table>
        </div>
      ) : hasItems && billing ? (
        <>
          <dl className="request-detail-receipt">
            {billing.items.map(item => (
              <div className="request-detail-receipt-row" key={item.item_id}>
                <dt>
                  <span className="request-detail-receipt-label">
                    {billingItemLabel(item.item_id, compact, copy)}
                  </span>
                  <span className="request-detail-receipt-meta">
                    {billingQuantityText(item, copy)} · {copy('官方单价', 'Official rate')}{' '}
                    {billingRateText(item, copy)}
                  </span>
                  <span className="request-detail-receipt-meta">
                    {copy('原价金额', 'Original amount')}{' '}
                    {formatDetailedUsd(item.original_cost_usd, item.original_cost_usd_exact)}
                  </span>
                </dt>
                <dd>
                  <span className="request-detail-receipt-meta">{copy('金额', 'Amount')}</span>
                  <strong>{formatDetailedUsd(item.cost_usd, item.cost_usd_exact)}</strong>
                </dd>
              </div>
            ))}
          </dl>
          <dl className="request-detail-billing-totals">
            <div>
              <dt>{copy('合计', 'Total')}</dt>
              <dd>
                {formatDetailedUsd(billing.original_cost_usd, billing.original_cost_usd_exact)}
              </dd>
            </div>
            <div>
              <dt>{copy('小计', 'Subtotal')}</dt>
              <dd>{formatDetailedUsd(billing.subtotal_usd, billing.subtotal_usd_exact)}</dd>
            </div>
            <div className="request-detail-billing-total">
              <dt>{copy('实际扣费', 'Actual charge')}</dt>
              <dd>{formatDetailedUsd(billing.charged_cost_usd, billing.charged_cost_usd_exact)}</dd>
            </div>
          </dl>
        </>
      ) : (
        <p className="request-detail-muted">
          {pending
            ? copy('等待结算，费用尚未确定。', 'This request is awaiting settlement.')
            : billing && billing.charged_cost_usd === 0
              ? copy(
                  '本次请求没有产生可计费用量，实际扣费为 $0.00。',
                  'This request produced no billable usage and was charged $0.00.'
                )
              : lyraChild
                ? copy(
                    '这次调用缺少可核对的分项结算数据。',
                    'No verifiable itemized settlement is available for this call.'
                  )
                : copy('此请求暂无计费明细。', 'Billing details are unavailable for this request.')}
        </p>
      )}
    </section>
  )
}
