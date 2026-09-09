import type {
  AuthenticatedResult,
  AuthenticationResult,
  AuthUser,
  MFARequiredResult,
  OAuthBinding,
  AccessSession
} from './types'

export type AuthUserPayload = Omit<AuthUser, 'oauth_bindings'> & {
  oauth_bindings?: OAuthBinding[] | null
}

export type AccessSessionPayload = Omit<AccessSession, 'user'> & {
  user: AuthUserPayload
}

export type AuthenticationResultPayload =
  (AccessSessionPayload & { authentication_state?: 'authenticated' }) | MFARequiredResult

export function normalizeAuthUser(user: AuthUserPayload): AuthUser {
  return {
    ...user,
    locale_confirmed: user.locale_confirmed === true,
    mfa_enabled: user.mfa_enabled === true,
    mfa_recovery_codes_remaining:
      typeof user.mfa_recovery_codes_remaining === 'number' ? user.mfa_recovery_codes_remaining : 0,
    oauth_bindings: Array.isArray(user.oauth_bindings) ? user.oauth_bindings : []
  }
}

export function normalizeAccessSession(pair: AccessSessionPayload): AccessSession {
  return {
    ...pair,
    user: normalizeAuthUser(pair.user)
  }
}

export function normalizeAuthenticationResult(
  payload: AuthenticationResultPayload
): AuthenticationResult {
  if (payload.authentication_state === 'mfa_required') {
    return {
      authentication_state: 'mfa_required',
      challenge_token: payload.challenge_token,
      expires_in: payload.expires_in
    }
  }
  return {
    ...normalizeAccessSession(payload),
    authentication_state: 'authenticated'
  } satisfies AuthenticatedResult
}
