import type { BillingExportJob, BillingExportStatus } from '@/api/types'

export type BillingExportPrimaryAction = 'download' | 'retry' | null
export type BillingExportDeleteTarget = Pick<
  BillingExportJob,
  'id' | 'period_type' | 'period' | 'requested_at'
>

export function snapshotBillingExportDeleteTarget(job: BillingExportJob): BillingExportDeleteTarget {
  return {
    id: job.id,
    period_type: job.period_type,
    period: job.period,
    requested_at: job.requested_at
  }
}

export function billingExportRowActions(status: BillingExportStatus): {
  primary: BillingExportPrimaryAction
  canDelete: boolean
} {
  return {
    primary: status === 'ready' ? 'download' : status === 'failed' ? 'retry' : null,
    canDelete: status === 'failed' || status === 'ready'
  }
}
