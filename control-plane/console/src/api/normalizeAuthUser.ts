import type { AccessSession, AuthenticationResult, AuthUser } from './types'

export type AuthUserPayload = AuthUser
export type AccessSessionPayload = AccessSession
export type AuthenticationResultPayload = AccessSessionPayload

export function normalizeAuthUser(user: AuthUserPayload): AuthUser {
  return user
}

export function normalizeAccessSession(pair: AccessSessionPayload): AccessSession {
  return { ...pair, user: normalizeAuthUser(pair.user) }
}

export function normalizeAuthenticationResult(payload: AuthenticationResultPayload): AuthenticationResult {
  return normalizeAccessSession(payload)
}
