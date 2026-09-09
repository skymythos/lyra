import { useEffect, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'

import {
  Badge,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import * as apis from '@/api/endpoints/console'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { BillingExportSection } from '@/features/console/components/BillingExportSection'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import { TablePager } from '@/features/console/components/TablePager'
import { Toast } from '@/features/console/components/Toast'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset
} from '@/features/console/components/dateTimeRange'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import { DataTableViewport } from '@/components/table/DataTable'
import { dataTableClassName } from '@/components/table/dataTableStyles'
import { useI18n } from '@/i18n/I18nProvider'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { formatBillingRecordUsd } from './billingRecordAmount'
import {
  BILLING_RECORD_PAGE_SIZES,
  billingRecordsQueryInput,
  clampBillingRecordsPage,
  resetBillingRecordsPageSize
} from './billingRecordsPagination'

const mono: React.CSSProperties = { fontVariantNumeric: 'tabular-nums' }

export default function BillingView() {
  const { copy } = useI18n()
  const { workspace, permissions } = useWorkspace()
  const [recordsPage, setRecordsPage] = useState(1)
  const [recordsPageSize, setRecordsPageSize] = useState(20)
  const [recordsTimeRange, setRecordsTimeRange] = useState(() => resolveDateTimeRangePreset('7d'))
  const [toast, setToast] = useState({ message: '', visible: false })
  const recordsQuery = useQuery({
    queryKey: [
      'billing/records',
      workspace.id,
      permissions.role,
      recordsTimeRange.preset,
      recordsTimeRange.from,
      recordsTimeRange.to,
      recordsPage,
      recordsPageSize
    ],
    queryFn: () =>
      apis.billingRecords(
        billingRecordsQueryInput(
          workspace.id,
          { page: recordsPage, pageSize: recordsPageSize },
          resolveDateTimeRangeForRequest(recordsTimeRange)
        )
      ),
    enabled: Boolean(workspace.id) && permissions.canViewBilling
  })
  const records = useMemo(() => recordsQuery.data?.items ?? [], [recordsQuery.data])
  const recordsTotal = recordsQuery.data?.total ?? 0

  useEffect(() => setRecordsPage(1), [workspace.id, workspace.timeZone])
  useEffect(() => {
    if (!recordsQuery.data) return
    const nextPage = clampBillingRecordsPage(recordsPage, recordsPageSize, recordsTotal)
    if (nextPage !== recordsPage) setRecordsPage(nextPage)
  }, [recordsPage, recordsQuery.data, recordsPageSize, recordsTotal])

  return (
    <>
      <ConsolePageHeader title={copy('消费与金额记录', 'Usage and cost records')} />
      <ConsoleSection>
        <div className="workspace-canvas">
          <div className="workspace-canvas__section">
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                flexWrap: 'wrap',
                gap: 12
              }}>
              <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
                <Text size={300} weight="semibold">
                  {copy('消费与金额记录', 'Usage and cost records')}
                </Text>
                <DataFreshnessInfo kind="billingSnapshot" />
              </div>
              <DateTimeRangePicker
                value={recordsTimeRange}
                onChange={value => {
                  setRecordsTimeRange(value)
                  setRecordsPage(1)
                }}
              />
            </div>
            <Text
              size={200}
              style={{ color: 'var(--colorNeutralForeground3)', marginTop: 4, lineHeight: 1.5 }}>
              {copy(
                '记录展示已结算的调用消费和金额调整。管理员额度规则将在领域契约确认后提供。',
                'Records show settled usage charges and monetary adjustments. Administrator quota rules will be available after the domain contract is confirmed.'
              )}
            </Text>
            <DataTableViewport>
              <Table size="small" className={dataTableClassName()} style={{ minWidth: 760 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell>{copy('时间', 'Time')}</TableHeaderCell>
                    <TableHeaderCell>{copy('类型', 'Type')}</TableHeaderCell>
                    <TableHeaderCell>{copy('金额', 'Amount')}</TableHeaderCell>
                    <TableHeaderCell>
                      {copy('结算后记录值', 'Recorded value after settlement')}
                    </TableHeaderCell>
                    <TableHeaderCell>{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell>{copy('备注', 'Note')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {recordsQuery.isLoading && recordsQuery.data == null ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        <ConsoleTableSkeleton
                          columns={6}
                          label={copy('正在加载消费记录', 'Loading usage and cost records')}
                          rows={5}
                        />
                      </TableCell>
                    </TableRow>
                  ) : recordsQuery.isError ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        {recordsQuery.error instanceof Error
                          ? recordsQuery.error.message
                          : copy('消费记录加载失败。', 'Failed to load usage and cost records.')}
                      </TableCell>
                    </TableRow>
                  ) : records.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        {copy('暂无消费与金额记录', 'No usage or cost records yet')}
                      </TableCell>
                    </TableRow>
                  ) : (
                    records.map(record => (
                      <TableRow key={record.id}>
                        <TableCell style={mono}>{formatBrowserDateTime(record.time)}</TableCell>
                        <TableCell>
                          {record.type === 'usage'
                            ? copy('调用消费', 'Usage')
                            : copy('金额调整', 'Monetary adjustment')}
                        </TableCell>
                        <TableCell style={mono}>
                          {formatBillingRecordUsd(record.amount_usd)}
                        </TableCell>
                        <TableCell style={mono}>
                          {record.balance_after_usd == null
                            ? '—'
                            : formatBillingRecordUsd(record.balance_after_usd)}
                        </TableCell>
                        <TableCell>
                          <Badge appearance="tint" color="success">
                            {record.status === 'posted'
                              ? copy('已入账', 'Posted')
                              : record.status === 'settled'
                                ? copy('已结算', 'Settled')
                                : record.status === 'generated'
                                  ? copy('已生成', 'Generated')
                                  : copy('失败', 'Failed')}
                          </Badge>
                        </TableCell>
                        <TableCell>{record.note}</TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </DataTableViewport>
            <TablePager
              page={recordsPage}
              pageSize={recordsPageSize}
              total={recordsTotal}
              onPage={setRecordsPage}
              pageSizeOptions={BILLING_RECORD_PAGE_SIZES}
              onPageSize={next => {
                const pagination = resetBillingRecordsPageSize(next)
                setRecordsPage(pagination.page)
                setRecordsPageSize(pagination.pageSize)
              }}
              onRefresh={() => void recordsQuery.refetch()}
              isRefreshing={recordsQuery.isFetching}
              unitLabel={{ zh: '笔', en: 'records' }}
            />
          </div>
          <BillingExportSection
            canViewBilling={permissions.canViewBilling}
            workspaceId={workspace.id}
            workspaceTimeZone={workspace.timeZone}
            onNotify={message => setToast({ message, visible: true })}
          />
        </div>
      </ConsoleSection>
      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
    </>
  )
}
