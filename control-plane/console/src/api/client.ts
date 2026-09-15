// HTTP client for the Platform API.
//
// Client responsibilities (Spec §0.1):
//   * Attach Authorization: Bearer <access_token>
//   * Attach Idempotency-Key on POST when caller opted-in
//   * Envelope handling (throw ApiError on non-zero code)

import { ApiError, ErrorCode } from './errors'
import { unwrap } from './envelope'
import type { Envelope } from './types'
import { newIdempotencyKey } from './idempotency'
import { getDeviceID } from './deviceIdentity'
import { createRandomUUID } from '../lib/randomUUID'
import { toastDanger, toastSuccess } from '../features/console/components/Toast'
import { requestErrorMessage } from './errors'
import { resolveInitialLocale, toUserLocale } from '../i18n/locale'
// ─── Config ────────────────────────────────────────────────────────────
const BASE_URL: string =
  (import.meta as unknown as { env?: Record<string, string> }).env?.VITE_API_BASE_URL ?? ''

export function platformApiUrl(path: string): string {
  if (/^https?:\/\//i.test(path)) return path
  return `${BASE_URL}${path}`
}

// ─── Auth token store ──────────────────────────────────────────────────
const TOKEN_KEY = 'apigo.auth.token'
const REFRESH_GENERATION_KEY = 'apigo.auth.refresh-generation'
const AUTH_CHANNEL_NAME = 'apigo-auth-session'
const REFRESH_AHEAD_MS = 2 * 60 * 1000
const CROSS_TAB_TOKEN_WAIT_MS = 1_000
const HTTP_UNAUTHORIZED = 401

export const SESSION_EXPIRED_EVENT = 'apigo:session-expired'

interface TokenStore {
  access_token: string
  expires_at: number
}

let cachedToken: TokenStore | null = null
let refreshPromise: Promise<void> | null = null
let refreshTimer: ReturnType<typeof setTimeout> | null = null
let authVersion = 0
let authChannel: BroadcastChannel | null = null
let currentTokenGeneration: string | null = null
const generationWaiters = new Map<string, Set<() => void>>()

type AuthChannelMessage =
  | { type: 'token'; generation: string; access_token: string; expires_at: number }
  | { type: 'cleared'; generation: string }

function clearRefreshTimer(): void {
  if (refreshTimer != null) {
    clearTimeout(refreshTimer)
    refreshTimer = null
  }
}

function notifySessionExpired(): void {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT))
  }
}

function getAuthChannel(): BroadcastChannel | null {
  if (typeof window === 'undefined' || typeof window.BroadcastChannel !== 'function') return null
  if (authChannel) return authChannel
  authChannel = new window.BroadcastChannel(AUTH_CHANNEL_NAME)
  authChannel.addEventListener('message', event => {
    const message = event.data as Partial<AuthChannelMessage>
    const sharedGeneration = readRefreshGeneration()
    if (
      typeof message.generation !== 'string' ||
      (sharedGeneration !== null && message.generation !== sharedGeneration)
    ) {
      return
    }
    if (
      message.type === 'token' &&
      typeof message.access_token === 'string' &&
      typeof message.expires_at === 'number' &&
      message.expires_at > Date.now()
    ) {
      applyAuthToken(
        { access_token: message.access_token, expires_at: message.expires_at },
        false,
        message.generation
      )
      resolveGenerationWaiters(message.generation)
      return
    }
    if (message.type === 'cleared') {
      clearAuthToken(false, message.generation)
      resolveGenerationWaiters(message.generation)
    }
  })
  return authChannel
}

function scheduleTokenRefresh(token: TokenStore): void {
  clearRefreshTimer()
  if (typeof window === 'undefined') return
  const delay = Math.max(0, token.expires_at - Date.now() - REFRESH_AHEAD_MS)
  refreshTimer = setTimeout(() => {
    void refreshAccessToken().catch(() => undefined)
  }, delay)
}

function clearLegacyAuthStorage(): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.removeItem(TOKEN_KEY)
  } catch {
    // Browser privacy settings may make localStorage unavailable.
  }
}

