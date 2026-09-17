import './ConsoleLayout.styles.css'
import '../components/ConsolePanel.css'
import '@/styles/console-pages.css'
import { Avatar, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import {
  OverlayDrawer
} from '@/components/ui/dialog'
import { Tooltip } from '@/components/ui/tooltip'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'
import {
  Dismiss24Regular,
  Navigation24Regular,
  SignOut20Regular
} from '@/components/ui/icons'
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
import { Outlet, Link as RouterLink, useLocation, useNavigate } from 'react-router-dom'

import { getUserPrimaryIdentifier, useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { usePlatform } from '@/state/PlatformContext'
import { installTableOverflowTitleSync } from '@/components/table/tableCellOverflow'
import {
  workspaceNavigationItemIsActive
} from '@/lib/workspaceNavigation'
import { ConsoleDisplayPreferences } from '@/components/layout/DisplayPreferencesControl'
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
    brand: 'apigo-features-console-layout-consolelayout-4-brand',
    navScroll: 'apigo-features-console-layout-consolelayout-5-navScroll',
    navGroup: 'apigo-features-console-layout-consolelayout-6-navGroup',
    navGroupTitle: 'apigo-features-console-layout-consolelayout-7-navGroupTitle',
    navItem: 'apigo-features-console-layout-consolelayout-8-navItem',
    navItemActive: 'apigo-features-console-layout-consolelayout-9-navItemActive',
    navIcon: 'apigo-features-console-layout-consolelayout-10-navIcon',
    footerControls: 'apigo-features-console-layout-consolelayout-11-footerControls',
    switcher: 'apigo-features-console-layout-consolelayout-12-switcher',
    switcherText: 'apigo-features-console-layout-consolelayout-13-switcherText',
    gradChip: 'apigo-features-console-layout-consolelayout-14-gradChip',
    workspaceGroupHeader: 'apigo-features-console-layout-consolelayout-15-workspaceGroupHeader',
    userCard: 'apigo-features-console-layout-consolelayout-16-userCard',
    userMeta: 'apigo-features-console-layout-consolelayout-17-userMeta',
    truncate: 'apigo-features-console-layout-consolelayout-18-truncate',
    userAction: 'apigo-features-console-layout-consolelayout-19-userAction',
    mobileBar: 'apigo-features-console-layout-consolelayout-20-mobileBar',
    mobileActions: 'apigo-features-console-layout-consolelayout-21-mobileActions',
    drawerBody: 'apigo-features-console-layout-consolelayout-22-drawerBody',
    drawerSidebar: 'apigo-features-console-layout-consolelayout-23-drawerSidebar',
    main: 'apigo-features-console-layout-consolelayout-24-main',
    mainFillViewport: 'apigo-features-console-layout-consolelayout-25-mainFillViewport',
    ellipsisBtn: 'apigo-features-console-layout-consolelayout-26-ellipsisBtn',
    pageHeader: 'apigo-features-console-layout-consolelayout-27-pageHeader',
    pageHeaderCopy: 'apigo-features-console-layout-consolelayout-28-pageHeaderCopy',
    pageHeaderCopyInlineActions:
      'apigo-features-console-layout-consolelayout-29-pageHeaderCopyInlineActions',
    pageTitleRow: 'apigo-features-console-layout-consolelayout-30-pageTitleRow',
    pageTitle: 'apigo-features-console-layout-consolelayout-31-pageTitle',
    pageTitleAdornment: 'apigo-features-console-layout-consolelayout-32-pageTitleAdornment',
    pageActions: 'apigo-features-console-layout-consolelayout-33-pageActions',
    pageActionsInline: 'apigo-features-console-layout-consolelayout-34-pageActionsInline',
    sectionContent: 'apigo-features-console-layout-consolelayout-35-sectionContent',
    sectionContentFillViewport:
      'apigo-features-console-layout-consolelayout-36-sectionContentFillViewport'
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
    models: {
      to: '/workspace/models',
      label: copy('全局模型', 'Global models'),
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
  const groups: NavGroupDefinition[] = [
    // Chat stays admin-only: its model picker reads supply (provider) data
    // that requires the platform administrator role.
    {
      id: 'access',
      title: copy('接入', 'Access'),
      items: isAdmin
        ? [items.overview, items.models, items.chat, items['api-keys']]
        : [items.models, items['api-keys']]
    },
    {
      id: 'monitoring',
      title: copy('监控', 'Monitoring'),
      items: isAdmin
        ? [items.health, items.logs, items.audit, items.billing]
        : [items.logs, items.audit, items.billing]
    },
    { id: 'personal', title: copy('个人', 'Personal'), items: [items.profile] }
  ]
  if (isAdmin) {
    groups.splice(1, 0, {
      id: 'platform',
      title: copy('平台管理', 'Platform management'),
      items: [
        items.company,
        items.projects,
        items.providers,
        items['supply-models'],
        items['provider-ledger']
      ]
    })
  }
  return groups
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
      <div className={styles.navGroupTitle}>{title}</div>
      <nav aria-label={title} className={styles.navGroup}>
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
  className,
  showFooter = false
}: {
  onSelect?: () => void
  className?: string
  showFooter?: boolean
}) {
  const styles = useStyles()
  const { copy } = useI18n()
  const platformNavGroups = usePlatformNavGroups()
  const { user, logout } = useAuth()
  const navigate = useNavigate()

  async function handleLogout() {
    await logout()
    onSelect?.()
    navigate('/login', { replace: true })
  }

  return (
    <div className={mergeClasses(styles.sidebar, className)}>
      <div className={styles.navScroll}>
        {platformNavGroups.map(group => (
          <NavGroup key={group.id} items={group.items} title={group.title} onSelect={onSelect} />
        ))}
      </div>

      {showFooter ? (
        <div className={styles.footerControls}>
          <ConsoleDisplayPreferences />

          <div className={styles.userCard}>
            <Avatar
              name={user?.name ?? 'Me'}
              color="colorful"
              size={36}
              style={{ flexShrink: 0 }}
            />
            <div className={styles.userMeta}>
              <Text
                size={300}
                weight="semibold"
                as="span"
                className={styles.truncate}
                title={user?.name ?? undefined}>
                {user?.name ?? '—'}
              </Text>
              <Text
                size={200}
                as="span"
                className={styles.truncate}
                style={{ color: tokens.colorNeutralForeground3 }}
                title={user ? getUserPrimaryIdentifier(user) : undefined}>
                {user ? getUserPrimaryIdentifier(user) : ''}
              </Text>
            </div>
            <Tooltip content={copy('登出', 'Logout')} relationship="label">
              <Button
                appearance="subtle"
                className={styles.userAction}
                icon={<SignOut20Regular />}
                onClick={handleLogout}
              />
            </Tooltip>
          </div>
        </div>
      ) : null}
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
        <div className={styles.mobileBar}>
          <RouterLink aria-label="ApiGo" className={styles.brand} to="/workspace/api-keys">
            <img
              alt="ApiGo"
              style={{ height: 20, width: 'auto' }}
              draggable={false}
              src="/images/brand/apigo-wordmark.png"
            />
          </RouterLink>
          <div className={styles.mobileActions}>
            <Button
              appearance="subtle"
              icon={<Navigation24Regular />}
              aria-label={copy('打开菜单', 'Open menu')}
              onClick={() => setMobileOpen(true)}
            />
          </div>
        </div>

        <div className={styles.shell} ref={shellRef}>
          <aside className={styles.aside}>
            <SidebarBody showFooter />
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
                showFooter
              />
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
