import { Fragment, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  Check,
  ChartNoAxesGantt,
  CircleDollarSign,
  Copy,
  ChevronRight,
  Layers,
  Timer,
  Workflow,
  X
} from 'lucide-react'

import { logsList } from '@/api/endpoints/console'
import type { LlmRequestLog, LyraExecutionSummary } from '@/api/types'
import { Button } from '@/components/ui/button'
import {
  DialogClose,
  DrawerBody,
  DrawerHeader,
  DrawerHeaderTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import { Badge, MessageBar, MessageBarBody } from '@/components/ui/display'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Tooltip } from '@/components/ui/tooltip'
import { BillingBreakdownPanel } from '@/features/console/components/BillingBreakdownPanel'
import type { AnalyticsScope } from '@/features/console/components/analyticsScope'
import { formatChatDuration } from '@/lib/chatTiming'
import { compactRequestId, formatDetailedUsd, totalTokenCount } from '@/lib/llmRequestLogFormatting'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { displayTimeZone } from '@/lib/dateTime'
import { formatNumber, formatUsdExact } from '@/lib/formatCurrency'
import { LyraExecutionGraph } from './LyraExecutionGraph'
import { LyraInputContent, LyraOutputContent } from './LyraContentPanel'
import { useLogDetail } from './useLogDetail'
import {
  attemptRole,
  attemptTimeline,
  canInspectCompositionTimeline,
  compositionGraph,
  executionDuration,
  executionMode,
  executionStatus,
  executionTime,
  tokenShare
} from './lyraExecutionPresentation'

const PAGE_SIZE = 10

export function ExecutionStatus({ status }: { status: string }) {
  const { copy } = useI18n()
  const { color, label } = executionStatus(status, copy)
  return (
    <Badge appearance="tint" color={color} className="max-w-full gap-1.5">
      <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-current" />
      {label}
    </Badge>
  )
}

function ExecutionHeader({ execution }: { execution: LyraExecutionSummary }) {
  const { copy } = useI18n()
  const [copied, setCopied] = useState<boolean | null>(null)
  const copyLabel = copy('复制执行 ID', 'Copy execution ID')

  async function copyId() {
    const result = await copyTextToClipboard(execution.execution_id)
    setCopied(result.ok)
  }

  return (
    <header>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h3 className="min-w-0 text-xl font-bold tracking-tight wrap-anywhere @lg:text-2xl">
          {execution.model}
        </h3>
        <ExecutionStatus status={execution.status} />
      </div>
      <div className="mt-2 flex flex-col items-start gap-x-4 gap-y-1 text-sm text-ui-muted-foreground @lg:flex-row @lg:items-center">
        <span
          className="flex max-w-full shrink-0 items-center gap-2 wrap-anywhere"
          title={execution.mode}>
          <Workflow aria-hidden className="shrink-0" size={16} />
          {executionMode(execution.mode, copy)}
        </span>
        <span aria-hidden className="hidden h-4 border-l border-ui-border @lg:block" />
        <div className="flex min-w-0 max-w-full items-center gap-2">
          <span className="shrink-0">{copy('执行 ID', 'Execution ID')}</span>
          <code className="text-[13px] wrap-anywhere select-all">{execution.execution_id}</code>
          <Tooltip content={copyLabel}>
            <Button
              appearance="subtle"
              size="small"
              aria-label={copyLabel}
              onClick={copyId}
              icon={
                copied ? (
                  <Check className="text-[var(--colorStatusSuccessForeground1)]" />
                ) : (
                  <Copy />
                )
              }
            />
          </Tooltip>
        </div>
      </div>
      <div role="status">
        {copied === true && (
          <span className="sr-only">{copy('已复制执行 ID', 'Execution ID copied')}</span>
        )}
        {copied === false && (
          <p className="mt-2 text-sm text-ui-destructive">
            {copy('复制失败，请手动复制执行 ID。', 'Could not copy. Copy the ID manually.')}
          </p>
        )}
      </div>
    </header>
  )
}

