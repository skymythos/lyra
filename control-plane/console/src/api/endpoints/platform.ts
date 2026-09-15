import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'
import type { KeyLimits } from '../types'

export interface PlatformContext {
  user_id: string
  role: 'admin' | 'member'
  is_admin: boolean
}

export interface PlatformSettings {
  label: string
  timezone: string
  api_key_default_limits?: KeyLimits
  settings?: { premium_model_guard_enabled?: boolean }
}

export function platformContext(): Promise<PlatformContext> {
  return apiGet('/api/v1/platform/context', {}, { cache: 'no-store' })
}

export function platformSettings(): Promise<PlatformSettings> {
  return apiGet('/api/v1/platform/settings', {}, { cache: 'no-store' })
}

export function platformSettingsUpdate(
  input: Partial<PlatformSettings>,
  toast?: ToastControl
): Promise<PlatformSettings> {
  return apiPost('/api/v1/platform/settings', input, {
    toast: resolveToast(toast, { success: { zh: '设置已保存', en: 'Settings saved' } })
  })
}
