import './ConsoleLayout.styles.css'
import '../components/ConsolePanel.css'
import '@/styles/console-pages.css'
import { Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import {
  OverlayDrawer
} from '@/components/ui/dialog'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'
import { Dismiss24Regular } from '@/components/ui/icons'
import {
  Building2,
  Activity,
  Boxes,
  Factory,
  FolderKanban,
  Gauge,
  History,
  KeyRound,
  LayoutDashboard,
  MessageSquare,
  Network,
  PackageOpen,
  Receipt,
  ScrollText,
  User
} from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Outlet, Link as RouterLink, useLocation } from 'react-router-dom'

import { useI18n } from '@/i18n/I18nProvider'
import { usePlatform } from '@/state/PlatformContext'
import { installTableOverflowTitleSync } from '@/components/table/tableCellOverflow'
import {
  workspaceNavigationItemIsActive
} from '@/lib/workspaceNavigation'
import { OPEN_SOURCE_DOCS_URL, OPEN_SOURCE_SITE_URL } from '@/lib/seo'
import { ConsoleTopBar } from '@/components/layout/ConsoleTopBar'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'

interface NavItem {
  to: string
  label: string
  icon: ReactNode
  reloadDocument?: boolean
}

interface NavGroupDefinition {
  id: string
  title: string
  items: NavItem[]
}

const useStyles = () =>
  ({
    root: 'apigo-features-console-layout-consolelayout-0-root',
    shell: 'apigo-features-console-layout-consolelayout-1-shell',
    aside: 'apigo-features-console-layout-consolelayout-2-aside',
    sidebar: 'apigo-features-console-layout-consolelayout-3-sidebar',
    navScroll: 'apigo-features-console-layout-consolelayout-4-navScroll',
    navGroup: 'apigo-features-console-layout-consolelayout-5-navGroup',
    navGroupTitle: 'apigo-features-console-layout-consolelayout-6-navGroupTitle',
    navItem: 'apigo-features-console-layout-consolelayout-7-navItem',
    navItemActive: 'apigo-features-console-layout-consolelayout-8-navItemActive',
    navIcon: 'apigo-features-console-layout-consolelayout-9-navIcon',
    drawerBody: 'apigo-features-console-layout-consolelayout-10-drawerBody',
    drawerSidebar: 'apigo-features-console-layout-consolelayout-11-drawerSidebar',
    drawerFooter: 'apigo-features-console-layout-consolelayout-12-drawerFooter',
    drawerExternalLink: 'apigo-features-console-layout-consolelayout-13-drawerExternalLink',
    main: 'apigo-features-console-layout-consolelayout-14-main',
    mainFillViewport: 'apigo-features-console-layout-consolelayout-15-mainFillViewport',
    pageHeader: 'apigo-features-console-layout-consolelayout-16-pageHeader',
    pageHeaderCopy: 'apigo-features-console-layout-consolelayout-17-pageHeaderCopy',
    pageHeaderCopyInlineActions:
      'apigo-features-console-layout-consolelayout-18-pageHeaderCopyInlineActions',
    pageTitleRow: 'apigo-features-console-layout-consolelayout-19-pageTitleRow',
    pageTitle: 'apigo-features-console-layout-consolelayout-20-pageTitle',
    pageTitleAdornment: 'apigo-features-console-layout-consolelayout-21-pageTitleAdornment',
    pageActions: 'apigo-features-console-layout-consolelayout-22-pageActions',
    pageActionsInline: 'apigo-features-console-layout-consolelayout-23-pageActionsInline',
    sectionContent: 'apigo-features-console-layout-consolelayout-24-sectionContent',
    sectionContentFillViewport:
      'apigo-features-console-layout-consolelayout-25-sectionContentFillViewport'
  }) as const

