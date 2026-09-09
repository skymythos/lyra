import {
  BarChart3,
  CreditCard,
  KeyRound,
  LayoutDashboard,
  LogOut,
  Mail,
  ScrollText,
  Split,
  Users
} from 'lucide-react'
import { Menu, MenuDivider, MenuGroup, MenuGroupHeader, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'

import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { getUserPrimaryIdentifier, useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { trackEvent } from '@/lib/analytics'
import { useWorkspace } from '@/state/WorkspaceContext'
import { workspacePermissions } from '@/lib/workspacePermissions'

interface UserMenuControlProps {
  className?: string
  trackingLocation?: string
  variant?: 'site' | 'consoleHeader'
}

function getAvatarMonogram(name: string) {
  return name
    .trim()
    .split(/\s+/)
    .slice(0, 2)
    .map(part => part.charAt(0).toUpperCase())
    .join('')
}

export function UserMenuControl({
  className = 'hidden md:block',
  trackingLocation = 'header',
  variant = 'site'
}: UserMenuControlProps) {
  const navigate = useNavigate()
  const location = useLocation()
  const { copy } = useI18n()
  const { isAuthenticated, logout, user } = useAuth()
  const { workspace } = useWorkspace()
  const [isOpen, setIsOpen] = useState(false)
  const [lastPath, setLastPath] = useState(location.pathname)

  if (lastPath !== location.pathname) {
    setLastPath(location.pathname)
    if (isOpen) {
      setIsOpen(false)
    }
  }

  if (!isAuthenticated || !user) {
    return null
  }

  async function handleLogout() {
    await logout()
    trackEvent('logout_click', { location: trackingLocation })
    setIsOpen(false)
    navigate('/login', { replace: true })
  }

  function openConsolePath(path: string) {
    setIsOpen(false)
    navigate(path)
  }

  const permissions = workspace ? workspacePermissions(workspace) : null
  const consoleShortcuts = [
    { to: '/workspace/api-keys', icon: KeyRound, label: copy('API Keys', 'API Keys') },
    { to: '/workspace/usage', icon: BarChart3, label: copy('用量', 'Usage') },
    ...(permissions?.canViewBilling
      ? [{ to: '/workspace/billing', icon: CreditCard, label: copy('账单', 'Billing') }]
      : []),
    { to: '/workspace/routing', icon: Split, label: copy('路由', 'Routing') },
    { to: '/workspace/logs', icon: ScrollText, label: copy('日志', 'Logs') },
    { to: '/workspace/invitations', icon: Mail, label: copy('我的邀请', 'My invitations') },
    ...(workspace?.type === 'enterprise' && permissions?.canManageWorkspace
      ? [{ to: '/workspace/company', icon: Users, label: copy('企业信息', 'Company') }]
      : [])
  ]

  return (
    <AppThemeSurface className={className} style={{ background: 'transparent' }}>
      <Menu
        open={isOpen}
        positioning={{ align: 'end', offset: 8, position: 'below' }}
        onOpenChange={(_, data) => setIsOpen(data.open)}>
        <MenuTrigger disableButtonEnhancement>
          <button
            aria-label={copy('打开账户菜单', 'Open account menu')}
            className={`inline-flex h-9 w-9 items-center justify-center transition ${
              variant === 'consoleHeader'
                ? 'rounded-full border-0 bg-accent-100 hover:bg-accent-200'
                : 'border border-ink-200 bg-[var(--surface)] hover:border-accent-500'
            }`}
            type="button">
            <span
              className={`inline-flex items-center justify-center text-[11px] font-bold tracking-wide ${
                variant === 'consoleHeader'
                  ? 'h-9 w-9 rounded-full text-accent-700'
                  : 'h-7 w-7 text-white'
              }`}
              style={variant === 'consoleHeader' ? undefined : { background: 'var(--grad)' }}>
              {getAvatarMonogram(user.name)}
            </span>
          </button>
        </MenuTrigger>

        <MenuPopover className="w-[244px] max-w-[calc(100vw-24px)]">
          <div className="flex flex-col gap-0.5 px-3 py-2.5">
            <Text size={300} weight="semibold">
              {user.name}
            </Text>
            <Text truncate size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {getUserPrimaryIdentifier(user)}
            </Text>
          </div>

          <MenuDivider />
          <MenuList>
            <MenuItem
              icon={<LayoutDashboard className="h-4 w-4" />}
              onClick={() => openConsolePath('/workspace/overview')}>
              {copy('工作空间', 'Workspace')}
            </MenuItem>

            <MenuDivider />
            <MenuGroup>
              <MenuGroupHeader>{copy('快捷跳转', 'Quick links')}</MenuGroupHeader>
              {consoleShortcuts.map(item => (
                <MenuItem
                  icon={<item.icon className="h-4 w-4" />}
                  key={item.to}
                  onClick={() => openConsolePath(item.to)}>
                  {item.label}
                </MenuItem>
              ))}
            </MenuGroup>

            <MenuDivider />
            <MenuItem icon={<LogOut className="h-4 w-4" />} onClick={handleLogout}>
              {copy('登出', 'Logout')}
            </MenuItem>
          </MenuList>
        </MenuPopover>
      </Menu>
    </AppThemeSurface>
  )
}
