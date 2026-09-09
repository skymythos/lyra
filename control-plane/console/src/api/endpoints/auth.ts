// Auth + Account endpoints — Spec §1
import { apiPost, apiGet, setAuthToken, clearAuthToken } from '../client'
import {
  normalizeAuthenticationResult,
  normalizeAuthUser,
  normalizeAccessSession,
  type AuthenticationResultPayload,
  type AuthUserPayload,
  type AccessSessionPayload
} from '../normalizeAuthUser'
import type {
  AuthenticationResult,
  AuthUser,
  LoginDevicesResponse,
  MFAEnrollment,
  MFARecoveryCodesResult,
  OAuthProvider,
  AccessSession,
  UserLocale,
  VerificationCodeTiming
} from '../types'
import { browserMailTimeZone } from '../../lib/mailTimeZone'

// ─── Auth ──────────────────────────────────────────────────────────────
export async function sendRegisterCode(
  email: string,
  turnstileToken: string
): Promise<VerificationCodeTiming> {
  return apiPost(
    '/api/v1/auth/register/send_code',
    { email, timezone: browserMailTimeZone(), 'cf-turnstile-response': turnstileToken },
    { withWorkspace: false, auth: false }
  )
}

export async function register(input: {
  name: string
  email: string
  password: string
  code: string
  agree_terms: boolean
  locale: UserLocale
}): Promise<AccessSession> {
  const payload = await apiPost<AccessSessionPayload>(
    '/api/v1/auth/register',
    {
      ...input,
      timezone: browserMailTimeZone()
    },
    {
      withWorkspace: false,
      auth: false,
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
  const t = normalizeAccessSession(payload)
  setAuthToken(t.access_token, t.expires_in)
  return t
}

export async function login(input: {
  email: string
  password: string
  remember?: boolean
}): Promise<AuthenticationResult> {
  const payload = await apiPost<AuthenticationResultPayload>('/api/v1/auth/login', input, {
    withWorkspace: false,
    auth: false,
    cache: 'no-store',
    credentials: 'include',
    authTransport: 'cookie'
  })
  const result = normalizeAuthenticationResult(payload)
  if (result.authentication_state === 'authenticated') {
    setAuthToken(result.access_token, result.expires_in)
  } else {
    clearAuthToken()
  }
  return result
}

export async function logout(): Promise<void> {
  try {
    await apiPost(
      '/api/v1/auth/logout',
      {},
      {
        withWorkspace: false,
        auth: false,
        credentials: 'include',
        authTransport: 'cookie',
        cache: 'no-store'
      }
    )
  } finally {
    clearAuthToken()
  }
}

export async function oauthStart(input: {
  provider: OAuthProvider
  redirect?: string
  locale: UserLocale
  turnstile_token: string
}): Promise<{ authorize_url: string; state: string }> {
  const { turnstile_token, ...oauth } = input
  return apiPost(
    '/api/v1/auth/oauth/start',
    {
      ...oauth,
      'cf-turnstile-response': turnstile_token
    },
    {
      withWorkspace: false,
      auth: false,
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
}

export async function oauthCallback(input: {
  provider?: OAuthProvider
  code: string
  state: string
}): Promise<AuthenticationResult> {
  const payload = await apiPost<AuthenticationResultPayload>('/api/v1/auth/oauth/callback', input, {
    withWorkspace: false,
    auth: false,
    cache: 'no-store',
    credentials: 'include',
    authTransport: 'cookie'
  })
  const result = normalizeAuthenticationResult(payload)
  if (result.authentication_state === 'authenticated') {
    setAuthToken(result.access_token, result.expires_in)
  } else {
    clearAuthToken()
  }
  return result
}

export async function verifyMFAChallenge(input: {
  challenge_token: string
  code: string
}): Promise<AccessSession> {
  const payload = await apiPost<AccessSessionPayload>('/api/v1/auth/mfa/verify', input, {
    withWorkspace: false,
    auth: false,
    cache: 'no-store',
    credentials: 'include',
    authTransport: 'cookie'
  })
  const pair = normalizeAccessSession(payload)
  setAuthToken(pair.access_token, pair.expires_in)
  return pair
}

export async function passwordForgot(email: string): Promise<{ accepted: boolean }> {
  return apiPost('/api/v1/auth/password/forgot', { email }, { withWorkspace: false, auth: false })
}

export async function passwordReset(input: {
  token: string
  new_password: string
}): Promise<{ ok: boolean; requires_login: boolean }> {
  return apiPost('/api/v1/auth/password/reset', input, { withWorkspace: false, auth: false })
}

// ─── Account ───────────────────────────────────────────────────────────
export async function accountMe(): Promise<AuthUser> {
  const user = await apiGet<AuthUserPayload>('/api/v1/account/me', {}, { withWorkspace: false })
  return normalizeAuthUser(user)
}

export async function accountLoginDevices(): Promise<LoginDevicesResponse> {
  return apiGet('/api/v1/account/login_devices/list', {}, { withWorkspace: false })
}

export async function accountUpdate(input: {
  workspace_id: string
  name?: string
  account_contact?: string
  billing_contact?: string
  default_workspace_id?: string
}): Promise<AuthUser> {
  const user = await apiPost<AuthUserPayload>('/api/v1/account/update', input, {
    withWorkspace: false
  })
  return normalizeAuthUser(user)
}

export async function accountUpdateLocale(locale: UserLocale): Promise<AuthUser> {
  const user = await apiPost<AuthUserPayload>(
    '/api/v1/account/locale/update',
    { locale },
    { withWorkspace: false }
  )
  return normalizeAuthUser(user)
}

export async function accountPasswordChange(input: {
  current: string
  next: string
}): Promise<{ ok: boolean; password_changed_at: string }> {
  return apiPost('/api/v1/account/password/change', input, { withWorkspace: false })
}

export async function accountPasswordSetupRequest(): Promise<{ queued: boolean }> {
  return apiPost('/api/v1/account/password/setup/request', {}, { withWorkspace: false })
}

export async function accountOAuthLinkStart(input: {
  provider: OAuthProvider
  redirect: string
}): Promise<{ authorize_url: string; state: string }> {
  return apiPost('/api/v1/account/oauth/link/start', input, { withWorkspace: false })
}

export async function accountOAuthLinkCallback(input: {
  provider?: OAuthProvider
  code: string
  state: string
}): Promise<{ user: AuthUser }> {
  const result = await apiPost<{ user: AuthUserPayload }>(
    '/api/v1/account/oauth/link/callback',
    input,
    { withWorkspace: false }
  )
  return { user: normalizeAuthUser(result.user) }
}

export async function accountOAuthUnlink(provider: OAuthProvider): Promise<{ user: AuthUser }> {
  const result = await apiPost<{ user: AuthUserPayload }>(
    '/api/v1/account/oauth/unlink',
    { provider },
    { withWorkspace: false }
  )
  return { user: normalizeAuthUser(result.user) }
}

export async function accountMFAEnrollmentStart(currentPassword: string): Promise<MFAEnrollment> {
  return apiPost(
    '/api/v1/account/mfa/totp/enroll/start',
    { current_password: currentPassword },
    {
      withWorkspace: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
}

export async function accountMFAEnrollmentConfirm(code: string): Promise<MFARecoveryCodesResult> {
  return apiPost(
    '/api/v1/account/mfa/totp/enroll/confirm',
    { code },
    {
      withWorkspace: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
}

export async function accountMFADisable(
  code: string
): Promise<{ ok: boolean; reauthentication_required: boolean }> {
  return apiPost(
    '/api/v1/account/mfa/totp/disable',
    { code },
    {
      withWorkspace: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
}

export async function accountMFARecoveryCodesRegenerate(
  code: string
): Promise<MFARecoveryCodesResult> {
  return apiPost(
    '/api/v1/account/mfa/recovery_codes/regenerate',
    { code },
    {
      withWorkspace: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
}

export async function accountClose(input: {
  confirm: 'DELETE'
  reason?: string
}): Promise<{ closure_id: string; processing_days: number; cancelable_until: string }> {
  return apiPost('/api/v1/account/close', input, { withWorkspace: false })
}
