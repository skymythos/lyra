import { useEffect, useState } from 'react'
import { useLocation } from 'react-router-dom'

import { useI18n } from '@/i18n/I18nProvider'
import { routeSkeletonKind, type RouteSkeletonKind } from '@/lib/routeLoading'

import { SkeletonBlock, SkeletonLine } from './PageSkeleton'

function MarketingSkeleton() {
  return (
    <div className="section-shell space-y-16 py-12 md:py-20">
      <div className="mx-auto flex max-w-3xl flex-col items-center gap-5 text-center">
        <SkeletonLine className="h-4 w-28" />
        <SkeletonLine className="h-10 w-4/5 max-w-2xl md:h-14" />
        <SkeletonLine className="w-3/5 max-w-lg" />
        <div className="flex gap-3">
          <SkeletonBlock className="h-11 w-32 rounded-full" />
          <SkeletonBlock className="h-11 w-28 rounded-full" />
        </div>
      </div>
      <div className="grid gap-8 border-t border-ink-200 pt-10 md:grid-cols-3">
        {[0, 1, 2].map(item => (
          <div className="space-y-3" key={item}>
            <SkeletonBlock className="h-9 w-9 rounded-lg" />
            <SkeletonLine className="h-5 w-2/5" />
            <SkeletonLine className="w-full" />
            <SkeletonLine className="w-4/5" />
          </div>
        ))}
      </div>
    </div>
  )
}

function AuthSkeleton() {
  return (
    <div className="grid min-h-[100svh] lg:grid-cols-2">
      <div className="flex items-center justify-center px-6 py-12">
        <div className="w-full max-w-md space-y-6">
          <SkeletonLine className="h-8 w-36" />
          <div className="space-y-3">
            <SkeletonLine className="h-7 w-2/3" />
            <SkeletonLine className="w-full" />
          </div>
          {[0, 1, 2].map(item => (
            <div className="space-y-2" key={item}>
              <SkeletonLine className="w-24" />
              <SkeletonBlock className="h-11 w-full rounded-md" />
            </div>
          ))}
          <SkeletonBlock className="h-11 w-full rounded-md" />
        </div>
      </div>
      <SkeletonBlock className="hidden min-h-full lg:block" />
    </div>
  )
}

