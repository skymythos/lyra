import './TopNavigation.styles.css'
import {
  AlertTriangle,
  Bell,
  CircleDollarSign,
  KeyRound,
  Menu,
  Sparkles,
  UserCog,
  X
} from 'lucide-react'
import { useState } from 'react'
import { Link as RouterLink, NavLink, useLocation, useNavigate } from 'react-router-dom'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { mergeClasses } from '@/components/ui/utils'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'

import { useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { SkeletonLine } from '@/components/common/PageSkeleton'
import { apigoCompactButtonLayoutClass } from '@/lib/button-shapes'
import type { AppNotification, NotificationSeverity } from '@/api/types'
import { useNotifications } from '@/hooks/useNotifications'
import { useWorkspace } from '@/state/WorkspaceContext'

import { DisplayPreferencesControl } from './DisplayPreferencesControl'
import { UserMenuControl } from './UserMenuControl'
import { CurrentWorkspaceBadge } from './CurrentWorkspaceBadge'

interface NavItem {
  to: string
  label: string
  badge?: string
  documentNavigation?: boolean
}
function useNavItems(isAuthenticated: boolean): NavItem[] {
  const { copy, locale } = useI18n()
  const items: NavItem[] = [
    { to: 'https://www.apigo.ai/models', label: copy('模型', 'Models'), documentNavigation: true },
    { to: 'https://www.apigo.ai/chat', label: 'Chat', documentNavigation: true }
  ]
  items.push({
    to: 'https://www.apigo.ai/enterprise',
    label: copy('企业', 'Enterprise'),
    documentNavigation: true
  })
  if (isAuthenticated) {
    items.push({
      to: '/workspace/overview',
      label: copy('工作空间', 'Workspace')
    })
  }
  items.push(
    {
      to: locale === 'zh' ? 'https://www.apigo.ai/docs/zh/' : 'https://www.apigo.ai/docs/',
      label: copy('文档', 'Docs'),
      documentNavigation: true
    },
    {
      to: 'https://www.apigo.ai/news',
      label: copy('新闻', 'News'),
      documentNavigation: true
    },
    {
      to: 'https://www.apigo.ai/token-factory',
      label: copy('Token 工厂', 'Token Factory'),
      documentNavigation: true
    }
  )
  return items
}

function NavigationItemLabel({ item }: { item: NavItem }) {
  return (
    <span className="inline-flex items-start gap-1.5">
      <span>{item.label}</span>
      {item.badge ? (
        <span className="-translate-y-1 rounded-full border border-accent-500/35 bg-accent-500/10 px-1.5 text-[9px] font-bold leading-4 tracking-[0.04em] text-accent-600">
          {item.badge}
        </span>
      ) : null}
    </span>
  )
}

function BrandMark() {
  return (
    <RouterLink aria-label="ApiGo" className="flex items-center" to="/">
      <img
        alt="ApiGo"
        className="h-7 w-auto select-none md:h-8"
        draggable={false}
        src="/images/brand/apigo-wordmark.png"
      />
    </RouterLink>
  )
}

const useNotificationStyles = () =>
  ({
    provider: 'apigo-components-layout-topnavigation-0-provider',
    trigger: 'apigo-components-layout-topnavigation-1-trigger',
    countBadge: 'apigo-components-layout-topnavigation-2-countBadge',
    surface: 'apigo-components-layout-topnavigation-3-surface',
    header: 'apigo-components-layout-topnavigation-4-header',
    heading: 'apigo-components-layout-topnavigation-5-heading',
    list: 'apigo-components-layout-topnavigation-6-list',
    item: 'apigo-components-layout-topnavigation-7-item',
    itemButton: 'apigo-components-layout-topnavigation-8-itemButton',
    unreadItem: 'apigo-components-layout-topnavigation-9-unreadItem',
    icon: 'apigo-components-layout-topnavigation-10-icon',
    infoIcon: 'apigo-components-layout-topnavigation-11-infoIcon',
    warnIcon: 'apigo-components-layout-topnavigation-12-warnIcon',
    successIcon: 'apigo-components-layout-topnavigation-13-successIcon',
    dangerIcon: 'apigo-components-layout-topnavigation-14-dangerIcon',
    itemContent: 'apigo-components-layout-topnavigation-15-itemContent',
    itemHeading: 'apigo-components-layout-topnavigation-16-itemHeading',
    itemTitle: 'apigo-components-layout-topnavigation-17-itemTitle',
    itemTime: 'apigo-components-layout-topnavigation-18-itemTime',
    itemBody: 'apigo-components-layout-topnavigation-19-itemBody',
    expandedItemBody: 'apigo-components-layout-topnavigation-20-expandedItemBody',
    itemDetailsAction: 'apigo-components-layout-topnavigation-21-itemDetailsAction',
    unreadDot: 'apigo-components-layout-topnavigation-22-unreadDot',
    empty: 'apigo-components-layout-topnavigation-23-empty',
    footer: 'apigo-components-layout-topnavigation-24-footer',
    footerButton: 'apigo-components-layout-topnavigation-25-footerButton',
    actionError: 'apigo-components-layout-topnavigation-26-actionError'
  }) as const

function notificationIcon(item: AppNotification) {
  switch (item.kind) {
    case 'low_balance':
    case 'payment_failed':
      return <AlertTriangle className="h-4 w-4" />
    case 'system_announcement':
    case 'subscription_expiring':
      return <Sparkles className="h-4 w-4" />
    case 'key_changed':
    case 'key_disabled':
      return <KeyRound className="h-4 w-4" />
    case 'member_role_changed':
      return <UserCog className="h-4 w-4" />
    default:
      return <CircleDollarSign className="h-4 w-4" />
  }
}

function relativeNotificationTime(createdAt: string, locale: 'zh' | 'en') {
  const timestamp = Date.parse(createdAt)
  if (!Number.isFinite(timestamp)) return ''
  const elapsedSeconds = Math.round((timestamp - Date.now()) / 1000)
  const formatter = new Intl.RelativeTimeFormat(locale === 'zh' ? 'zh-CN' : 'en', {
    numeric: 'auto'
  })
  if (Math.abs(elapsedSeconds) < 60) return formatter.format(elapsedSeconds, 'second')
  const elapsedMinutes = Math.round(elapsedSeconds / 60)
  if (Math.abs(elapsedMinutes) < 60) return formatter.format(elapsedMinutes, 'minute')
  const elapsedHours = Math.round(elapsedMinutes / 60)
  if (Math.abs(elapsedHours) < 24) return formatter.format(elapsedHours, 'hour')
  return formatter.format(Math.round(elapsedHours / 24), 'day')
}

export function NotificationBell({
  className,
  positioning
}: {
  className?: string
  positioning?: 'after-top' | 'below-end' | 'below-start'
} = {}) {
  const { copy, locale } = useI18n()
  const lang: 'zh' | 'en' = locale === 'zh' ? 'zh' : 'en'
  const [open, setOpen] = useState(false)
  const [actionError, setActionError] = useState('')
  const [expandedNotificationID, setExpandedNotificationID] = useState('')
  const routerLocation = useLocation()
  const navigate = useNavigate()
  const styles = useNotificationStyles()
  const notifications = useNotifications(open)
  const { activeWorkspaceId, workspaces, setActiveWorkspace, refreshAndSetActiveWorkspace } =
    useWorkspace()
  const items = notifications.list.data?.items ?? []
  const unreadCount = notifications.unread.data?.unread ?? 0
  const isConsolePath =
    routerLocation.pathname === '/workspace' || routerLocation.pathname.startsWith('/workspace/')
  const showConsoleFooter = !isConsolePath

  const [lastPath, setLastPath] = useState(routerLocation.pathname)
  if (lastPath !== routerLocation.pathname) {
    setLastPath(routerLocation.pathname)
    if (open) setOpen(false)
  }

  const notificationLabel =
    unreadCount > 0
      ? copy(`通知，${unreadCount} 条未读`, `Notifications, ${unreadCount} unread`)
      : copy('通知', 'Notifications')

  const toneClass: Record<NotificationSeverity, string> = {
    info: styles.infoIcon,
    warn: styles.warnIcon,
    success: styles.successIcon,
    danger: styles.dangerIcon
  }

  async function markAllRead() {
    setActionError('')
    try {
      await notifications.readAll.mutateAsync()
    } catch {
      setActionError(
        copy('标记已读失败，请重试', 'Could not mark notifications as read. Try again.')
      )
    }
  }

  async function openNotification(item: AppNotification) {
    setActionError('')
    if (!item.is_read) {
      try {
        await notifications.read.mutateAsync(item.id)
      } catch {
        setActionError(
          copy('标记已读失败，请重试', 'Could not mark this notification as read. Try again.')
        )
        return
      }
    }
    if (item.cta?.href) {
      if (item.workspace_id && item.workspace_id !== activeWorkspaceId) {
        if (workspaces.some(workspace => workspace.id === item.workspace_id)) {
          setActiveWorkspace(item.workspace_id)
        } else if (!(await refreshAndSetActiveWorkspace(item.workspace_id))) {
          setActionError(
            copy('对应的工作区已不可用', 'The related workspace is no longer available.')
          )
          return
        }
      }
      setOpen(false)
      navigate(item.cta.href)
    }
  }

  async function toggleNotificationDetails(item: AppNotification) {
    setActionError('')
    const expanding = expandedNotificationID !== item.id
    setExpandedNotificationID(expanding ? item.id : '')
    if (expanding && !item.is_read) {
      try {
        await notifications.read.mutateAsync(item.id)
      } catch {
        setActionError(
          copy('标记已读失败，请重试', 'Could not mark this notification as read. Try again.')
        )
      }
    }
  }

  return (
    <AppThemeSurface className={styles.provider}>
      <Popover
        open={open}
        positioning={positioning ?? 'below-end'}
        trapFocus
        onOpenChange={(_, data) => {
          setOpen(data.open)
          if (data.open) void notifications.list.refetch()
        }}>
        <PopoverTrigger disableButtonEnhancement>
          <Button
            appearance="subtle"
            aria-label={notificationLabel}
            className={mergeClasses(styles.trigger, className)}
            title={notificationLabel}>
            <Bell aria-hidden="true" size={16} />
            {unreadCount > 0 ? (
              <Badge
                appearance="filled"
                aria-hidden="true"
                className={styles.countBadge}
                color="brand"
                size="tiny">
                {unreadCount}
              </Badge>
            ) : null}
          </Button>
        </PopoverTrigger>
        <PopoverSurface aria-label={copy('通知', 'Notifications')} className={styles.surface}>
          <div className={styles.header}>
            <div className={styles.heading}>
              <Text size={400} weight="semibold">
                {copy('通知', 'Notifications')}
              </Text>
              {unreadCount > 0 ? (
                <Badge appearance="tint" color="brand" size="small">
                  {unreadCount} {copy('未读', 'unread')}
                </Badge>
              ) : null}
            </div>
            {unreadCount > 0 ? (
              <Button
                appearance="subtle"
                disabled={notifications.readAll.isPending}
                size="small"
                onClick={() => void markAllRead()}>
                {copy('全部标为已读', 'Mark all read')}
              </Button>
            ) : null}
          </div>
          {actionError ? (
            <Text className={styles.actionError} role="alert" size={200}>
              {actionError}
            </Text>
          ) : null}
          <ul className={styles.list}>
            {notifications.list.isLoading ? (
              <li
                aria-busy="true"
                aria-label={copy('正在加载通知', 'Loading notifications')}
                className="space-y-3 px-4 py-3">
                {[0, 1, 2].map(item => (
                  <SkeletonLine className={item === 1 ? 'w-4/5' : 'w-full'} key={item} />
                ))}
              </li>
            ) : notifications.list.isError ? (
              <li className={styles.empty}>
                <Button
                  appearance="subtle"
                  size="small"
                  onClick={() => void notifications.list.refetch()}>
                  {copy('加载失败，点击重试', 'Could not load. Retry')}
                </Button>
              </li>
            ) : items.length === 0 ? (
              <li className={styles.empty}>
                <Text size={300}>{copy('暂无通知', 'No notifications')}</Text>
              </li>
            ) : (
              items.map(item => {
                const body = item.body[lang] || item.body.en || item.body.zh
                const canExpand = item.kind === 'member_role_changed' && body.includes('\n')
                const isExpanded = expandedNotificationID === item.id
                return (
                  <li
                    className={mergeClasses(styles.item, !item.is_read && styles.unreadItem)}
                    key={item.id}>
                    <button
                      className={styles.itemButton}
                      type="button"
                      onClick={() => void openNotification(item)}>
                      <span className={mergeClasses(styles.icon, toneClass[item.severity])}>
                        {notificationIcon(item)}
                      </span>
                      <div className={styles.itemContent}>
                        <div className={styles.itemHeading}>
                          <Text className={styles.itemTitle} size={300} weight="semibold">
                            {item.title[lang] || item.title.en || item.title.zh}
                          </Text>
                          <Text className={styles.itemTime} size={200}>
                            {relativeNotificationTime(item.created_at, lang)}
                          </Text>
                        </div>
                        <Text
                          className={mergeClasses(
                            styles.itemBody,
                            isExpanded && styles.expandedItemBody
                          )}
                          size={200}>
                          {body}
                        </Text>
                      </div>
                      {!item.is_read ? (
                        <span aria-hidden="true" className={styles.unreadDot} />
                      ) : null}
                    </button>
                    {canExpand ? (
                      <div className={styles.itemDetailsAction}>
                        <Button
                          appearance="subtle"
                          aria-expanded={isExpanded}
                          size="small"
                          onClick={() => void toggleNotificationDetails(item)}>
                          {isExpanded
                            ? copy('收起权限变化', 'Hide permission changes')
                            : copy('查看权限变化', 'View permission changes')}
                        </Button>
                      </div>
                    ) : null}
                  </li>
                )
              })
            )}
          </ul>
          {showConsoleFooter ? (
            <div className={styles.footer}>
              <Button
                appearance="transparent"
                className={`${styles.footerButton} ${apigoCompactButtonLayoutClass}`}
                size="small"
                onClick={() => {
                  setOpen(false)
                  navigate('/workspace/overview')
                }}>
                {copy('打开工作空间 →', 'Open Workspace →')}
              </Button>
            </div>
          ) : null}
        </PopoverSurface>
      </Popover>
    </AppThemeSurface>
  )
}

export function TopNavigation({ variant = 'site' }: { variant?: 'site' | 'console' } = {}) {
  const { copy } = useI18n()
  const { isAuthenticated } = useAuth()
  const { workspace } = useWorkspace()
  const navigate = useNavigate()
  const items = useNavItems(isAuthenticated)
  const location = useLocation()
  const [isOpen, setIsOpen] = useState(false)
  const [lastPath, setLastPath] = useState(location.pathname)
  const isDocsPage = location.pathname === '/docs' || location.pathname.startsWith('/docs/')
  const isConsoleVariant = variant === 'console'

  if (lastPath !== location.pathname) {
    setLastPath(location.pathname)
    if (isOpen) setIsOpen(false)
  }

  return (
    <header
      data-nav-layout={variant}
      className={`site-nav-glass inset-x-0 top-0 z-40 ${
        isConsoleVariant ? 'sticky hidden min-[1080px]:block' : 'fixed'
      }`}
      style={{ height: 'var(--site-header-offset, 64px)' }}>
      <div className="site-nav-shell flex h-full items-center gap-4">
        <div className="flex shrink-0 items-center gap-4">
          <BrandMark />
        </div>
        <div className="ml-auto flex min-w-0 items-center gap-3 self-stretch">
          <nav
            aria-label={copy('主导航', 'Main navigation')}
            className="hidden h-full items-center gap-1 min-[1080px]:flex">
            {items.map(item =>
              item.documentNavigation ? (
                <a
                  key={item.to}
                  aria-current={isDocsPage ? 'page' : undefined}
                  className={`site-navigation-item group relative inline-flex shrink-0 h-full items-center whitespace-nowrap px-4 text-[15px] font-semibold transition-colors ${
                    isDocsPage ? 'text-accent-600' : 'text-ink-700 hover:text-accent-600'
                  }`}
                  href={item.to}>
                  <NavigationItemLabel item={item} />
                  <span
                    aria-hidden="true"
                    className={`pointer-events-none absolute inset-x-2 -bottom-px h-[3px] origin-center transition-transform duration-200 ease-out ${
                      isDocsPage
                        ? 'scale-x-100 bg-accent-500 shadow-[0_0_10px_rgba(120,90,220,0.55)]'
                        : 'scale-x-0 bg-accent-500/55 group-hover:scale-x-100'
                    }`}
                  />
                </a>
              ) : (
                <NavLink
                  key={item.to}
                  className={({ isActive }) =>
                    `site-navigation-item group relative inline-flex shrink-0 h-full items-center whitespace-nowrap px-4 text-[15px] font-semibold transition-colors ${
                      isActive ? 'text-accent-600' : 'text-ink-700 hover:text-accent-600'
                    }`
                  }
                  end={
                    item.to === '/chat' ||
                    item.to === '/models' ||
                    item.to === '/enterprise'
                  }
                  to={item.to}>
                  {({ isActive }) => (
                    <>
                      <NavigationItemLabel item={item} />
                      <span
                        aria-hidden="true"
                        className={`pointer-events-none absolute inset-x-2 -bottom-px h-[3px] origin-center transition-transform duration-200 ease-out ${
                          isActive
                            ? 'scale-x-100 bg-accent-500 shadow-[0_0_10px_rgba(120,90,220,0.55)]'
                            : 'scale-x-0 bg-accent-500/55 group-hover:scale-x-100'
                        }`}
                      />
                    </>
                  )}
                </NavLink>
              )
            )}
          </nav>
          <DisplayPreferencesControl />
          {isAuthenticated ? (
            <>
              <NotificationBell />
              <div className="hidden min-[1320px]:block">
                <CurrentWorkspaceBadge workspace={workspace} />
              </div>
              <UserMenuControl />
            </>
          ) : (
            <AppThemeSurface
              className="hidden min-[1080px]:block"
              style={{ background: 'transparent' }}>
              <Button appearance="primary" onClick={() => navigate('/login')}>
                {copy('登录', 'Sign in')}
              </Button>
            </AppThemeSurface>
          )}
          <button
            aria-label={isOpen ? copy('关闭菜单', 'Close menu') : copy('打开菜单', 'Open menu')}
            className="site-navigation-menu-trigger glass-button inline-flex h-11 w-11 items-center justify-center text-ink-700 hover:text-accent-500 min-[1080px]:hidden"
            type="button"
            onClick={() => setIsOpen(prev => !prev)}>
            {isOpen ? <X className="h-4 w-4" /> : <Menu className="h-4 w-4" />}
          </button>
        </div>
      </div>

      {isOpen ? (
        <div className="absolute inset-x-0 top-full site-nav-glass min-[1080px]:hidden">
          <div className="site-nav-shell flex flex-col gap-1 py-3">
            {items.map(item =>
              item.documentNavigation ? (
                <a
                  key={item.to}
                  aria-current={isDocsPage ? 'page' : undefined}
                  className={`flex min-h-11 items-center px-3 py-2.5 text-sm font-medium transition ${
                    isDocsPage ? 'bg-accent-50 text-accent-600' : 'text-ink-700 hover:bg-ink-100'
                  }`}
                  href={item.to}>
                  <NavigationItemLabel item={item} />
                </a>
              ) : (
                <NavLink
                  key={item.to}
                  className={({ isActive }) =>
                    `flex min-h-11 items-center px-3 py-2.5 text-sm font-medium transition ${
                      isActive ? 'bg-accent-50 text-accent-600' : 'text-ink-700 hover:bg-ink-100'
                    }`
                  }
                  end={
                    item.to === '/chat' ||
                    item.to === '/models' ||
                    item.to === '/enterprise'
                  }
                  to={item.to}>
                  <NavigationItemLabel item={item} />
                </NavLink>
              )
            )}
            {isAuthenticated ? null : (
              <AppThemeSurface style={{ background: 'transparent', marginTop: 4 }}>
                <Button
                  appearance="primary"
                  style={{ width: '100%', minHeight: 44 }}
                  onClick={() => {
                    navigate('/login')
                    setIsOpen(false)
                  }}>
                  {copy('登录', 'Sign in')}
                </Button>
              </AppThemeSurface>
            )}
          </div>
        </div>
      ) : null}
    </header>
  )
}
