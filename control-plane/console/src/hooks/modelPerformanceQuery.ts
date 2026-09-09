import { keepPreviousData, type UseQueryOptions } from '@tanstack/react-query'

import { monitoringQueryOptions } from '../lib/monitoringRefresh'

type PerformanceSectionData = {
  data_status: string
}

export class ModelPerformanceDataUnavailableError extends Error {
  constructor() {
    super('Model performance data is unavailable')
    this.name = 'ModelPerformanceDataUnavailableError'
  }
}

export function modelPerformanceSectionQueryOptions<T extends PerformanceSectionData>({
  enabled,
  queryKey,
  queryFn
}: {
  enabled: boolean
  queryKey: readonly unknown[]
  queryFn: () => Promise<T>
}): UseQueryOptions<T, Error, T, readonly unknown[]> {
  return {
    queryKey,
    enabled,
    queryFn: async () => {
      const data = await queryFn()
      if (data.data_status === 'unavailable') throw new ModelPerformanceDataUnavailableError()
      return data
    },
    placeholderData: (previousData, previousQuery) =>
      previousQuery?.queryKey[2] === queryKey[2] ? keepPreviousData(previousData) : undefined,
    staleTime: 30_000,
    ...monitoringQueryOptions()
  }
}
