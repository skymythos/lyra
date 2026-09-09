import './LlmRequestDetailDrawer.styles.css'
import { Check, ChevronDown, Copy, X } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { Link as RouterLink } from 'react-router-dom'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { DialogBody, DialogContent, OverlayDrawer } from '@/components/ui/dialog'
import { tokens } from '@/components/ui/tokens'

import type {
  LlmRequestLogDetail,
  LogBillingBreakdown,
  LogBillingItem,
  ManagedToolBillingDetail,
  ManagedToolFacts,
  RouteTrace
} from '@/api/types'
import { DataTableViewport } from '@/components/table/DataTable'
import { dataTableClassName } from '@/components/table/dataTableStyles'
import { llmRequestFailureStatus } from '@/features/console/components/llmRequestFailureStatus'
import { ConsoleDrawerSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ProviderUsagePanel } from '@/features/console/components/ProviderUsagePanel'
import { routingPolicyHref } from '@/features/console/state/routingPolicyLink'
import { useI18n } from '@/i18n/I18nProvider'
import { formatChatDuration } from '@/lib/chatTiming'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { formatNumber } from '@/lib/formatCurrency'
import { formatDetailedUsd, totalTokenCount } from '@/lib/llmRequestLogFormatting'
import {
  formatPriceTimeRange,
  formatPriceTimeRangeName,
  formatPriceWeekdays
} from '@/lib/timeRangePricing'
import {
  formatToolExecutionMetadataJson,
  toolAttemptCount,
  toolExecutionRows,
  toolSucceededCount
} from '@/lib/toolExecutionPresentation'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: 'var(--font-mono)'
}

const useRequestDetailStyles = () =>
  ({
    policyLink: 'apigo-features-console-components-llmrequestdetaildrawer-0-policyLink'
  }) as const

function DetailRow({
  label,
  value,
  muted = false
}: {
  label: string
  value: React.ReactNode
  muted?: boolean
}) {
  return (
    <div className={`request-detail-field${muted ? ' request-detail-field--muted' : ''}`}>
      <dt>{label}</dt>
      <dd>{value}</dd>
    </div>
  )
}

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
  grounding: { zh: '联网搜索', en: 'Web search' },
  web_search: { zh: '联网搜索', en: 'Web search' }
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

function BillingBreakdownPanel({
  billing,
  copy,
  locale
}: {
  billing: LogBillingBreakdown | null
  copy: (zh: string, en: string) => string
  locale: 'zh' | 'en'
}) {
  const hasItems = Boolean(billing?.items?.length)
  return (
    <section className="request-detail-billing" aria-label={copy('计费明细', 'Billing breakdown')}>
      <div className="request-detail-section-heading">
        <Text size={300} weight="semibold">
          {copy('计费明细', 'Billing breakdown')}
        </Text>
        <Text size={200} className="request-detail-muted">
          {billing
            ? copy(
                '结算时保存的价格快照，不按当前目录重新计价。',
                'Settlement price snapshot; never re-rated against the current catalog.'
              )
            : copy('暂无计费明细', 'Billing details unavailable')}
        </Text>
      </div>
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
      {hasItems && billing ? (
        <>
          <dl className="request-detail-receipt">
            {billing.items.map(item => {
              const label = BILLING_ITEM_LABELS[item.item_id]
              return (
                <div className="request-detail-receipt-row" key={item.item_id}>
                  <dt>
                    <span className="request-detail-receipt-label">
                      {label ? copy(label.zh, label.en) : item.item_id}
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
                    <span className="request-detail-receipt-meta">
                      {copy('折后金额', 'Discounted amount')}
                    </span>
                    <strong>{formatDetailedUsd(item.cost_usd, item.cost_usd_exact)}</strong>
                  </dd>
                </div>
              )
            })}
          </dl>
          <dl className="request-detail-billing-totals">
            <div>
              <dt>{copy('合计（官方价）', 'Total (official price)')}</dt>
              <dd>
                {formatDetailedUsd(billing.original_cost_usd, billing.original_cost_usd_exact)}
              </dd>
            </div>
            <div>
              <dt>{copy('用户折扣', 'User price multiplier')}</dt>
              <dd>{Math.max(0, 100 - billing.discount_off_percent)}%</dd>
            </div>
            <div>
              <dt>{copy('折后小计', 'Discounted subtotal')}</dt>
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
          {billing && billing.charged_cost_usd === 0
            ? copy(
                '本次请求没有产生可计费用量，实际扣费为 $0.00。',
                'This request produced no billable usage and was charged $0.00.'
              )
            : copy('此请求暂无计费明细。', 'Billing details are unavailable for this request.')}
        </p>
      )}
    </section>
  )
}

