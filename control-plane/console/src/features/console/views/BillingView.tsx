import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'

import { Table } from 'tdesign-react'
import { Button } from '@/components/ui/button'
import { Text } from '@/components/ui/display'
import type { BillingUsageRecord } from '@/api/types'
import * as apis from '@/api/endpoints/console'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset,
  type DateTimeRangeValue
} from '@/features/console/components/dateTimeRange'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { TablePager } from '@/features/console/components/TablePager'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useConsoleState } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { DataTableViewport } from '@/components/table/DataTable'
import { formatUsdExact } from '@/lib/formatCurrency'

type Period = 'day' | 'month'

function calendarDate(iso: string, timeZone: string): string {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit'
  }).formatToParts(new Date(iso))
  const value = (name: string) => parts.find(part => part.type === name)?.value ?? ''
  return `${value('year')}-${value('month')}-${value('day')}`
}

export default function BillingView() {
  const { copy } = useI18n()
  const { platform, permissions, ready, sessionKey } = useConsoleState()
  const [period, setPeriod] = useState<Period>('month')
  const [timeRange, setTimeRange] = useState<DateTimeRangeValue>(() =>
    resolveDateTimeRangePreset('7d')
  )
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const query = useQuery({
    queryKey: [
      'billing/records',
      sessionKey,
      period,
      timeRange.preset,
      timeRange.from,
      timeRange.to,
      page,
      pageSize
    ],
    queryFn: () => {
      const requestRange = resolveDateTimeRangeForRequest(timeRange)
      return apis.billingRecords({
        period,
        from: calendarDate(requestRange.from, platform.timeZone),
        to: calendarDate(requestRange.to, platform.timeZone),
        page,
        page_size: pageSize
      })
    },
    enabled: ready && permissions.canViewBilling
  })
  const rows = useMemo(() => query.data?.items ?? [], [query.data])

  return (
    <>
      <ConsolePageHeader title={copy('消费账单', 'Usage billing')} />
      <ConsoleSection>
        <div className="workspace-canvas">
          <div className="flex min-h-0 flex-col gap-6">
            <ConsolePanel>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-2">
                  <Text weight="semibold">
                    {copy('按平台时区聚合', 'Grouped in the platform time zone')}
                  </Text>
                  <Text size={200}>{platform.timeZone}</Text>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <DateTimeRangePicker
                    value={timeRange}
                    onChange={value => {
                      setTimeRange(value)
                      setPage(1)
                    }}
                  />
                  <Button
                    appearance={period === 'day' ? 'primary' : 'secondary'}
                    onClick={() => {
                      setPeriod('day')
                      setPage(1)
                    }}>
                    {copy('按日', 'Daily')}
                  </Button>
                  <Button
                    appearance={period === 'month' ? 'primary' : 'secondary'}
                    onClick={() => {
                      setPeriod('month')
                      setPage(1)
                    }}>
                    {copy('按月', 'Monthly')}
                  </Button>
                </div>
              </div>
            </ConsolePanel>
            <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
              <DataTableViewport>
                <Table<BillingUsageRecord & { tableKey: string }>
                  rowKey="tableKey"
                  tableLayout="fixed"
                  size="small"
                  style={{ minWidth: 760 }}
                  data={
                    query.isLoading || query.isError
                      ? []
                      : rows.map(record => ({
                          ...record,
                          tableKey: `${record.period_start}-${record.period_end}`
                        }))
                  }
                  columns={[
                    {
                      colKey: 'period_start',
                      title: copy('周期', 'Period'),
                      width: '28%',
                      cell: ({ row }) => `${row.period_start} — ${row.period_end}`
                    },
                    {
                      colKey: 'requests',
                      title: copy('请求数', 'Requests'),
                      width: '16%',
                      cell: ({ row }) => row.requests.toLocaleString()
                    },
                    {
                      colKey: 'input_tokens',
                      title: copy('输入 Token', 'Input tokens'),
                      width: '20%',
                      cell: ({ row }) => row.input_tokens.toLocaleString()
                    },
                    {
                      colKey: 'output_tokens',
                      title: copy('输出 Token', 'Output tokens'),
                      width: '20%',
                      cell: ({ row }) => row.output_tokens.toLocaleString()
                    },
                    {
                      colKey: 'amount_usd',
                      title: copy('消费金额', 'Amount'),
                      width: '16%',
                      cell: ({ row }) => formatUsdExact(row.amount_usd)
                    }
                  ]}
                  empty={
                    query.isLoading ? (
                      <ConsoleTableSkeleton
                        columns={5}
                        label={copy('正在加载账单', 'Loading billing')}
                        rows={5}
                      />
                    ) : query.isError ? (
                      query.error instanceof Error ? (
                        query.error.message
                      ) : (
                        copy('账单加载失败。', 'Could not load billing.')
                      )
                    ) : (
                      copy('暂无消费记录。', 'No usage records.')
                    )
                  }
                />
              </DataTableViewport>
              <TablePager
                page={page}
                pageSize={pageSize}
                total={query.data?.total ?? 0}
                onPage={setPage}
                onPageSize={value => {
                  setPageSize(value)
                  setPage(1)
                }}
                onRefresh={() => void query.refetch()}
                isRefreshing={query.isFetching}
                unitLabel={{ zh: '条', en: 'periods' }}
              />
            </ConsolePanel>
          </div>
        </div>
      </ConsoleSection>
    </>
  )
}
