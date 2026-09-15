// Password authentication and account profile endpoints.
import { apiGet, apiPost, clearAuthToken, resolveToast, setAuthToken, type ToastControl } from '../client'
import {
  normalizeAuthenticationResult,
  normalizeAuthUser,
  type AuthenticationResultPayload,
  type AuthUserPayload
} from '../normalizeAuthUser'
import type { AuthenticationResult, AuthUser, UserLocale } from '../types'

export async function login(input: {
  email: string
  password: string
  remember?: boolean
}): Promise<AuthenticationResult> {
  const payload = await apiPost<AuthenticationResultPayload>('/api/v1/auth/login', input, {
    auth: false,
    cache: 'no-store',
    credentials: 'include',
    authTransport: 'cookie'
  })
  const result = normalizeAuthenticationResult(payload)
  setAuthToken(result.access_token, result.expires_in)
  return result
}

export async function logout(): Promise<void> {
  try {
    await apiPost('/api/v1/auth/logout', {}, {
      auth: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    })
  } finally {
    clearAuthToken()
  }
}

export async function accountMe(): Promise<AuthUser> {
  return normalizeAuthUser(await apiGet<AuthUserPayload>('/api/v1/account/me', {}, {}))
}

export async function accountUpdate(input: { name?: string }): Promise<AuthUser> {
  return normalizeAuthUser(await apiPost<AuthUserPayload>('/api/v1/account/update', input, {}))
}

export async function accountUpdateLocale(locale: UserLocale): Promise<AuthUser> {
  return normalizeAuthUser(
    await apiPost<AuthUserPayload>('/api/v1/account/locale/update', { locale }, {})
  )
}

export async function accountPasswordChange(input: {
  current: string
  next: string
}, toast?: ToastControl): Promise<{ ok: boolean; password_changed_at: string }> {
  return apiPost('/api/v1/account/password/change', input, {
    toast: resolveToast(toast, { success: { zh: '密码已更新', en: 'Password updated' } })
  })
}

// Changing the login email re-verifies the current password server-side.
export async function accountEmailChange(input: {
  email: string
  current: string
}, toast?: ToastControl): Promise<AuthUser> {
  return normalizeAuthUser(
    await apiPost<AuthUserPayload>('/api/v1/account/email/change', input, {
      toast: resolveToast(toast, { success: { zh: '邮箱已修改', en: 'Email updated' } })
    })
  )
}
