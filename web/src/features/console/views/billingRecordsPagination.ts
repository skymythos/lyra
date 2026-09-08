import {
  isRemotePageSize,
  REMOTE_PAGE_SIZE_OPTIONS
} from '../components/remotePagination'

export const BILLING_RECORD_PAGE_SIZES = REMOTE_PAGE_SIZE_OPTIONS

export interface BillingRecordsPagination {
  page: number
  pageSize: number
}

export interface BillingRecordsRange {
  from: string
  to: string
}

export function billingRecordsQueryInput(
  workspaceId: string,
  pagination: BillingRecordsPagination,
  range: BillingRecordsRange
) {
  return {
    workspace_id: workspaceId,
    type: 'all' as const,
    from: range.from,
    to: range.to,
    page: Math.max(1, Math.trunc(pagination.page)),
    page_size: isRemotePageSize(pagination.pageSize) ? pagination.pageSize : 20
  }
}

export function resetBillingRecordsPageSize(pageSize: number): BillingRecordsPagination {
  return {
    page: 1,
    pageSize: isRemotePageSize(pageSize) ? pageSize : 20
  }
}

export function clampBillingRecordsPage(page: number, pageSize: number, total: number) {
  return Math.min(Math.max(1, page), Math.max(1, Math.ceil(total / pageSize)))
}
