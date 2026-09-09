import type { ReactNode } from 'react'
import { Links, Outlet, Scripts, ScrollRestoration, useRouteError } from 'react-router'
import '@fontsource-variable/plus-jakarta-sans/index.css'
import '@fontsource-variable/plus-jakarta-sans/wght-italic.css'
import '@fontsource-variable/jetbrains-mono/index.css'
import './styles/globals.css'
import { Provider } from './provider'
import { PrivateFallback } from './framework/private-boundary'
export function HydrateFallback() {
  return (
    <Provider>
      <PrivateFallback />
    </Provider>
  )
}
export function Layout({ children }: { children: ReactNode }) {
  return (
    <html lang="zh-CN" suppressHydrationWarning>
      <head>
        <meta charSet="utf-8" />
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <meta name="robots" content="noindex,nofollow" />
        <title>ApiGo Workspace</title>
        <link rel="icon" href="/favicon.png" />
        <Links />
      </head>
      <body>
        {children}
        <ScrollRestoration />
        <Scripts />
      </body>
    </html>
  )
}
export default function App() {
  return (
    <Provider>
      <div className="site-shell">
        <main>
          <Outlet />
        </main>
      </div>
    </Provider>
  )
}
export function ErrorBoundary() {
  const error = useRouteError()
  return (
    <main role="alert">
      <h1>页面暂时不可用 / Page unavailable</h1>
      <p>{error instanceof Error ? error.message : 'Please reload the page.'}</p>
      <a href="/workspace/overview">返回工作区 / Workspace</a>
    </main>
  )
}
