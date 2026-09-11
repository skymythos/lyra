import './TopNavigation.styles.css'
import {
  Menu,
  X
} from 'lucide-react'
import { useState } from 'react'
import { Link as RouterLink, NavLink, useLocation, useNavigate } from 'react-router-dom'

import { Button } from '@/components/ui/button'

import { useAuth } from '@/state/AuthContext'
import { useI18n } from '@/i18n/I18nProvider'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { usePlatform } from '@/state/PlatformContext'

import { DisplayPreferencesControl } from './DisplayPreferencesControl'
import { UserMenuControl } from './UserMenuControl'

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

export function TopNavigation({ variant = 'site' }: { variant?: 'site' | 'console' } = {}) {
  const { copy } = useI18n()
  const { isAuthenticated } = useAuth()
  usePlatform()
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
