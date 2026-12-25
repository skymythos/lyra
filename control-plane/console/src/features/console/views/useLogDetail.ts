import { useEffect, useMemo } from 'react'
import { useQuery, useQueryClient, type QueryClient, type QueryKey } from '@tanstack/react-query'
import { logsDetail } from '@/api/endpoints/console'
import type { LlmRequestLog, LlmRequestLogDetail } from '@/api/types'
import type { AnalyticsScope } from '@/features/console/components/analyticsScope'
import { contentDeadline } from './lyraContentPresentation'

export function withoutExpiredLyraContent(
  detail: LlmRequestLogDetail | undefined,
  now: number
): LlmRequestLogDetail | undefined {
  if (!detail?.lyra_content) return detail
  const deadline = contentDeadline(detail.lyra_content)
  if (deadline !== null && deadline > now) return detail
  return { ...detail, lyra_content: undefined }
}

export function scheduleLogContentExpiry(client: QueryClient, key: QueryKey) {
  let timer: ReturnType<typeof setTimeout> | undefined
  const check = () => {
    if (timer) clearTimeout(timer)
    const detail = client.getQueryData<LlmRequestLogDetail>(key)
    if (!detail?.lyra_content) return
    const safe = withoutExpiredLyraContent(detail, Date.now())
    if (safe !== detail) {
      client.setQueryData(key, safe)
      return
    }
    const deadline = contentDeadline(detail.lyra_content)!
    timer = setTimeout(check, Math.min(deadline - Date.now(), 2_147_483_647))
  }
  check()
  if (typeof document !== 'undefined') document.addEventListener('visibilitychange', check)
  return () => {
    if (timer) clearTimeout(timer)
    if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', check)
  }
}

export function useLogDetail(
  sessionKey: string | null,
  scope: AnalyticsScope,
  request: Pick<LlmRequestLog, 'id' | 'api_key_id'> | null
) {
  const client = useQueryClient()
  const requestId = request?.id ?? ''
  const keyId = request?.api_key_id
  const input = useMemo(
    () => ({ scope, request_id: requestId, key_id: keyId }),
    [scope, requestId, keyId]
  )
  const queryKey = useMemo(() => ['logs/detail', sessionKey, input] as const, [sessionKey, input])
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => logsDetail(input, signal),
    enabled: Boolean(request),
    gcTime: 0
  })
  useEffect(
    () => scheduleLogContentExpiry(client, queryKey),
    [client, queryKey, query.data?.lyra_content]
  )
  return { ...query, data: withoutExpiredLyraContent(query.data, Date.now()) }
}