function readRefreshGeneration(): string | null {
  if (typeof window === 'undefined') return null
  try {
    return window.localStorage.getItem(REFRESH_GENERATION_KEY)
  } catch {
    return null
  }
}

function newRefreshGeneration(): string {
  return createRandomUUID()
}

function writeRefreshGeneration(generation: string): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(REFRESH_GENERATION_KEY, generation)
  } catch {
    // Refresh still works in this tab when shared storage is unavailable.
  }
}

function resolveGenerationWaiters(generation: string): void {
  for (const resolve of generationWaiters.get(generation) ?? []) resolve()
  generationWaiters.delete(generation)
}

async function waitForGeneration(generation: string): Promise<void> {
  if (cachedToken && currentTokenGeneration === generation) return
  await new Promise<void>(resolve => {
    const waiters = generationWaiters.get(generation) ?? new Set()
    waiters.add(resolve)
    generationWaiters.set(generation, waiters)
    setTimeout(() => {
      waiters.delete(resolve)
      if (waiters.size === 0) generationWaiters.delete(generation)
      resolve()
    }, CROSS_TAB_TOKEN_WAIT_MS)
  })
}

function readStoredToken(): TokenStore | null {
  return cachedToken
}

function applyAuthToken(store: TokenStore, broadcast: boolean, generation = newRefreshGeneration()): void {
  authVersion++
  cachedToken = store
  currentTokenGeneration = generation
  scheduleTokenRefresh(store)
  clearLegacyAuthStorage()
  if (broadcast) {
    writeRefreshGeneration(generation)
    getAuthChannel()?.postMessage({
      type: 'token',
      generation,
      access_token: store.access_token,
      expires_at: store.expires_at
    } satisfies AuthChannelMessage)
  }
}

export function setAuthToken(access_token: string, expires_in_sec: number): void {
  applyAuthToken(
    {
      access_token,
      expires_at: Date.now() + expires_in_sec * 1000
    },
    true
  )
}

export function clearAuthToken(broadcast = true, generation = newRefreshGeneration()): void {
  authVersion++
  clearRefreshTimer()
  cachedToken = null
  currentTokenGeneration = null
  clearLegacyAuthStorage()
  if (broadcast) {
    writeRefreshGeneration(generation)
    getAuthChannel()?.postMessage({ type: 'cleared', generation } satisfies AuthChannelMessage)
  }
}

export function getAccessToken(): string | null {
  return readStoredToken()?.access_token ?? null
}

interface RefreshedAccessToken {
  access_token: string
  expires_in: number
}

async function withCrossTabRefreshLock(
  refresh: () => Promise<void>
): Promise<void> {
  const locks = typeof navigator !== 'undefined' ? navigator.locks : undefined
  if (!locks) {
    await refresh()
    return
  }
  getAuthChannel()
  const observedGeneration = readRefreshGeneration()
  await locks.request('apigo-auth-refresh', async () => {
    const currentGeneration = readRefreshGeneration()
    if (currentGeneration !== observedGeneration && currentGeneration) {
      await waitForGeneration(currentGeneration)
      if (cachedToken && currentTokenGeneration === currentGeneration) return
    }
    await refresh()
  })
}

function refreshAccessToken(notifyOnFailure = true): Promise<void> {
  if (refreshPromise) return refreshPromise

  refreshPromise = withCrossTabRefreshLock(async () => {
    const startedAtVersion = authVersion
    try {
      const response = await fetch(platformApiUrl('/api/v1/auth/refresh'), {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json; charset=utf-8',
          'X-Device-ID': getDeviceID(),
          'X-Auth-Transport': 'cookie'
        },
        body: JSON.stringify({}),
        cache: 'no-store',
        credentials: 'include'
      })
      const envelope = (await response.json()) as Envelope<RefreshedAccessToken>
      const token = unwrap(envelope)
      if (authVersion !== startedAtVersion) return
      setAuthToken(token.access_token, token.expires_in)
    } catch (error) {
      if (authVersion !== startedAtVersion) return
      clearAuthToken()
      if (notifyOnFailure) notifySessionExpired()
      throw error
    }
  }).finally(() => {
    refreshPromise = null
  })
  return refreshPromise
}

