import { useEffect } from 'react'

import { MessageBar, MessageBarActions, MessageBarBody } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Dismiss16Regular } from '@/components/ui/icons'
import { useI18n } from '@/i18n/I18nProvider'

interface ToastProps {
  message: string
  visible: boolean
  tone?: 'success' | 'info' | 'danger'
  onDismiss: () => void
  duration?: number
}

const TONE_INTENT: Record<NonNullable<ToastProps['tone']>, 'success' | 'info' | 'error'> = {
  success: 'success',
  info: 'info',
  danger: 'error'
}

export function Toast({ message, visible, tone = 'success', onDismiss, duration = 2200 }: ToastProps) {
  const { copy } = useI18n()
  useEffect(() => {
    if (!visible) return
    const handle = window.setTimeout(onDismiss, duration)
    return () => window.clearTimeout(handle)
  }, [duration, onDismiss, visible])

  if (!visible) return null

  return (
    <div
      style={{ position: 'fixed', bottom: 24, left: '50%', transform: 'translateX(-50%)', zIndex: 60, minWidth: 280, maxWidth: 'min(92vw, 420px)' }}
      role='status'
      aria-live='polite'>
      <MessageBar intent={TONE_INTENT[tone]}>
        <MessageBarBody>{message}</MessageBarBody>
        <MessageBarActions>
          <Button
            appearance='transparent'
            size='small'
            aria-label={copy('关闭', 'Dismiss')}
            icon={<Dismiss16Regular />}
            onClick={onDismiss}
          />
        </MessageBarActions>
      </MessageBar>
    </div>
  )
}
