function sleep(ms: number) {
  return new Promise(resolve => window.setTimeout(resolve, ms))
}

function normalizeDelay(value: unknown) {
  if (typeof value !== 'string') {
    return 0
  }

  const parsed = Number(value.trim())

  if (!Number.isFinite(parsed) || parsed <= 0) {
    return 0
  }

  return parsed
}

function normalizeMatchPrefix(value: unknown) {
  if (typeof value !== 'string') {
    return '/api'
  }

  const normalized = value.trim()
  return normalized || '/api'
}

function toRequestUrl(input: RequestInfo | URL) {
  if (typeof input === 'string') {
    return input
  }

  if (input instanceof URL) {
    return input.toString()
  }

  return input.url
}

function shouldDelayRequest(url: string, matchPrefix: string) {
  if (!url) {
    return false
  }

  if (url.startsWith(matchPrefix)) {
    return true
  }

  try {
    const resolved = new URL(url, window.location.origin)
    return resolved.pathname.startsWith(matchPrefix)
  } catch {
    return false
  }
}

let installed = false

export function installDevFetchDelay() {
  if (installed || !import.meta.env.DEV || typeof window === 'undefined') {
    return
  }

  const delayMs = normalizeDelay(import.meta.env.VITE_DEV_API_DELAY_MS)

  if (delayMs <= 0) {
    return
  }

  installed = true
  const matchPrefix = normalizeMatchPrefix(import.meta.env.VITE_DEV_API_DELAY_MATCH)
  const originalFetch = window.fetch.bind(window)

  window.fetch = async (input, init) => {
    const url = toRequestUrl(input)

    if (shouldDelayRequest(url, matchPrefix)) {
      await sleep(delayMs)
    }

    return originalFetch(input, init)
  }
}
