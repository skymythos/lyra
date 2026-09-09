import { createRandomUUID } from '../lib/randomUUID'

const DEVICE_ID_KEY = 'apigo.auth.device_id'
const DEVICE_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._:-]{15,127}$/

export function resolveDeviceID(stored: string | null, create: () => string): string {
  const value = stored?.trim() ?? ''
  return DEVICE_ID_PATTERN.test(value) ? value : create()
}

export function getDeviceID(): string {
  if (typeof window === 'undefined') return ''
  const deviceID = resolveDeviceID(window.localStorage.getItem(DEVICE_ID_KEY), createRandomUUID)
  window.localStorage.setItem(DEVICE_ID_KEY, deviceID)
  return deviceID
}