function usePlatformNavGroups(): NavGroupDefinition[] {
  const { copy } = useI18n()
  const { isAdmin } = usePlatform()
  const items = {
    overview: {
      to: '/workspace/overview',
      label: copy('总览', 'Overview'),
      icon: <LayoutDashboard className="h-4 w-4" />
    },
    'api-keys': {
      to: '/workspace/api-keys',
      label: copy('API 密钥', 'API Keys'),
      icon: <KeyRound className="h-4 w-4" />
    },
    providers: {
      to: '/workspace/providers',
      label: copy('供应商管理', 'Providers'),
      icon: <Factory className="h-4 w-4" />
    },
    'supply-models': {
      to: '/workspace/supply-models',
      label: copy('模型管理', 'Supply models'),
      icon: <PackageOpen className="h-4 w-4" />
    },
    'lyra-executions': {
      to: '/workspace/lyra-executions',
      label: copy('Lyra 执行记录', 'Lyra executions'),
      icon: <History className="h-4 w-4" />
    },
    'lyra-models': {
      to: '/workspace/lyra-models',
      label: copy('Lyra 模型', 'Lyra models'),
      icon: <Boxes className="h-4 w-4" />
    },
    models: {
      to: '/workspace/models',
      label: copy('模型列表', 'Model list'),
      icon: <Boxes className="h-4 w-4" />
    },
    chat: {
      to: '/workspace/chat',
      label: copy('对话', 'Chat'),
      icon: <MessageSquare className="h-4 w-4" />
    },
    'provider-ledger': {
      to: '/workspace/provider-ledger',
      label: copy('供应商账本', 'Provider ledger'),
      icon: <Receipt className="h-4 w-4" />
    },
    routing: {
      to: '/workspace/routing',
      label: copy('路由策略', 'Routing'),
      icon: <Network className="h-4 w-4" />
    },
    health: {
      to: '/workspace/health',
      label: copy('接口健康', 'API Health'),
      icon: <Activity className="h-4 w-4" />
    },
    usage: {
      to: '/workspace/usage',
      label: copy('用量统计', 'Usage'),
      icon: <Gauge className="h-4 w-4" />
    },
    logs: {
      to: '/workspace/logs',
      label: copy('调用日志', 'Call Logs'),
      icon: <ScrollText className="h-4 w-4" />
    },
    audit: {
      to: '/workspace/audit',
      label: copy('操作记录', 'Audit Log'),
      icon: <History className="h-4 w-4" />
    },
    company: {
      to: '/workspace/members',
      label: copy('成员管理', 'Members'),
      icon: <Building2 className="h-4 w-4" />
    },
    projects: {
      to: '/workspace/projects',
      label: copy('项目管理', 'Projects'),
      icon: <FolderKanban className="h-4 w-4" />
    },
    billing: {
      to: '/workspace/billing',
      label: copy('消费账单', 'Usage billing'),
      icon: <Receipt className="h-4 w-4" />
    },
    profile: {
      to: '/workspace/profile',
      label: copy('个人信息', 'Profile'),
      icon: <User className="h-4 w-4" />
    }
  }
  // Chat is open to every member: admins get the supply-backed picker
  // cascade, regular accounts the member-visible platform catalog.
  const workspace: NavGroupDefinition = {
    id: 'workspace',
    title: copy('工作区', 'Workspace'),
    items: [items.chat, items.models, items['lyra-executions'], items['api-keys']]
  }
  const monitoring: NavGroupDefinition = {
    id: 'monitoring',
    title: copy('监控', 'Monitoring'),
    items: [items.health, items.logs, items.audit]
  }
  const personal: NavGroupDefinition = {
    id: 'personal',
    title: copy('个人', 'Personal'),
    items: [items.profile]
  }
  if (isAdmin) {
    // Task-domain grouping: overview stands alone on top (no group header),
    // daily entry points next, observability directly underneath, then the
    // supply chain and organization/finance administration.
    return [
      { id: 'overview', title: '', items: [items.overview] },
      workspace,
      monitoring,
      {
        id: 'supply',
        title: copy('供应', 'Supply'),
        items: [items.providers, items['supply-models'], items['lyra-models'], items['provider-ledger']]
      },
      {
        id: 'administration',
        title: copy('管理', 'Administration'),
        items: [items.company, items.projects, items.billing]
      },
      personal
    ]
  }
  return [
    workspace,
    monitoring,
    { id: 'billing', title: copy('账单', 'Billing'), items: [items.billing] },
    personal
  ]
}

function NavGroup({
  title,
  items,
  onSelect,
  children
}: {
  title: string
  items: NavItem[]
  onSelect?: () => void
  children?: ReactNode
}) {
  const styles = useStyles()
  const location = useLocation()
  return (
    <div className={styles.navGroup}>
      {title ? <div className={styles.navGroupTitle}>{title}</div> : null}
      <nav aria-label={title || undefined} className={styles.navGroup}>
        {children}
        {items.map(item => {
          const isActive = workspaceNavigationItemIsActive(item, location)

          return (
            <RouterLink
              key={item.to}
              aria-current={isActive ? 'page' : undefined}
              reloadDocument={item.reloadDocument}
              to={item.to}
              onClick={onSelect}
              className={mergeClasses(styles.navItem, isActive && styles.navItemActive)}>
              <span className={styles.navIcon}>{item.icon}</span>
              {item.label}
            </RouterLink>
          )
        })}
      </nav>
    </div>
  )
}

function SidebarBody({
  onSelect,
  className
}: {
  onSelect?: () => void
  className?: string
}) {
  const styles = useStyles()
  const platformNavGroups = usePlatformNavGroups()

  return (
    <div className={mergeClasses(styles.sidebar, className)}>
      <div className={styles.navScroll}>
        {platformNavGroups.map(group => (
          <NavGroup key={group.id} items={group.items} title={group.title} onSelect={onSelect} />
        ))}
      </div>
    </div>
  )
}

