declare global {
  interface Window {
    dataLayer?: Record<string, unknown>[]
    gtag?: (...args: unknown[]) => void
  }
}

export function trackEvent(
  event: string,
  params: Record<string, string | number | boolean | undefined> = {}
) {
  if (typeof window === 'undefined') {
    return
  }

  window.dataLayer?.push({ event, ...params })
  window.gtag?.('event', event, params)
}

export function trackPageView(pathname: string) {
  trackEvent('page_view', { page_path: pathname })
}
