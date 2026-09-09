import { lazy, Suspense, useEffect, useState, type ReactElement } from 'react'
import { Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'

import {
  ConsoleLayout,
  ConsolePageHeader,
  ConsoleSection
} from '@/features/console/layout/ConsoleLayout'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { useI18n } from '@/i18n/I18nProvider'
import { usePageMeta } from '@/lib/seo'
import { useWorkspace as useWorkspaceState } from '@/state/WorkspaceContext'
import { legacySecurityRedirect } from '@/features/console/state/profileSecurityRoute'

function WorkspaceDeepLinkSync() {
  const location = useLocation()
  const navigate = useNavigate()
  const {
    activeWorkspaceId,
    workspaces,
    setActiveWorkspace,
    refreshAndSetActiveWorkspace,
    loading
  } = useWorkspaceState()
  const targetWorkspaceId = new URLSearchParams(location.search).get('workspace_id')

  useEffect(() => {
    if (!targetWorkspaceId || loading) return
    const target = targetWorkspaceId
    let cancelled = false

    async function activateTargetWorkspace() {
      if (target !== activeWorkspaceId) {
        if (workspaces.some(workspace => workspace.id === target)) {
          setActiveWorkspace(target)
        } else if (!(await refreshAndSetActiveWorkspace(target))) {
          return
        }
      }
      if (cancelled) return
      const params = new URLSearchParams(location.search)
      params.delete('workspace_id')
      navigate({ pathname: location.pathname, search: params.toString() }, { replace: true })
    }

    void activateTargetWorkspace()
    return () => {
      cancelled = true
    }
  }, [
    activeWorkspaceId,
    loading,
    location.pathname,
    location.search,
    navigate,
    refreshAndSetActiveWorkspace,
    setActiveWorkspace,
    targetWorkspaceId,
    workspaces
  ])

  return null
}

function RequireWorkspaceManager({ children }: { children: ReactElement }) {
  const { workspace, permissions } = useWorkspace()
  if (workspace.type !== 'enterprise' || !permissions.canManageWorkspace) {
    return <Navigate replace to="/workspace/overview" />
  }
  return children
}

function RequireBillingAccess({ children }: { children: ReactElement }) {
  const { permissions } = useWorkspace()
  if (!permissions.canViewBilling) return <Navigate replace to="/workspace/overview" />
  return children
}

function RequireWorkspaceManagement({ children }: { children: ReactElement }) {
  const { permissions } = useWorkspace()
  if (!permissions.canManageWorkspace) return <Navigate replace to="/workspace/overview" />
  return children
}

const OverviewView = lazy(() => import('@/features/console/views/OverviewView'))
const ApiKeysView = lazy(() => import('@/features/console/views/ApiKeysView'))
const RoutingView = lazy(() => import('@/features/console/views/RoutingView'))
const UsageView = lazy(() => import('@/features/console/views/UsageView'))
const LlmHealthView = lazy(() => import('@/features/console/views/LlmHealthView'))
const LogsView = lazy(() => import('@/features/console/views/LogsView'))
const AuditView = lazy(() => import('@/features/console/views/AuditView'))
const BillingView = lazy(() => import('@/features/console/views/BillingView'))
const ProfileView = lazy(() => import('@/features/console/views/ProfileView'))
const CompanyView = lazy(() => import('@/features/console/views/CompanyView'))
const InvitationsView = lazy(() => import('@/features/console/views/InvitationsView'))
const SupplyView = lazy(() => import('@/features/console/views/SupplyView'))

const CONSOLE_LOADING_HEADERS = {
  overview: {
    title: ['总览', 'Overview']
  },
  'api-keys': {
    title: ['API 密钥', 'API Keys']
  },
  providers: {
    title: ['供应商', 'Providers']
  },
  models: {
    title: ['供应模型', 'Supply models']
  },
  'provider-ledger': {
    title: ['供应商账本', 'Provider ledger']
  },
  routing: {
    title: ['路由策略', 'Routing Policies']
  },
  health: {
    title: ['LLM 接口健康', 'LLM API health']
  },
  usage: {
    title: ['用量统计', 'Usage']
  },
  logs: {
    title: ['调用日志', 'Call Logs']
  },
  audit: {
    title: ['操作记录', 'Audit Log']
  },
  billing: {
    title: ['账单流水', 'Billing']
  },
  invitations: {
    title: ['我的邀请', 'My invitations']
  },
  profile: {
    title: ['个人信息', 'Profile']
  },
  company: {
    title: ['企业信息', 'Company']
  }
} as const

function LegacySecurityRedirect() {
  const location = useLocation()
  return <Navigate replace to={legacySecurityRedirect(location.search)} />
}

function ConsoleLoading() {
  const { copy } = useI18n()
  const location = useLocation()
  const [visiblePath, setVisiblePath] = useState<string | null>(null)
  const segment = location.pathname.split('/').filter(Boolean).at(-1) ?? 'overview'
  const header =
    CONSOLE_LOADING_HEADERS[segment as keyof typeof CONSOLE_LOADING_HEADERS] ??
    CONSOLE_LOADING_HEADERS.overview
  const skeletonVariant =
    segment === 'overview'
      ? 'overview'
      : ['api-keys', 'logs', 'audit', 'billing', 'routing'].includes(segment)
        ? 'table'
        : segment === 'usage' || segment === 'health'
          ? 'analytics'
          : segment === 'profile' || segment === 'company'
            ? 'settings'
            : 'list'

  useEffect(() => {
    const timeout = window.setTimeout(() => setVisiblePath(location.pathname), 120)
    return () => window.clearTimeout(timeout)
  }, [location.pathname])

  if (visiblePath !== location.pathname) return null

  return (
    <ConsoleSection header={<ConsolePageHeader title={copy(header.title[0], header.title[1])} />}>
      <ConsolePageSkeleton
        label={copy('正在加载工作空间页面', 'Loading workspace page')}
        variant={skeletonVariant}
      />
    </ConsoleSection>
  )
}

export default function ConsolePage() {
  const { copy } = useI18n()
  usePageMeta({
    title: copy('ApiGo 工作空间', 'ApiGo Workspace'),
    description: copy(
      '管理 API Key、路由、用量、日志与账单。',
      'Manage API keys, routing, usage, logs and billing.'
    ),
    path: '/workspace',
    robots: 'noindex, nofollow'
  })

  return (
    <>
      <WorkspaceDeepLinkSync />
      <Routes>
        <Route element={<ConsoleLayout />}>
          <Route element={<Navigate replace to="overview" />} index />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <OverviewView />
              </Suspense>
            }
            path="overview"
          />
          <Route element={<Navigate replace to="/workspace/company" />} path="workspace" />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <ApiKeysView />
              </Suspense>
            }
            path="api-keys"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <SupplyView mode="providers" />
              </Suspense>
            }
            path="providers"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <SupplyView mode="models" />
              </Suspense>
            }
            path="models"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <SupplyView mode="ledger" />
              </Suspense>
            }
            path="provider-ledger"
          />
          <Route
            element={
              <RequireWorkspaceManagement>
                <Suspense fallback={<ConsoleLoading />}>
                  <RoutingView />
                </Suspense>
              </RequireWorkspaceManagement>
            }
            path="routing"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <UsageView />
              </Suspense>
            }
            path="usage"
          />
          <Route
            element={
              <RequireWorkspaceManagement>
                <Suspense fallback={<ConsoleLoading />}>
                  <LlmHealthView />
                </Suspense>
              </RequireWorkspaceManagement>
            }
            path="health"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <LogsView />
              </Suspense>
            }
            path="logs"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <AuditView />
              </Suspense>
            }
            path="audit"
          />
          <Route
            element={
              <RequireBillingAccess>
                <Suspense fallback={<ConsoleLoading />}>
                  <BillingView />
                </Suspense>
              </RequireBillingAccess>
            }
            path="billing"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <InvitationsView />
              </Suspense>
            }
            path="invitations"
          />
          <Route
            element={
              <Suspense fallback={<ConsoleLoading />}>
                <ProfileView />
              </Suspense>
            }
            path="profile"
          />
          <Route element={<LegacySecurityRedirect />} path="security" />
          <Route
            element={
              <RequireWorkspaceManager>
                <Suspense fallback={<ConsoleLoading />}>
                  <CompanyView />
                </Suspense>
              </RequireWorkspaceManager>
            }
            path="company"
          />
          <Route element={<Navigate replace to="overview" />} path="*" />
        </Route>
      </Routes>
    </>
  )
}