export async function restoreAccessTokenFromCookie(): Promise<boolean> {
  clearLegacyAuthStorage()
  try {
    await refreshAccessToken(false)
    return getAccessToken() != null
  } catch {
    return false
  }
}

async function refreshIfNeeded(): Promise<void> {
  const token = readStoredToken()
  if (!token || token.expires_at - Date.now() > REFRESH_AHEAD_MS) return
  await refreshAccessToken()
}

// ─── Request helpers ───────────────────────────────────────────────────
export interface ToastOptions {
  /**
   * Localized message for the success toast; omit to keep the call silent.
   * Reads stay silent by default so background polling never spams toasts.
   */
  success?: string
  /**
   * Failure toast: `true` maps the backend error code to its localized copy,
   * a string overrides it with a caller-supplied localized message.
   */
  error?: string | boolean
}

/**
 * Endpoint-level toast control. The default (`true`) emits the wrapper's
 * built-in success copy plus the mapped failure copy; `false` silences both;
 * the object form silences one side selectively (e.g. inline form errors).
 */
export type ToastControl = boolean | { success?: false; error?: false }

/** Resolve a bilingual default through the current UI locale. */
export function toastText(text: { zh: string; en: string }): string {
  return currentUserLocale() === 'zh-CN' ? text.zh : text.en
}

/** Translate an endpoint-level control into client options with built-in copy. */
export function resolveToast(
  control: ToastControl | undefined,
  defaults: { success: { zh: string; en: string } }
): ToastOptions | undefined {
  if (control === false) return undefined
  const override = typeof control === 'object' ? control : undefined
  const success = override?.success === false ? undefined : toastText(defaults.success)
  const error = override?.error === false ? undefined : true
  if (success === undefined && error === undefined) return undefined
  return { success, error }
}

export interface RequestOptions {
  /** If true, generate + attach Idempotency-Key header (default: true for POST). */
  idempotent?: boolean
  /** Abort signal for cancellation. */
  signal?: AbortSignal
  /** Fetch cache policy. Use `no-store` for responses containing short-lived secrets. */
  cache?: RequestCache
  /** False disables auth; required restores a cookie-backed session before the first request. */
  auth?: boolean | 'required'
  /** Cookie transport is opt-in; authentication session endpoints use `include`. */
  credentials?: RequestCredentials
  /** Select Platform's HttpOnly-cookie auth contract instead of the legacy token body. */
  authTransport?: 'cookie'
  /** Opt-in result notifications rendered by the shared toast host. */
  toast?: ToastOptions
}

const LOCALE_STORAGE_KEY = 'tidemind.locale'

function currentUserLocale(): 'zh-CN' | 'en-US' {
  if (typeof window === 'undefined') return 'en-US'
  try {
    return toUserLocale(resolveInitialLocale(window.localStorage.getItem(LOCALE_STORAGE_KEY)))
  } catch {
    return 'en-US'
  }
}

/** Fire the failure toast for a rejected request, then let the error propagate. */
function notifyFailure(caught: unknown, toast?: ToastOptions): void {
  if (!toast || toast.error === undefined || toast.error === false) return
  const override = typeof toast.error === 'string' ? toast.error : undefined
  toastDanger(override ?? requestErrorMessage(caught, currentUserLocale()))
}

function buildHeaders(method: 'GET' | 'POST', opts: RequestOptions): Record<string, string> {
  const headers: Record<string, string> = {}
  const deviceID = getDeviceID()
  if (deviceID) headers['X-Device-ID'] = deviceID
  const token = getAccessToken()
  if (token) headers.Authorization = `Bearer ${token}`
  if (opts.authTransport) headers['X-Auth-Transport'] = opts.authTransport
  if (method === 'POST') {
    headers['Content-Type'] = 'application/json; charset=utf-8'
    if (opts.idempotent !== false) {
      headers['Idempotency-Key'] = newIdempotencyKey()
    }
  }
  return headers
}

