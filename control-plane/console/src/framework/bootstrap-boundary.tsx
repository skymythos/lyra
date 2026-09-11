import { useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { Navigate, useSearchParams } from 'react-router-dom'

import { bootstrapStatus } from '@/api/endpoints/bootstrap'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/i18n/I18nProvider'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'

export const bootstrapStatusKey = ['auth', 'bootstrap-status'] as const

export function BootstrapBoundary({
  children,
  setup = false
}: {
  children: ReactNode
  setup?: boolean
}) {
  const { copy } = useI18n()
  const [params] = useSearchParams()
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
  if (status.data.required !== setup) {
    const redirect = encodeURIComponent(normalizeSafeRedirect(params.get('redirect')))
    return (
      <Navigate replace to={`${status.data.required ? '/setup' : '/login'}?redirect=${redirect}`} />
    )
  }
  return children
}
