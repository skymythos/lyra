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

import { modelPerformanceSectionQueryOptions } from './modelPerformanceQuery'

function catalogModelsQuery() {
  return {
    queryKey: ['catalog', 'models'],
    queryFn: () => modelsList(),
    staleTime: 30_000
  } as const
}

export function useCatalogModels() {
  return useQuery({
    ...catalogModelsQuery(),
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

export function useModels() {
  return useQuery({
    ...catalogModelsQuery(),
    select: response => response.items.map(item => toApigoModel(item))
  })
}

// useModelDetail fetches a single model by slug (falls back to null when absent).
export function useModelDetail(slug: string | undefined) {
  return useQuery({
    queryKey: ['catalog', 'model', slug],
    enabled: Boolean(slug),
    queryFn: async () => {
      const detail = await modelsDetail({ slug: slug as string, include_performance: false })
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