function NewsSkeleton() {
  return (
    <div className="min-h-[70vh]">
      <div className="border-b border-ink-200 bg-[var(--surface)]">
        <div className="section-shell py-10">
          <SkeletonLine className="w-28" />
        </div>
      </div>
      <div className="section-shell py-10">
        <SkeletonLine className="mb-5 w-24" />
        {[0, 1, 2, 3, 4, 5].map(item => (
          <div
            className="grid grid-cols-[2rem_minmax(0,1fr)] gap-4 border-t border-ink-200 py-6"
            key={item}>
            <SkeletonLine className="w-6" />
            <div className="space-y-3">
              <SkeletonLine className="w-44" />
              <SkeletonLine className="h-6 w-3/4" />
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

function ArticleSkeleton() {
  return (
    <div className="section-shell max-w-4xl space-y-8 py-10 md:py-16">
      <SkeletonLine className="w-28" />
      <div className="space-y-4">
        <SkeletonLine className="h-10 w-5/6 md:h-12" />
        <SkeletonLine className="h-10 w-2/3 md:h-12" />
        <SkeletonLine className="w-48" />
      </div>
      <SkeletonBlock className="h-64 w-full md:h-80" />
      <div className="space-y-3">
        {[0, 1, 2, 3, 4, 5].map(item => (
          <SkeletonLine className={item % 3 === 2 ? 'w-4/5' : 'w-full'} key={item} />
        ))}
      </div>
    </div>
  )
}

function ModelsSkeleton({ detail = false }: { detail?: boolean }) {
  if (detail) return <ArticleSkeleton />

  return (
    <div className="mx-auto flex w-full max-w-[1600px] gap-8 px-4 py-10 sm:px-6 lg:px-10 xl:px-14">
      <div className="hidden w-60 shrink-0 space-y-8 lg:block">
        {[0, 1, 2, 3].map(item => (
          <div className="space-y-3" key={item}>
            <SkeletonLine className="w-28" />
            <div className="flex flex-wrap gap-2">
              {[0, 1, 2, 3].map(chip => (
                <SkeletonBlock className="h-8 w-20 rounded-full" key={chip} />
              ))}
            </div>
          </div>
        ))}
      </div>
      <div className="min-w-0 flex-1 space-y-4">
        <SkeletonBlock className="h-11 w-full rounded-md" />
        {[0, 1, 2, 3, 4].map(item => (
          <div className="space-y-4 rounded-xl border border-ink-200 bg-white p-4" key={item}>
            <div className="flex items-center gap-3">
              <SkeletonBlock className="h-9 w-9 rounded-lg" />
              <div className="flex-1 space-y-2">
                <SkeletonLine className="w-44" />
                <SkeletonLine className="w-32" />
              </div>
            </div>
            <SkeletonLine className="h-12 w-full" />
            <div className="flex gap-2">
              {[0, 1, 2, 3].map(chip => (
                <SkeletonBlock className="h-7 w-16 rounded-full" key={chip} />
              ))}
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

function ChatSkeleton() {
  return (
    <div className="grid min-h-[calc(100svh-var(--site-header-offset,64px))] grid-cols-1 md:grid-cols-[17rem_minmax(0,1fr)]">
      <div className="hidden space-y-4 border-r border-ink-200 p-4 md:block">
        <SkeletonBlock className="h-10 w-full rounded-md" />
        {[0, 1, 2, 3, 4].map(item => (
          <SkeletonLine className="h-9 w-full" key={item} />
        ))}
      </div>
      <div className="flex min-w-0 flex-col">
        <div className="flex h-14 items-center justify-between border-b border-ink-200 px-4">
          <SkeletonLine className="w-40" />
          <SkeletonBlock className="h-9 w-9 rounded-md" />
        </div>
        <div className="flex flex-1 items-center justify-center px-4">
          <div className="w-full max-w-2xl space-y-3">
            <SkeletonLine className="mx-auto h-7 w-48" />
            <SkeletonLine className="mx-auto w-72 max-w-full" />
          </div>
        </div>
        <div className="mx-auto w-full max-w-3xl p-4">
          <SkeletonBlock className="h-28 w-full rounded-2xl" />
        </div>
      </div>
    </div>
  )
}

function WorkspaceSkeleton() {
  return (
    <div className="grid min-h-screen lg:grid-cols-[17rem_minmax(0,1fr)]">
      <div className="hidden space-y-5 border-r border-ink-200 bg-white p-5 lg:block">
        <SkeletonLine className="h-7 w-32" />
        {[0, 1, 2, 3, 4, 5, 6].map(item => (
          <SkeletonLine className="h-9 w-full" key={item} />
        ))}
      </div>
      <div className="min-w-0 space-y-6 p-5 md:p-8">
        <div className="space-y-2">
          <SkeletonLine className="h-7 w-44" />
          <SkeletonLine className="w-72 max-w-full" />
        </div>
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
          {[0, 1, 2, 3].map(item => (
            <div className="space-y-3 border border-ink-200 bg-white p-5" key={item}>
              <SkeletonLine className="w-1/2" />
              <SkeletonLine className="h-7 w-2/3" />
            </div>
          ))}
        </div>
        <SkeletonBlock className="h-72 w-full" />
      </div>
    </div>
  )
}

function RouteSkeletonContent({ kind }: { kind: RouteSkeletonKind }) {
  if (kind === 'auth') return <AuthSkeleton />
  if (kind === 'news') return <NewsSkeleton />
  if (kind === 'article') return <ArticleSkeleton />
  if (kind === 'models') return <ModelsSkeleton />
  if (kind === 'model-detail') return <ModelsSkeleton detail />
  if (kind === 'chat') return <ChatSkeleton />
  if (kind === 'workspace') return <WorkspaceSkeleton />
  return <MarketingSkeleton />
}

export function RouteSkeleton({ delayMs = 0 }: { delayMs?: number }) {
  const location = useLocation()
  const { copy } = useI18n()
  const [visible, setVisible] = useState(delayMs === 0)

  useEffect(() => {
    if (delayMs === 0) {
      setVisible(true)
      return
    }

    setVisible(false)
    const timer = window.setTimeout(() => setVisible(true), delayMs)
    return () => window.clearTimeout(timer)
  }, [delayMs, location.pathname])

  if (!visible) return <div aria-hidden="true" className="min-h-[60vh]" />

  return (
    <section aria-busy="true" aria-live="polite" role="status">
      <span className="sr-only">{copy('正在载入页面', 'Loading page')}</span>
      <div aria-hidden="true">
        <RouteSkeletonContent kind={routeSkeletonKind(location.pathname)} />
      </div>
    </section>
  )
}
