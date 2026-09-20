import {
  ArrowClockwise20Regular,
  ChevronLeft20Regular,
  ChevronRight20Regular
} from '@/components/ui/icons'
import { Button } from '@/components/ui/button'
import { Dropdown, Option } from '@/components/ui/select'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'

import { useI18n } from '@/i18n/I18nProvider'
import { REMOTE_PAGE_SIZE_OPTIONS } from './remotePagination'

interface TablePagerProps {
  page: number
  pageSize: number
  total: number
  onPage: (next: number) => void
  pageSizeOptions?: readonly number[]
  onPageSize: (next: number) => void
  /** Optional refresh control; omit for purely local pagination. */
  onRefresh?: () => void
  isRefreshing?: boolean
  className?: string
  unitLabel?: { zh: string; en: string }
}

export function TablePager({
  page,
  pageSize,
  total,
  onPage,
  pageSizeOptions = REMOTE_PAGE_SIZE_OPTIONS,
  onPageSize,
  onRefresh,
  isRefreshing,
  className,
  unitLabel
}: TablePagerProps) {
  const { copy } = useI18n()
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const currentPage = Math.min(Math.max(page, 1), totalPages)
  const start = total === 0 ? 0 : (currentPage - 1) * pageSize + 1
  const end = Math.min(currentPage * pageSize, total)
  const unit = unitLabel ? copy(unitLabel.zh, unitLabel.en) : copy('条', 'items')

  return (
    <div
      className={className}
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        justifyContent: 'space-between',
        gap: 12,
        padding: '12px 16px',
        color: tokens.colorNeutralForeground3
      }}>
      <Text size={200} style={{ fontVariantNumeric: 'tabular-nums' }}>
        {total === 0 ? copy('无数据', 'No data') : `${start}–${end} / ${total} ${unit}`}
      </Text>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        {pageSizeOptions.length ? (
          <Dropdown
            aria-label={copy('每页条数', 'Items per page')}
            size="small"
            selectedOptions={[String(pageSize)]}
            value={copy(`${pageSize} 条/页`, `${pageSize} / page`)}
            disabled={isRefreshing}
            style={{ minWidth: 112 }}
            onOptionSelect={(_, data) => {
              const next = Number(data.optionValue)
              if (Number.isFinite(next)) {
                onPage(1)
                onPageSize(next)
              }
            }}>
            {pageSizeOptions.map(option => (
              <Option key={option} value={String(option)}>
                {copy(`${option} 条/页`, `${option} / page`)}
              </Option>
            ))}
          </Dropdown>
        ) : null}
        {onRefresh ? (
          <Button
            appearance="subtle"
            size="small"
            aria-label={copy('刷新表格', 'Refresh table')}
            icon={<ArrowClockwise20Regular />}
            disabled={isRefreshing}
            onClick={onRefresh}
          />
        ) : null}
        <Button
          appearance="subtle"
          size="small"
          aria-label={copy('上一页', 'Previous page')}
          icon={<ChevronLeft20Regular />}
          disabled={isRefreshing || currentPage <= 1}
          onClick={() => onPage(currentPage - 1)}
        />
        <Text
          size={200}
          style={{ fontVariantNumeric: 'tabular-nums', color: tokens.colorNeutralForeground2 }}>
          {currentPage} / {totalPages}
        </Text>
        <Button
          appearance="subtle"
          size="small"
          aria-label={copy('下一页', 'Next page')}
          icon={<ChevronRight20Regular />}
          disabled={isRefreshing || currentPage >= totalPages}
          onClick={() => onPage(currentPage + 1)}
        />
      </div>
    </div>
  )
}
