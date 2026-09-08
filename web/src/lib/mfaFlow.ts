import { normalizeSafeRedirect, safeRedirectOrNull } from './safeRedirect'

export type MFAFlowSource = 'password' | 'oauth' | 'enterprise'

export interface MFAFlow {
  challengeToken: string
  expiresAt: number
  redirect: string
  source: MFAFlowSource
}

export interface MFAFlowStorage {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

const storageKey = 'apigo.mfa.login'

export function saveMFAFlow(
  storage: MFAFlowStorage,
  input: {
    challengeToken: string
    expiresIn: number
    redirect: string
    source: MFAFlowSource
  },
  now = Date.now()
): MFAFlow {
  const flow: MFAFlow = {
    challengeToken: input.challengeToken,
    expiresAt: now + Math.max(0, input.expiresIn) * 1000,
    redirect: normalizeSafeRedirect(input.redirect),
    source: input.source
  }
  storage.setItem(storageKey, JSON.stringify(flow))
  return flow
}

export function readMFAFlow(storage: MFAFlowStorage, now = Date.now()): MFAFlow | null {
  const value = storage.getItem(storageKey)
  if (!value) return null
  try {
    const flow = JSON.parse(value) as Partial<MFAFlow>
    if (
      typeof flow.challengeToken !== 'string' ||
      flow.challengeToken.length === 0 ||
      typeof flow.expiresAt !== 'number' ||
      flow.expiresAt <= now ||
      typeof flow.redirect !== 'string' ||
      safeRedirectOrNull(flow.redirect) == null ||
      (flow.source !== 'password' && flow.source !== 'oauth' && flow.source !== 'enterprise')
    ) {
      clearMFAFlow(storage)
      return null
    }
    return flow as MFAFlow
  } catch {
    clearMFAFlow(storage)
    return null
  }
}

export function clearMFAFlow(storage: MFAFlowStorage): void {
  storage.removeItem(storageKey)
}
