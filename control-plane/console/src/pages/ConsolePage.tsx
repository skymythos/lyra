import { lazy, Suspense, type ReactElement } from 'react'
import { Navigate, Route, Routes } from 'react-router-dom'

import { ConsoleLayout } from '@/features/console/layout/ConsoleLayout'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ToastHost } from '@/features/console/components/Toast'
import { usePlatform } from '@/state/PlatformContext'
import { useI18n } from '@/i18n/I18nProvider'
import { usePageMeta } from '@/lib/seo'

const OverviewView = lazy(() => import('@/features/console/views/OverviewView'))
const PersonalKeyView = lazy(() => import('@/features/console/views/PersonalKeyView'))
const PlatformKeysView = lazy(() => import('@/features/console/views/PlatformKeysView'))
const SupplyView = lazy(() => import('@/features/console/views/SupplyView'))
const PlatformModelsView = lazy(() => import('@/features/console/views/PlatformModelsView'))
const LyraExecutionsView = lazy(() => import('@/features/console/views/LyraExecutionsView'))
const LyraModelsView = lazy(() => import('@/features/console/views/LyraModelsView'))
const ChatView = lazy(() => import('@/features/console/views/ChatView'))
const MembersView = lazy(() => import('@/features/console/views/MembersView'))
const ProjectsView = lazy(() => import('@/features/console/views/ProjectsView'))
const LlmHealthView = lazy(() => import('@/features/console/views/LlmHealthView'))
const LogsView = lazy(() => import('@/features/console/views/LogsView'))
const AuditView = lazy(() => import('@/features/console/views/AuditView'))
const ProfileView = lazy(() => import('@/features/console/views/ProfileView'))
const BillingView = lazy(() => import('@/features/console/views/BillingView'))

function Loading() {
  const { copy } = useI18n()
  return <ConsolePageSkeleton label={copy('正在加载…', 'Loading…')} variant="table" />
}
function AdminOnly({ children }: { children: ReactElement }) {
  const { loading, isAdmin } = usePlatform()
  if (loading) return <Loading />
  return isAdmin ? children : <Navigate replace to="/workspace/api-keys" />
}
function KeyRoute() {
  const { loading, isAdmin } = usePlatform()
  if (loading) return <Loading />
  return isAdmin ? <PlatformKeysView /> : <PersonalKeyView />
}
function view(element: ReactElement, admin = false) {
  return <Suspense fallback={<Loading />}>{admin ? <AdminOnly>{element}</AdminOnly> : element}</Suspense>
}
export default function ConsolePage() {
  const { copy } = useI18n()
  usePageMeta({ title: copy('Mars 控制台', 'Mars Console'), description: copy('管理成员、API 密钥、供应商、模型与调用观测。', 'Manage members, API keys, providers, models and request observations.'), path: '/workspace', robots: 'noindex, nofollow' })
  return <><ToastHost /><Routes><Route element={<ConsoleLayout />}>
    <Route index element={<Navigate replace to="api-keys" />} />
    <Route path="api-keys" element={view(<KeyRoute />)} />
    <Route path="overview" element={view(<OverviewView />, true)} />
    <Route path="providers" element={view(<SupplyView mode="providers" />, true)} />
    <Route path="providers/:providerId/models" element={view(<SupplyView mode="models" />, true)} />
    <Route path="lyra-executions" element={view(<LyraExecutionsView />)} />
    <Route path="lyra-models" element={view(<LyraModelsView />, true)} />
    <Route path="supply-models" element={view(<SupplyView mode="models" />, true)} />
    <Route path="models" element={view(<PlatformModelsView />)} />
    <Route path="chat" element={view(<ChatView />)} />
    <Route path="provider-ledger" element={view(<SupplyView mode="ledger" />, true)} />
    <Route path="members" element={view(<MembersView />, true)} />
    <Route path="projects" element={view(<ProjectsView />, true)} />
    <Route path="company" element={<Navigate replace to="/workspace/members" />} />
    <Route path="health" element={view(<LlmHealthView />)} />
    <Route path="logs" element={view(<LogsView />)} />
    <Route path="audit" element={view(<AuditView />)} />
    <Route path="billing" element={view(<BillingView />)} />
    <Route path="profile" element={view(<ProfileView />)} />
    <Route path="security" element={<Navigate replace to="/workspace/profile" />} />
    <Route path="*" element={<Navigate replace to="/workspace/api-keys" />} />
  </Route></Routes></>
}
