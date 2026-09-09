import type { ReactNode } from 'react'

function joinClassNames(...values: Array<string | false | null | undefined>) {
  return values.filter(Boolean).join(' ')
}

export function SkeletonBlock({ className }: { className?: string }) {
  return (
    <div
      aria-hidden="true"
      className={joinClassNames('animate-pulse bg-ink-100 motion-reduce:animate-none', className)}
    />
  )
}

export function SkeletonLine({ className }: { className?: string }) {
  return <SkeletonBlock className={joinClassNames('h-4 ', className)} />
}

export function SkeletonCard({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={joinClassNames(' border border-ink-200 bg-white p-5 shadow-sm', className)}>
      {children}
    </div>
  )
}
