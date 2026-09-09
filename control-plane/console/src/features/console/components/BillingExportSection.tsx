import { Badge, Card, MessageBar, MessageBarBody, Spinner, Table, TableBody, TableCell, TableHeader, TableHeaderCell, TableRow, Text } from '@/components/ui/display'
import { Tab, TabList } from '@/components/ui/tabs'
import { Button } from '@/components/ui/button'
import { Dialog, DialogActions, DialogBody, DialogContent, DialogSurface, DialogTitle } from '@/components/ui/dialog'
import { Menu, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  CalendarRange,
  Download,
  FileSpreadsheet,
  MoreHorizontal,
  Plus,
  RefreshCw,
  RotateCcw,
  Trash2
} from 'lucide-react'
import { useEffect, useMemo, useState, type FormEvent } from 'react'

import * as apis from '@/api/endpoints/console'
import { platformApiUrl } from '@/api/client'
import type { BillingExportJob, BillingExportPeriodType, BillingExportStatus } from '@/api/types'
import { DataTableViewport } from '@/components/table/DataTable'
import { dataTableClassName } from '@/components/table/dataTableStyles'
import { TablePager } from '@/features/console/components/TablePager'
import {
  billingExportRowActions,
  snapshotBillingExportDeleteTarget,
  type BillingExportDeleteTarget
} from '@/features/console/components/billingExportActions'
import { useI18n } from '@/i18n/I18nProvider'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { normalizeIanaTimeZone } from '@/lib/timeZone'
import {
  buildBillingExportPeriodPreview,
  currentBillingExportPeriod
} from '@/features/console/views/billingExportPeriod'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace
}

const billingExportActionColumnStyle: React.CSSProperties = {
  width: 270,
  minWidth: 270
}

const nonShrinkingActionButtonStyle: React.CSSProperties = {
  flexShrink: 0
}

function formatFileSize(sizeBytes: number | null): string {
  if (sizeBytes == null || sizeBytes < 0) return '—'
  if (sizeBytes < 1024) return `${sizeBytes} B`
  const units = ['KB', 'MB', 'GB']
  let size = sizeBytes / 1024
  let unit = units[0]
  for (let index = 1; index < units.length && size >= 1024; index += 1) {
    size /= 1024
    unit = units[index]
  }
  return `${size.toFixed(size >= 10 ? 1 : 2)} ${unit}`
}

function formatDateTime(value: string | null): string {
  if (!value) return '—'
  const date = new Date(value)
  if (!Number.isFinite(date.getTime())) return value
  return new Intl.DateTimeFormat(undefined, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit'
  }).format(date)
}

function statusBadge(status: BillingExportStatus, copy: (zh: string, en: string) => string) {
  const config = {
    queued: { color: 'informative' as const, label: copy('排队中', 'Queued') },
    running: { color: 'brand' as const, label: copy('生成中', 'Running') },
    ready: { color: 'success' as const, label: copy('可下载', 'Ready') },
    failed: { color: 'danger' as const, label: copy('失败', 'Failed') }
  }[status]
  return (
    <Badge appearance="tint" color={config.color}>
      {config.label}
    </Badge>
  )
}

function periodLabel(
  job: Pick<BillingExportJob, 'period_type' | 'period'>,
  copy: (zh: string, en: string) => string
) {
  const type = {
    day: copy('按日', 'Day'),
    month: copy('按月', 'Month'),
    year: copy('按年', 'Year')
  }[job.period_type]
  return `${type} · ${job.period}`
}

