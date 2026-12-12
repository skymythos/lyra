import '@/styles/chat.css'
import '../chat/ChatWorkspace.css'

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { MessageSquare, MessageSquarePlus, PanelLeft, Trash2, X } from 'lucide-react'

import {
  addLyraChatGroup,
  LYRA_CHAT_GROUP,
  buildChatCatalogGroups,
  buildChatSupplyGroups,
  chatMessageSend,
  chatModelList,
  formatChatStreamError,
  initialChatSelection,
  type ChatAttachment,
  type ChatReasoningEffort,
  type ChatSelection
} from '@/api/endpoints/chat'
import {
  platformModels,
  workspaceSupplyModels,
  workspaceSupplyProviders
} from '@/api/endpoints/workspaceSupply'
import { ProviderModelPicker } from '@/features/console/chat/ProviderModelPicker'
import { Button } from '@/components/ui/button'
import { Alert } from 'tdesign-react'
import { ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { usePlatform } from '@/state/PlatformContext'
import ChatMessageList, { type ChatMessage } from '@/features/console/chat/ChatMessageList'
import ChatComposer from '@/features/console/chat/ChatComposer'
import {
  appendMessage,
  createConversation,
  createLocalChatId,
  deleteConversation,
  listConversations,
  loadMessages,
  updateConversationSelection,
  updateMessage,
  type LocalChatConversation,
  type LocalChatMessage
} from '@/features/console/chat/localChatStore'

import {
  acceptsFile,
  buildChatHistory,
  chatCapabilities,
  MAX_MESSAGE_BYTES
} from '@/features/console/chat/chatContext'

const TITLE_LENGTH = 30

function toChatMessage({
  conversationId: _id,
  createdAt: _time,
  ...message
}: LocalChatMessage): ChatMessage {
  return message
}

export default function ChatView() {
  const { userId, isAdmin } = usePlatform()
  return <ChatSession key={userId} userId={userId} isAdmin={isAdmin} />
}

function ChatSession({ userId, isAdmin }: { userId: string | null; isAdmin: boolean }) {
  const { copy } = useI18n()
  const [storageFailed, setStorageFailed] = useState(false)
  const storeSafe = useCallback((task: Promise<unknown>) => {
    task.catch(() => setStorageFailed(true))
  }, [])
  // Supply providers/models are platform-admin endpoints; skip the queries
  // for regular accounts instead of firing requests that 403.
  const chatModelsQuery = useQuery({
    queryKey: ['chat/model-list', userId],
    queryFn: ({ signal }) => chatModelList(signal)
  })
  const providersQuery = useQuery({
    queryKey: ['supply/providers', userId],
    queryFn: ({ signal }) => workspaceSupplyProviders(signal),
    enabled: isAdmin
  })
  const supplyModelsQuery = useQuery({
    queryKey: ['supply/models', userId],
    queryFn: ({ signal }) => workspaceSupplyModels(signal),
    enabled: isAdmin
  })
  // Regular members cannot read the supply endpoints; their picker cascade
  // comes from the member-visible platform catalog projection instead.
  const platformModelsQuery = useQuery({
    queryKey: ['platform/models', userId],
    queryFn: ({ signal }) => platformModels(signal),
    enabled: !isAdmin
  })
  const groups = useMemo(
    () =>
      addLyraChatGroup(
        isAdmin
          ? buildChatSupplyGroups(
              providersQuery.data?.items ?? [],
              supplyModelsQuery.data?.items ?? []
            )
          : buildChatCatalogGroups(platformModelsQuery.data?.items ?? []),
        chatModelsQuery.data?.items ?? []
      ),
    [
      isAdmin,
      providersQuery.data,
      supplyModelsQuery.data,
      platformModelsQuery.data,
      chatModelsQuery.data
    ]
  )

  const [providerId, setProviderId] = useState('')
  const [modelSlug, setModelSlug] = useState('')
  const initializedRef = useRef(false)
  const [effort, setEffort] = useState<ChatReasoningEffort>()
  const [files, setFiles] = useState<ChatAttachment[]>([])
  const [loadingHistory, setLoadingHistory] = useState(false)
  const selectedGroup = groups.find(group => group.id === providerId)
  const selectedModel = selectedGroup?.models.find(model => model.slug === modelSlug)
  const capabilities = useMemo(
    () =>
      chatCapabilities(
        selectedModel,
        chatModelsQuery.data?.items.find(model => model.slug === modelSlug)
      ),
    [selectedModel, chatModelsQuery.data, modelSlug]
  )
  const activeEffort = effort && capabilities.efforts.includes(effort) ? effort : undefined
  const modelsReady =
    chatModelsQuery.isSuccess &&
    (isAdmin
      ? providersQuery.isSuccess && supplyModelsQuery.isSuccess
      : platformModelsQuery.isSuccess)

  useEffect(() => {
    if (initializedRef.current || !modelsReady) return
    const selection = initialChatSelection(groups, chatModelsQuery.data?.default_slug ?? '')
    if (!selection) return
    initializedRef.current = true
    setProviderId(selection.providerId)
    setModelSlug(selection.modelSlug)
  }, [groups, modelsReady, chatModelsQuery.data])

  const [conversations, setConversations] = useState<LocalChatConversation[]>([])
  // Null means the current chat has not been persisted yet.
  const [activeConversationId, setActiveConversationId] = useState<string | null>(null)
  const [newChatKey, setNewChatKey] = useState(0)
  const [mobileSidebarOpen, setMobileSidebarOpen] = useState(false)
  const sidebarToggleRef = useRef<HTMLButtonElement>(null)
  const sidebarRef = useRef<HTMLElement>(null)
  const wasSidebarOpen = useRef(false)
  useEffect(() => {
    if (mobileSidebarOpen) {
      sidebarRef.current?.querySelector<HTMLButtonElement>('.chat-sidebar-close')?.focus()
    } else if (wasSidebarOpen.current && window.matchMedia('(max-width: 760px)').matches) {
      sidebarToggleRef.current?.focus()
    }
    wasSidebarOpen.current = mobileSidebarOpen
  }, [mobileSidebarOpen])
  const closeSidebar = useCallback(() => setMobileSidebarOpen(false), [])
  const [messages, setMessages] = useState<ChatMessage[]>([])
  const [draft, setDraft] = useState('')
  const [streaming, setStreaming] = useState(false)
  const abortRef = useRef<AbortController | null>(null)
  const scrollRef = useRef<HTMLDivElement>(null)
  // Guards async message loads against rapid conversation switches.
  const loadTokenRef = useRef(0)

  useEffect(() => {
    const el = scrollRef.current
    if (el) el.scrollTop = el.scrollHeight
  }, [messages])

  useEffect(
    () => () => {
      loadTokenRef.current++
      abortRef.current?.abort()
    },
    []
  )

  const applyConversationSelection = useCallback((conversation: LocalChatConversation) => {
    setEffort(conversation.reasoningEffort)
    // Keep the original target even if unavailable. Only an explicit picker
    // action may move an existing conversation to a different channel.
    initializedRef.current = true
    setProviderId(conversation.providerId)
    setModelSlug(conversation.modelSlug)
  }, [])

  const restoredRef = useRef(false)
  // Restore the most recent conversation once the account and model groups are known.
  useEffect(() => {
    if (restoredRef.current || !userId || !modelsReady) return
    restoredRef.current = true
    setLoadingHistory(true)
    const loadToken = loadTokenRef.current
    let cancelled = false
    let completed = false
    void (async () => {
      try {
        const list = await listConversations(userId)
        if (cancelled) return
        const latest = list[0]
        const stored = latest ? await loadMessages(userId, latest.id) : []
        if (cancelled || loadToken !== loadTokenRef.current) return
        completed = true
        setConversations(list)
        if (!latest || loadToken !== loadTokenRef.current) return
        setActiveConversationId(latest.id)
        applyConversationSelection(latest)
        setMessages(stored.map(toChatMessage))
      } catch (error) {
        if (!cancelled) setStorageFailed(true)
        console.warn('[chat] unable to restore local conversations', error)
      } finally {
        if (!cancelled && loadToken === loadTokenRef.current) setLoadingHistory(false)
      }
    })()
    return () => {
      cancelled = true
      if (!completed && loadToken === loadTokenRef.current) restoredRef.current = false
    }
  }, [userId, modelsReady, applyConversationSelection])

  const changeSelection = (selection: ChatSelection, reasoningEffort?: ChatReasoningEffort) => {
    if (!selection.modelSlug || !selection.providerId) return
    initializedRef.current = true
    setProviderId(selection.providerId)
    setModelSlug(selection.modelSlug)
    setEffort(reasoningEffort)
    if (!userId || !activeConversationId) return
    const settings = { ...selection, reasoningEffort }
    setConversations(previous =>
      previous.map(item => (item.id === activeConversationId ? { ...item, ...settings } : item))
    )
    storeSafe(updateConversationSelection(userId, activeConversationId, settings))
  }

  const touchConversation = useCallback((conversationId: string) => {
    setConversations(prev =>
      prev
        .map(item => (item.id === conversationId ? { ...item, updatedAt: Date.now() } : item))
        .sort((left, right) => right.updatedAt - left.updatedAt)
    )
  }, [])

  const patchMessage = useCallback(
    (id: string, patch: (message: ChatMessage) => Partial<ChatMessage>) => {
      setMessages(prev =>
        prev.map(message => (message.id === id ? { ...message, ...patch(message) } : message))
      )
    },
    []
  )

  const lyraPrompt = modelSlug.startsWith('lyra/') ? draft.trim() : ''
  const { history, excludedFiles, oversized } = useMemo(
    () =>
      streaming
        ? { history: [], excludedFiles: 0, oversized: false }
        : buildChatHistory(messages, { providerId, modelSlug }, capabilities, files, lyraPrompt),
    [streaming, messages, providerId, modelSlug, capabilities, files, lyraPrompt]
  )
  const unsupported = files.find(file => !acceptsFile(file, capabilities))
  const validationError = unsupported
    ? copy(
        '当前模型不支持这个附件，请移除或切换模型。',
        'Remove this attachment or switch models.'
      ) +
      ' ' +
      unsupported.filename
    : oversized
      ? copy(
          'Lyra 的请求上限为 8 MiB，请减小文件或缩短消息。',
          'Lyra requests are limited to 8 MiB. Use smaller files or shorten the message.'
        )
      : draft.length > MAX_MESSAGE_BYTES / 3 &&
          new TextEncoder().encode(draft.trim()).length > MAX_MESSAGE_BYTES
        ? copy(
            '消息过长，请缩短内容或添加为文本文件。',
            'Shorten the message or attach it as a text file.'
          )
        : undefined

  const send = async () => {
    const content = draft.trim()
    if (
      (!content && !files.length) ||
      validationError ||
      !modelsReady ||
      loadingHistory ||
      abortRef.current ||
      !selectedModel
    )
      return
    const controller = new AbortController()
    abortRef.current = controller
    setStreaming(true)
    ++loadTokenRef.current
    const title = content || files[0].filename
    try {
      // Lazily persist the conversation on the first send; if IndexedDB is
      // unavailable the chat simply stays ephemeral.
      let conversationId = activeConversationId
      if (!conversationId && userId) {
        try {
          const conversation = await createConversation(userId, {
            title: title.length > TITLE_LENGTH ? title.slice(0, TITLE_LENGTH) + '…' : title,
            reasoningEffort: activeEffort,
            modelSlug,
            providerId
          })
          if (controller.signal.aborted) {
            storeSafe(deleteConversation(userId, conversation.id))
            return
          }
          conversationId = conversation.id
          setActiveConversationId(conversation.id)
          setConversations(prev => [conversation, ...prev])
        } catch (error) {
          setStorageFailed(true)
          console.warn('[chat] unable to persist conversation', error)
        }
      }

      if (controller.signal.aborted) return
      const now = Date.now()
      const userMessage: ChatMessage = {
        id: createLocalChatId('msg'),
        role: 'user',
        content,
        ...(files.length
          ? { attachments: files, attachmentSource: { providerId, modelSlug } }
          : {}),
        reasoning: '',
        status: 'done'
      }
      const assistantId = createLocalChatId('msg')
      const assistantMessage: ChatMessage = {
        id: assistantId,
        role: 'assistant',
        content: '',
        reasoning: '',
        status: 'streaming',
        model: modelSlug,
        reasoningEffort: activeEffort
      }
      setMessages(prev => [...prev, userMessage, assistantMessage])
      setDraft(current => (current === draft ? '' : current))
      setFiles([])

      // The store mirrors terminal states only; chunks stay in memory.
      const assistantDraft: ChatMessage = { ...assistantMessage }
      const persistAssistant = () => {
        if (!conversationId || !userId) return
        storeSafe(updateMessage(userId, { ...assistantDraft, conversationId, createdAt: now + 1 }))
      }
      if (conversationId && userId) {
        storeSafe(appendMessage(userId, { ...userMessage, conversationId, createdAt: now }))
        storeSafe(
          appendMessage(userId, { ...assistantMessage, conversationId, createdAt: now + 1 })
        )
        touchConversation(conversationId)
      }

      let finished = false
      let failed = false
      await chatMessageSend(
        {
          content,
          model_slug: modelSlug,
          provider_id: providerId === LYRA_CHAT_GROUP ? undefined : providerId || undefined,
          history,
          reasoning_effort: activeEffort,
          attachments: files
        },
        {
          onMeta: data => {
            assistantDraft.model = data.model ?? assistantDraft.model
            patchMessage(assistantId, message => ({ model: data.model ?? message.model }))
          },
          onChunk: delta => {
            assistantDraft.content += delta
            patchMessage(assistantId, message => ({ content: message.content + delta }))
          },
          onReasoning: delta => {
            assistantDraft.reasoning += delta
            patchMessage(assistantId, message => ({ reasoning: message.reasoning + delta }))
          },
          onUsage: usage => {
            assistantDraft.usage = usage
            patchMessage(assistantId, () => ({ usage }))
          },
          onFinish: () => {
            finished = true
            // The server still emits `done` after an `error` event; keep the error visible.
            if (!failed) {
              assistantDraft.status = 'done'
              patchMessage(assistantId, () => ({ status: 'done' }))
              persistAssistant()
            }
          },
          onStreamError: streamError => {
            failed = true
            const message = formatChatStreamError(streamError, copy)
            assistantDraft.status = 'error'
            assistantDraft.error = message
            patchMessage(assistantId, () => ({ status: 'error', error: message }))
            persistAssistant()
          },
          onClose: () => {
            if (!finished && !failed) {
              const status = controller.signal.aborted ? 'cancelled' : 'interrupted'
              assistantDraft.status = status
              patchMessage(assistantId, () => ({ status }))
              persistAssistant()
            }
          }
        },
        controller.signal
      )
    } finally {
      if (abortRef.current === controller) {
        abortRef.current = null
        setStreaming(false)
      }
    }
  }

  const cancel = useCallback(() => {
    abortRef.current?.abort()
  }, [])

  const startNewChat = useCallback(() => {
    const controller = abortRef.current
    abortRef.current = null
    controller?.abort()
    setStreaming(false)
    loadTokenRef.current += 1
    setNewChatKey(key => key + 1)
    setActiveConversationId(null)
    setLoadingHistory(false)
    setDraft('')
    setFiles([])
    if (!selectedModel) {
      const selection = initialChatSelection(groups, chatModelsQuery.data?.default_slug ?? '')
      setProviderId(selection?.providerId ?? '')
      setModelSlug(selection?.modelSlug ?? '')
    }
    setEffort(undefined)
    setMessages([])
    setMobileSidebarOpen(false)
  }, [selectedModel, groups, chatModelsQuery.data])

  const openConversation = useCallback(
    (conversation: LocalChatConversation) => {
      setMobileSidebarOpen(false)
      if (conversation.id === activeConversationId) return
      const controller = abortRef.current
      abortRef.current = null
      controller?.abort()
      setStreaming(false)
      const token = ++loadTokenRef.current
      setActiveConversationId(conversation.id)
      setDraft('')
      setFiles([])
      applyConversationSelection(conversation)
      setMessages([])
      if (!userId) return
      setLoadingHistory(true)
      loadMessages(userId, conversation.id)
        .then(stored => {
          if (loadTokenRef.current !== token) return
          setMessages(stored.map(toChatMessage))
        })
        .catch(error => {
          if (loadTokenRef.current === token) setStorageFailed(true)
          console.warn('[chat] unable to load conversation', error)
        })
        .finally(() => {
          if (loadTokenRef.current === token) setLoadingHistory(false)
        })
    },
    [activeConversationId, userId, applyConversationSelection]
  )

  const removeConversation = useCallback(
    (conversationId: string) => {
      setConversations(prev => prev.filter(item => item.id !== conversationId))
      if (conversationId === activeConversationId) startNewChat()
      if (!userId) return
      storeSafe(deleteConversation(userId, conversationId))
    },
    [activeConversationId, userId, startNewChat, storeSafe]
  )

  const loading =
    chatModelsQuery.isLoading ||
    providersQuery.isLoading ||
    supplyModelsQuery.isLoading ||
    (!isAdmin && platformModelsQuery.isLoading)
  const queryError =
    chatModelsQuery.isError ||
    providersQuery.isError ||
    supplyModelsQuery.isError ||
    (!isAdmin && platformModelsQuery.isError)
  const noModels = !loading && !queryError && groups.every(group => group.models.length === 0)

  const composer = (
    <ChatComposer
      key={activeConversationId ?? newChatKey}
      value={draft}
      capabilities={capabilities}
      files={files}
      onFiles={setFiles}
      effort={activeEffort}
      onEffort={next => changeSelection({ providerId, modelSlug }, next)}
      validationError={validationError}
      excludedFiles={excludedFiles}
      onChange={setDraft}
      onSend={() => void send()}
      onCancel={cancel}
      streaming={streaming}
      docked={messages.length > 0}
      disabled={loading || loadingHistory || queryError || !selectedModel}
    />
  )

  return (
    <ConsoleSection fillViewport className="!p-0">
      <div
        className="chat-shell chat-workspace"
        onKeyDown={event => {
          if (event.key === 'Escape' && mobileSidebarOpen) closeSidebar()
        }}>
        <aside
          ref={sidebarRef}
          id="chat-conversation-sidebar"
          aria-label={copy('会话列表', 'Conversation list')}
          className={mobileSidebarOpen ? 'chat-sidebar is-mobile-open' : 'chat-sidebar'}>
          <div className="chat-side-menu">
            <button
              type="button"
              className="chat-side-item chat-side-item--primary"
              onClick={startNewChat}>
              <MessageSquarePlus size={16} aria-hidden />
              {copy('新会话', 'New chat')}
            </button>
            <button
              type="button"
              className="chat-sidebar-close"
              aria-label={copy('关闭会话列表', 'Close conversation list')}
              onClick={closeSidebar}>
              <X size={18} aria-hidden />
            </button>
          </div>
          <div className="chat-side-section-title">{copy('最近会话', 'Recent chats')}</div>
          <div className="chat-conv-list">
            {conversations.length === 0 ? (
              <div className="chat-conv-empty">{copy('暂无历史会话', 'No conversations yet')}</div>
            ) : (
              conversations.map(conversation => (
                <div
                  key={conversation.id}
                  className={
                    conversation.id === activeConversationId
                      ? 'chat-conv-item active'
                      : 'chat-conv-item'
                  }>
                  <button
                    type="button"
                    className="chat-conv-open"
                    aria-pressed={conversation.id === activeConversationId}
                    onClick={() => openConversation(conversation)}>
                    <MessageSquare size={14} aria-hidden />
                    <span className="chat-conv-title">{conversation.title}</span>
                  </button>
                  <button
                    type="button"
                    className="chat-conv-del"
                    aria-label={`${copy('删除会话', 'Delete conversation')}: ${conversation.title}`}
                    onClick={event => {
                      event.stopPropagation()
                      removeConversation(conversation.id)
                    }}>
                    <Trash2 size={14} aria-hidden />
                  </button>
                </div>
              ))
            )}
          </div>
          <div className="chat-side-foot">
            <p className="chat-side-hint">
              {copy('会话仅保存在此浏览器中。', 'Conversations are stored only in this browser.')}
            </p>
          </div>
        </aside>
        {mobileSidebarOpen ? (
          <button
            type="button"
            className="chat-sidebar-scrim"
            aria-label={copy('关闭会话列表', 'Close conversation list')}
            onClick={closeSidebar}
          />
        ) : null}
        <div className="chat-main min-h-0">
          <header className="chat-topbar">
            <div className="chat-topbar-controls">
              <button
                type="button"
                ref={sidebarToggleRef}
                className="chat-mobile-sidebar-toggle"
                aria-expanded={mobileSidebarOpen}
                aria-controls="chat-conversation-sidebar"
                aria-label={copy('打开会话列表', 'Open conversation list')}
                onClick={() => setMobileSidebarOpen(true)}>
                <PanelLeft size={18} aria-hidden />
              </button>
              <div className="chat-model-picker">
                <ProviderModelPicker
                  ariaLabel={copy('选择模型', 'Select model')}
                  disabled={streaming || loadingHistory || loading || !groups.length}
                  error={queryError}
                  errorLabel={copy('聊天模型列表暂不可用。', 'The chat model list is unavailable.')}
                  groups={groups}
                  loading={loading}
                  loadingLabel={copy('加载模型中…', 'Loading models…')}
                  noModelsLabel={copy('暂无可用模型', 'No models available')}
                  noResultsLabel={copy('没有匹配的模型', 'No matching models')}
                  placeholder={
                    loading
                      ? copy('加载模型中…', 'Loading models…')
                      : copy('选择模型', 'Select model')
                  }
                  value={{ providerId, modelSlug }}
                  onChange={selection =>
                    changeSelection(
                      selection,
                      selection.modelSlug === modelSlug ? activeEffort : undefined
                    )
                  }
                />
              </div>
              {selectedModel && selectedGroup && selectedGroup.id !== LYRA_CHAT_GROUP && (
                <span className="chat-selected-provider" title={selectedGroup.name}>
                  {selectedGroup.name}
                </span>
              )}
            </div>
            <button
              type="button"
              className="chat-mobile-new"
              aria-label={copy('新会话', 'New chat')}
              onClick={startNewChat}>
              <MessageSquarePlus size={18} aria-hidden />
            </button>
          </header>
          {modelsReady && !noModels && !!modelSlug && !selectedModel && (
            <div className="chat-input-note" role="status">
              {copy(
                '之前的模型或渠道已不可用，请重新选择。',
                'The previous model or channel is unavailable. Choose another to continue.'
              )}
            </div>
          )}
          {storageFailed && (
            <div className="chat-input-note" role="alert">
              {copy(
                '浏览器存储不可用，消息可能无法保存。',
                'Browser storage unavailable. Messages may not be saved.'
              )}
            </div>
          )}
          {queryError ? (
            <div className="px-6 pt-4">
              <div role="alert">
                <Alert
                  theme="error"
                  message={copy('聊天模型列表暂不可用。', 'The chat model list is unavailable.')}
                  operation={
                    <Button
                      size="small"
                      appearance="subtle"
                      onClick={() => {
                        void chatModelsQuery.refetch()
                        if (isAdmin) {
                          void providersQuery.refetch()
                          void supplyModelsQuery.refetch()
                        } else void platformModelsQuery.refetch()
                      }}>
                      {copy('重试', 'Retry')}
                    </Button>
                  }
                />
              </div>
            </div>
          ) : null}
          {messages.length === 0 ? (
            <div className="chat-messages">
              <div className="chat-empty">
                <h1 className="chat-empty-title">
                  {copy('有什么可以帮你？', 'How can I help you today?')}
                </h1>
                {noModels && (
                  <p className="chat-empty-sub">
                    {copy(
                      '当前账号没有可对话的模型，请联系管理员开通。',
                      'No chat models are authorized for your account. Contact an administrator.'
                    )}
                  </p>
                )}
                <div className="chat-empty-composer">{composer}</div>
              </div>
            </div>
          ) : (
            <>
              <div className="chat-messages" ref={scrollRef}>
                <ChatMessageList messages={messages} />
              </div>
              <div className="chat-composer-dock">{composer}</div>
            </>
          )}
        </div>
      </div>
    </ConsoleSection>
  )
}
