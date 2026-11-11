import '@/styles/chat.css'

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
  type ChatHistoryMessage,
  type ChatSelection
} from '@/api/endpoints/chat'
import { platformModels, workspaceSupplyModels, workspaceSupplyProviders } from '@/api/endpoints/workspaceSupply'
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

const HISTORY_LIMIT = 20
const TITLE_LENGTH = 30

function storeSafe(task: Promise<unknown>): void {
  task.catch(error => console.warn('[chat] local store write failed', error))
}

function toChatMessage(message: LocalChatMessage): ChatMessage {
  return {
    id: message.id,
    role: message.role,
    content: message.content,
    reasoning: message.reasoning,
    status: message.status,
    error: message.error,
    model: message.model,
    usage: message.usage
  }
}

export default function ChatView() {
  const { copy } = useI18n()
  const { userId, isAdmin } = usePlatform()
  // Supply providers/models are platform-admin endpoints; skip the queries
  // for regular accounts instead of firing requests that 403.
  const chatModelsQuery = useQuery({
    queryKey: ['chat/model-list'],
    queryFn: ({ signal }) => chatModelList(signal)
  })
  const providersQuery = useQuery({
    queryKey: ['supply/providers'],
    queryFn: ({ signal }) => workspaceSupplyProviders(signal),
    enabled: isAdmin
  })
  const supplyModelsQuery = useQuery({
    queryKey: ['supply/models'],
    queryFn: ({ signal }) => workspaceSupplyModels(signal),
    enabled: isAdmin
  })
  // Regular members cannot read the supply endpoints; their picker cascade
  // comes from the member-visible platform catalog projection instead.
  const platformModelsQuery = useQuery({
    queryKey: ['platform/models'],
    queryFn: ({ signal }) => platformModels(signal),
    enabled: !isAdmin
  })
  const groups = useMemo(
    () =>
      addLyraChatGroup(isAdmin
        ? buildChatSupplyGroups(
            providersQuery.data?.items ?? [],
            supplyModelsQuery.data?.items ?? []
          )
        : buildChatCatalogGroups(platformModelsQuery.data?.items ?? []), chatModelsQuery.data?.items ?? []),
    [isAdmin, providersQuery.data, supplyModelsQuery.data, platformModelsQuery.data, chatModelsQuery.data]
  )

  const [providerId, setProviderId] = useState('')
  const [modelSlug, setModelSlug] = useState('')
  const initializedRef = useRef(false)
  const selectModel = useCallback((selection: ChatSelection) => {
    if (!selection.modelSlug || !selection.providerId) return
    setProviderId(selection.providerId)
    setModelSlug(selection.modelSlug)
  }, [])
  useEffect(() => {
    if (initializedRef.current || !groups.length) return
    if (chatModelsQuery.isLoading) return
    const selection = initialChatSelection(groups, chatModelsQuery.data?.default_slug ?? '')
    if (!selection) return
    initializedRef.current = true
    setProviderId(selection.providerId)
    setModelSlug(selection.modelSlug)
  }, [groups, chatModelsQuery.isLoading, chatModelsQuery.data])

  const [conversations, setConversations] = useState<LocalChatConversation[]>([])
  // Null means the current chat has not been persisted yet.
  const [activeConversationId, setActiveConversationId] = useState<string | null>(null)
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
      abortRef.current?.abort()
    },
    []
  )

  const applyConversationSelection = useCallback(
    (conversation: LocalChatConversation) => {
      const group = groups.find(item => item.id === conversation.providerId)
      if (group?.models.some(model => model.slug === conversation.modelSlug)) {
        setProviderId(conversation.providerId)
        setModelSlug(conversation.modelSlug)
        return
      }
      const fallback = groups.find(item =>
        item.models.some(model => model.slug === conversation.modelSlug)
      )
      if (fallback) {
        setProviderId(fallback.id)
        setModelSlug(conversation.modelSlug)
      }
    },
    [groups]
  )

  // Reset local state when the signed-in account changes.
  const restoredRef = useRef(false)
  useEffect(() => {
    restoredRef.current = false
    loadTokenRef.current += 1
    setConversations([])
    setActiveConversationId(null)
    setMessages([])
  }, [userId])

  // Restore the most recent conversation once the account and model groups are known.
  useEffect(() => {
    if (restoredRef.current || !userId || !groups.length) return
    restoredRef.current = true
    const loadToken = loadTokenRef.current
    let cancelled = false
    let completed = false
    void (async () => {
      try {
        const list = await listConversations(userId)
        if (cancelled) return
        const latest = list[0]
        const stored = latest ? await loadMessages(userId, latest.id) : []
        if (cancelled) return
        completed = true
        setConversations(list)
        if (!latest || loadToken !== loadTokenRef.current) return
        setActiveConversationId(latest.id)
        applyConversationSelection(latest)
        setMessages(stored.map(toChatMessage))
      } catch (error) {
        console.warn('[chat] unable to restore local conversations', error)
      }
    })()
    return () => {
      cancelled = true
      if (!completed && loadToken === loadTokenRef.current) restoredRef.current = false
    }
  }, [userId, groups, applyConversationSelection])

  // Keep the active conversation's stored provider/model in sync with the picker.
  useEffect(() => {
    if (!userId || !activeConversationId || !modelSlug) return
    storeSafe(
      updateConversationSelection(userId, activeConversationId, { providerId, modelSlug })
    )
  }, [userId, activeConversationId, providerId, modelSlug])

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

  const send = useCallback(async () => {
    const content = draft.trim()
    if (!content || streaming || !modelSlug) return
    const history: ChatHistoryMessage[] = messages
      .filter(
        message =>
          message.content &&
          (message.role === 'user' || (message.role === 'assistant' && message.status === 'done'))
      )
      .slice(-HISTORY_LIMIT)
      .map(message => ({ role: message.role, content: message.content }))

    // Lazily persist the conversation on the first send; if IndexedDB is
    // unavailable the chat simply stays ephemeral.
    let conversationId = activeConversationId
    if (!conversationId && userId) {
      try {
        const conversation = await createConversation(userId, {
          title: content.length > TITLE_LENGTH ? `${content.slice(0, TITLE_LENGTH)}…` : content,
          modelSlug,
          providerId
        })
        conversationId = conversation.id
        setActiveConversationId(conversation.id)
        setConversations(prev => [conversation, ...prev])
      } catch (error) {
        console.warn('[chat] unable to persist conversation', error)
      }
    }

    const now = Date.now()
    const userMessage: ChatMessage = {
      id: createLocalChatId('msg'),
      role: 'user',
      content,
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
      model: modelSlug
    }
    setMessages(prev => [...prev, userMessage, assistantMessage])
    setDraft('')
    setStreaming(true)

    // The store mirrors terminal states only; chunks stay in memory.
    const assistantDraft: ChatMessage = { ...assistantMessage }
    const persistAssistant = () => {
      if (!conversationId || !userId) return
      storeSafe(
        updateMessage(userId, { ...assistantDraft, conversationId, createdAt: now + 1 })
      )
    }
    if (conversationId && userId) {
      storeSafe(appendMessage(userId, { ...userMessage, conversationId, createdAt: now }))
      storeSafe(appendMessage(userId, { ...assistantMessage, conversationId, createdAt: now + 1 }))
      touchConversation(conversationId)
    }

    const controller = new AbortController()
    abortRef.current = controller
    let finished = false
    let failed = false
    await chatMessageSend(
      { content, model_slug: modelSlug, provider_id: providerId === LYRA_CHAT_GROUP ? undefined : providerId || undefined, history },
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
    if (abortRef.current === controller) {
      abortRef.current = null
      setStreaming(false)
    }
  }, [
    draft,
    streaming,
    modelSlug,
    providerId,
    messages,
    activeConversationId,
    userId,
    patchMessage,
    touchConversation
  ])

  const cancel = useCallback(() => {
    abortRef.current?.abort()
  }, [])

  const startNewChat = useCallback(() => {
    const controller = abortRef.current
    abortRef.current = null
    controller?.abort()
    setStreaming(false)
    loadTokenRef.current += 1
    setActiveConversationId(null)
    setMessages([])
    setMobileSidebarOpen(false)
  }, [])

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
      applyConversationSelection(conversation)
      setMessages([])
      if (!userId) return
      loadMessages(userId, conversation.id)
        .then(stored => {
          if (loadTokenRef.current !== token) return
          setMessages(stored.map(toChatMessage))
        })
        .catch(error => console.warn('[chat] unable to load conversation', error))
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
    [activeConversationId, userId, startNewChat]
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
      value={draft}
      onChange={setDraft}
      onSend={() => void send()}
      onCancel={cancel}
      streaming={streaming}
      disabled={loading || queryError || noModels || !modelSlug}
    />
  )

  return (
    <ConsoleSection fillViewport className="!p-0">
      <div className="chat-shell" onKeyDown={event => {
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
                  disabled={streaming || loading || !groups.length}
                  error={queryError}
                  errorLabel={copy('聊天模型列表暂不可用。', 'The chat model list is unavailable.')}
                  groups={groups}
                  loading={loading}
                  loadingLabel={copy('加载模型中…', 'Loading models…')}
                  noModelsLabel={copy('暂无可用模型', 'No models available')}
                  noResultsLabel={copy('没有匹配的模型', 'No matching models')}
                  placeholder={
                    loading ? copy('加载模型中…', 'Loading models…') : copy('选择模型', 'Select model')
                  }
                  searchPlaceholder={copy('搜索供应商或模型', 'Search provider or model')}
                  value={{ providerId, modelSlug }}
                  onChange={selectModel}
                />
              </div>
            </div>
          </header>
          {queryError ? (
            <div className="px-6 pt-4">
              <div role="alert">
                <Alert
                  theme="error"
                  message={copy('聊天模型列表暂不可用。', 'The chat model list is unavailable.')}
                  operation={<Button
                    size="small"
                    appearance="subtle"
                    onClick={() => {
                      void chatModelsQuery.refetch()
                      void providersQuery.refetch()
                      void supplyModelsQuery.refetch()
                    }}>
                    {copy('重试', 'Retry')}
                  </Button>}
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
                <p className="chat-empty-sub">
                  {noModels
                    ? copy(
                        '当前账号没有可对话的模型，请联系管理员开通。',
                        'No chat models are authorized for your account. Contact an administrator.'
                      )
                    : copy(
                        '在上方选择供应商与模型，然后输入消息开始对话。',
                        'Pick a provider and a model above, then type a message to start.'
                      )}
                </p>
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