export function ConsoleLayout() {
  const styles = useStyles()
  const { copy } = useI18n()
  const { loading } = usePlatform()
  const location = useLocation()
  const [mobileOpen, setMobileOpen] = useState(false)
  const [lastPath, setLastPath] = useState(location.pathname)
  const shellRef = useRef<HTMLDivElement>(null)

  // Tables outside a DataTableViewport (health, supply, and similar pages)
  // still get hover titles for overflowing cells.
  useEffect(() => {
    const shell = shellRef.current
    if (!shell) return
    return installTableOverflowTitleSync(shell)
  }, [])

  if (lastPath !== location.pathname) {
    setLastPath(location.pathname)
    if (mobileOpen) setMobileOpen(false)
  }

  const segment = location.pathname.split('/').filter(Boolean).at(-1) ?? 'overview'
  const fillViewport = ['api-keys', 'routing', 'logs', 'audit', 'chat'].includes(segment)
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

  return (
    <AppThemeSurface className="console-theme-surface" style={{ backgroundColor: 'transparent' }}>
      <div className={styles.root}>
        <ConsoleTopBar onOpenNavigation={() => setMobileOpen(true)} />

        <div className={styles.shell} ref={shellRef}>
          <aside className={styles.aside}>
            <SidebarBody />
          </aside>

          <OverlayDrawer
            position="start"
            open={mobileOpen}
            onOpenChange={(_, d) => setMobileOpen(d.open)}>
            <div className={styles.drawerBody}>
              <div style={{ display: 'flex', justifyContent: 'flex-end', marginBottom: 8 }}>
                <Button
                  appearance="subtle"
                  icon={<Dismiss24Regular />}
                  aria-label={copy('关闭菜单', 'Close menu')}
                  onClick={() => setMobileOpen(false)}
                />
              </div>
              <SidebarBody
                className={styles.drawerSidebar}
                onSelect={() => setMobileOpen(false)}
              />
              <div className={styles.drawerFooter}>
                <a
                  className={styles.drawerExternalLink}
                  href={OPEN_SOURCE_SITE_URL}
                  rel="noreferrer"
                  target="_blank">
                  {copy('官网', 'Website')}
                </a>
                <a
                  className={styles.drawerExternalLink}
                  href={OPEN_SOURCE_DOCS_URL}
                  rel="noreferrer"
                  target="_blank">
                  {copy('文档', 'Docs')}
                </a>
              </div>
            </div>
          </OverlayDrawer>

          <main className={mergeClasses(styles.main, fillViewport && styles.mainFillViewport)}>
            {loading ? (
              <div className={styles.sectionContent}>
                <ConsolePageSkeleton
                  label={copy('正在加载控制台', 'Loading console')}
                  variant={skeletonVariant}
                />
              </div>
            ) : (
              <Outlet />
            )}
          </main>
        </div>
      </div>
    </AppThemeSurface>
  )
}

export function ConsolePageHeader({
  title,
  actions,
  inlineActions = false,
  titleAdornment
}: {
  title?: string
  actions?: ReactNode
  inlineActions?: boolean
  titleAdornment?: ReactNode
}) {
  const styles = useStyles()

  if (!title && !actions && !titleAdornment) return null

  return (
    <header className={styles.pageHeader}>
      {title ? (
        <div
          className={mergeClasses(
            styles.pageHeaderCopy,
            inlineActions && styles.pageHeaderCopyInlineActions
          )}>
          <div className={styles.pageTitleRow}>
            <Text as="h1" className={styles.pageTitle}>
              {title}
            </Text>
            {titleAdornment ? (
              <span className={styles.pageTitleAdornment}>{titleAdornment}</span>
            ) : null}
          </div>
        </div>
      ) : null}
      {actions ? (
        <div
          className={mergeClasses(styles.pageActions, inlineActions && styles.pageActionsInline)}>
          {actions}
        </div>
      ) : null}
    </header>
  )
}

export function ConsoleSection({
  children,
  className = '',
  fillViewport = false,
  header
}: {
  children: ReactNode
  className?: string
  fillViewport?: boolean
  header?: ReactNode
}) {
  const styles = useStyles()
  return (
    <>
      {header}
      <div
        className={mergeClasses(
          styles.sectionContent,
          fillViewport && styles.sectionContentFillViewport,
          className
        )}>
        {children}
      </div>
    </>
  )
}

export function PlaceholderCard({
  icon,
  title,
  description
}: {
  icon: ReactNode
  title: string
  description: string
}) {
  return (
    <div
      style={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'flex-start',
        gap: 16,
        padding: 32,
        borderRadius: tokens.borderRadiusLarge,
        border: `1px dashed ${tokens.colorNeutralStroke2}`,
        backgroundColor: tokens.colorNeutralBackground1
      }}>
      <span
        style={{
          display: 'inline-flex',
          height: 48,
          width: 48,
          alignItems: 'center',
          justifyContent: 'center',
          borderRadius: tokens.borderRadiusMedium,
          backgroundColor: tokens.colorBrandBackground2,
          color: tokens.colorBrandForeground1
        }}>
        {icon}
      </span>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <Text size={500} weight="semibold">
          {title}
        </Text>
        <Text size={300} style={{ color: tokens.colorNeutralForeground3 }}>
          {description}
        </Text>
      </div>
    </div>
  )
}
