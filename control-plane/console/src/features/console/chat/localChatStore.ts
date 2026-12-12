import type { ChatMessage } from './ChatMessageList'
import type { ChatReasoningEffort } from '@/api/endpoints/chat'

const DATABASE_VERSION = 1
const CONVERSATIONS_STORE = 'conversations'
const MESSAGES_STORE = 'messages'

export interface LocalChatConversation {
  id: string
  title: string
  modelSlug: string
  providerId: string
  reasoningEffort?: ChatReasoningEffort
  createdAt: number
  updatedAt: number
}

export interface LocalChatMessage extends ChatMessage {
  conversationId: string
  createdAt: number
}

interface CreateConversationInput {
  title: string
  modelSlug: string
  providerId: string
  reasoningEffort?: ChatReasoningEffort
}

export function createLocalChatId(prefix: 'chat' | 'msg'): string {
  const uuid =
    typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID()
      : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
  return `${prefix}_${uuid}`
}

function databaseName(userId: string): string {
  return `apigo-console-chat-${userId}`
}

function requestResult<T>(request: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error ?? new Error('IndexedDB request failed'))
  })
}

function transactionComplete(transaction: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    transaction.oncomplete = () => resolve()
    transaction.onerror = () =>
      reject(transaction.error ?? new Error('IndexedDB transaction failed'))
    transaction.onabort = () =>
      reject(transaction.error ?? new Error('IndexedDB transaction aborted'))
  })
}

// Each account gets its own database so local chats stay isolated per user and
// can be dropped wholesale on sign-out without touching other accounts.
const databasePromises = new Map<string, Promise<IDBDatabase>>()

function openDatabase(userId: string): Promise<IDBDatabase> {
  const cached = databasePromises.get(userId)
  if (cached) return cached
  if (typeof indexedDB === 'undefined') {
    return Promise.reject(new Error('IndexedDB is not available in this browser'))
  }

  const promise = new Promise<IDBDatabase>((resolve, reject) => {
    const request = indexedDB.open(databaseName(userId), DATABASE_VERSION)
    request.onupgradeneeded = () => {
      const database = request.result
      if (!database.objectStoreNames.contains(CONVERSATIONS_STORE)) {
        const conversations = database.createObjectStore(CONVERSATIONS_STORE, { keyPath: 'id' })
        conversations.createIndex('updatedAt', 'updatedAt', { unique: false })
      }
      if (!database.objectStoreNames.contains(MESSAGES_STORE)) {
        const messages = database.createObjectStore(MESSAGES_STORE, { keyPath: 'id' })
        messages.createIndex('conversationId', 'conversationId', { unique: false })
      }
    }
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => {
      databasePromises.delete(userId)
      reject(request.error ?? new Error('Unable to open IndexedDB'))
    }
    request.onblocked = () => {
      databasePromises.delete(userId)
      reject(new Error('IndexedDB upgrade is blocked by another tab'))
    }
  })
  databasePromises.set(userId, promise)
  return promise
}

export async function listConversations(userId: string): Promise<LocalChatConversation[]> {
  const database = await openDatabase(userId)
  const transaction = database.transaction(CONVERSATIONS_STORE, 'readonly')
  const records = (await requestResult(
    transaction.objectStore(CONVERSATIONS_STORE).getAll()
  )) as LocalChatConversation[]
  await transactionComplete(transaction)
  return records.sort((left, right) => right.updatedAt - left.updatedAt)
}

export async function loadMessages(
  userId: string,
  conversationId: string
): Promise<LocalChatMessage[]> {
  const database = await openDatabase(userId)
  const transaction = database.transaction(MESSAGES_STORE, 'readwrite')
  const store = transaction.objectStore(MESSAGES_STORE)
  const records = (await requestResult(
    store.index('conversationId').getAll(IDBKeyRange.only(conversationId))
  )) as LocalChatMessage[]
  // A message left in `streaming` means the page closed mid-response.
  const recovered = records.map(message => {
    if (message.status !== 'streaming') return message
    const interrupted: LocalChatMessage = { ...message, status: 'interrupted' }
    store.put(interrupted)
    return interrupted
  })
  await transactionComplete(transaction)
  return recovered.sort((left, right) => left.createdAt - right.createdAt)
}

