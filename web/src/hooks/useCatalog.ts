import { useLocation } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'

import {
  modelsDetail,
  modelsList,
  modelsPerformanceSummary,
  modelsPerformanceTokens,
  modelsPerformanceTrends,
  modelsSummary
} from '@/api/endpoints/features'
import { toApigoModel } from '@/content/catalogAdapter'
import { useWorkspace } from '@/state/WorkspaceContext'

import { modelPerformanceSectionQueryOptions } from './modelPerformanceQuery'

function useCatalogWorkspace() {
  const { activeWorkspaceId } = useWorkspace()
  const { pathname } = useLocation()
  return /^\/(?:zh\/)?models(?:\/|$)/.test(pathname) ? null : activeWorkspaceId
}

function catalogModelsQuery(activeWorkspaceId: string | null | undefined) {
  return {
    queryKey: ['catalog', 'models', activeWorkspaceId ?? 'anon'],
    queryFn: () => modelsList(activeWorkspaceId ? { workspace_id: activeWorkspaceId } : {}),
    staleTime: 30_000
  } as const
}

export function useCatalogModels() {
  const activeWorkspaceId = useCatalogWorkspace()
  return useQuery({
    ...catalogModelsQuery(activeWorkspaceId),
    select: response => response.items
  })
}

export function useModelSummary() {
  return useQuery({
    queryKey: ['catalog', 'summary'],
    queryFn: modelsSummary,
    staleTime: 30_000
  })
}

// Model pricing is workspace-scoped and personalized: when the user is logged in and
// a workspace is active, we pass workspace_id so the backend returns that
// workspace's discounted prices. Logged-out visitors get official prices.
// activeWorkspaceId is part of the query key so switching workspaces refetches.
export function useModels() {
  const activeWorkspaceId = useCatalogWorkspace()
  return useQuery({
    ...catalogModelsQuery(activeWorkspaceId),
    select: response => response.items.map(item => toApigoModel(item))
  })
}

// useModelDetail fetches a single model by slug (falls back to null when absent).
export function useModelDetail(slug: string | undefined) {
  const activeWorkspaceId = useCatalogWorkspace()
  return useQuery({
    queryKey: ['catalog', 'model', slug, activeWorkspaceId ?? 'anon'],
    enabled: Boolean(slug),
    queryFn: async () => {
      const detail = await modelsDetail(
        activeWorkspaceId
          ? {
              slug: slug as string,
              workspace_id: activeWorkspaceId,
              include_performance: false
            }
          : { slug: slug as string, include_performance: false }
      )
      return { model: toApigoModel(detail) }
    },
    staleTime: 30_000
  })
}

export function useModelPerformance(slug: string | undefined) {
  const enabled = Boolean(slug)
  const query = { slug: slug as string, range: '7d' as const }

  const summary = useQuery(
    modelPerformanceSectionQueryOptions({
      enabled,
      queryKey: ['catalog', 'model-performance', slug, 'summary', '7d'],
      queryFn: () => modelsPerformanceSummary(query)
    })
  )
  const tokens = useQuery(
    modelPerformanceSectionQueryOptions({
      enabled,
      queryKey: ['catalog', 'model-performance', slug, 'tokens', '7d'],
      queryFn: () => modelsPerformanceTokens(query)
    })
  )
  const trends = useQuery(
    modelPerformanceSectionQueryOptions({
      enabled,
      queryKey: ['catalog', 'model-performance', slug, 'trends', '7d'],
      queryFn: () => modelsPerformanceTrends(query)
    })
  )

  return { summary, tokens, trends }
}
