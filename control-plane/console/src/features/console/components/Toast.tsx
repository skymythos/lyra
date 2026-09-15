import { useEffect, useRef, useState } from 'react'
import { CheckCircle2, Info, XCircle } from 'lucide-react'

interface ToastProps {
  message: string
  visible: boolean
  tone?: 'success' | 'info' | 'danger'
  onDismiss: () => void
  duration?: number
}

export type ToastTone = NonNullable<ToastProps['tone']>

// Lightweight top-center notification in the spirit of shadcn sonner and
// Ant Design message: a leading status icon carries the tone so the text
// stays neutral, the card stays solid enough to read over busy tables, and
// the exit animates instead of snapping away.
const TONE_META: Record<ToastTone, { icon: typeof Info; iconClass: string }> = {
  success: { icon: CheckCircle2, iconClass: 'text-emerald-500' },
  info: { icon: Info, iconClass: 'text-sky-500' },
  danger: { icon: XCircle, iconClass: 'text-red-500' }
}

const EXIT_MS = 200

export function Toast({ message, visible, onDismiss, duration = 1800, tone = 'info' }: ToastProps) {
  const [leaving, setLeaving] = useState(false)
  // Keep the latest dismiss callback without re-arming the timers.
  const dismissRef = useRef(onDismiss)
  dismissRef.current = onDismiss

  useEffect(() => {
    if (!visible) {
      setLeaving(false)
      return
    }
    setLeaving(false)
    const leave = window.setTimeout(() => setLeaving(true), duration)
    const dismiss = window.setTimeout(() => dismissRef.current(), duration + EXIT_MS)
    return () => {
      window.clearTimeout(leave)
      window.clearTimeout(dismiss)
    }
  }, [visible, message, duration])

  if (!visible) return null

  const meta = TONE_META[tone]
  const Icon = meta.icon
  return (
    <div
      className={`fixed left-1/2 top-5 z-[60] -translate-x-1/2 duration-200 ${
        leaving
          ? 'animate-out fade-out slide-out-to-top-3'
          : 'animate-in fade-in slide-in-from-top-3'
      }`}
      role="status"
      aria-live="polite">
      <div className="flex items-center gap-2 rounded-lg border border-black/10 bg-white px-4 py-2.5 text-sm font-medium text-neutral-800 shadow-lg dark:border-white/10 dark:bg-neutral-900 dark:text-neutral-100">
        <Icon size={16} className={`shrink-0 ${meta.iconClass}`} aria-hidden />
        <span className="whitespace-nowrap">{message}</span>
      </div>
    </div>
  )
}

// ─── Global toast bus ────────────────────────────────────────────────────
//
// A module-level singleton lets any call site (view, drawer, or endpoint
// wrapper) fire a toast without prop drilling or context providers; the
// single <ToastHost/> mounted at the console root renders whatever arrives.
type ToastListener = (message: string, tone: ToastTone) => void

let toastListener: ToastListener | null = null

function pushToast(message: string, tone: ToastTone): void {
  if (!message) return
  toastListener?.(message, tone)
}

export const toastSuccess = (message: string): void => pushToast(message, 'success')
export const toastInfo = (message: string): void => pushToast(message, 'info')
export const toastDanger = (message: string): void => pushToast(message, 'danger')

/** Single host that renders global-bus toasts; mount once at the console root. */
export function ToastHost() {
  const [current, setCurrent] = useState<{ key: number; message: string; tone: ToastTone } | null>(
    null
  )

  useEffect(() => {
    toastListener = (message, tone) => setCurrent({ key: Date.now(), message, tone })
    return () => {
      toastListener = null
    }
  }, [])

  return (
    <Toast
      key={current?.key}
      message={current?.message ?? ''}
      visible={current !== null}
      tone={current?.tone}
      onDismiss={() => setCurrent(null)}
    />
  )
}
