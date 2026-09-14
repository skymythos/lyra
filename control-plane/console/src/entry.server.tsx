import { PassThrough } from 'node:stream'
import { renderToPipeableStream } from 'react-dom/server'
import { createReadableStreamFromReadable } from '@react-router/node'
import { ServerRouter, type EntryContext, type AppLoadContext } from 'react-router'
import { NonceContext } from './framework/nonce'
import { securityHeaders } from './framework/security.server'
export const streamTimeout = 10000
export default function handleRequest(
  request: Request,
  status: number,
  headers: Headers,
  context: EntryContext,
  _loadContext: AppLoadContext
) {
  // The static document is authorized by the embedding server using script hashes.
  const nonce = undefined
  return new Promise<Response>((resolve, reject) => {
    let failed = false
    const { pipe, abort } = renderToPipeableStream(
      <NonceContext.Provider value={nonce}>
        <ServerRouter context={context} url={request.url} nonce={nonce} />
      </NonceContext.Provider>,
      {
        nonce,
        onAllReady() {
          const body = new PassThrough()
          headers.set('Content-Type', 'text/html; charset=utf-8')
          headers.set('Cache-Control', 'no-store')
          // The dev server emits inline hydration scripts without hashes, so
          // the strict CSP only applies to production builds served with
          // computed script hashes.
          if (process.env.NODE_ENV === 'production')
            for (const [name, value] of Object.entries(securityHeaders(nonce)))
              headers.set(name, value)
          if (
            failed ||
            status >= 400 ||
            /^\/(?:workspace|console|auth|login|enterprise\/(?:apply|register))(?:\/|$)/.test(
              new URL(request.url).pathname
            )
          )
            headers.set('X-Robots-Tag', 'noindex, nofollow')
          resolve(
            new Response(createReadableStreamFromReadable(body), {
              status: failed ? 500 : status,
              headers
            })
          )
          pipe(body)
        },
        onShellError: reject,
        onError(error) {
          failed = true
          console.error(
            JSON.stringify({ level: 'error', event: 'ssr-render', error: String(error) })
          )
        }
      }
    )
    const timer = setTimeout(abort, streamTimeout)
    timer.unref()
    request.signal.addEventListener('abort', abort, { once: true })
  })
}