export function BillingExportSection({
  workspaceId,
  workspaceTimeZone,
  canViewBilling,
  onNotify
}: {
  workspaceId: string
  workspaceTimeZone: string
  canViewBilling: boolean
  onNotify: (message: string) => void
}) {
  const { copy } = useI18n()
  const queryClient = useQueryClient()
  const timeZone = normalizeIanaTimeZone(workspaceTimeZone)
  const [dialogOpen, setDialogOpen] = useState(false)
  const [periodType, setPeriodType] = useState<BillingExportPeriodType>('month')
  const [period, setPeriod] = useState(() => currentBillingExportPeriod('month', timeZone))
  const [formError, setFormError] = useState<string | null>(null)
  const [downloadingId, setDownloadingId] = useState<string | null>(null)
  const [deletingTarget, setDeletingTarget] = useState<BillingExportDeleteTarget | null>(null)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)

  useEffect(() => {
    setPage(1)
    setPeriod(currentBillingExportPeriod(periodType, timeZone))
    setDeletingTarget(null)
    setDeleteError(null)
  }, [periodType, timeZone, workspaceId])

  const listQuery = useQuery({
    queryKey: ['billing/export/list', workspaceId, page, pageSize],
    queryFn: () =>
      apis.billingExportList({
        workspace_id: workspaceId,
        page,
        page_size: pageSize
      }),
    enabled: canViewBilling && Boolean(workspaceId),
    refetchInterval: query =>
      query.state.data?.items.some(job => job.status === 'queued' || job.status === 'running')
        ? 5_000
        : false
  })

  useEffect(() => {
    if (listQuery.data?.total == null) return
    const lastPage = Math.max(1, Math.ceil(listQuery.data.total / pageSize))
    if (page > lastPage) setPage(lastPage)
  }, [listQuery.data?.total, page, pageSize])

  const createMutation = useMutation({
    mutationFn: apis.billingExportCreate,
    onSuccess: async () => {
      setPage(1)
      await queryClient.invalidateQueries({ queryKey: ['billing/export/list', workspaceId] })
    }
  })

  const retryMutation = useMutation({
    mutationFn: apis.billingExportRetry,
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['billing/export/list', workspaceId] })
    }
  })

  const deleteMutation = useMutation({
    mutationFn: apis.billingExportDelete,
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ['billing/export/list', workspaceId] })
    }
  })

  const preview = useMemo(() => {
    try {
      return buildBillingExportPeriodPreview(periodType, period, timeZone)
    } catch {
      return null
    }
  }, [period, periodType, timeZone])

  function selectPeriodType(next: BillingExportPeriodType) {
    setPeriodType(next)
    setPeriod(currentBillingExportPeriod(next, timeZone))
    setFormError(null)
  }

  function closeDialog() {
    if (createMutation.isPending) return
    setDialogOpen(false)
    setFormError(null)
  }

  async function submitExport(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    try {
      buildBillingExportPeriodPreview(periodType, period, timeZone)
    } catch {
      setFormError(
        copy(
          '请选择有效且不晚于当前时间的周期。',
          'Choose a valid period that is not in the future.'
        )
      )
      return
    }

    setFormError(null)
    try {
      await createMutation.mutateAsync({
        workspace_id: workspaceId,
        period_type: periodType,
        period
      })
      setDialogOpen(false)
      onNotify(copy('账单导出任务已提交。', 'Billing export queued.'))
    } catch (error) {
      setFormError(error instanceof Error ? error.message : String(error))
    }
  }

  async function download(job: BillingExportJob) {
    const downloadWindow = window.open('about:blank', '_blank')
    if (downloadWindow) downloadWindow.opener = null
    setDownloadingId(job.id)
    try {
      const result = await apis.billingExportDownloadUrl({
        workspace_id: workspaceId,
        export_id: job.id
      })
      const downloadUrl = platformApiUrl(result.url)
      if (downloadWindow && !downloadWindow.closed) downloadWindow.location.replace(downloadUrl)
      else window.location.assign(downloadUrl)
      onNotify(
        copy(
          `已创建短时下载链接，有效至 ${formatDateTime(result.expires_at)}。`,
          `Temporary download link created, valid until ${formatDateTime(result.expires_at)}.`
        )
      )
    } catch (error) {
      downloadWindow?.close()
      onNotify(
        copy(
          `获取下载链接失败：${error instanceof Error ? error.message : String(error)}`,
          `Could not get download link: ${error instanceof Error ? error.message : String(error)}`
        )
      )
    } finally {
      setDownloadingId(null)
    }
  }

  async function retry(job: BillingExportJob) {
    try {
      await retryMutation.mutateAsync({ workspace_id: workspaceId, export_id: job.id })
      onNotify(copy('账单导出任务已重新排队。', 'The billing export job was requeued.'))
    } catch (error) {
      onNotify(
        copy(
          `重试失败：${error instanceof Error ? error.message : String(error)}`,
          `Retry failed: ${error instanceof Error ? error.message : String(error)}`
        )
      )
    }
  }

  function closeDeleteDialog() {
    if (deleteMutation.isPending) return
    setDeletingTarget(null)
    setDeleteError(null)
  }

  async function confirmDelete() {
    if (!deletingTarget) return
    setDeleteError(null)
    try {
      await deleteMutation.mutateAsync({ workspace_id: workspaceId, export_id: deletingTarget.id })
      setDeletingTarget(null)
      onNotify(copy('账单导出任务已删除。', 'Billing export job deleted.'))
    } catch (error) {
      setDeleteError(error instanceof Error ? error.message : String(error))
    }
  }

  if (!canViewBilling) return null

  const jobs = listQuery.data?.items ?? []
  const currentMax = currentBillingExportPeriod(periodType, timeZone)

  return (
    <>
      <ConsolePanel>
        <div
          style={{
            display: 'flex',
            alignItems: 'flex-start',
            justifyContent: 'space-between',
            flexWrap: 'wrap',
            gap: 12
          }}>
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10, minWidth: 0 }}>
            <FileSpreadsheet
              aria-hidden="true"
              className="h-4 w-4"
              style={{ color: tokens.colorBrandForeground1, marginTop: 3, flexShrink: 0 }}
            />
            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <Text size={300} weight="semibold">
                {copy('账单导出', 'Billing exports')}
              </Text>
              <Text size={200} style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
                {copy(
                  '按日、月或年导出 XLSX 账单；下载链接会在短时间后失效。',
                  'Export daily, monthly or yearly billing as XLSX. Download links expire after a short time.'
                )}
              </Text>
            </div>
          </div>
          <Button
            appearance="primary"
            icon={<Plus className="h-4 w-4" />}
            onClick={() => setDialogOpen(true)}>
            {copy('创建导出', 'Create export')}
          </Button>
        </div>

        <div style={{ marginTop: 16 }}>
          {listQuery.isLoading && listQuery.data == null ? (
            <div style={{ paddingTop: 8 }}>
              <ConsoleTableSkeleton
                columns={4}
                label={copy('正在加载导出任务', 'Loading export jobs')}
                rows={3}
              />
            </div>
          ) : listQuery.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy('账单导出任务加载失败。', 'Could not load billing export jobs.')}{' '}
                {listQuery.error instanceof Error
                  ? listQuery.error.message
                  : String(listQuery.error)}
              </MessageBarBody>
              <Button
                appearance="transparent"
                size="small"
                icon={<RefreshCw className="h-4 w-4" />}
                onClick={() => void listQuery.refetch()}>
                {copy('重试', 'Retry')}
              </Button>
            </MessageBar>
          ) : jobs.length === 0 ? (
            <div
              style={{
                display: 'flex',
                flexDirection: 'column',
                alignItems: 'center',
                justifyContent: 'center',
                textAlign: 'center',
                minHeight: 140,
                gap: 8,
                border: `1px dashed ${tokens.colorNeutralStroke2}`,
                borderRadius: tokens.borderRadiusMedium,
                backgroundColor: tokens.colorNeutralBackground2
              }}>
              <CalendarRange
                aria-hidden="true"
                className="h-5 w-5"
                style={{ color: tokens.colorNeutralForeground3 }}
              />
              <Text size={300} weight="medium">
                {copy('暂无账单导出任务', 'No billing exports yet')}
              </Text>
              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '可按日、月或年创建第一份账单。',
                  'Create your first daily, monthly, or yearly bill.'
                )}
              </Text>
            </div>
          ) : (
            <>
              <DataTableViewport>
                <Table size="small" className={dataTableClassName()} style={{ minWidth: 1170 }}>
                  <TableHeader>
                    <TableRow>
                      <TableHeaderCell>{copy('导出周期', 'Period')}</TableHeaderCell>
                      <TableHeaderCell>{copy('创建时间', 'Requested')}</TableHeaderCell>
                      <TableHeaderCell>{copy('数据截止', 'Data as of')}</TableHeaderCell>
                      <TableHeaderCell>{copy('状态', 'Status')}</TableHeaderCell>
                      <TableHeaderCell>{copy('调用数', 'Requests')}</TableHeaderCell>
                      <TableHeaderCell>{copy('文件', 'File')}</TableHeaderCell>
                      <TableHeaderCell>{copy('大小', 'Size')}</TableHeaderCell>
                      <TableHeaderCell style={billingExportActionColumnStyle}>
                        {copy('操作', 'Action')}
                      </TableHeaderCell>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {jobs.map(job => {
                      const actions = billingExportRowActions(job.status)
                      const isRetrying =
                        retryMutation.isPending && retryMutation.variables?.export_id === job.id
                      return (
                        <TableRow key={job.id}>
                          <TableCell style={mono}>{periodLabel(job, copy)}</TableCell>
                          <TableCell style={mono}>{formatDateTime(job.requested_at)}</TableCell>
                          <TableCell style={mono}>{formatDateTime(job.data_as_of)}</TableCell>
                          <TableCell title={job.error_reason ?? undefined}>
                            <span
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: 6,
                                minWidth: 0,
                                whiteSpace: 'nowrap'
                              }}>
                              {statusBadge(job.status, copy)}
                              {job.status === 'failed' && job.error_reason ? (
                                <Text
                                  size={100}
                                  style={{
                                    color: tokens.colorStatusDangerForeground1,
                                    minWidth: 0,
                                    maxWidth: 180,
                                    overflow: 'hidden',
                                    textOverflow: 'ellipsis',
                                    whiteSpace: 'nowrap'
                                  }}>
                                  {job.error_reason}
                                </Text>
                              ) : null}
                            </span>
                          </TableCell>
                          <TableCell style={mono}>
                            {job.request_count == null ? '—' : job.request_count.toLocaleString()}
                          </TableCell>
                          <TableCell title={job.file_name ?? undefined}>
                            {job.file_name ?? '—'}
                          </TableCell>
                          <TableCell style={mono}>{formatFileSize(job.size_bytes)}</TableCell>
                          <TableCell style={billingExportActionColumnStyle}>
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: 8,
                                whiteSpace: 'nowrap'
                              }}>
                              {actions.primary === 'download' ? (
                                <Button
                                  appearance="outline"
                                  size="small"
                                  style={nonShrinkingActionButtonStyle}
                                  disabled={downloadingId === job.id}
                                  icon={
                                    downloadingId === job.id ? (
                                      <Spinner size="tiny" />
                                    ) : (
                                      <Download className="h-4 w-4" />
                                    )
                                  }
                                  onClick={() => void download(job)}>
                                  {copy('下载', 'Download')}
                                </Button>
                              ) : actions.primary === 'retry' ? (
                                <Button
                                  appearance="outline"
                                  size="small"
                                  style={nonShrinkingActionButtonStyle}
                                  disabled={retryMutation.isPending}
                                  icon={
                                    isRetrying ? (
                                      <Spinner size="tiny" />
                                    ) : (
                                      <RotateCcw className="h-4 w-4" />
                                    )
                                  }
                                  onClick={() => void retry(job)}>
                                  {isRetrying ? copy('重试中', 'Retrying') : copy('重试', 'Retry')}
                                </Button>
                              ) : null}
                              {actions.canDelete ? (
                                <Menu positioning={{ align: 'end', position: 'below' }}>
                                  <MenuTrigger disableButtonEnhancement>
                                    <Button
                                      appearance="outline"
                                      aria-label={copy(
                                        `${periodLabel(job, copy)}的更多操作`,
                                        `More actions for ${periodLabel(job, copy)}`
                                      )}
                                      size="small"
                                      style={nonShrinkingActionButtonStyle}
                                      icon={<MoreHorizontal className="h-4 w-4" />}>
                                      {copy('更多', 'More')}
                                    </Button>
                                  </MenuTrigger>
                                  <MenuPopover>
                                    <MenuList>
                                      <MenuItem
                                        icon={<Trash2 className="h-4 w-4" />}
                                        style={{ color: tokens.colorPaletteRedForeground1 }}
                                        onClick={() => {
                                          setDeleteError(null)
                                          setDeletingTarget(snapshotBillingExportDeleteTarget(job))
                                        }}>
                                        {copy('删除', 'Delete')}
                                      </MenuItem>
                                    </MenuList>
                                  </MenuPopover>
                                </Menu>
                              ) : actions.primary === null ? (
                                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                                  —
                                </Text>
                              ) : null}
                            </div>
                          </TableCell>
                        </TableRow>
                      )
                    })}
                  </TableBody>
                </Table>
              </DataTableViewport>
            </>
          )}
          <TablePager
            page={page}
            pageSize={pageSize}
            total={listQuery.data?.total ?? 0}
            unitLabel={{ zh: '个任务', en: 'jobs' }}
            onPage={setPage}
            onPageSize={setPageSize}
            onRefresh={() => void listQuery.refetch()}
            isRefreshing={listQuery.isFetching}
          />
        </div>
      </ConsolePanel>

      <Dialog
        open={dialogOpen}
        onOpenChange={(_, data) => {
          if (!data.open) closeDialog()
        }}>
        <DialogSurface style={{ maxWidth: 560 }}>
          <DialogBody>
            <DialogTitle>{copy('创建账单导出', 'Create billing export')}</DialogTitle>
            <DialogContent>
              <form
                id="billing-export-form"
                style={{ display: 'flex', flexDirection: 'column', gap: 18 }}
                onSubmit={submitExport}>
                <Field label={copy('时间粒度', 'Period type')}>
                  <TabList
                    appearance="subtle"
                    selectedValue={periodType}
                    onTabSelect={(_, data) =>
                      selectPeriodType(data.value as BillingExportPeriodType)
                    }>
                    <Tab value="day">{copy('按日', 'Day')}</Tab>
                    <Tab value="month">{copy('按月', 'Month')}</Tab>
                    <Tab value="year">{copy('按年', 'Year')}</Tab>
                  </TabList>
                </Field>

                <Field
                  required
                  label={
                    periodType === 'day'
                      ? copy('日期', 'Date')
                      : periodType === 'month'
                        ? copy('月份', 'Month')
                        : copy('年份', 'Year')
                  }>
                  <Input
                    required
                    aria-label={copy('账单导出周期', 'Billing export period')}
                    type={
                      periodType === 'day' ? 'date' : periodType === 'month' ? 'month' : 'number'
                    }
                    max={currentMax}
                    step={periodType === 'year' ? 1 : undefined}
                    style={mono}
                    value={period}
                    onChange={(_, data) => {
                      setPeriod(data.value)
                      setFormError(null)
                    }}
                  />
                </Field>

                <Card style={{ backgroundColor: tokens.colorNeutralBackground2 }}>
                  <Text size={200} weight="semibold">
                    {copy('导出范围预览', 'Export range preview')}
                  </Text>
                  <div style={{ display: 'grid', gap: 6, marginTop: 8 }}>
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'baseline',
                        gap: 16
                      }}>
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('Workspace 默认时区', 'Workspace default time zone')}
                      </Text>
                      <Text size={200} style={mono}>
                        {timeZone}
                      </Text>
                    </div>
                    <div
                      style={{
                        display: 'flex',
                        justifyContent: 'space-between',
                        alignItems: 'baseline',
                        gap: 16
                      }}>
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('周期', 'Period')}
                      </Text>
                      <Text size={200} style={mono}>
                        {period || '—'}
                      </Text>
                    </div>
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('账单时间范围（UTC）', 'Billing range (UTC)')}
                      </Text>
                      <Text size={200} style={{ ...mono, overflowWrap: 'anywhere' }}>
                        {preview ? `${preview.rangeStartUtc} → ${preview.rangeEndUtc}` : '—'}
                      </Text>
                    </div>
                  </div>
                </Card>

                <Text size={200} style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
                  {copy(
                    '导出仅包含数据截止时间前已结算的调用；下载链接会在短时间后失效。',
                    'Exports include only calls settled before the data cutoff. Download links expire after a short time.'
                  )}
                </Text>

                {formError ? (
                  <MessageBar intent="error">
                    <MessageBarBody>{formError}</MessageBarBody>
                  </MessageBar>
                ) : null}
              </form>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={createMutation.isPending}
                onClick={closeDialog}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                type="submit"
                form="billing-export-form"
                disabled={!preview || createMutation.isPending}
                icon={createMutation.isPending ? <Spinner size="tiny" /> : undefined}>
                {createMutation.isPending
                  ? copy('正在提交', 'Submitting')
                  : copy('创建任务', 'Create job')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      <Dialog
        open={deletingTarget !== null}
        onOpenChange={(_, data) => {
          if (!data.open) closeDeleteDialog()
        }}>
        <DialogSurface style={{ maxWidth: 460 }}>
          <DialogBody>
            <DialogTitle>{copy('删除账单导出任务', 'Delete billing export job')}</DialogTitle>
            <DialogContent>
              <Text as="p" size={300} style={{ margin: 0 }}>
                {copy(
                  `确定删除「${deletingTarget ? periodLabel(deletingTarget, copy) : ''}」吗？任务记录和已生成的文件将被移除，此操作不可恢复。`,
                  `Delete “${deletingTarget ? periodLabel(deletingTarget, copy) : ''}”? The job record and any generated file will be removed. This cannot be undone.`
                )}
              </Text>
              {deletingTarget ? (
                <Text
                  as="p"
                  size={200}
                  style={{ margin: '8px 0 0', color: tokens.colorNeutralForeground3 }}>
                  {copy('任务', 'Job')} · …{deletingTarget.id.slice(-8)} ·{' '}
                  {formatDateTime(deletingTarget.requested_at)}
                </Text>
              ) : null}
              {deleteError ? (
                <Text
                  as="p"
                  role="alert"
                  size={200}
                  style={{ margin: '12px 0 0', color: tokens.colorPaletteRedForeground1 }}>
                  {copy(`删除失败：${deleteError}`, `Delete failed: ${deleteError}`)}
                </Text>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={deleteMutation.isPending}
                onClick={closeDeleteDialog}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                disabled={deleteMutation.isPending}
                icon={
                  deleteMutation.isPending ? (
                    <Spinner size="tiny" />
                  ) : (
                    <Trash2 className="h-4 w-4" />
                  )
                }
                onClick={() => void confirmDelete()}>
                {deleteMutation.isPending ? copy('删除中…', 'Deleting…') : copy('删除', 'Delete')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>
    </>
  )
}
