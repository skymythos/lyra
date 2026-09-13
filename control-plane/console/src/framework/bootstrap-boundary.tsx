import { useQuery } from '@tanstack/react-query'
import { createContext, useContext, type ReactNode } from 'react'

import { bootstrapStatus } from '@/api/endpoints/bootstrap'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/i18n/I18nProvider'

export const bootstrapStatusKey = ['auth', 'bootstrap-status'] as const

const BootstrapRequiredContext = createContext<boolean | null>(null)

// Reports whether the platform still lacks its first administrator. The sign-in
// page renders the initialization card while this is true. Must be consumed
// below BootstrapBoundary, which owns the status query.
export function useBootstrapRequired(): boolean {
  const required = useContext(BootstrapRequiredContext)
  if (required === null) {
    throw new Error('useBootstrapRequired must be used within BootstrapBoundary')
  }
  return required
}

export function BootstrapBoundary({ children }: { children: ReactNode }) {
  const { copy } = useI18n()
  const status = useQuery({
    queryKey: bootstrapStatusKey,
    queryFn: ({ signal }) => bootstrapStatus(signal),
    staleTime: 0,
    gcTime: 0,
    retry: false,
    refetchOnMount: 'always',
    refetchOnWindowFocus: 'always'
  })
  if (status.isPending || (!status.isFetchedAfterMount && !status.isError))
    return (
      <main className="grid min-h-screen place-items-center" role="status">
        {copy('正在检查初始化状态…', 'Checking initialization status…')}
      </main>
    )
  if (status.isError)
    return (
      <main className="flex min-h-screen flex-col items-center justify-center gap-4 p-6">
        <p role="alert">
          {copy(
            '无法检查初始化状态，请重试。',
            'Unable to check initialization status. Please retry.'
          )}
        </p>
        <Button disabled={status.isFetching} onClick={() => void status.refetch()}>
          {copy('重试', 'Retry')}
        </Button>
      </main>
    )
  return (
    <BootstrapRequiredContext.Provider value={status.data.required}>
      {children}
    </BootstrapRequiredContext.Provider>
  )
}
