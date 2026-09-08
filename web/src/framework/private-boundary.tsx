import type { ReactNode } from 'react'
import { Navigate, useLocation } from 'react-router'
import { useAuth } from '@/state/AuthContext'
import { RouteSkeleton } from '@/components/common/RouteSkeleton'
import { normalizeSafeRedirect } from '@/lib/safeRedirect'
export async function privateClientLoader() {
  return null
}
privateClientLoader.hydrate = true as const
export function PrivateFallback() {
  return <RouteSkeleton />
}
export function PrivateBoundary({
  children,
  mode = 'auth'
}: {
  children: ReactNode
  mode?: 'auth' | 'guest' | 'open'
}) {
  const { bootstrapping, isAuthenticated } = useAuth()
  const location = useLocation()
  if (bootstrapping) return <PrivateFallback />
  if (mode === 'auth' && !isAuthenticated)
    return (
      <Navigate
        replace
        to={`/login?redirect=${encodeURIComponent(location.pathname + location.search + location.hash)}`}
      />
    )
  if (mode === 'guest' && isAuthenticated)
    return (
      <Navigate
        replace
        to={normalizeSafeRedirect(new URLSearchParams(location.search).get('redirect'))}
      />
    )
  return children
}
