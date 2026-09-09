import { normalizeSafeRedirect, safeRedirectOrNull } from './safeRedirect'

export type OAuthProvider = 'google' | 'github'
export type OAuthFlowIntent = 'login' | 'link'

export interface OAuthFlow {
  intent: OAuthFlowIntent
  provider: OAuthProvider
  redirect: string
}

export interface OAuthFlowStorage {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

const intentKey = 'apigo.oauth.intent'
const providerKey = 'apigo.oauth.provider'
const redirectKey = 'apigo.oauth.redirect'

export function saveOAuthFlow(storage: OAuthFlowStorage, flow: OAuthFlow): void {
  storage.setItem(intentKey, flow.intent)
  storage.setItem(providerKey, flow.provider)
  storage.setItem(redirectKey, normalizeSafeRedirect(flow.redirect))
}

export function readOAuthFlow(storage: OAuthFlowStorage): OAuthFlow | null {
  const storedIntent = storage.getItem(intentKey)
  const intent = storedIntent == null ? 'login' : storedIntent
  const provider = storage.getItem(providerKey)
  const redirect = storage.getItem(redirectKey) ?? ''
  if (
    (intent !== 'login' && intent !== 'link') ||
    (provider !== 'google' && provider !== 'github') ||
    safeRedirectOrNull(redirect) == null
  ) {
    return null
  }
  return { intent, provider, redirect }
}

export function clearOAuthFlow(storage: OAuthFlowStorage): void {
  storage.removeItem(intentKey)
  storage.removeItem(providerKey)
  storage.removeItem(redirectKey)
}
