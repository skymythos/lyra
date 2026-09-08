// WorkspaceContext — talks to /api/v1/workspace/* and drives the client-level
// workspace resolver so every subsequent GET/POST auto-injects workspace_id.

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode
} from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'

import { setWorkspaceResolver } from '@/api/client'
import * as wsApi from '@/api/endpoints/workspace'
import type { KeyLimits, Workspace } from '@/api/types'
import { setDisplayTimeZoneResolver } from '@/lib/dateTime'
import { DEFAULT_TIME_ZONE, resolveUserTimeZone } from '@/lib/timeZone'

import { useAuth } from './AuthContext'

interface WorkspaceContextValue {
  workspaces: Workspace[]
  workspace: Workspace | null
  activeWorkspaceId: string | null
  setActiveWorkspace: (id: string) => void
  refreshAndSetActiveWorkspace: (id: string) => Promise<boolean>
  loading: boolean
  refetch: () => Promise<void>
  apiKeyDefaultLimits: KeyLimits
  timeZone: string
}

const WorkspaceContext = createContext<WorkspaceContextValue | null>(null)

const STORAGE_KEY = 'apigo.workspace.active_id'

function readStored(): string | null {
  if (typeof window === 'undefined') return null
  try {
    return window.localStorage.getItem(STORAGE_KEY)
  } catch {
    return null
  }
}

function writeStored(id: string | null) {
  if (typeof window === 'undefined') return
  try {
    if (id) window.localStorage.setItem(STORAGE_KEY, id)
    else window.localStorage.removeItem(STORAGE_KEY)
  } catch {
    /* ignore */
  }
}

export function WorkspaceProvider({ children }: { children: ReactNode }) {
  const { isAuthenticated, user } = useAuth()
  const qc = useQueryClient()
  const [selectedWorkspaceId, setActiveIdInternal] = useState<string | null>(null)
  useEffect(() => {
    setActiveIdInternal(readStored())
  }, [])

  const query = useQuery({
    queryKey: ['workspace/list'],
    queryFn: () => wsApi.workspaceList().then(r => r.items),
    enabled: isAuthenticated,
    staleTime: 60_000
  })
  const workspaces = query.data ?? []

  // Pick a sensible default: stored → user.default_workspace_id → first.
  const activeWorkspaceId = useMemo(() => {
    if (!workspaces.length) return selectedWorkspaceId
    if (selectedWorkspaceId && workspaces.some(w => w.id === selectedWorkspaceId)) {
      return selectedWorkspaceId
    }
    const preferred = user?.default_workspace_id
      ? workspaces.find(w => w.id === user.default_workspace_id)
      : undefined
    return preferred?.id ?? workspaces[0]?.id ?? null
  }, [workspaces, user, selectedWorkspaceId])

  useEffect(() => {
    if (!workspaces.length) return
    writeStored(activeWorkspaceId)
  }, [workspaces.length, activeWorkspaceId])

  // Wire the client resolver so apiGet/apiPost auto-inject workspace_id.
  useEffect(() => {
    setWorkspaceResolver(() => activeWorkspaceId)
  }, [activeWorkspaceId])

  const setActiveWorkspace = useCallback(
    (id: string) => {
      if (!workspaces.some(w => w.id === id)) return
      setActiveIdInternal(id)
      writeStored(id)
      // Purge workspace-scoped caches so views refetch with the new context.
      qc.invalidateQueries()
    },
    [workspaces, qc]
  )

  const refreshAndSetActiveWorkspace = useCallback(
    async (id: string) => {
      const result = await query.refetch()
      if (!result.data?.some(w => w.id === id)) return false
      setActiveIdInternal(id)
      writeStored(id)
      await qc.invalidateQueries({ predicate: q => q.queryKey[0] !== 'workspace/list' })
      return true
    },
    [query, qc]
  )

  const refetch = useCallback(async () => {
    await query.refetch()
  }, [query])

  const workspace = useMemo(
    () => workspaces.find(w => w.id === activeWorkspaceId) ?? null,
    [workspaces, activeWorkspaceId]
  )
  const timeZone = resolveUserTimeZone(user?.timezone, workspace?.timezone)

  useEffect(() => {
    setDisplayTimeZoneResolver(() => timeZone)
    return () => setDisplayTimeZoneResolver(null)
  }, [timeZone])

  const value = useMemo<WorkspaceContextValue>(
    () => ({
      workspaces,
      workspace,
      activeWorkspaceId,
      setActiveWorkspace,
      refreshAndSetActiveWorkspace,
      loading: query.isLoading,
      refetch,
      apiKeyDefaultLimits: workspace?.api_key_default_limits ?? {},
      timeZone: workspace ? timeZone : DEFAULT_TIME_ZONE
    }),
    [
      workspaces,
      workspace,
      activeWorkspaceId,
      setActiveWorkspace,
      refreshAndSetActiveWorkspace,
      query.isLoading,
      refetch,
      timeZone
    ]
  )

  return <WorkspaceContext.Provider value={value}>{children}</WorkspaceContext.Provider>
}

export function useWorkspace() {
  const ctx = useContext(WorkspaceContext)
  if (!ctx) throw new Error('useWorkspace must be used within WorkspaceProvider')
  return ctx
}
