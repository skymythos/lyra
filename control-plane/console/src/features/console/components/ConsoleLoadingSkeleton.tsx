import { ConsolePanel } from './ConsolePanel'
import { SkeletonBlock, SkeletonCard, SkeletonLine } from '@/components/common/PageSkeleton'

type ConsolePageSkeletonVariant = 'overview' | 'table' | 'analytics' | 'settings' | 'list'

function TableRows({ columns = 5, rows = 6 }: { columns?: number; rows?: number }) {
  const columnStyle = { gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))` }

  return (
    <div className="overflow-hidden border-y border-ink-200" aria-hidden="true">
      <div className="grid gap-4 border-b border-ink-200 px-5 py-4" style={columnStyle}>
        {Array.from({ length: columns }, (_, index) => (
          <SkeletonLine className={index === 0 ? 'w-3/4' : 'w-2/3'} key={index} />
        ))}
      </div>
      {Array.from({ length: rows }, (_, rowIndex) => (
        <div
          className="grid gap-4 border-b border-ink-100 px-5 py-4 last:border-b-0"
          key={rowIndex}
          style={columnStyle}>
          {Array.from({ length: columns }, (_, columnIndex) => (
            <SkeletonLine
              className={
                columnIndex === 0 ? 'w-11/12' : columnIndex === columns - 1 ? 'w-1/2' : 'w-3/4'
              }
              key={columnIndex}
            />
          ))}
        </div>
      ))}
    </div>
  )
}

export function ConsoleTableSkeleton({
  columns = 5,
  label,
  rows = 6
}: {
  columns?: number
  label: string
  rows?: number
}) {
  return (
    <div aria-busy="true" aria-label={label} className="flex flex-col gap-4">
      <SkeletonBlock className="h-10 w-full max-w-xl" />
      <TableRows columns={columns} rows={rows} />
    </div>
  )
}

export function ConsoleDrawerSkeleton({ label }: { label: string }) {
  return (
    <div aria-busy="true" aria-label={label} className="flex flex-col gap-5 py-2">
      <SkeletonCard className="space-y-4">
        <SkeletonLine className="w-1/3" />
        <SkeletonBlock className="h-10 w-full" />
        <SkeletonLine className="w-2/3" />
      </SkeletonCard>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        {[0, 1, 2].map(item => (
          <SkeletonCard className="space-y-3" key={item}>
            <SkeletonLine className="w-1/2" />
            <SkeletonBlock className="h-8 w-3/4" />
          </SkeletonCard>
        ))}
      </div>
      <SkeletonCard className="space-y-4">
        <SkeletonLine className="w-1/4" />
        <SkeletonBlock className="h-52 w-full" />
      </SkeletonCard>
    </div>
  )
}

export function ConsolePageSkeleton({
  label,
  variant
}: {
  label: string
  variant: ConsolePageSkeletonVariant
}) {
  if (variant === 'table') return <ConsoleTableSkeleton columns={5} label={label} />

  if (variant === 'settings') {
    return (
      <div aria-busy="true" aria-label={label} className="flex max-w-5xl flex-col gap-6">
        <ConsolePanel className="space-y-5">
          <SkeletonLine className="w-1/4" />
          <div className="grid gap-4 sm:grid-cols-2">
            {[0, 1, 2, 3].map(item => (
              <SkeletonBlock className="h-10 w-full" key={item} />
            ))}
          </div>
        </ConsolePanel>
        {[0, 1, 2].map(item => (
          <ConsolePanel className="space-y-3" key={item}>
            <SkeletonLine className="w-1/3" />
            <SkeletonLine className="w-full" />
            <SkeletonLine className="w-4/5" />
          </ConsolePanel>
        ))}
      </div>
    )
  }

  if (variant === 'list') {
    return (
      <div aria-busy="true" aria-label={label} className="flex flex-col gap-6">
        {[0, 1].map(section => (
          <section className="space-y-4" key={section}>
            <SkeletonLine className="w-1/4" />
            {[0, 1, 2].map(item => (
              <ConsolePanel className="flex gap-4" key={item}>
                <SkeletonBlock className="h-10 w-10 shrink-0 rounded-full" />
                <div className="flex flex-1 flex-col gap-2">
                  <SkeletonLine className="w-2/5" />
                  <SkeletonLine className="w-3/4" />
                </div>
              </ConsolePanel>
            ))}
          </section>
        ))}
      </div>
    )
  }

  return (
    <div aria-busy="true" aria-label={label} className="flex flex-col gap-6">
      <div className="workspace-metrics">
        {[0, 1, 2, 3].map(item => (
          <ConsolePanel className="workspace-metric space-y-4" key={item}>
            <SkeletonLine className="w-1/2" />
            <SkeletonBlock className="h-9 w-3/4" />
          </ConsolePanel>
        ))}
      </div>
      <div
        className={variant === 'analytics' ? 'grid gap-4 xl:grid-cols-2' : 'flex flex-col gap-4'}>
        {[0, 1].map(item => (
          <ConsolePanel className="space-y-4" key={item}>
            <SkeletonLine className="w-1/3" />
            <SkeletonBlock className="h-52 w-full" />
          </ConsolePanel>
        ))}
      </div>
      <TableRows columns={5} rows={4} />
    </div>
  )
}
