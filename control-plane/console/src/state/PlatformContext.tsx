import { createContext, useContext, useMemo, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'

import { platformContext, platformSettings, type PlatformSettings } from '@/api/endpoints/platform'
import { useAuth } from '@/state/AuthContext'

export type PlatformRole = 'admin' | 'member'

interface PlatformContextValue {
  role: PlatformRole | null
  isAdmin: boolean
  userId: string | null
  settings: PlatformSettings | null
  loading: boolean
  refetchSettings: () => Promise<unknown>
}

const PlatformContext = createContext<PlatformContextValue | null>(null)

export function PlatformProvider({ children }: { children: ReactNode }) {
  const { user } = useAuth()
  const authUserId = user?.id ?? null
  // The supply mock flag only swaps SupplyView's data source; identity and
  // settings always come from the live control plane.
  const contextQuery = useQuery({
    queryKey: ['platform/context', authUserId],
    queryFn: platformContext,
    enabled: Boolean(authUserId),
    staleTime: 60_000
  })
  const settingsQuery = useQuery({
    queryKey: ['platform/settings', authUserId],
    queryFn: platformSettings,
    enabled: Boolean(authUserId),
    staleTime: 60_000
  })
  const value = useMemo<PlatformContextValue>(() => {
    return {
      role: contextQuery.data?.role ?? null,
      isAdmin: contextQuery.data?.is_admin ?? contextQuery.data?.role === 'admin',
      userId: contextQuery.data?.user_id ?? null,
      settings: settingsQuery.data ?? null,
      loading: contextQuery.isLoading || settingsQuery.isLoading,
      refetchSettings: settingsQuery.refetch
    }
  }, [
    contextQuery.data,
    contextQuery.isLoading,
    settingsQuery.data,
    settingsQuery.isLoading,
    settingsQuery.refetch
  ])
  return <PlatformContext.Provider value={value}>{children}</PlatformContext.Provider>
}

export function usePlatform() {
  const context = useContext(PlatformContext)
  if (!context) throw new Error('usePlatform must be used within PlatformProvider')
  return context
}
