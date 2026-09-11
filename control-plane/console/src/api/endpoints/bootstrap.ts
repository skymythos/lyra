import { apiGet, apiPost } from '../client'
import type { UserLocale } from '../types'
import { browserMailTimeZone } from '../../lib/mailTimeZone'

export function bootstrapStatus(signal?: AbortSignal): Promise<{ required: boolean }> {
  return apiGet(
    '/api/v1/auth/bootstrap/status',
    {},
    {
      auth: false,
            cache: 'no-store',
      signal
    }
  )
}

export function initializeAdministrator(input: {
  name: string
  email: string
  password: string
  locale: UserLocale
}): Promise<{ ok: boolean; requires_login: boolean }> {
  return apiPost(
    '/api/v1/auth/bootstrap',
    { ...input, timezone: browserMailTimeZone() },
    {
      auth: false,
            cache: 'no-store'
    }
  )
}
