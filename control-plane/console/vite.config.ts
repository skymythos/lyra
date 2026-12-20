import tailwindcss from '@tailwindcss/vite'
import { reactRouter } from '@react-router/dev/vite'
import { existsSync, readFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'
import { defineConfig, type Plugin } from 'vite'

interface ConsoleDevConfig {
  platformProxyTarget: string
  apiDelayMs: number
  apiDelayMatch: string
  port: number
}

function loadConsoleDevConfig(): ConsoleDevConfig {
  const rootFile = new URL('../../.local/deployment/current/native/console.dev.json', import.meta.url)
  const file = existsSync(rootFile) ? rootFile : new URL('./console.dev.json', import.meta.url)
  const defaults: ConsoleDevConfig = {
    platformProxyTarget: 'http://127.0.0.1:18888',
    apiDelayMs: 0,
    apiDelayMatch: '/api',
    port: 5173
  }
  if (!existsSync(file)) return defaults
  const raw: unknown = JSON.parse(readFileSync(file, 'utf8'))
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) {
    throw new Error('console.dev.json must contain a configuration object')
  }
  for (const key of Object.keys(raw)) {
    if (!Object.prototype.hasOwnProperty.call(defaults, key)) throw new Error('Unknown field in console.dev.json')
  }
  const config = { ...defaults, ...raw }
  if (typeof config.platformProxyTarget !== 'string') throw new Error('Invalid platformProxyTarget')
  const target = new URL(config.platformProxyTarget)
  if (
    !['http:', 'https:'].includes(target.protocol) ||
    target.username || target.password || target.search || target.hash
  ) {
    throw new Error('platformProxyTarget must be an HTTP(S) URL without credentials, query, or fragment')
  }
  if (!Number.isSafeInteger(config.apiDelayMs) || config.apiDelayMs < 0 || config.apiDelayMs > 2_147_483_647) {
    throw new Error('apiDelayMs must fit the browser timer range')
  }
  if (typeof config.apiDelayMatch !== 'string') throw new Error('Invalid apiDelayMatch')
  config.apiDelayMatch = config.apiDelayMatch.trim() || defaults.apiDelayMatch
  if (!Number.isSafeInteger(config.port) || config.port < 1 || config.port > 65535) {
    throw new Error('port must be an integer in 1–65535')
  }
  return config
}

function devFetchDelay(config?: ConsoleDevConfig): Plugin {
  const id = 'virtual:lyra-console-dev'
  const resolved = '\0' + id
  return {
    name: 'lyra-dev-fetch-delay',
    resolveId(source) {
      if (source === id) return resolved
    },
    load(source) {
      if (source !== resolved) return
      if (!config?.apiDelayMs) return 'export {}'
      return `const fetchNow = window.fetch.bind(window)
        const match = ${JSON.stringify(config.apiDelayMatch)}
        window.fetch = async (input, init) => {
          const url = new URL(input instanceof Request ? input.url : input, location.href)
          if (url.href.startsWith(match) || url.pathname.startsWith(match)) {
            await new Promise(resolve => setTimeout(resolve, ${config.apiDelayMs}))
          }
          return fetchNow(input, init)
        }`
    }
  }
}

export default defineConfig(({ command }) => {
  const dev = command === 'serve' ? loadConsoleDevConfig() : undefined
  return {
    envDir: false,
    envPrefix: [],
    define: { __LYRA_SUPPLY_MOCK__: false },
    plugins: [tailwindcss(), reactRouter(), devFetchDelay(dev)],
    server: dev && {
      host: '127.0.0.1',
      port: dev.port,
      strictPort: true,
      proxy: {
        '/api': {
          target: dev.platformProxyTarget,
          changeOrigin: true
        }
      }
    },
    resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } }
  }
})
