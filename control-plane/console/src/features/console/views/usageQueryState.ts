import type { UsageRange } from '@/api/types'

export function usageSplitQuery(input: {
  range: UsageRange
  from?: string
  to?: string
  group: 'member' | 'key' | 'model'
  query: string
  page: number
  pageSize: number
}) {
  return {
    range: input.range,
    ...(input.from ? { from: input.from } : {}),
    ...(input.to ? { to: input.to } : {}),
    group_by: input.group,
    q: input.query.trim() || undefined,
    page: input.page,
    page_size: input.pageSize
  }
}
