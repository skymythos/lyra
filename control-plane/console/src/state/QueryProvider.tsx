// React Query client + provider. Wrap the app in <QueryProvider> so hooks work.

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'

function createClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        // Cache is never trusted as fresh: every mount (drawer open, page
        // navigation) refetches from the backend before anything else.
        staleTime: 0,
        gcTime: 5 * 60_000,
        refetchOnWindowFocus: false,
        retry: (failureCount, error: unknown) => {
          // Never retry auth errors.
          const code = (error as { code?: number })?.code
          if (code === 40001 || code === 40002 || code === 40003 || code === 40301) return false
          return failureCount < 2
        }
      },
      mutations: {
        retry: false
      }
    }
  })
}

export function QueryProvider({ children }: { children: ReactNode }) {
  const [client] = useState(createClient)
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>
}
