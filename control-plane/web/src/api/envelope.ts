// Response envelope helper. See Spec §0.2.

import { ApiError } from './errors'
import type { Envelope } from './types'

export function unwrap<T>(env: Envelope<T>): T {
  if (env.code !== 0) {
    throw new ApiError(env.code, env.message, (env as unknown as { details?: Record<string, unknown> }).details ?? {})
  }
  if (env.data == null) {
    throw new ApiError(50001, 'Empty data in successful envelope')
  }
  return env.data
}

export function ok<T>(data: T): Envelope<T> {
  return { code: 0, message: 'success', data }
}

export function err(code: number, message: string, details: Record<string, unknown> = {}): Envelope<null> {
  return { code, message, data: null, ...(Object.keys(details).length ? { details } : {}) } as Envelope<null>
}
