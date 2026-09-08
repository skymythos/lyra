import type { LoginDevice, LoginDevicesResponse } from '@/api/types'

export function normalizeLoginDevices(payload: LoginDevicesResponse): LoginDevice[] {
  return (payload.items ?? []).map(item => ({
    device: item.device.trim() || 'Unknown device',
    browser: item.browser.trim() || 'Unknown browser',
    ip: item.ip?.trim() ?? '',
    last_login_at: item.last_login_at,
    is_current: item.is_current
  }))
}
