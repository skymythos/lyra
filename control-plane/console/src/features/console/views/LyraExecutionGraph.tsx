import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import { ArrowDownToLine, CircleCheck, CircleX, GitBranch, GitMerge } from 'lucide-react'

import type { LlmRequestLog } from '@/api/types'
import { useI18n } from '@/i18n/I18nProvider'
import { formatChatDuration } from '@/lib/chatTiming'
import { formatNumber } from '@/lib/formatCurrency'
import { formatDetailedUsd, totalTokenCount } from '@/lib/llmRequestLogFormatting'
import { executionStatus, type compositionGraph } from './lyraExecutionPresentation'
import './LyraExecutionGraph.css'

type Graph = NonNullable<ReturnType<typeof compositionGraph>>

function verticalEdge(from: number, to: number, top: number, bottom: number) {
  if (Math.abs(from - to) < 2) return `M${from} ${top} V${bottom}`
  const mid = (top + bottom) / 2
  const turn = Math.sign(to - from) * 9
  return `M${from} ${top} V${mid - 9} q0 9 ${turn} 9 H${to - turn} q${turn} 0 ${turn} 9 V${bottom}`
}

function graphEdges(canvas: HTMLElement) {
  const boxes = Array.from(canvas.querySelectorAll<HTMLElement>('[data-step]'), el => ({
    x: el.offsetLeft + el.offsetWidth / 2,
    y: el.offsetTop + el.offsetHeight / 2,
    top: el.offsetTop,
    bottom: el.offsetTop + el.offsetHeight,
    left: el.offsetLeft,
    right: el.offsetLeft + el.offsetWidth,
    succeeded: el.dataset.step === 'succeeded'
  }))
  const source = boxes[0]
  const sink = boxes[boxes.length - 1]
  const candidates = boxes.slice(1, -1)
  const stacked = candidates.some(node => node.top !== candidates[0].top)
  const paths: string[] = []
  for (const node of candidates) {
    if (stacked) {
      paths.push(`M${source.x} ${source.bottom} v14 H${node.left - 20} V${node.y} H${node.left}`)
      if (node.succeeded)
        paths.push(`M${node.right} ${node.y} h20 V${sink.top - 14} H${sink.x} V${sink.top}`)
    } else {
      paths.push(verticalEdge(source.x, node.x, source.bottom, node.top))
      if (node.succeeded) paths.push(verticalEdge(node.x, sink.x, node.bottom, sink.top))
    }
  }
  return paths
}

export function LyraExecutionGraph({
  graph,
  selected,
  onSelect,
  parallel,
  focusRequest,
  onFocusComplete
}: {
  graph: Graph
  selected: LlmRequestLog
  onSelect: (call: LlmRequestLog) => void
  parallel: (call: LlmRequestLog) => boolean
  focusRequest: Pick<LlmRequestLog, 'id' | 'api_key_id'> | null
  onFocusComplete: () => void
}) {
  const { copy } = useI18n()
  const arrow = useId()
  const ref = useRef<HTMLDivElement>(null)
  const nodes = useRef(new Map<string, HTMLButtonElement>())
  const [paths, setPaths] = useState<string[]>([])
  const { candidates, synthesis } = graph
  const statusKey = candidates.map(call => call.lyra_attempt?.status).join(',')

  useLayoutEffect(() => {
    const canvas = ref.current
    if (!canvas) return
    const update = () => setPaths(graphEdges(canvas))
    update()
    const observer = new ResizeObserver(update)
    observer.observe(canvas)
    canvas.querySelectorAll('[data-step]').forEach(el => observer.observe(el))
    return () => observer.disconnect()
  }, [statusKey])

  useEffect(() => {
    if (!focusRequest) return
    const target = nodes.current.get(JSON.stringify([focusRequest.api_key_id, focusRequest.id]))
    target?.focus({ preventScroll: true })
    target?.scrollIntoView({ block: 'center', behavior: 'smooth' })
    if (target) onFocusComplete()
  }, [focusRequest, onFocusComplete])

  function node(call: LlmRequestLog) {
    const identity = JSON.stringify([call.api_key_id, call.id])
    const final = call === synthesis
    const status = call.lyra_attempt!.status
    const success = status === 'succeeded'
    const RoleIcon = final ? GitMerge : GitBranch
    const StatusIcon = success ? CircleCheck : CircleX
    const label = final
      ? copy('合成回答', 'Synthesis')
      : parallel(call)
        ? copy('并行候选', 'Parallel candidate')
        : copy('生成候选', 'Candidate')
    return (
      <button
        key={identity}
        ref={element => {
          if (element) nodes.current.set(identity, element)
          else nodes.current.delete(identity)
        }}
        type="button"
        data-step={status}
        aria-pressed={selected === call}
        onClick={() => onSelect(call)}
        className="lyra-dag-node">
        <span className="lyra-dag-role">
          <RoleIcon size={15} aria-hidden />
          {label}
          <span
            className={
              success ? 'text-[var(--colorStatusSuccessForeground1)]' : 'text-ui-destructive'
            }>
            <StatusIcon size={15} aria-hidden />
            <span>{executionStatus(status, copy).label}</span>
          </span>
        </span>
        <strong>{call.model}</strong>
        <span className="mt-auto text-xs text-ui-muted-foreground">
          {formatChatDuration(call.duration_ms)} · {formatNumber(totalTokenCount(call.tokens))}{' '}
          Token
        </span>
        <span className="text-[13px] font-semibold">
          {call.billing_status === 'waiting_bill'
            ? copy('待结算', 'Pending')
            : formatDetailedUsd(call.cost_usd, call.cost_usd_exact)}
        </span>
      </button>
    )
  }

  const inputs = candidates
    .filter(call => call.lyra_attempt?.status === 'succeeded')
    .map(call => call.model)
    .join(', ')
  return (
    <div
      className="lyra-dag"
      role="group"
      aria-label={copy(
        `${synthesis.model} 合成来自 ${inputs} 的候选回答`,
        `${synthesis.model} synthesizes candidates from ${inputs}`
      )}>
      <div className="lyra-dag-canvas" ref={ref} data-count={candidates.length}>
        <svg
          aria-hidden
          className="absolute inset-0 h-full w-full pointer-events-none text-ui-primary-text">
          <defs>
            <marker
              id={arrow}
              viewBox="0 0 8 8"
              markerWidth="8"
              markerHeight="8"
              markerUnits="userSpaceOnUse"
              refX="8"
              refY="4"
              orient="auto">
              <path d="M0 0 8 4 0 8Z" fill="currentColor" />
            </marker>
          </defs>
          {paths.map(path => (
            <path
              key={path}
              d={path}
              fill="none"
              stroke="currentColor"
              strokeWidth={1.5}
              markerEnd={`url(#${arrow})`}
            />
          ))}
        </svg>
        <span
          data-step="source"
          className="flex w-fit items-center gap-1.5 rounded-full border border-[var(--colorNeutralStroke2)] bg-[var(--colorNeutralBackground1)] px-3 py-1.5 text-xs font-medium text-ui-muted-foreground">
          <ArrowDownToLine size={15} aria-hidden />
          {copy('请求输入', 'Request input')}
        </span>
        <div className="lyra-dag-candidates">{candidates.map(node)}</div>
        {node(synthesis)}
      </div>
    </div>
  )
}
