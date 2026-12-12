import { useEffect, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { Bot, Brain, Check, ChevronDown, Copy, User } from 'lucide-react'

import { mergeClasses } from '@/components/ui/utils'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import type {
  ChatAttachment,
  ChatReasoningEffort,
  ChatSelection,
  ChatUsageEvent
} from '@/api/endpoints/chat'
import { ChatAttachments } from './ChatAttachments'

export type ChatMessageStatus = 'streaming' | 'done' | 'error' | 'interrupted' | 'cancelled'

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  reasoning: string
  status: ChatMessageStatus
  error?: string
  model?: string
  usage?: ChatUsageEvent
  attachments?: ChatAttachment[]
  attachmentSource?: ChatSelection
  reasoningEffort?: ChatReasoningEffort
}

function ReasoningBlock({ reasoning, streaming }: { reasoning: string; streaming: boolean }) {
  const { copy } = useI18n()
  // Null follows the stream: open while streaming, collapsed once finished.
  const [manual, setManual] = useState<boolean | null>(null)
  const open = manual ?? streaming
  return (
    <div className={mergeClasses('chat-reasoning', open && 'is-open')}>
      <button
        type="button"
        className="chat-reasoning-trigger"
        aria-expanded={open}
        onClick={() => setManual(!open)}>
        <span className="chat-reasoning-label">
          <Brain size={13} aria-hidden />
          {copy('思考过程', 'Reasoning')}
          {streaming ? <span className="chat-reasoning-live">{copy('进行中', 'Live')}</span> : null}
        </span>
        <ChevronDown size={14} className="chat-reasoning-chevron" aria-hidden />
      </button>
      {open ? (
        <div className="chat-reasoning-content">
          <span className="chat-plain-text">{reasoning}</span>
        </div>
      ) : null}
    </div>
  )
}

function CopyReply({ content }: { content: string }) {
  const { copy } = useI18n()
  const [copied, setCopied] = useState<boolean>()
  useEffect(() => {
    if (copied === undefined) return
    const timer = window.setTimeout(() => setCopied(undefined), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])
  const label = copy('复制回复', 'Copy response')
  return (
    <div className="chat-msg-actions">
      <button
        type="button"
        className="chat-msg-action"
        title={label}
        aria-label={label}
        onClick={async () => setCopied((await copyTextToClipboard(content)).ok)}>
        {copied ? <Check size={15} aria-hidden /> : <Copy size={15} aria-hidden />}
        <span role="status">
          {copied === true && copy('已复制', 'Copied')}
          {copied === false && copy('请手动选择并复制', 'Select the text to copy manually')}
        </span>
      </button>
    </div>
  )
}

function AssistantContent({ message }: { message: ChatMessage }) {
  if (message.status === 'streaming' && !message.content && !message.reasoning) {
    return (
      <span className="inline-flex items-center gap-1" aria-hidden>
        <span className="chat-typing-dot" />
        <span className="chat-typing-dot" style={{ animationDelay: '0.15s' }} />
        <span className="chat-typing-dot" style={{ animationDelay: '0.3s' }} />
      </span>
    )
  }
  return (
    <div className="chat-markdown">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: props => <a {...props} target="_blank" rel="noreferrer" />,
          table: props => (
            <div className="chat-markdown-table-wrap">
              <table {...props} />
            </div>
          )
        }}>
        {message.content}
      </ReactMarkdown>
    </div>
  )
}

export default function ChatMessageList({ messages }: { messages: ChatMessage[] }) {
  const { copy } = useI18n()
  const effortLabels: Record<ChatReasoningEffort, string> = {
    low: copy('轻量思考', 'Light reasoning'),
    medium: copy('标准思考', 'Standard reasoning'),
    high: copy('深入思考', 'Deep reasoning')
  }
  return (
    <>
      {messages.map(message => (
        <div
          key={message.id}
          className={mergeClasses('chat-msg', message.role === 'user' && 'is-user')}>
          <span className="chat-msg-avatar" aria-hidden>
            {message.role === 'user' ? <User size={16} /> : <Bot size={16} />}
          </span>
          <div className="chat-msg-body">
            {message.role === 'assistant' ? (
              <div className="chat-msg-head">
                <span className="chat-msg-name">{message.model ?? copy('助手', 'Assistant')}</span>
                {message.reasoningEffort && effortLabels[message.reasoningEffort] && (
                  <span className="chat-effort-used">{effortLabels[message.reasoningEffort]}</span>
                )}
              </div>
            ) : null}
            {message.reasoning ? (
              <ReasoningBlock
                reasoning={message.reasoning}
                streaming={message.status === 'streaming'}
              />
            ) : null}
            {message.role === 'user' && !!message.attachments?.length && (
              <ChatAttachments files={message.attachments} />
            )}
            {(message.role === 'assistant' || message.content) && (
              <div className="chat-msg-content">
                {message.role === 'user' ? (
                  <span className="chat-plain-text">{message.content}</span>
                ) : (
                  <AssistantContent message={message} />
                )}
              </div>
            )}
            {message.status === 'error' ? (
              <p className="chat-msg-interrupted" role="alert">
                {message.error ?? copy('请求失败，请重试。', 'The request failed. Please retry.')}
              </p>
            ) : null}
            {message.status === 'interrupted' ? (
              <p className="chat-msg-interrupted" role="alert">
                {copy('回复已中断。', 'The response was interrupted.')}
              </p>
            ) : null}
            {message.status === 'cancelled' ? (
              <p className="chat-msg-interrupted">{copy('已停止生成。', 'Generation stopped.')}</p>
            ) : null}
            {message.role === 'assistant' && message.content && message.status !== 'streaming' && (
              <CopyReply content={message.content} />
            )}
          </div>
        </div>
      ))}
    </>
  )
}