function withCurrentAuthorization(init: RequestInit, opts: RequestOptions): RequestInit {
  const headers = new Headers(init.headers)
  headers.delete('Authorization')
  if (opts.auth !== false) {
    const accessToken = getAccessToken()
    if (accessToken) headers.set('Authorization', `Bearer ${accessToken}`)
  }
  return { ...init, headers }
}

async function fetchWithAuthRetry(
  path: string,
  init: RequestInit,
  opts: RequestOptions
): Promise<Response> {
  if (opts.auth === 'required' && !getAccessToken()) {
    // Access tokens deliberately live only in memory. A protected request can
    // race application bootstrap after a reload, so restore the cookie-backed
    // session before sending the business request instead of producing an
    // avoidable anonymous 401 first.
    await refreshAccessToken(false)
  }
  if (opts.auth !== false && getAccessToken()) {
    await refreshIfNeeded()
  }
  let response = await fetch(platformApiUrl(path), withCurrentAuthorization(init, opts))
  if (opts.auth === false || !(await isAuthenticationFailure(response))) return response

  await refreshAccessToken()
  response = await fetch(platformApiUrl(path), withCurrentAuthorization(init, opts))
  if (await isAuthenticationFailure(response)) {
    clearAuthToken()
    notifySessionExpired()
  }
  return response
}

async function isAuthenticationFailure(response: Response): Promise<boolean> {
  if (response.status !== 401) return false
  try {
    const envelope = (await response.clone().json()) as Envelope<unknown>
    return (
      envelope.code === HTTP_UNAUTHORIZED ||
      envelope.code === ErrorCode.UNAUTHENTICATED ||
      envelope.code === ErrorCode.INVALID_TOKEN
    )
  } catch {
    return false
  }
}

function serializeQuery(params: Record<string, unknown>): string {
  const sp = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v == null) continue
    if (Array.isArray(v)) {
      for (const item of v) sp.append(k, String(item))
    } else if (typeof v === 'boolean') {
      sp.set(k, v ? 'true' : 'false')
    } else {
      sp.set(k, String(v))
    }
  }
  return sp.toString()
}

// ─── Public API ────────────────────────────────────────────────────────
export async function apiGet<T>(
  path: string,
  params: Record<string, unknown> = {},
  opts: RequestOptions = {}
): Promise<T> {
  const finalParams: Record<string, unknown> = { ...params }
  const qs = serializeQuery(finalParams)
  const fullPath = qs ? `${path}?${qs}` : path

  try {
    const resp = await fetchWithAuthRetry(
      fullPath,
      {
        method: 'GET',
        headers: buildHeaders('GET', opts),
        signal: opts.signal,
        cache: opts.cache,
        credentials: opts.credentials
      },
      opts
    )
    const env = (await resp.json()) as Envelope<T>
    const result = unwrap(env)
    if (opts.toast?.success) toastSuccess(opts.toast.success)
    return result
  } catch (caught) {
    notifyFailure(caught, opts.toast)
    throw caught
  }
}

export async function apiDownload(
  path: string,
  params: Record<string, unknown> = {},
  opts: RequestOptions = {}
): Promise<{ blob: Blob; filename: string }> {
  const finalParams: Record<string, unknown> = { ...params }
  const qs = serializeQuery(finalParams)
  const response = await fetchWithAuthRetry(
    qs ? `${path}?${qs}` : path,
    {
      method: 'GET',
      headers: buildHeaders('GET', opts),
      signal: opts.signal,
      credentials: opts.credentials
    },
    opts
  )
  const contentType = response.headers.get('Content-Type') ?? ''
  if (contentType.includes('application/json')) {
    const envelope = (await response.json()) as Envelope<never>
    unwrap(envelope)
    throw new ApiError(response.status, `Download HTTP ${response.status}`)
  }
  if (!response.ok) {
    const message = (await response.text()).trim().slice(0, 512)
    throw new ApiError(response.status, message || `Download HTTP ${response.status}`)
  }
  const disposition = response.headers.get('Content-Disposition') ?? ''
  const filename = /filename="([^"]+)"/i.exec(disposition)?.[1] ?? 'audit-log-export'
  return { blob: await response.blob(), filename }
}

