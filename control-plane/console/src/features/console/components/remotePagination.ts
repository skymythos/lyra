export const REMOTE_PAGE_SIZE_OPTIONS = [10, 20, 50, 100] as const

export function isRemotePageSize(value: number): boolean {
  return REMOTE_PAGE_SIZE_OPTIONS.includes(
    value as (typeof REMOTE_PAGE_SIZE_OPTIONS)[number]
  )
}
