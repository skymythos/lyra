// Enterprise account endpoints — apply → (admin approve) → activate.
import { apiPost, clearAuthToken, setAuthToken } from '../client'
import {
  normalizeAuthenticationResult,
  type AuthenticationResultPayload
} from '../normalizeAuthUser'
import type { AuthenticationResult, UserLocale, VerificationCodeTiming } from '../types'
import { browserMailTimeZone } from '../../lib/mailTimeZone'

export interface EnterpriseApplyInput {
  email: string
  company_name: string
  contact_name?: string
  contact_phone?: string
  note?: string
  turnstile_token: string
}

export interface EnterpriseApplication {
  application_id: string
  email: string
  company_name: string
  status: string
  created_at: string
}

export async function applyEnterprise(
  input: EnterpriseApplyInput
): Promise<{ application: EnterpriseApplication; status: string }> {
  const { turnstile_token, ...application } = input
  return apiPost(
    '/api/v1/auth/enterprise/apply',
    { ...application, 'cf-turnstile-response': turnstile_token },
    { withWorkspace: false, auth: false }
  )
}

export async function sendEnterpriseCode(email: string): Promise<VerificationCodeTiming> {
  return apiPost(
    '/api/v1/auth/enterprise/send_code',
    { email, timezone: browserMailTimeZone() },
    { withWorkspace: false, auth: false }
  )
}

export async function activateEnterprise(input: {
  invite_code: string
  email: string
  code: string
  company_name: string
  password?: string
  name?: string
  locale: UserLocale
}): Promise<AuthenticationResult> {
  const payload = await apiPost<AuthenticationResultPayload>(
    '/api/v1/auth/enterprise/activate',
    input,
    {
      withWorkspace: false,
      auth: false,
      cache: 'no-store',
      credentials: 'include',
      authTransport: 'cookie'
    }
  )
  const result = normalizeAuthenticationResult(payload)
  if (result.authentication_state === 'authenticated') {
    setAuthToken(result.access_token, result.expires_in)
  } else {
    clearAuthToken()
  }
  return result
}
