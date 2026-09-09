export type LogsStatusFilter = 'all' | 'ok' | 'fail'
export type LogsTimeFilter = '1h' | '1d' | '7d' | 'custom'

export type LogsFilterDraft = {
  query: string
  status: LogsStatusFilter
  memberId: string
  keyId: string
  model: string
  time: LogsTimeFilter
  from: string
  to: string
}

export type AppliedLogsFilters = {
  query: string
  status: LogsStatusFilter
  memberId?: string
  keyId?: string
  model?: string
  time: LogsTimeFilter
  from?: string
  to?: string
}

export type LogsFilterValidationError =
  'custom_range_required' | 'custom_range_invalid' | 'custom_range_order' | 'custom_range_too_long'

export type ResolveLogsFiltersResult =
  { ok: true; filters: AppliedLogsFilters } | { ok: false; error: LogsFilterValidationError }

const MAX_CUSTOM_RANGE_MS = 30 * 24 * 60 * 60 * 1000

const initialLogsRangeNow = new Date()
const initialLogsRangeFrom = new Date(
  initialLogsRangeNow.getTime() - 7 * 24 * 60 * 60 * 1000
).toISOString()
const initialLogsRangeTo = initialLogsRangeNow.toISOString()

export const initialLogsFilterDraft: LogsFilterDraft = {
  query: '',
  status: 'all',
  memberId: '',
  keyId: '',
  model: '',
  time: '7d',
  from: initialLogsRangeFrom,
  to: initialLogsRangeTo
}

export const initialAppliedLogsFilters: AppliedLogsFilters = {
  query: '',
  status: 'all',
  time: '7d',
  from: initialLogsRangeFrom,
  to: initialLogsRangeTo
}

export function resolveLogsFilters(
  draft: LogsFilterDraft,
  now = new Date()
): ResolveLogsFiltersResult {
  const base = {
    query: draft.query.trim(),
    status: draft.status,
    ...(draft.memberId.trim() ? { memberId: draft.memberId.trim() } : {}),
    ...(draft.keyId.trim() ? { keyId: draft.keyId.trim() } : {}),
    ...(draft.model.trim() ? { model: draft.model.trim() } : {}),
    time: draft.time
  }

  if (!draft.from || !draft.to) {
    if (draft.time === 'custom') return { ok: false, error: 'custom_range_required' }

    const duration =
      draft.time === '1h'
        ? 60 * 60 * 1000
        : draft.time === '1d'
          ? 24 * 60 * 60 * 1000
          : 7 * 24 * 60 * 60 * 1000
    return {
      ok: true,
      filters: {
        ...base,
        from: new Date(now.getTime() - duration).toISOString(),
        to: now.toISOString()
      }
    }
  }

  const from = new Date(draft.from)
  const to = new Date(draft.to)
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) {
    return { ok: false, error: 'custom_range_invalid' }
  }
  if (to.getTime() <= from.getTime()) {
    return { ok: false, error: 'custom_range_order' }
  }
  if (to.getTime() - from.getTime() > MAX_CUSTOM_RANGE_MS) {
    return { ok: false, error: 'custom_range_too_long' }
  }

  return {
    ok: true,
    filters: {
      ...base,
      from: from.toISOString(),
      to: to.toISOString()
    }
  }
}

export function logsFilterScope(filters: AppliedLogsFilters, revision: number): string {
  return [
    filters.query,
    filters.status,
    filters.time,
    filters.memberId ?? '',
    filters.keyId ?? '',
    filters.model ?? '',
    filters.from ?? '',
    filters.to ?? '',
    revision
  ].join(':')
}

export function logsListQueryInput(
  workspaceId: string,
  filters: AppliedLogsFilters,
  page: number,
  pageSize: number,
  now = new Date()
) {
  const range =
    filters.time === 'custom'
      ? { from: filters.from, to: filters.to }
      : (() => {
          const duration =
            filters.time === '1h'
              ? 60 * 60 * 1000
              : filters.time === '1d'
                ? 24 * 60 * 60 * 1000
                : 7 * 24 * 60 * 60 * 1000
          return {
            from: new Date(now.getTime() - duration).toISOString(),
            to: now.toISOString()
          }
        })()
  return {
    workspace_id: workspaceId,
    q: filters.query || undefined,
    status: filters.status,
    time: 'custom' as const,
    from: range.from,
    to: range.to,
    ...(filters.memberId ? { member_id: filters.memberId } : {}),
    ...(filters.keyId ? { key_id: filters.keyId } : {}),
    ...(filters.model ? { model: filters.model } : {}),
    page,
    page_size: pageSize
  }
}