function ExecutionSummary({ execution }: { execution: LyraExecutionSummary }) {
  const { copy } = useI18n()
  const cost = formatUsdExact(execution.cost_usd)
  const metrics = [
    {
      label: copy('执行耗时', 'Duration'),
      value: executionDuration(execution.started_at, execution.finished_at),
      icon: Timer
    },
    {
      label: copy('总 Token', 'Total tokens'),
      value: `${formatNumber(execution.total_tokens)} Token`,
      icon: Layers
    },
    {
      label: copy('已结算费用 (USD)', 'Settled cost (USD)'),
      value: cost ?? '—',
      icon: CircleDollarSign,
      hint: cost === '$0.00' && copy('尚未结算时显示为 $0.00', 'Shown as $0.00 before settlement')
    }
  ]

  return (
    <dl className="mt-3 flex flex-wrap gap-x-5 gap-y-2 border-b border-ui-border pb-4 text-[13px] tabular-nums">
      {metrics.map(({ label, value, icon: Icon, hint }) => (
        <div key={label} className="flex items-center gap-1.5" title={hint || label}>
          <dt className="text-ui-muted-foreground">
            <Icon aria-hidden size={15} />
            <span className="sr-only">{label}</span>
          </dt>
          <dd className="font-medium">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

function ExecutionTiming({ execution }: { execution: LyraExecutionSummary }) {
  const { copy } = useI18n()
  const timeZone = displayTimeZone()
  const withMillis = [execution.started_at, execution.finished_at].some(
    time => time && Date.parse(time) % 1000
  )
  return (
    <section className="min-w-0">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-base font-semibold">{copy('执行时间', 'Timing')}</h3>
        <span className="text-xs text-ui-muted-foreground">{timeZone}</span>
      </div>
      <dl className="relative mt-4 space-y-3 text-sm before:absolute before:inset-y-4 before:left-1 before:border-l before:border-ui-border">
        {[
          { label: copy('开始时间', 'Started'), time: execution.started_at },
          { label: copy('结束时间', 'Finished'), time: execution.finished_at }
        ].map(({ label, time }) => (
          <div key={label} className="flex flex-wrap items-center justify-between gap-2">
            <dt className="flex items-center gap-3 text-ui-muted-foreground">
              <span aria-hidden className="size-2 rounded-full border-2 border-current" />
              {label}
            </dt>
            <dd className="ml-auto font-medium tabular-nums" title={time ?? undefined}>
              {executionTime(time, timeZone, withMillis)}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

function TokenBreakdown({ execution }: { execution: LyraExecutionSummary }) {
  const { copy } = useI18n()
  const { input_tokens: input, output_tokens: output, total_tokens: total } = execution
  const showSplit = total > 0 && input >= 0 && output >= 0 && input + output === total
  const parts = [
    { label: copy('输入 Token', 'Input tokens'), value: input, color: 'bg-ui-primary-text' },
    {
      label: copy('输出 Token', 'Output tokens'),
      value: output,
      color: 'bg-[var(--colorPaletteTealForeground2)]'
    }
  ]

  return (
    <section className="min-w-0 border-t border-ui-border pt-5">
      <h3 className="text-base font-semibold">{copy('Token 分布', 'Token breakdown')}</h3>
      {showSplit && (
        <div aria-hidden className="mt-4 flex h-2 overflow-hidden rounded-full">
          {parts.map(({ label, value, color }) => (
            <span key={label} className={color} style={{ flex: value }} />
          ))}
        </div>
      )}
      <dl className="mt-4 space-y-3 text-sm">
        {parts.map(({ label, value, color }) => (
          <div key={label} className="flex flex-wrap items-center justify-between gap-2">
            <dt className="flex items-center gap-2 text-ui-muted-foreground">
              {showSplit && <span aria-hidden className={`size-2 rounded-full ${color}`} />}
              {label}
            </dt>
            <dd className="ml-auto font-medium tabular-nums">
              {formatNumber(value)}
              {showSplit && (
                <span className="inline-block w-16 text-right font-normal text-ui-muted-foreground">
                  {tokenShare(value, total)}
                </span>
              )}
            </dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

function LoadError({ message, retry }: { message: string; retry: () => void }) {
  const { copy } = useI18n()
  return (
    <MessageBar intent="error">
      <MessageBarBody>
        {message}{' '}
        <Button appearance="subtle" onClick={retry}>
          {copy('重试', 'Retry')}
        </Button>
      </MessageBarBody>
    </MessageBar>
  )
}

const callGrid =
  'grid-cols-[minmax(0,1fr)_auto_auto] items-center gap-x-3 gap-y-1 @lg:grid-cols-[minmax(0,1fr)_auto_5rem_4.5rem_7rem_1rem] @lg:gap-x-2'

type AttemptInterval = NonNullable<ReturnType<typeof attemptTimeline>>[number]

function CallTimeline({ call, interval }: { call: LlmRequestLog; interval?: AttemptInterval }) {
  const { copy } = useI18n()
  const role = call.lyra_attempt?.role
  if (!role) return null
  const final = role === 'synthesizer' || role === 'answer'
  return (
    <span className="col-span-full mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
      <span
        className={final ? 'text-[var(--colorPaletteTealForeground2)]' : 'text-ui-primary-text'}>
        {attemptRole(role, copy)}
        {interval?.parallel && copy(' · 并行', ' · Parallel')}
      </span>
      {interval && (
        <>
          <span
            aria-hidden
            className="order-last relative h-1.5 w-full overflow-hidden rounded-full bg-ui-border @lg:order-none @lg:ml-auto @lg:w-[54%]">
            <span
              className={`absolute inset-y-0 rounded-full ${final ? 'bg-[var(--colorPaletteTealForeground2)]' : 'bg-ui-primary-text'}`}
              style={{ left: `${interval.left}%`, width: `${interval.width}%` }}
            />
          </span>
          <span className="ml-auto text-right text-ui-muted-foreground @lg:ml-0 @lg:w-32">
            {formatChatDuration(interval.start)} – {formatChatDuration(interval.end)}
          </span>
        </>
      )}
    </span>
  )
}

function ModelCall({
  call,
  interval,
  selected,
  onOpen
}: {
  call: LlmRequestLog
  interval?: AttemptInterval
  selected?: boolean
  onOpen: () => void
}) {
  const { copy } = useI18n()
  const duration = formatChatDuration(call.duration_ms)
  const total = formatNumber(totalTokenCount(call.tokens))
  const cost =
    call.billing_status === 'waiting_bill'
      ? copy('待结算', 'Pending')
      : formatDetailedUsd(call.cost_usd, call.cost_usd_exact)

  return (
    <button
      className={`${callGrid} grid w-full cursor-pointer px-3 py-3 text-left text-sm tabular-nums hover:bg-ui-muted focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ui-primary aria-pressed:bg-ui-primary/10 aria-pressed:shadow-[inset_3px_0_var(--colorBrandForegroundLink)]`}
      type="button"
      aria-pressed={selected}
      aria-haspopup={selected == null ? 'dialog' : undefined}
      onClick={onOpen}>
      <span className="min-w-0">
        <span className="block truncate font-medium" title={call.model}>
          {call.model}
        </span>
        <span
          className="mt-0.5 block truncate font-mono text-xs text-ui-muted-foreground"
          title={call.id}>
          {compactRequestId(call.id)}
        </span>
      </span>
      <span className="flex justify-center @lg:w-20">
        <ExecutionStatus status={call.lyra_attempt?.status ?? (call.ok ? 'completed' : 'failed')} />
      </span>
      <span className="hidden text-right @lg:block">{duration}</span>
      <span className="hidden text-right @lg:block">
        {total}
        <span className="sr-only"> {copy('Token', 'tokens')}</span>
      </span>
      <span className="hidden text-right wrap-anywhere @lg:block">{cost}</span>
      {selected == null ? (
        <ChevronRight aria-hidden size={16} className="text-ui-muted-foreground" />
      ) : selected ? (
        <Check size={16} aria-hidden className="text-ui-primary-text" />
      ) : (
        <span />
      )}
      <span className="col-span-full flex flex-wrap gap-x-4 text-xs text-ui-muted-foreground @lg:hidden">
        <span>{duration}</span>
        <span>
          {total} {copy('Token', 'tokens')}
        </span>
        <span>{cost}</span>
      </span>
      <CallTimeline call={call} interval={interval} />
    </button>
  )
}

type CallsProps = {
  sessionKey: string | null
  scope: AnalyticsScope
  onOpenRequest: (call: LlmRequestLog) => void
}

function CallTable({
  items,
  timeline,
  selected,
  onSelect
}: {
  items: LlmRequestLog[]
  timeline: AttemptInterval[] | null
  selected?: LlmRequestLog | null
  onSelect: (call: LlmRequestLog) => void
}) {
  const { copy } = useI18n()
  return (
    <div className="overflow-hidden rounded-lg border border-ui-border">
      <div
        aria-hidden
        className={`${callGrid} hidden bg-ui-muted px-3 py-2 text-xs text-ui-muted-foreground @lg:grid`}>
        <span>{copy('模型 / 请求 ID', 'Model / Request ID')}</span>
        <span className="w-20 text-center">{copy('状态', 'Status')}</span>
        <span className="text-right">{copy('耗时', 'Duration')}</span>
        <span className="text-right">{copy('Token', 'Tokens')}</span>
        <span className="text-right">{copy('费用', 'Cost')}</span>
      </div>
      <ul className="divide-y divide-ui-border">
        {items.map((call, index) => (
          <li key={`${call.api_key_id}:${call.time}:${call.id}`}>
            <ModelCall
              call={call}
              selected={selected === undefined ? undefined : selected === call}
              interval={timeline?.[index]}
              onOpen={() => onSelect(call)}
            />
          </li>
        ))}
      </ul>
    </div>
  )
}

function SelectedCallDetails({
  call,
  sessionKey,
  scope,
  onOpenRequest,
  candidates,
  onSelect,
  tab,
  onTabChange
}: CallsProps & {
  call: LlmRequestLog
  candidates: LlmRequestLog[]
  onSelect: (call: LlmRequestLog) => void
  tab: string
  onTabChange: (tab: string) => void
}) {
  const { copy } = useI18n()
  const detail = useLogDetail(sessionKey, scope, call)
  const content = detail.data?.lyra_content
  const billing = detail.data && (
    <BillingBreakdownPanel
      billing={detail.data.billing}
      lyraChild
      pending={detail.data.billing_status === 'waiting_bill'}
      compact
    />
  )
  return (
    <section className="mt-4 min-w-0">
      <div className="mb-1 flex flex-wrap items-center gap-x-2 gap-y-1">
        <h3 className="text-base font-semibold">
          {content ? copy('模型调用', 'Model call') : copy('计费明细', 'Billing breakdown')}
        </h3>
        <span className="text-xs text-ui-muted-foreground wrap-anywhere">{call.model}</span>
        {content?.redacted && (
          <Badge appearance="tint" color="subtle" size="small">
            {copy('已脱敏', 'Redacted')}
          </Badge>
        )}
        <Button
          appearance="subtle"
          size="small"
          className="ml-auto text-ui-primary-text"
          aria-haspopup="dialog"
          onClick={() => onOpenRequest(call)}>
          {copy('请求详情', 'Request detail')}
          <ChevronRight size={15} aria-hidden />
        </Button>
      </div>
      {detail.isError ? (
        <LoadError
          message={copy('无法加载计费明细。', 'Could not load billing details.')}
          retry={() => void detail.refetch()}
        />
      ) : !detail.data ? (
        <p role="status" className="text-sm text-ui-muted-foreground">
          {copy('正在加载调用详情…', 'Loading call details…')}
        </p>
      ) : content ? (
        <Tabs value={tab} onValueChange={onTabChange} className="mt-2 min-w-0 gap-3">
          <TabsList aria-label={copy('调用详情', 'Call details')}>
            <TabsTrigger value="input">{copy('输入', 'Input')}</TabsTrigger>
            <TabsTrigger value="output">{copy('输出', 'Output')}</TabsTrigger>
            <TabsTrigger value="billing">{copy('计费明细', 'Billing breakdown')}</TabsTrigger>
          </TabsList>
          <TabsContent value="input" className="min-w-0">
            <LyraInputContent
              key={JSON.stringify([call.api_key_id, call.id])}
              content={content}
              selected={call}
              candidates={candidates}
              onSelect={onSelect}
            />
          </TabsContent>
          <TabsContent value="output" className="min-w-0">
            <LyraOutputContent
              key={JSON.stringify([call.api_key_id, call.id])}
              output={content.output}
              call={call}
            />
          </TabsContent>
          <TabsContent value="billing" className="min-w-0">
            {billing}
          </TabsContent>
        </Tabs>
      ) : (
        billing
      )}
    </section>
  )
}

function useCallSelection(items: LlmRequestLog[]) {
  const [selection, setSelection] = useState<Pick<LlmRequestLog, 'id' | 'api_key_id'> | null>(null)
  const [tab, setTab] = useState('input')
  const selected = items.find(
    item => item.id === selection?.id && item.api_key_id === selection.api_key_id
  )
  function select({ id, api_key_id }: LlmRequestLog) {
    setSelection({ id, api_key_id })
  }
  return { selected, select, tab, setTab }
}

function CompositionCalls({
  items,
  graph,
  timeline,
  ...props
}: CallsProps & {
  items: LlmRequestLog[]
  graph: NonNullable<ReturnType<typeof compositionGraph>>
  timeline: AttemptInterval[] | null
}) {
  const { copy } = useI18n()
  const { selected = graph.synthesis, select, tab, setTab } = useCallSelection(items)
  const [view, setView] = useState('dag')
  const [focusRequest, setFocusRequest] = useState<Pick<LlmRequestLog, 'id' | 'api_key_id'> | null>(
    null
  )
  function selectSource(call: LlmRequestLog) {
    select(call)
    setView('dag')
    setFocusRequest({ id: call.id, api_key_id: call.api_key_id })
  }
  return (
    <section className="min-w-0 border-b border-ui-border pb-3">
      <Tabs value={view} onValueChange={setView} className="gap-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-base font-semibold">{copy('执行编排', 'Orchestration')}</h3>
          <TabsList aria-label={copy('编排视图', 'Orchestration view')}>
            <TabsTrigger value="dag">
              <Workflow aria-hidden />
              {copy('依赖图', 'DAG')}
            </TabsTrigger>
            <TabsTrigger value="timeline">
              <ChartNoAxesGantt aria-hidden />
              {copy('时间线', 'Timeline')}
            </TabsTrigger>
          </TabsList>
        </div>
        <TabsContent value="dag">
          <LyraExecutionGraph
            graph={graph}
            selected={selected}
            onSelect={select}
            focusRequest={focusRequest}
            onFocusComplete={() => setFocusRequest(null)}
            parallel={call => timeline?.[items.indexOf(call)]?.parallel ?? false}
          />
        </TabsContent>
        <TabsContent value="timeline">
          {timeline && (
            <p className="mb-2 text-xs text-ui-muted-foreground">
              {copy('相对首次子调用', 'From first model call')}
            </p>
          )}
          <CallTable items={items} timeline={timeline} selected={selected} onSelect={select} />
        </TabsContent>
      </Tabs>
      <SelectedCallDetails
        call={selected}
        candidates={graph.candidates}
        onSelect={selectSource}
        tab={tab}
        onTabChange={setTab}
        {...props}
      />
    </section>
  )
}

function CompositionTimeline({
  items,
  timeline,
  ...props
}: CallsProps & {
  items: LlmRequestLog[]
  timeline: AttemptInterval[]
}) {
  const { selected, select, tab, setTab } = useCallSelection(items)
  const candidates = items.filter(call => call.lyra_attempt?.role === 'panel')
  return (
    <>
      <CallTable items={items} timeline={timeline} selected={selected ?? null} onSelect={select} />
      {selected && (
        <SelectedCallDetails
          call={selected}
          candidates={candidates}
          onSelect={select}
          tab={tab}
          onTabChange={setTab}
          {...props}
        />
      )}
    </>
  )
}

function ExecutionCalls({
  execution,
  sessionKey,
  scope,
  onOpenRequest
}: CallsProps & {
  execution: LyraExecutionSummary
}) {
  const { copy } = useI18n()
  const { execution_id: executionId, attempt_count: attemptCount } = execution
  const [page, setPage] = useState(1)
  const calls = useQuery({
    queryKey: ['logs/list', 'lyra_calls', sessionKey, scope, executionId, page],
    queryFn: ({ signal }) =>
      logsList(
        {
          view: 'lyra_calls',
          execution_id: executionId,
          scope,
          page,
          page_size: PAGE_SIZE
        },
        signal
      )
  })
  const total = calls.data?.total
  const incomplete = total != null && attemptCount != null && total !== attemptCount
  const timeline =
    calls.data && !incomplete ? attemptTimeline(calls.data.items, calls.data.total) : null
  if (calls.data && !calls.isError) {
    const graph = compositionGraph(execution, calls.data.items, calls.data.total)
    if (graph)
      return (
        <CompositionCalls
          items={calls.data.items}
          graph={graph}
          timeline={timeline}
          sessionKey={sessionKey}
          scope={scope}
          onOpenRequest={onOpenRequest}
        />
      )
  }
  const hasRoles = calls.data?.items.some(call => call.lyra_attempt)
  return (
    <section className="min-w-0 border-b border-ui-border pb-5">
      <h3 className="mb-3 flex flex-wrap items-baseline gap-2 text-base font-semibold">
        {hasRoles ? copy('执行编排', 'Orchestration') : copy('子模型调用', 'Model calls')}
        {total != null && !incomplete && (
          <span className="text-sm font-normal text-ui-muted-foreground">
            {hasRoles
              ? copy(`${formatNumber(total)} 次子模型调用`, `${formatNumber(total)} model calls`)
              : copy(`共 ${formatNumber(total)} 次`, `${formatNumber(total)} total`)}
          </span>
        )}
        {timeline && (
          <span className="ml-auto text-xs font-normal text-ui-muted-foreground">
            {copy('相对首次子调用', 'From first model call')}
          </span>
        )}
      </h3>
      {incomplete && (
        <p className="mb-3 text-sm text-ui-muted-foreground" role="status">
          {copy(
            `引擎记录了 ${attemptCount} 次尝试，当前有 ${total} 条子请求明细。`,
            `The engine recorded ${attemptCount} attempts. Details are available for ${total} requests.`
          )}
        </p>
      )}
      {calls.isLoading ? (
        <p role="status" className="text-sm text-ui-muted-foreground">
          {copy('正在加载子模型调用…', 'Loading model calls…')}
        </p>
      ) : calls.isError ? (
        <LoadError
          message={copy('无法加载子模型调用。', 'Could not load model calls.')}
          retry={() => void calls.refetch()}
        />
      ) : !calls.data?.items.length ? (
        <p className="text-sm text-ui-muted-foreground">
          {copy('暂无子模型调用记录。', 'No model calls recorded.')}
        </p>
      ) : timeline && canInspectCompositionTimeline(execution, calls.data.items) ? (
        <CompositionTimeline
          items={calls.data.items}
          timeline={timeline}
          sessionKey={sessionKey}
          scope={scope}
          onOpenRequest={onOpenRequest}
        />
      ) : (
        <CallTable items={calls.data.items} timeline={timeline} onSelect={onOpenRequest} />
      )}
      {(page > 1 || (total != null && total > PAGE_SIZE)) && (
        <div className="mt-3 flex items-center justify-end gap-2 text-sm">
          <Button
            appearance="outline"
            size="small"
            disabled={page === 1 || calls.isFetching}
            onClick={() => setPage(page - 1)}>
            {copy('上一页', 'Previous')}
          </Button>
          <span>{copy(`第 ${page} 页`, `Page ${page}`)}</span>
          <Button
            appearance="outline"
            size="small"
            disabled={calls.isFetching || !total || page * PAGE_SIZE >= total}
            onClick={() => setPage(page + 1)}>
            {copy('下一页', 'Next')}
          </Button>
        </div>
      )}
    </section>
  )
}

export function LyraExecutionDrawer({
  execution,
  onClose,
  ...calls
}: CallsProps & {
  execution: LyraExecutionSummary | null
  onClose: () => void
}) {
  const { copy } = useI18n()
  return (
    <OverlayDrawer
      className="text-ui-foreground"
      open={!!execution}
      position="end"
      size="large"
      style={{ maxWidth: 680, width: '100%' }}
      onOpenChange={(event, data) => {
        if (data.open) return
        if (event.type === 'pointerdown') event.preventDefault()
        onClose()
      }}>
      <DrawerHeader className="border-b border-ui-border px-4 py-4 sm:px-6">
        <DrawerHeaderTitle
          action={
            <DialogClose asChild>
              <Button
                appearance="subtle"
                aria-label={copy('关闭详情', 'Close details')}
                icon={<X />}
              />
            </DialogClose>
          }>
          {copy('执行详情', 'Execution details')}
        </DrawerHeaderTitle>
      </DrawerHeader>
      <DrawerBody className="@container space-y-4 px-4 py-4 sm:px-6">
        {execution && (
          <Fragment key={execution.execution_id}>
            <ExecutionHeader execution={execution} />
            <ExecutionSummary execution={execution} />
            <ExecutionCalls execution={execution} {...calls} />
            <ExecutionTiming execution={execution} />
            <TokenBreakdown execution={execution} />
          </Fragment>
        )}
      </DrawerBody>
    </OverlayDrawer>
  )
}
