import { forwardRef, useEffect, useImperativeHandle, useRef, type ForwardedRef } from 'react'

import { useConsoleConfig } from '@/lib/consoleConfig'
import { loadTurnstile } from './turnstileLoader'

const TURNSTILE_ACTION = 'turnstile-spin-v2'

export interface TurnstileWidgetHandle {
  reset(): void
}

interface TurnstileWidgetProps {
  label: string
  language: string
  onError(): void
  onToken(token: string | null): void
}

function TurnstileWidgetInner(
  { label, language, onError, onToken }: TurnstileWidgetProps,
  ref: ForwardedRef<TurnstileWidgetHandle>
) {
  const config = useConsoleConfig()
  const siteKey = config.data?.turnstile_site_key ?? ''
  const containerRef = useRef<HTMLDivElement>(null)
  const widgetIDRef = useRef<string | null>(null)
  const onErrorRef = useRef(onError)
  const onTokenRef = useRef(onToken)

  useEffect(() => {
    onErrorRef.current = onError
    onTokenRef.current = onToken
  }, [onError, onToken])

  useImperativeHandle(ref, () => ({
    reset() {
      onTokenRef.current(null)
      if (widgetIDRef.current && window.turnstile) {
        window.turnstile.reset(widgetIDRef.current)
      }
    }
  }))

  useEffect(() => {
    if (!siteKey) return
    let active = true
    void loadTurnstile()
      .then(turnstile => {
        if (!active || !containerRef.current) return
        widgetIDRef.current = turnstile.render(containerRef.current, {
          sitekey: siteKey,
          action: TURNSTILE_ACTION,
          language,
          callback: token => onTokenRef.current(token),
          'expired-callback': () => onTokenRef.current(null),
          'refresh-expired': 'auto',
          'error-callback': () => {
            onTokenRef.current(null)
            onErrorRef.current()
          },
          theme: 'auto'
        })
      })
      .catch(() => {
        if (active) onErrorRef.current()
      })

    return () => {
      active = false
      if (widgetIDRef.current && window.turnstile) {
        window.turnstile.remove(widgetIDRef.current)
      }
      widgetIDRef.current = null
      onTokenRef.current(null)
    }
  }, [language, siteKey])

  if (!siteKey) return null

  return (
    <div className="turnstile-field">
      <div
        ref={containerRef}
        className="cf-turnstile"
        data-action={TURNSTILE_ACTION}
        data-sitekey={siteKey}
      />
      <span className="turnstile-label">{label}</span>
    </div>
  )
}

export const TurnstileWidget = forwardRef(TurnstileWidgetInner)