function ToolUsagePanel({
  facts,
  billing,
  llmBillingStatus,
  copy
}: {
  facts: ManagedToolFacts | null
  billing: ManagedToolBillingDetail | null
  llmBillingStatus: string
  copy: (zh: string, en: string) => string
}) {
  const contentId = useId()
  const [expanded, setExpanded] = useState(false)
  const [copyStatus, setCopyStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const executionJson = useMemo(() => formatToolExecutionMetadataJson(facts), [facts])
  const entries = facts?.entries ?? []
  if (entries.length === 0 && !billing) return null

  const modelCalls = entries.reduce((sum, entry) => sum + entry.model_call_count, 0)
  const executions = toolExecutionRows(facts)
  const attemptedCalls = toolAttemptCount(facts)
  const succeededCalls = toolSucceededCount(facts)
  const llmStatus =
    llmBillingStatus === 'waiting_bill'
      ? copy('LLM 待官方结算', 'LLM awaiting official bill')
      : llmBillingStatus === 'settled'
        ? copy('LLM 已结算', 'LLM settled')
        : copy(`LLM：${llmBillingStatus || '—'}`, `LLM: ${llmBillingStatus || '—'}`)

  async function handleCopyExecutions() {
    if (!executionJson) return
    const result = await copyTextToClipboard(executionJson)
    setCopyStatus(result.ok ? 'copied' : 'failed')
    window.setTimeout(() => setCopyStatus('idle'), 1600)
  }

  return (
    <div
      style={{
        display: 'grid',
        gap: 12,
        marginTop: 20,
        paddingTop: 4
      }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'flex-start',
          justifyContent: 'space-between',
          flexWrap: 'wrap',
          gap: 10
        }}>
        <div style={{ display: 'grid', gap: 3 }}>
          <Text size={300} weight="semibold">
            {copy('工具执行记录', 'Tool execution record')}
          </Text>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {copy(
              'Gateway 记录的脱敏执行事实；费用与单价以计费明细为准。',
              'Privacy-safe Gateway execution facts; charges and rates follow the billing breakdown.'
            )}
          </Text>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
          <Badge appearance="tint" color={billing?.status === 'settled' ? 'success' : 'subtle'}>
            {billing?.status === 'settled'
              ? copy('WebSearch 已独立扣费', 'WebSearch charged independently')
              : copy('WebSearch 未扣费', 'WebSearch not charged')}
          </Badge>
          <Badge appearance="tint" color={llmBillingStatus === 'settled' ? 'success' : 'warning'}>
            {llmStatus}
          </Badge>
        </div>
      </div>
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'repeat(auto-fit, minmax(130px, 1fr))',
          gap: 12
        }}
        role="group"
        aria-label={copy('工具调用过程', 'Tool usage flow')}>
        <DetailRow
          label={copy('模型触发次数', 'Model tool calls')}
          value={formatNumber(modelCalls)}
        />
        <DetailRow
          label={copy('实际发起', 'Executed attempts')}
          value={formatNumber(attemptedCalls)}
        />
        <DetailRow
          label={copy('响应成功', 'Successful responses')}
          value={formatNumber(billing?.successful_calls ?? succeededCalls)}
        />
      </div>
      {executions.length > 0 ? (
        <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
          <Button
            appearance="subtle"
            size="small"
            aria-expanded={expanded}
            aria-controls={contentId}
            icon={
              <ChevronDown
                size={16}
                style={{
                  transform: expanded ? 'rotate(180deg)' : undefined,
                  transition: 'transform 120ms ease'
                }}
              />
            }
            iconPosition="after"
            onClick={() => setExpanded(current => !current)}>
            {expanded
              ? copy('收起记录', 'Collapse records')
              : copy(`查看 ${executions.length} 次记录`, `${executions.length} execution records`)}
          </Button>
        </div>
      ) : facts ? (
        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
          {copy(
            '历史请求仅保存聚合计数，没有逐次执行元数据。',
            'This historical request contains aggregate counts only.'
          )}
        </Text>
      ) : null}
      {expanded && executions.length > 0 ? (
        <div
          id={contentId}
          style={{
            display: 'grid',
            gap: 10,
            overflow: 'hidden',
            borderTop: `1px solid ${tokens.colorNeutralStroke2}`,
            paddingTop: 12
          }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <Text size={200} weight="semibold">
              {copy('逐次执行元数据', 'Per-execution metadata')}
            </Text>
            <Button
              appearance="subtle"
              size="small"
              icon={copyStatus === 'copied' ? <Check size={14} /> : <Copy size={14} />}
              onClick={() => void handleCopyExecutions()}>
              {copyStatus === 'copied'
                ? copy('已复制', 'Copied')
                : copyStatus === 'failed'
                  ? copy('复制失败', 'Copy failed')
                  : copy('复制 JSON', 'Copy JSON')}
            </Button>
          </div>
          <DataTableViewport>
            <table
              className={dataTableClassName()}
              style={{ minWidth: 680, borderCollapse: 'collapse' }}>
              <thead>
                <tr>
                  {[
                    copy('调用', 'Execution'),
                    copy('状态', 'Status'),
                    copy('开始时间', 'Started at'),
                    copy('耗时', 'Duration'),
                    copy('结果', 'Result')
                  ].map((label, index) => (
                    <th
                      key={label}
                      style={{
                        padding: '9px 12px',
                        textAlign: index === 0 ? 'left' : 'right',
                        color: tokens.colorNeutralForeground3,
                        fontSize: 12,
                        fontWeight: 600,
                        whiteSpace: 'nowrap'
                      }}>
                      {label}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {executions.map(execution => (
                  <tr
                    key={`${execution.tool_type}-${execution.sequence}`}
                    style={{ borderTop: `1px solid ${tokens.colorNeutralStroke2}` }}>
                    <td style={{ padding: '10px 12px', fontWeight: 600 }}>
                      {copy(`联网搜索 #${execution.sequence}`, `Web search #${execution.sequence}`)}
                    </td>
                    <td style={{ padding: '10px 12px', textAlign: 'right' }}>
                      <Badge
                        appearance="tint"
                        color={
                          execution.status === 'succeeded'
                            ? 'success'
                            : execution.status === 'failed'
                              ? 'danger'
                              : 'warning'
                        }>
                        {execution.status === 'succeeded'
                          ? copy('响应成功', 'Succeeded')
                          : execution.status === 'failed'
                            ? copy('执行失败', 'Failed')
                            : copy('未执行', 'Skipped')}
                      </Badge>
                    </td>
                    <td style={{ ...mono, padding: '10px 12px', textAlign: 'right' }}>
                      {formatBrowserDateTime(execution.started_at)}
                    </td>
                    <td style={{ ...mono, padding: '10px 12px', textAlign: 'right' }}>
                      {formatChatDuration(execution.duration_ms)}
                    </td>
                    <td style={{ ...mono, padding: '10px 12px', textAlign: 'right' }}>
                      {execution.status === 'succeeded'
                        ? copy(
                            `${formatNumber(execution.result_count ?? 0)} 条结果`,
                            `${formatNumber(execution.result_count ?? 0)} results`
                          )
                        : execution.error_code || '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </DataTableViewport>
        </div>
      ) : null}
    </div>
  )
}

const ROUTE_STEP_LABELS: Record<string, { zh: string; en: string }> = {
  policy_match: { zh: '匹配路由策略', en: 'Match routing policy' },
  candidate_evaluation: { zh: '评估候选模型', en: 'Evaluate candidate' },
  model_selection: { zh: '选择上游模型', en: 'Select upstream model' },
  request_rewrite: { zh: '应用请求改写', en: 'Apply request rewrite' },
  upstream_attempt: { zh: '请求上游模型', en: 'Call upstream model' }
}

const ROUTE_OUTCOME_LABELS: Record<string, { zh: string; en: string }> = {
  matched: { zh: '已命中', en: 'Matched' },
  eligible: { zh: '可用', en: 'Eligible' },
  ineligible: { zh: '不可用', en: 'Ineligible' },
  selected: { zh: '已选择', en: 'Selected' },
  applied: { zh: '已应用', en: 'Applied' },
  succeeded: { zh: '成功', en: 'Succeeded' },
  failed: { zh: '失败', en: 'Failed' }
}

const ROUTE_REASON_LABELS: Record<string, { zh: string; en: string }> = {
  requested_model_allowed: { zh: '请求模型在允许列表中', en: 'Requested model is allowed' },
  candidate_model_not_allowed: {
    zh: '备选模型不在允许列表中',
    en: 'Fallback candidate is not allowed'
  },
  protocol_compatible: {
    zh: '模型协议与请求兼容',
    en: 'Model protocol is compatible with the request'
  },
  protocol_mismatch: {
    zh: '模型协议与请求不兼容',
    en: 'Model protocol is incompatible with the request'
  },
  fallback_mode_auto: { zh: '按自动路由选择', en: 'Selected by automatic routing' },
  fallback_mode_explicit: {
    zh: '按显式备选顺序选择',
    en: 'Selected from the explicit fallback order'
  },
  request_model_rewritten: {
    zh: '已将请求改写为选中模型',
    en: 'Request was rewritten to the selected model'
  },
  upstream_response_success: { zh: '上游请求成功', en: 'Upstream request succeeded' },
  upstream_response_error: { zh: '上游请求失败', en: 'Upstream request failed' }
}

function RouteTracePanel({
  trace,
  copy
}: {
  trace: RouteTrace | null
  copy: (zh: string, en: string) => string
}) {
  const styles = useRequestDetailStyles()
  const [expanded, setExpanded] = useState(false)

  if (!trace) {
    return <p className="request-detail-empty-route">{copy('无路由记录', 'No routing record')}</p>
  }

  const steps = [...(trace.steps ?? [])].sort((a, b) => a.sequence - b.sequence)
  return (
    <div
      style={{
        marginTop: 20,
        overflow: 'hidden',
        border: `1px solid ${tokens.colorNeutralStroke2}`,
        borderRadius: tokens.borderRadiusMedium,
        background: tokens.colorNeutralBackground2
      }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          flexWrap: 'wrap',
          gap: '10px 16px',
          padding: '12px 16px',
          borderBottom: expanded ? `1px solid ${tokens.colorNeutralStroke2}` : undefined
        }}>
        <div
          style={{
            display: 'grid',
            minWidth: 220,
            flex: '1 1 280px',
            gap: 2
          }}>
          <Text as="p" size={300} weight="semibold" style={{ margin: 0 }}>
            {copy('路由执行过程', 'Routing execution')}
          </Text>
          <Text
            as="p"
            size={200}
            title={`${trace.policy_name} · ${trace.policy_id} · v${trace.policy_version}`}
            style={{
              margin: 0,
              overflow: 'hidden',
              color: tokens.colorNeutralForeground3,
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap'
            }}>
            {trace.policy_name} ·{' '}
            <RouterLink
              aria-label={copy(
                `查看路由策略 ${trace.policy_name}（${trace.policy_id}）`,
                `View routing policy ${trace.policy_name} (${trace.policy_id})`
              )}
              className={styles.policyLink}
              to={routingPolicyHref(trace.policy_id)}>
              {trace.policy_id}
            </RouterLink>{' '}
            · v{trace.policy_version} ·{' '}
            {trace.fallback_mode === 'auto'
              ? copy('自动选择', 'Automatic selection')
              : copy('显式备选', 'Explicit fallback')}
          </Text>
        </div>
        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'minmax(0, 1fr) auto minmax(0, 1fr)',
            alignItems: 'center',
            minWidth: 280,
            flex: '2 1 420px',
            gap: 10
          }}>
          <div style={{ minWidth: 0 }}>
            <Text size={100} style={{ display: 'block', color: tokens.colorNeutralForeground3 }}>
              {copy('请求模型', 'Requested model')}
            </Text>
            <Text
              size={200}
              weight="semibold"
              style={{
                ...mono,
                display: 'block',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap'
              }}
              title={trace.requested_model}>
              {trace.requested_model}
            </Text>
          </div>
          <Text
            size={400}
            style={{
              color: trace.model_rewritten
                ? tokens.colorBrandForeground1
                : tokens.colorNeutralForeground3
            }}>
            →
          </Text>
          <div style={{ minWidth: 0, textAlign: 'right' }}>
            <Text size={100} style={{ display: 'block', color: tokens.colorNeutralForeground3 }}>
              {copy('最终上游模型', 'Final upstream model')}
            </Text>
            <Text
              size={200}
              weight="semibold"
              style={{
                ...mono,
                display: 'block',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap'
              }}
              title={trace.final_model}>
              {trace.final_model}
            </Text>
          </div>
        </div>
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'flex-end',
            flex: '0 0 auto',
            gap: 8
          }}>
          <Badge appearance="tint" color={trace.truncated ? 'warning' : 'success'}>
            {trace.truncated
              ? copy('轨迹已截断', 'Trace truncated')
              : copy('策略已执行', 'Policy applied')}
          </Badge>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {copy(`${steps.length} 个步骤`, `${steps.length} steps`)}
          </Text>
          <Button
            appearance="subtle"
            size="small"
            icon={
              <ChevronDown
                size={16}
                style={{
                  transform: expanded ? 'rotate(180deg)' : undefined,
                  transition: 'transform 120ms ease'
                }}
              />
            }
            iconPosition="after"
            aria-expanded={expanded}
            onClick={() => setExpanded(current => !current)}>
            {expanded ? copy('收起详情', 'Collapse') : copy('展开详情', 'Details')}
          </Button>
        </div>
      </div>
      {expanded ? (
        <div style={{ display: 'grid', padding: '4px 16px 12px' }}>
          {trace.truncated ? (
            <Text
              size={200}
              style={{ padding: '10px 0 0', color: tokens.colorPaletteDarkOrangeForeground1 }}>
              {copy(
                '步骤超过安全上限，以下轨迹不完整。',
                'The safe step limit was reached; this trace is incomplete.'
              )}
            </Text>
          ) : null}
          {steps.map((step, index) => {
            const kind = ROUTE_STEP_LABELS[step.kind]
            const outcome = ROUTE_OUTCOME_LABELS[step.outcome]
            const reason = step.reason_code ? ROUTE_REASON_LABELS[step.reason_code] : undefined
            const failed = step.outcome === 'failed' || step.outcome === 'ineligible'
            return (
              <div
                key={`${step.sequence}-${step.kind}-${step.model ?? ''}`}
                style={{ display: 'grid', gridTemplateColumns: '28px minmax(0, 1fr)', gap: 10 }}>
                <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center' }}>
                  <div
                    style={{
                      display: 'grid',
                      flex: '0 0 22px',
                      width: 22,
                      height: 22,
                      marginTop: 12,
                      placeItems: 'center',
                      borderRadius: '50%',
                      color: failed
                        ? tokens.colorStatusDangerForeground1
                        : tokens.colorBrandForeground1,
                      background: failed
                        ? tokens.colorStatusDangerBackground1
                        : tokens.colorBrandBackground2,
                      fontSize: 11,
                      fontWeight: 700
                    }}>
                    {step.sequence}
                  </div>
                  {index < steps.length - 1 ? (
                    <div
                      style={{
                        width: 1,
                        minHeight: 30,
                        flex: 1,
                        background: tokens.colorNeutralStroke2
                      }}
                    />
                  ) : null}
                </div>
                <div style={{ display: 'grid', gap: 4, padding: '10px 0 12px' }}>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      gap: 8
                    }}>
                    <Text size={200} weight="semibold">
                      {kind ? copy(kind.zh, kind.en) : copy('路由处理', 'Routing step')}
                    </Text>
                    <Badge appearance="tint" color={failed ? 'danger' : 'success'}>
                      {outcome ? copy(outcome.zh, outcome.en) : copy('已处理', 'Processed')}
                    </Badge>
                  </div>
                  {step.model ? (
                    <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground2 }}>
                      {step.model}
                    </Text>
                  ) : null}
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {reason
                      ? copy(reason.zh, reason.en)
                      : copy(
                          '由路由策略完成此步判定。',
                          'This decision was made by the routing policy.'
                        )}
                  </Text>
                </div>
              </div>
            )
          })}
          {steps.length === 0 ? (
            <Text
              size={200}
              style={{ padding: '14px 0 2px', color: tokens.colorNeutralForeground3 }}>
              {copy(
                '策略已命中，但未记录执行步骤。',
                'The policy matched, but no execution steps were recorded.'
              )}
            </Text>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

export function LlmRequestDetailDrawer({
  open,
  log,
  loading,
  error,
  onClose,
  onRetry,
  onCopySnippet
}: {
  open: boolean
  log: LlmRequestLogDetail | null
  loading: boolean
  error: string | null
  onClose: () => void
  onRetry: () => void
  onCopySnippet: (text: string) => void
}) {
  const { copy, locale } = useI18n()
  const [idCopyResult, setIdCopyResult] = useState<{ id: string; ok: boolean } | null>(null)
  const currentIdCopyResult = idCopyResult?.id === log?.id ? idCopyResult : null

  async function copyRequestId() {
    if (!log) return
    const id = log.id
    const result = await copyTextToClipboard(id)
    setIdCopyResult({ id, ok: result.ok })
  }

  const failureStatus = log && !log.ok ? llmRequestFailureStatus(log.error_code) : null

  return (
    <OverlayDrawer
      open={open}
      position="end"
      size="large"
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}
      className="request-detail-drawer max-w-[860px]"
      style={{
        maxWidth: 680,
        width: '100%'
      }}>
      <DialogBody style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 0 }}>
        <header className="request-detail-header">
          <div className="request-detail-heading-row">
            <div className="request-detail-heading">
              <Text size={200} className="request-detail-muted">
                {copy('请求详情', 'Request detail')}
              </Text>
              <Text as="h2" size={500} weight="semibold">
                {log?.model ?? copy('正在加载', 'Loading')}
              </Text>
            </div>
            <Button
              appearance="subtle"
              size="small"
              aria-label={copy('关闭抽屉', 'Close drawer')}
              icon={<X className="h-4 w-4" />}
              onClick={onClose}
            />
          </div>
          {log ? (
            <>
              <div className="request-detail-identity">
                <span title={log.id} className="request-detail-id">
                  {log.id}
                </span>
                <Button
                  appearance="subtle"
                  size="small"
                  aria-label={
                    currentIdCopyResult?.ok
                      ? copy('请求 ID 已复制', 'Request ID copied')
                      : currentIdCopyResult
                        ? copy('复制失败，重试', 'Copy failed, retry')
                        : copy('复制请求 ID', 'Copy request ID')
                  }
                  icon={
                    currentIdCopyResult?.ok ? (
                      <Check className="h-3.5 w-3.5" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )
                  }
                  onClick={() => void copyRequestId()}
                />
              </div>
              <div className="request-detail-status">
                <Badge appearance="tint" color={log.ok ? 'success' : 'danger'}>
                  {log.ok ? copy('成功', 'Success') : copy('失败', 'Failed')}
                </Badge>
                <Text size={200} className="request-detail-muted">
                  {formatBrowserDateTime(log.time)}
                </Text>
              </div>
            </>
          ) : null}
        </header>

        <DialogContent
          style={{ flex: 1, overflowY: 'auto', padding: '16px 20px' }}
          className="request-detail-content">
          {loading && !log ? (
            <ConsoleDrawerSkeleton label={copy('正在加载请求详情', 'Loading request detail')} />
          ) : error ? (
            <div
              style={{
                display: 'grid',
                minHeight: 240,
                placeItems: 'center',
                textAlign: 'center'
              }}>
              <div>
                <Text as="p" style={{ color: tokens.colorStatusDangerForeground1 }}>
                  {error}
                </Text>
                <Button appearance="secondary" onClick={onRetry}>
                  {copy('重试', 'Retry')}
                </Button>
              </div>
            </div>
          ) : log ? (
            <>
              {failureStatus ? (
                <section
                  className="request-detail-failure"
                  aria-label={copy('失败原因', 'Failure reason')}>
                  <Text size={300} weight="semibold">
                    {copy(failureStatus.title.zh, failureStatus.title.en)}
                  </Text>
                  <p>{copy(failureStatus.explanation.zh, failureStatus.explanation.en)}</p>
                  {log.error_code ? <code>{log.error_code}</code> : null}
                  {log.error_reason ? <p>{log.error_reason}</p> : null}
                </section>
              ) : null}
              <dl
                className="request-detail-kpis"
                aria-label={copy('费用与性能', 'Cost and performance')}>
                <DetailRow
                  label={copy('实际扣费', 'Actual charge')}
                  value={
                    log.billing_status === 'waiting_bill'
                      ? copy('待结算', 'Pending')
                      : formatDetailedUsd(
                          log.billing?.charged_cost_usd ?? log.cost_usd,
                          log.billing?.charged_cost_usd_exact ?? log.cost_usd_exact
                        )
                  }
                />
                <DetailRow
                  label={copy('首 Token 延迟', 'First-token latency')}
                  value={
                    <>
                      {formatNumber(log.first_token_ms)} <small>ms</small>
                    </>
                  }
                />
                <DetailRow
                  label={copy('完整耗时', 'Full duration')}
                  value={
                    <>
                      {formatNumber(log.duration_ms)} <small>ms</small>
                    </>
                  }
                />
                <DetailRow
                  label={copy('Token 总量', 'Total tokens')}
                  value={formatNumber(totalTokenCount(log.tokens))}
                />
              </dl>
              <section
                className="request-detail-section"
                aria-label={copy('基础信息', 'Request information')}>
                <Text as="h3" size={300} weight="semibold">
                  {copy('基础信息', 'Request information')}
                </Text>
                <dl className="request-detail-metadata">
                  <DetailRow label={copy('成员', 'Member')} value={log.member_name} />
                  <DetailRow label="API Key" value={log.api_key_name} />
                  <DetailRow
                    label={copy('请求接口', 'Request endpoint')}
                    value={log.request_path || '—'}
                  />
                  <DetailRow
                    label={copy('请求类型', 'Request type')}
                    value={
                      log.is_stream === null
                        ? copy('未知', 'Unknown')
                        : log.is_stream
                          ? copy('流式（Stream）', 'Streaming')
                          : copy('非流式', 'Non-streaming')
                    }
                  />
                  <DetailRow
                    label={copy('调用者原始 IP', 'Original caller IP')}
                    value={log.client_ip || '—'}
                  />
                  {log.response_model && log.response_model !== log.model ? (
                    <DetailRow
                      label={copy('实际响应模型', 'Response model')}
                      value={log.response_model}
                    />
                  ) : null}
                </dl>
              </section>
              <section
                className="request-detail-section"
                aria-label={copy('Token 用量', 'Token usage')}>
                <Text as="h3" size={300} weight="semibold">
                  {copy('Token 用量', 'Token usage')}
                </Text>
                <dl className="request-detail-tokens">
                  <DetailRow
                    label={copy('输入', 'Input')}
                    value={formatNumber(log.tokens.input)}
                    muted={log.tokens.input === 0}
                  />
                  <DetailRow
                    label={copy('输出', 'Output')}
                    value={formatNumber(log.tokens.output)}
                    muted={log.tokens.output === 0}
                  />
                  <DetailRow
                    label={copy('缓存命中', 'Cached')}
                    value={formatNumber(log.tokens.cached)}
                    muted={log.tokens.cached === 0}
                  />
                  <DetailRow
                    label={copy('推理 / 思考', 'Reasoning')}
                    value={formatNumber(log.tokens.reasoning)}
                    muted={log.tokens.reasoning === 0}
                  />
                  {(log.tokens.cache_write_5m ?? 0) > 0 ? (
                    <DetailRow
                      label={copy('缓存写入（5 分钟）', 'Cache write (5m)')}
                      value={formatNumber(log.tokens.cache_write_5m ?? 0)}
                    />
                  ) : null}
                  {(log.tokens.cache_write_1h ?? 0) > 0 ? (
                    <DetailRow
                      label={copy('缓存写入（1 小时）', 'Cache write (1h)')}
                      value={formatNumber(log.tokens.cache_write_1h ?? 0)}
                    />
                  ) : null}
                </dl>
              </section>
              <BillingBreakdownPanel
                billing={log.billing}
                copy={copy}
                locale={locale === 'zh' ? 'zh' : 'en'}
              />
              <ToolUsagePanel
                facts={log.tool_facts}
                billing={log.tool_billing}
                llmBillingStatus={log.billing_status}
                copy={copy}
              />
              <RouteTracePanel key={log.id} trace={log.route_trace} copy={copy} />

              <ProviderUsagePanel
                key={log.id}
                exactJson={log.provider_usage_json}
                usage={log.provider_usage}
              />

              {log.request_snippet ? (
                <div
                  style={{
                    marginTop: 20,
                    border: `1px solid ${tokens.colorNeutralStroke2}`,
                    background: tokens.colorNeutralBackgroundInverted,
                    padding: 16
                  }}>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      marginBottom: 8
                    }}>
                    <Text
                      className="locale-uppercase"
                      size={100}
                      style={{
                        textTransform: 'uppercase',
                        letterSpacing: '0.16em',
                        color: tokens.colorNeutralForegroundInverted2
                      }}>
                      {copy('请求示例', 'Request snippet')}
                    </Text>
                    <Button
                      appearance="primary"
                      size="small"
                      icon={<Copy className="h-3 w-3" />}
                      onClick={() => onCopySnippet(log.request_snippet)}>
                      {copy('复制', 'Copy')}
                    </Button>
                  </div>
                  <pre
                    style={{
                      ...mono,
                      maxHeight: 192,
                      overflow: 'auto',
                      fontSize: 12,
                      lineHeight: 1.6,
                      color: tokens.colorNeutralForegroundInverted,
                      margin: 0,
                      whiteSpace: 'pre-wrap'
                    }}>
                    {log.request_snippet}
                  </pre>
                </div>
              ) : null}
            </>
          ) : null}
        </DialogContent>
      </DialogBody>
    </OverlayDrawer>
  )
}
