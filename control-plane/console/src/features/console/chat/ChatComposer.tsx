import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowUp, Brain, ChevronDown, LoaderCircle, Plus, Square, X } from 'lucide-react'

import type { ChatAttachment, ChatReasoningEffort } from '@/api/endpoints/chat'
import { Menu, MenuItemRadio, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { Tooltip } from '@/components/ui/tooltip'
import { useI18n } from '@/i18n/I18nProvider'
import { ChatAttachments } from './ChatAttachments'
import { acceptsFile, filePickerAccept, type ChatCapabilities } from './chatContext'
import { MAX_CHAT_ATTACHMENTS, readChatFiles } from './chatFiles'

interface ComposerProps {
  value: string
  onChange: (value: string) => void
  files: ChatAttachment[]
  onFiles: (files: ChatAttachment[]) => void
  capabilities: ChatCapabilities
  effort?: ChatReasoningEffort
  onEffort: (effort?: ChatReasoningEffort) => void
  onSend: () => void
  onCancel: () => void
  streaming: boolean
  docked: boolean
  disabled: boolean
  validationError?: string
  excludedFiles: number
}

function ReasoningPicker({
  effort,
  onEffort,
  capabilities,
  docked,
  disabled
}: Pick<ComposerProps, 'effort' | 'onEffort' | 'capabilities' | 'docked' | 'disabled'>) {
  const { copy } = useI18n()
  const choices = {
    auto: [copy('自动', 'Auto'), copy('沿用模型默认设置', 'Use the model default')],
    low: [copy('轻量', 'Light'), copy('适合快速问答', 'For quick questions')],
    medium: [copy('标准', 'Standard'), copy('兼顾速度与分析深度', 'Balance speed and analysis')],
    high: [
      copy('深入', 'Deep'),
      copy('适合复杂问题，可能耗时更长', 'For complex tasks, may take longer')
    ]
  }
  const mode = effort ?? 'auto'
  const label = copy('思考模式', 'Reasoning')
  if (!capabilities.efforts.length) {
    const hint = copy(
      '当前模型使用默认设置，无法调整思考强度。',
      'This model uses its default reasoning settings.'
    )
    return (
      <Tooltip content={hint}>
        <span className="chat-effort is-default" tabIndex={0} aria-label={hint}>
          <Brain size={16} aria-hidden />
          {copy('模型默认', 'Model default')}
        </span>
      </Tooltip>
    )
  }
  return (
    <Menu positioning={docked ? 'above-start' : 'below-start'} checkedValues={{ effort: [mode] }}>
      <MenuTrigger>
        <button
          type="button"
          className={effort ? 'chat-effort is-selected' : 'chat-effort'}
          aria-label={label + ' · ' + choices[mode][0]}
          disabled={disabled}>
          <Brain size={16} aria-hidden />
          {copy('思考', 'Reasoning')} · {choices[mode][0]}
          <ChevronDown size={14} aria-hidden />
        </button>
      </MenuTrigger>
      <MenuPopover className="chat-effort-menu">
        <MenuList aria-label={label}>
          {['auto' as const, ...capabilities.efforts].map(choice => (
            <MenuItemRadio
              name="effort"
              key={choice}
              value={choice}
              onSelect={() => onEffort(choice === 'auto' ? undefined : choice)}>
              <span className="chat-effort-option">
                <strong>{choices[choice][0]}</strong>
                <small>{choices[choice][1]}</small>
              </span>
            </MenuItemRadio>
          ))}
        </MenuList>
      </MenuPopover>
    </Menu>
  )
}

export default function ChatComposer({
  value,
  onChange,
  files,
  onFiles,
  capabilities,
  effort,
  onEffort,
  onSend,
  onCancel,
  streaming,
  docked,
  disabled,
  validationError,
  excludedFiles
}: ComposerProps) {
  const { copy } = useI18n()
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const picker = useRef<HTMLInputElement>(null)
  const pendingRead = useRef<symbol | null>(null)
  const [reading, setReading] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [fileError, setFileError] = useState('')
  const locked = disabled || streaming || reading
  const canSend = !locked && !validationError && (!!value.trim() || !!files.length)
  const addLabel = copy('添加文件', 'Add files')
  const removeFile = useCallback(
    (index: number) => {
      setFileError('')
      onFiles(files.filter((_, i) => i !== index))
    },
    [files, onFiles]
  )
  function submit() {
    if (!canSend || pendingRead.current) return
    setFileError('')
    onSend()
  }
  const supported = [
    copy('文本和代码', 'Text and code'),
    capabilities.image && copy('图片', 'Images'),
    capabilities.pdf && 'PDF'
  ]
    .filter(Boolean)
    .join(' · ')

  useEffect(
    () => () => {
      pendingRead.current = null
    },
    []
  )

  const resizeInput = useCallback(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`
  }, [])

  useEffect(resizeInput, [resizeInput, value])
  useEffect(() => {
    const el = textareaRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    let width = el.clientWidth
    const observer = new ResizeObserver(() => {
      if (width === el.clientWidth) return
      width = el.clientWidth
      resizeInput()
    })
    observer.observe(el)
    return () => observer.disconnect()
  }, [resizeInput])

  async function addFiles(input: File[]) {
    if (!input.length || pendingRead.current || locked) return
    const token = Symbol()
    pendingRead.current = token
    setReading(true)
    setFileError('')
    try {
      const added = await readChatFiles(input, files, copy)
      if (pendingRead.current !== token) return
      const invalid = added.find(file => !acceptsFile(file, capabilities))
      if (invalid) {
        setFileError(
          copy(
            '当前模型不支持这个文件，请切换模型。',
            'Switch to a model that supports this file.'
          ) +
            ' ' +
            invalid.filename
        )
        return
      }
      onFiles([...files, ...added])
      textareaRef.current?.focus()
    } catch (error) {
      if (pendingRead.current === token)
        setFileError(
          error instanceof Error ? error.message : copy('无法读取文件。', 'Cannot read file.')
        )
    } finally {
      if (pendingRead.current === token) {
        pendingRead.current = null
        setReading(false)
      }
    }
  }

  return (
    <div
      className={'chat-composer chat-input' + (dragging ? ' is-dragging' : '')}
      onDragOver={event => {
        if (!event.dataTransfer.types.includes('Files')) return
        event.preventDefault()
        event.dataTransfer.dropEffect = locked ? 'none' : 'copy'
        setDragging(!locked)
      }}
      onDragLeave={event => {
        if (
          !(event.relatedTarget instanceof Node) ||
          !event.currentTarget.contains(event.relatedTarget)
        )
          setDragging(false)
      }}
      onDrop={event => {
        if (!event.dataTransfer.files.length) return
        event.preventDefault()
        setDragging(false)
        void addFiles(Array.from(event.dataTransfer.files))
      }}>
      {dragging && (
        <div className="chat-drop-target">{copy('松开以添加文件', 'Drop to attach files')}</div>
      )}
      {files.length > 0 && (
        <ChatAttachments files={files} onRemove={locked ? undefined : removeFile} />
      )}
      <textarea
        ref={textareaRef}
        className="chat-textarea"
        rows={1}
        value={value}
        disabled={disabled}
        placeholder={copy('输入消息，或拖入文件…', 'Message or drop files here…')}
        aria-label={copy('消息输入框', 'Message input')}
        onChange={event => onChange(event.target.value)}
        onPaste={event => {
          const pasted = Array.from(event.clipboardData.files)
          if (!pasted.length) return
          event.preventDefault()
          void addFiles(pasted)
        }}
        onKeyDown={event => {
          if (
            event.key === 'Enter' &&
            !event.shiftKey &&
            !event.nativeEvent.isComposing &&
            event.keyCode !== 229
          ) {
            event.preventDefault()
            submit()
          }
        }}
      />
      {(fileError || validationError) && (
        <div className="chat-input-alert" role="alert">
          <span>{fileError || validationError}</span>
          {fileError && (
            <button
              type="button"
              aria-label={copy('关闭提示', 'Dismiss')}
              onClick={() => setFileError('')}>
              <X size={14} />
            </button>
          )}
        </div>
      )}
      {!streaming && excludedFiles > 0 && !fileError && !validationError && (
        <div className="chat-input-note" role="status">
          {copy(
            `本次将跳过 ${excludedFiles} 个历史附件。`,
            `${excludedFiles} earlier file(s) will be skipped.`
          )}
        </div>
      )}
      <div className="chat-composer-bottom">
        <div className="chat-composer-tools">
          <input
            ref={picker}
            type="file"
            hidden
            multiple
            accept={filePickerAccept(capabilities)}
            disabled={locked}
            aria-label={addLabel}
            onChange={event => {
              const picked = Array.from(event.target.files ?? [])
              event.target.value = ''
              void addFiles(picked)
            }}
          />
          <Tooltip
            content={
              files.length >= MAX_CHAT_ATTACHMENTS ? (
                copy('最多添加 4 个文件', 'Up to 4 files')
              ) : (
                <span>
                  {supported}
                  <br />
                  {copy(
                    '最多 4 个，单个 8 MiB，共 12 MiB',
                    'Up to 4 files, 8 MiB each, 12 MiB total'
                  )}
                </span>
              )
            }>
            <button
              type="button"
              className="chat-add-file"
              onClick={() => picker.current?.click()}
              aria-label={reading ? copy('正在读取文件', 'Reading files') : addLabel}
              disabled={locked || files.length >= MAX_CHAT_ATTACHMENTS}>
              {reading ? (
                <LoaderCircle size={18} className="animate-spin" aria-hidden />
              ) : (
                <Plus size={20} aria-hidden />
              )}
            </button>
          </Tooltip>
          <ReasoningPicker
            capabilities={capabilities}
            docked={docked}
            effort={effort}
            onEffort={onEffort}
            disabled={disabled || streaming}
          />
        </div>
        {streaming ? (
          <button
            type="button"
            className="chat-send is-stop"
            onClick={onCancel}
            aria-label={copy('停止生成', 'Stop generating')}
            title={copy('停止生成', 'Stop generating')}>
            <Square size={14} fill="currentColor" aria-hidden />
          </button>
        ) : (
          <button
            type="button"
            className="chat-send"
            disabled={!canSend}
            onClick={submit}
            aria-label={copy('发送', 'Send')}
            title={copy('发送消息 (Enter)', 'Send message (Enter)')}>
            <ArrowUp size={20} strokeWidth={2.4} aria-hidden />
          </button>
        )}
      </div>
    </div>
  )
}
