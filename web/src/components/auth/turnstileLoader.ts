const TURNSTILE_SCRIPT_ID = 'cloudflare-turnstile-script'
const TURNSTILE_SCRIPT_URL = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'

export interface TurnstileAPI {
  render(
    container: HTMLElement,
    options: {
      sitekey: string
      action: string
      language: string
      callback(token: string): void
      'expired-callback'(): void
      'error-callback'(): void
      'refresh-expired': 'auto'
      theme: 'auto'
    }
  ): string
  remove(widgetID: string): void
  reset(widgetID: string): void
}

declare global {
  interface Window {
    turnstile?: TurnstileAPI
  }
}

let turnstileScriptPromise: Promise<TurnstileAPI> | null = null

export function loadTurnstile(): Promise<TurnstileAPI> {
  if (window.turnstile) return Promise.resolve(window.turnstile)
  if (turnstileScriptPromise) return turnstileScriptPromise

  const promise = new Promise<TurnstileAPI>((resolve, reject) => {
    const existing = document.getElementById(TURNSTILE_SCRIPT_ID) as HTMLScriptElement | null
    const script = existing ?? document.createElement('script')
    const handleLoad = () => {
      if (window.turnstile) resolve(window.turnstile)
      else {
        script.remove()
        reject(new Error('Turnstile API unavailable'))
      }
    }
    const handleError = () => {
      script.remove()
      reject(new Error('Turnstile script failed to load'))
    }

    script.addEventListener('load', handleLoad, { once: true })
    script.addEventListener('error', handleError, { once: true })
    if (!existing) {
      script.id = TURNSTILE_SCRIPT_ID
      script.src = TURNSTILE_SCRIPT_URL
      script.async = true
      script.defer = true
      document.head.append(script)
    }
  }).catch(error => {
    turnstileScriptPromise = null
    throw error
  })
  turnstileScriptPromise = promise
  return promise
}
