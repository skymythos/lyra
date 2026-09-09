import { useCallback, useEffect, useState } from 'react'

import type { VerificationCodeTiming } from '@/api/types'

interface ActiveVerificationCode {
  email: string
  resendAt: number
  validForSeconds: number
}

export const DEFAULT_EMAIL_CODE_VALID_SECONDS = 30 * 60

function secondsRemaining(timestamp: number, now: number): number {
  return Math.max(0, Math.ceil((timestamp - now) / 1000))
}

function safeTimingSeconds(value: number, fallback: number): number {
  return Number.isFinite(value) && value >= 0 ? value : fallback
}

export function formatVerificationCountdown(seconds: number): string {
  const minutes = Math.floor(seconds / 60)
  const remainder = seconds % 60
  return `${String(minutes).padStart(2, '0')}:${String(remainder).padStart(2, '0')}`
}

export function useEmailVerification() {
  const [active, setActive] = useState<ActiveVerificationCode | null>(null)
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    if (!active) return
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [active])

  const resendIn = active ? secondsRemaining(active.resendAt, now) : 0

  const start = useCallback((email: string, timing: VerificationCodeTiming) => {
    const startedAt = Date.now()
    setNow(startedAt)
    setActive({
      email: email.trim().toLowerCase(),
      resendAt: startedAt + safeTimingSeconds(timing.resend_after, 60) * 1000,
      validForSeconds: safeTimingSeconds(timing.expires_in, DEFAULT_EMAIL_CODE_VALID_SECONDS)
    })
  }, [])

  const reset = useCallback(() => {
    setActive(null)
    setNow(Date.now())
  }, [])

  return {
    activeEmail: active?.email ?? null,
    validForSeconds: active?.validForSeconds ?? DEFAULT_EMAIL_CODE_VALID_SECONDS,
    resendIn,
    reset,
    start
  }
}
