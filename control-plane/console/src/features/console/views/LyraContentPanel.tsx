import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Check, ChevronRight, Copy, ExternalLink } from 'lucide-react'

import type { LlmRequestLog, LyraRequestContent } from '@/api/types'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import {
  candidateSource,
  contentCandidates,
  lyraRequestSections,
  type ContentText
} from './lyraContentPresentation'
import './LyraContentPanel.css'

function TextBlock({ value }: { value: ContentText }) {
  const { copy } = useI18n()
  const [status, setStatus] = useState<'idle' | 'copied' | 'failed'>('idle')
  const [expandable, setExpandable] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const pre = useRef<HTMLPreElement>(null)
  useLayoutEffect(() => {
    const element = pre.current
    if (!element) return
    const measure = () => setExpandable(element.scrollHeight > 320)
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    measure()
    return () => observer.disconnect()
  }, [value.display, expanded])
  async function copyValue() {
    const result = await copyTextToClipboard(value.copy)
    setStatus(result.ok ? 'copied' : 'failed')
  }
  return (
    <div className="lyra-content-text" data-expanded={expanded}>
      <div className="lyra-content-actions">
        {(expandable || expanded) && (
          <Button
            appearance="subtle"
            size="small"
            aria-expanded={expanded}
            onClick={() => setExpanded(current => !current)}>
            {expanded ? copy('收起', 'Collapse') : copy('展开全文', 'Expand full text')}
          </Button>
        )}
        <Button
          appearance="subtle"
          size="small"
          icon={status === 'copied' ? <Check size={14} /> : <Copy size={14} />}
          onClick={() => void copyValue()}>
          {status === 'copied'
            ? copy('已复制', 'Copied')
            : status === 'failed'
              ? copy('复制失败', 'Copy failed')
              : copy('复制', 'Copy')}
        </Button>
      </div>
      <pre ref={pre}>{value.display || copy('没有记录内容。', 'No content was recorded.')}</pre>
    </div>
  )
}

function Disclosure({
  title,
  children,
  defaultOpen = false
}: {
  title: ReactNode
  children: ReactNode
  defaultOpen?: boolean
}) {
  const [open, setOpen] = useState(defaultOpen)
  return (
    <details
      className="lyra-content-disclosure"
      open={open}
      onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span>{title}</span>
      </summary>
      <div className="lyra-content-disclosure-body">{children}</div>
    </details>
  )
}

export function LyraInputContent({
  content,
  selected,
  candidates,
  onSelect
}: {
  content: LyraRequestContent
  selected: LlmRequestLog
  candidates: LlmRequestLog[]
  onSelect: (call: LlmRequestLog) => void
}) {
  const { copy } = useI18n()
  const sections = lyraRequestSections(content)
  const answers = contentCandidates(content)
  return (
    <div className="lyra-content-sections">
      {sections.instructions && (
        <Disclosure title={copy('系统指令', 'System instructions')}>
          <TextBlock value={sections.instructions} />
        </Disclosure>
      )}
      {sections.original && (
        <Disclosure title={copy('原始用户请求', 'Original user request')} defaultOpen>
          {!sections.originalExact && (
            <p className="lyra-content-note">
              {copy(
                '原始 JSON 不可用，数值可能已被舍入。',
                'Exact JSON is unavailable; numbers may have been rounded.'
              )}
            </p>
          )}
          <TextBlock value={sections.original} />
        </Disclosure>
      )}
      {answers.map((answer, index) => {
        const source = candidateSource(answer, selected, candidates)
        return (
          <Disclosure
            key={`${answer.request_id}:${index}`}
            title={
              <>
                {copy(`候选回答 ${index + 1}`, `Candidate ${index + 1}`)}
                <span className="lyra-content-model">{answer.model}</span>
              </>
            }>
            <div className="lyra-content-source">
              <span title={answer.request_id}>{answer.request_id}</span>
              {source ? (
                <Button
                  appearance="subtle"
                  size="small"
                  onClick={() => onSelect(source)}
                  icon={<ExternalLink size={14} />}>
                  {copy('查看来源节点', 'View source node')}
                </Button>
              ) : (
                <span>{copy('来源节点不可用', 'Source node unavailable')}</span>
              )}
            </div>
            <LyraOutputContent output={answer.output} call={source} />
          </Disclosure>
        )
      })}
      <Disclosure title={copy('实际输入', 'Actual input')} defaultOpen={!sections.original}>
        <p className="lyra-content-note">
          {copy('Lyra 发往网关的实际输入。', 'The actual input sent by Lyra to the gateway.')}
        </p>
        <TextBlock value={sections.input} />
      </Disclosure>
      <Disclosure title={copy('完整请求 JSON', 'Full request JSON')}>
        <p className="lyra-content-note">
          {copy('Lyra 发往网关的完整请求。', 'The complete request sent by Lyra to the gateway.')}
        </p>
        <TextBlock value={sections.request} />
      </Disclosure>
    </div>
  )
}

export function LyraOutputContent({ output, call }: { output: string; call?: LlmRequestLog }) {
  const { copy } = useI18n()
  if (output !== '') return <TextBlock value={{ display: output, copy: output }} />
  const tokens = call?.tokens
  return (
    <div className="lyra-content-text space-y-1 p-3">
      <div className="text-sm font-medium">
        {copy('模型返回了空文本', 'The model returned empty text')}
      </div>
      <p className="lyra-content-note">
        {tokens && tokens.output === 0 && tokens.reasoning > 0
          ? copy(
              `本次输出的 ${tokens.reasoning} 个 Token 全部用于推理，没有可展示的回答。`,
              `All ${tokens.reasoning} output tokens were used for reasoning. There is no visible answer.`
            )
          : copy('此调用没有返回可展示的回答。', 'This call returned no visible answer.')}
      </p>
    </div>
  )
}