export async function createConversation(
  userId: string,
  input: CreateConversationInput
): Promise<LocalChatConversation> {
  const now = Date.now()
  const conversation: LocalChatConversation = {
    id: createLocalChatId('chat'),
    title: input.title,
    modelSlug: input.modelSlug,
    providerId: input.providerId,
    reasoningEffort: input.reasoningEffort,
    createdAt: now,
    updatedAt: now
  }
  const database = await openDatabase(userId)
  const transaction = database.transaction(CONVERSATIONS_STORE, 'readwrite')
  transaction.objectStore(CONVERSATIONS_STORE).add(conversation)
  await transactionComplete(transaction)
  return conversation
}

async function putMessage(
  userId: string,
  message: LocalChatMessage,
  mode: 'add' | 'put'
): Promise<void> {
  const database = await openDatabase(userId)
  const transaction = database.transaction([CONVERSATIONS_STORE, MESSAGES_STORE], 'readwrite')
  const conversationStore = transaction.objectStore(CONVERSATIONS_STORE)
  const conversation = (await requestResult(
    conversationStore.get(message.conversationId)
  )) as LocalChatConversation | undefined
  // Skip writes for a conversation that was deleted while a stream was open.
  if (!conversation) {
    transaction.abort()
    return
  }
  const messageStore = transaction.objectStore(MESSAGES_STORE)
  if (mode === 'add') messageStore.add(message)
  else messageStore.put(message)
  conversationStore.put({ ...conversation, updatedAt: Date.now() })
  await transactionComplete(transaction)
}

export async function appendMessage(userId: string, message: LocalChatMessage): Promise<void> {
  await putMessage(userId, message, 'add')
}

export async function updateMessage(userId: string, message: LocalChatMessage): Promise<void> {
  await putMessage(userId, message, 'put')
}

export async function renameConversation(
  userId: string,
  conversationId: string,
  title: string
): Promise<void> {
  const database = await openDatabase(userId)
  const transaction = database.transaction(CONVERSATIONS_STORE, 'readwrite')
  const store = transaction.objectStore(CONVERSATIONS_STORE)
  const existing = (await requestResult(store.get(conversationId))) as
    | LocalChatConversation
    | undefined
  if (!existing) {
    transaction.abort()
    return
  }
  store.put({ ...existing, title, updatedAt: Date.now() })
  await transactionComplete(transaction)
}

export async function updateConversationSelection(
  userId: string,
  conversationId: string,
  selection: { providerId: string; modelSlug: string; reasoningEffort?: ChatReasoningEffort }
): Promise<void> {
  const database = await openDatabase(userId)
  const transaction = database.transaction(CONVERSATIONS_STORE, 'readwrite')
  const store = transaction.objectStore(CONVERSATIONS_STORE)
  const existing = (await requestResult(store.get(conversationId))) as
    | LocalChatConversation
    | undefined
  if (!existing) {
    transaction.abort()
    return
  }
  store.put({ ...existing, ...selection })
  await transactionComplete(transaction)
}

export async function deleteConversation(
  userId: string,
  conversationId: string
): Promise<void> {
  const database = await openDatabase(userId)
  const transaction = database.transaction([CONVERSATIONS_STORE, MESSAGES_STORE], 'readwrite')
  transaction.objectStore(CONVERSATIONS_STORE).delete(conversationId)
  const messageStore = transaction.objectStore(MESSAGES_STORE)
  await new Promise<void>((resolve, reject) => {
    const request = messageStore
      .index('conversationId')
      .openKeyCursor(IDBKeyRange.only(conversationId))
    request.onsuccess = () => {
      const cursor = request.result
      if (!cursor) {
        resolve()
        return
      }
      messageStore.delete(cursor.primaryKey)
      cursor.continue()
    }
    request.onerror = () => reject(request.error ?? new Error('Unable to delete local messages'))
  })
  await transactionComplete(transaction)
}