export async function apiPostDownload(
  path: string,
  body: Record<string, unknown> = {},
  opts: RequestOptions = {}
): Promise<{ blob: Blob; filename: string }> {
  const finalBody: Record<string, unknown> = { ...body }
  const response = await fetchWithAuthRetry(
    path,
    {
      method: 'POST',
      headers: buildHeaders('POST', opts),
      body: JSON.stringify(finalBody),
      signal: opts.signal,
      credentials: opts.credentials
    },
    opts
  )
  const contentType = response.headers.get('Content-Type') ?? ''
  if (contentType.includes('application/json')) {
    const envelope = (await response.json()) as Envelope<never>
    unwrap(envelope)
    throw new ApiError(response.status, `Download HTTP ${response.status}`)
  }
  if (!response.ok) {
    const message = (await response.text()).trim().slice(0, 512)
    throw new ApiError(response.status, message || `Download HTTP ${response.status}`)
  }
  const disposition = response.headers.get('Content-Disposition') ?? ''
  const filename = /filename="([^"]+)"/i.exec(disposition)?.[1] ?? 'download'
  return { blob: await response.blob(), filename }
}

export async function apiPost<T>(
  path: string,
  body: Record<string, unknown> = {},
  opts: RequestOptions = {}
): Promise<T> {
  const finalBody: Record<string, unknown> = { ...body }
  const headers = buildHeaders('POST', opts)

  try {
    const resp = await fetchWithAuthRetry(
      path,
      {
        method: 'POST',
        headers,
        body: JSON.stringify(finalBody),
        signal: opts.signal,
        cache: opts.cache,
        credentials: opts.credentials
      },
      opts
    )
    const env = (await resp.json()) as Envelope<T>
    const result = unwrap(env)
    if (opts.toast?.success) toastSuccess(opts.toast.success)
    return result
  } catch (caught) {
    notifyFailure(caught, opts.toast)
    throw caught
  }
}

// ─── SSE (chat/message/send only in MVP) ───────────────────────────────
export interface SseHandlers {
  onEvent: (chunk: SseChunk) => void
  onError?: (e: unknown) => void
  onDone?: () => void
}

/**
 * Open an SSE stream and parse the Platform's standard `text/event-stream` protocol.
 */
export async function apiSse(
  path: string,
  body: Record<string, unknown>,
  handlers: SseHandlers,
  opts: RequestOptions = {}
): Promise<void> {
  const finalBody: Record<string, unknown> = { ...body }
  const headers = buildHeaders('POST', opts)

  let resp: Response
  try {
    resp = await fetchWithAuthRetry(
      path,
      {
        method: 'POST',
        headers: { ...headers, Accept: 'text/event-stream' },
        body: JSON.stringify(finalBody),
        signal: opts.signal,
        credentials: opts.credentials
      },
      opts
    )
  } catch (error) {
    handlers.onError?.(error)
    return
  }
  if (!resp.ok || !resp.body) {
    handlers.onError?.(new ApiError(resp.status, `SSE HTTP ${resp.status}`))
    return
  }
  const reader = resp.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  while (true) {
    const { value, done } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    const parts = buffer.split('\n\n')
    buffer = parts.pop() ?? ''
    for (const part of parts) {
      const lines = part.split('\n')
      let event = 'message'
      const dataLines: string[] = []
      for (const line of lines) {
        if (line.startsWith('event: ')) event = line.slice(7).trim()
        else if (line.startsWith('data: ')) dataLines.push(line.slice(6))
      }
      const dataStr = dataLines.join('\n')
      try {
        handlers.onEvent({ event, data: dataStr ? JSON.parse(dataStr) : null })
      } catch {
        handlers.onEvent({ event, data: dataStr })
      }
    }
  }
  handlers.onDone?.()
}

export interface SseChunk {
  event: string
  data: unknown
}
