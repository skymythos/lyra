import {
  CreditCard,
  KeyRound,
  LayoutDashboard,
  LogOut,
  ScrollText,
  User
} from 'lucide-react'
import {
  Menu,
  MenuDivider,
  MenuItem,
  MenuList,
  MenuPopover,
  MenuTrigger
} from '@/components/ui/menu'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { useState } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'

import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { getUserPrimaryIdentifier, useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { trackEvent } from '@/lib/analytics'
import { usePlatform } from '@/state/PlatformContext'

interface UserMenuControlProps {
  className?: string
  trackingLocation?: string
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
  className,
  trackingLocation = 'consoleTopBar'
}: UserMenuControlProps) {
  const navigate = useNavigate()
  const location = useLocation()
  const { copy } = useI18n()
  const { isAuthenticated, logout, user } = useAuth()
  const { isAdmin } = usePlatform()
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

  // Labels mirror the sidebar navigation so both surfaces stay in sync.
  const quickLinks = [
    ...(isAdmin
      ? [
          {
            to: '/workspace/overview',
            icon: LayoutDashboard,
            label: copy('总览', 'Overview')
          }
        ]
      : []),
    { to: '/workspace/api-keys', icon: KeyRound, label: copy('API 密钥', 'API Keys') },
    { to: '/workspace/logs', icon: ScrollText, label: copy('调用日志', 'Call Logs') },
    { to: '/workspace/billing', icon: CreditCard, label: copy('消费账单', 'Usage billing') },
    { to: '/workspace/profile', icon: User, label: copy('个人信息', 'Profile') }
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
            className="inline-flex h-9 w-9 items-center justify-center rounded-full border border-ink-200 bg-[var(--surface)] transition-colors hover:border-accent-500"
            type="button">
            <span
              className="inline-flex h-7 w-7 items-center justify-center rounded-full text-[11px] font-bold tracking-wide text-white"
              style={{ background: 'var(--grad)' }}>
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
            {quickLinks.map(item => (
              <MenuItem
                icon={<item.icon className="h-4 w-4" />}
                key={item.to}
                onClick={() => openConsolePath(item.to)}>
                {item.label}
              </MenuItem>
            ))}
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
