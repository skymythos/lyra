import { useEffect, useRef } from 'react'
import { Send, Square } from 'lucide-react'

import { mergeClasses } from '@/components/ui/utils'
import { Tooltip } from '@/components/ui/tooltip'
import { useI18n } from '@/i18n/I18nProvider'

export default function ChatComposer({
  value,
  onChange,
  onSend,
  onCancel,
  streaming,
  disabled
}: {
  value: string
  onChange: (value: string) => void
  onSend: () => void
  onCancel: () => void
  streaming: boolean
  disabled?: boolean
}) {
  const { copy } = useI18n()
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`
  }, [value])

  const canSend = !streaming && !disabled && value.trim().length > 0

  return (
    <div className="chat-composer">
      <textarea
        ref={textareaRef}
        className="chat-textarea"
        rows={1}
        value={value}
        disabled={disabled}
        aria-label={copy('消息输入框', 'Message input')}
        onChange={event => onChange(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
            event.preventDefault()
            if (canSend) onSend()
          }
        }}
      />
      <div className="chat-composer-bottom">
        <div className="chat-composer-actions">
          {streaming ? (
            <Tooltip content={copy('停止生成', 'Stop generating')} relationship="label">
              <button
                type="button"
                className={mergeClasses('chat-send', 'is-stop')}
                onClick={onCancel}>
                <Square size={15} aria-hidden />
              </button>
            </Tooltip>
          ) : (
            <Tooltip content={copy('发送', 'Send')} relationship="label">
              <button
                type="button"
                className="chat-send"
                disabled={!canSend}
                onClick={onSend}>
                <Send size={15} aria-hidden />
              </button>
            </Tooltip>
          )}
        </div>
      </div>
    </div>
  )
}
