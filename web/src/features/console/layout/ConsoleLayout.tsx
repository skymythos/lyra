import './ConsoleLayout.styles.css'
import '../components/ConsolePanel.css'
import '@/styles/console-pages.css'
import { Avatar, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import {
  Menu,
  MenuDivider,
  MenuGroup,
  MenuGroupHeader,
  MenuItem,
  MenuList,
  MenuPopover,
  MenuTrigger
} from '@/components/ui/menu'
import { OverlayDrawer } from '@/components/ui/dialog'
import { Tooltip } from '@/components/ui/tooltip'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'
import {
  ChevronUpDown20Regular,
  Checkmark16Filled,
  Dismiss24Regular,
  Navigation24Regular,
  SignOut20Regular
} from '@/components/ui/icons'
import {
  Building2,
  Activity,
  Boxes,
  Factory,
  Gauge,
  History,
  KeyRound,
  LayoutDashboard,
  Network,
  Receipt,
  ScrollText,
  User,
  UserRound,
  UserRoundPlus
} from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { Outlet, Link as RouterLink, useLocation, useNavigate } from 'react-router-dom'

import { getUserPrimaryIdentifier, useAuth } from '@/state/AuthContext'
import { useWorkspace as useWorkspaceState } from '@/state/WorkspaceContext'
import { useI18n } from '@/i18n/I18nProvider'
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import {
  workspaceNavigationGroups,
  workspaceNavigationItemIsActive,
  type WorkspaceNavigationGroupId,
  type WorkspaceNavigationItemId
} from '@/lib/workspaceNavigation'
import { ConsoleDisplayPreferences } from '@/components/layout/DisplayPreferencesControl'
import { WorkspaceCreateDialog } from '@/features/console/components/WorkspaceCreateDialog'
import { NotificationBell } from '@/components/layout/TopNavigation'
import {
  groupWorkspacesByType,
  workspaceDisplayLabel,
  workspaceGroupLabel,
  workspaceSidebarSecondaryLabel
} from '@/components/layout/currentWorkspacePresentation'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'

interface NavItem {
  to: string
  label: string
  icon: ReactNode
  reloadDocument?: boolean
}

interface NavGroupDefinition {
  id: WorkspaceNavigationGroupId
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

function useWorkspaceNavGroups(): NavGroupDefinition[] {
  const { copy } = useI18n()
  const { workspace } = useWorkspace()
  const items: Record<WorkspaceNavigationItemId, NavItem> = {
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
      label: copy('供应商', 'Providers'),
      icon: <Factory className="h-4 w-4" />
    },
    models: {
      to: '/workspace/models',
      label: copy('供应模型', 'Supply models'),
      icon: <Boxes className="h-4 w-4" />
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
      to: '/workspace/company',
      label: copy('企业信息', 'Company'),
      icon: <Building2 className="h-4 w-4" />
    },
    billing: {
      to: '/workspace/billing',
      label: copy('账单流水', 'Billing'),
      icon: <Receipt className="h-4 w-4" />
    },
    invitations: {
      to: '/workspace/invitations',
      label: copy('我的邀请', 'My invitations'),
      icon: <UserRoundPlus className="h-4 w-4" />
    },
    profile: {
      to: '/workspace/profile',
      label: copy('个人信息', 'Profile'),
      icon: <User className="h-4 w-4" />
    }
  }
  const titles: Record<WorkspaceNavigationGroupId, string> = {
    workbench: copy('工作台', 'Workbench'),
    access: copy('接入与策略', 'Access & policies'),
    monitoring: copy('监控与用量', 'Monitoring & usage'),
    enterprise: copy('企业管理', 'Enterprise management'),
    account: copy('账户', 'Account'),
    personal: copy('个人', 'Personal')
  }

  return workspaceNavigationGroups(workspace).map(group => ({
    id: group.id,
    title: titles[group.id],
    items: group.items.map(id => items[id])
  }))
}

function WorkspaceSwitcher({ onPick }: { onPick?: () => void }) {
  const styles = useStyles()
  const { copy, locale } = useI18n()
  const [createWorkspaceOpen, setCreateWorkspaceOpen] = useState(false)
  const { workspaces, workspace, setActiveWorkspace } = useWorkspace()
  const secondaryLabel = workspaceSidebarSecondaryLabel(workspace, locale)
  const workspaceGroups = groupWorkspacesByType(workspaces)
  const hasEnterpriseWorkspace = workspaces.some(candidate => candidate.type === 'enterprise')

  return (
    <>
      <Menu positioning="below-start">
        <MenuTrigger disableButtonEnhancement>
          <button
            className={styles.switcher}
            type="button"
            aria-label={copy('切换 Workspace', 'Switch workspace')}>
            <span style={{ display: 'flex', minWidth: 0, alignItems: 'center', gap: 10 }}>
              <span
                className={styles.gradChip}
                style={{ background: 'var(--grad)', height: 32, width: 32, fontSize: 14 }}>
                {workspace.type === 'enterprise' ? 'T' : 'P'}
              </span>
              <span className={styles.switcherText}>
                <Text weight="semibold" size={300} className={styles.truncate}>
                  {workspaceDisplayLabel(workspace, locale)}
                </Text>
                {secondaryLabel ? (
                  <Text
                    size={100}
                    className={styles.truncate}
                    style={{
                      color: tokens.colorNeutralForeground4
                    }}>
                    {secondaryLabel}
                  </Text>
                ) : null}
              </span>
            </span>
            <ChevronUpDown20Regular
              style={{ flexShrink: 0, color: tokens.colorNeutralForeground3 }}
            />
          </button>
        </MenuTrigger>
        <MenuPopover>
          <MenuList>
            {workspaceGroups.map(group => (
              <MenuGroup key={group.type}>
                <MenuGroupHeader>
                  <span className={styles.workspaceGroupHeader}>
                    {group.type === 'personal' ? (
                      <UserRound aria-hidden="true" size={14} />
                    ) : (
                      <Building2 aria-hidden="true" size={14} />
                    )}
                    <span>{workspaceGroupLabel(group.type, locale)}</span>
                  </span>
                </MenuGroupHeader>
                {group.workspaces.map(ws => (
                  <MenuItem
                    key={ws.id}
                    icon={
                      <span
                        className={styles.gradChip}
                        style={{ background: 'var(--grad)', height: 22, width: 22, fontSize: 10 }}>
                        {ws.type === 'enterprise' ? 'T' : 'P'}
                      </span>
                    }
                    secondaryContent={
                      ws.id === workspace.id ? (
                        <Checkmark16Filled color={tokens.colorBrandForeground1} />
                      ) : undefined
                    }
                    onClick={() => {
                      setActiveWorkspace(ws.id)
                      onPick?.()
                    }}>
                    <span style={{ display: 'flex', flexDirection: 'column' }}>
                      <Text size={300} weight="semibold">
                        {workspaceDisplayLabel(ws, locale)}
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy(
                          `${ws.role.toUpperCase()} · 工作空间`,
                          `${ws.role.toUpperCase()} · workspace`
                        )}
                      </Text>
                    </span>
                  </MenuItem>
                ))}
              </MenuGroup>
            ))}
            {!hasEnterpriseWorkspace ? (
              <>
                <MenuDivider />
                <MenuItem
                  icon={<Building2 aria-hidden="true" size={16} />}
                  onClick={() => {
                    onPick?.()
                    setCreateWorkspaceOpen(true)
                  }}>
                  {copy('创建 Enterprise Workspace', 'Create an Enterprise Workspace')}
                </MenuItem>
              </>
            ) : null}
          </MenuList>
        </MenuPopover>
      </Menu>
      <WorkspaceCreateDialog
        open={createWorkspaceOpen}
        onClose={() => setCreateWorkspaceOpen(false)}
      />
    </>
  )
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
  const workspaceNavGroups = useWorkspaceNavGroups()
  const { user, logout } = useAuth()
  const navigate = useNavigate()

  async function handleLogout() {
    await logout()
    onSelect?.()
    navigate('/login', { replace: true })
  }

  return (
    <div className={mergeClasses(styles.sidebar, className)}>
      <WorkspaceSwitcher onPick={onSelect} />

      <div className={styles.navScroll}>
        {workspaceNavGroups.map(group => (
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
            <span className="hidden min-[1080px]:contents">
              <NotificationBell positioning="after-top" />
            </span>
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
  const { activeWorkspaceId, loading } = useWorkspaceState()
  const location = useLocation()
  const [mobileOpen, setMobileOpen] = useState(false)
  const [lastPath, setLastPath] = useState(location.pathname)

  if (lastPath !== location.pathname) {
    setLastPath(location.pathname)
    if (mobileOpen) setMobileOpen(false)
  }

  const segment = location.pathname.split('/').filter(Boolean).at(-1) ?? 'overview'
  const fillViewport = ['api-keys', 'routing', 'logs', 'audit'].includes(segment)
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
          <RouterLink aria-label="ApiGo Workspace" className={styles.brand} to="/">
            <img
              alt="ApiGo"
              style={{ height: 20, width: 'auto' }}
              draggable={false}
              src="/images/brand/apigo-wordmark.png"
            />
          </RouterLink>
          <div className={styles.mobileActions}>
            <NotificationBell positioning="below-end" />
            <Button
              appearance="subtle"
              icon={<Navigation24Regular />}
              aria-label={copy('打开菜单', 'Open menu')}
              onClick={() => setMobileOpen(true)}
            />
          </div>
        </div>

        <div className={styles.shell}>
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
                  label={copy('正在加载工作空间', 'Loading workspace')}
                  variant={skeletonVariant}
                />
              </div>
            ) : (
              <Outlet key={activeWorkspaceId} />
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
