import { ArrowUpRight } from 'lucide-react'
import { Link as RouterLink } from 'react-router-dom'

import { Button } from '@/components/ui/button'
import { Navigation24Regular } from '@/components/ui/icons'
import { useI18n } from '@/i18n/I18nProvider'
import { OPEN_SOURCE_DOCS_URL, OPEN_SOURCE_SITE_URL } from '@/lib/seo'

import { DisplayPreferencesControl } from './DisplayPreferencesControl'
import { UserMenuControl } from './UserMenuControl'

interface ConsoleTopBarProps {
  onOpenNavigation: () => void
}

function ExternalLink({ href, label }: { href: string; label: string }) {
  return (
    <a
      className="inline-flex h-8 shrink-0 items-center gap-1 rounded-lg px-2.5 text-[13px] font-medium text-ink-600 transition-colors hover:bg-accent-50 hover:text-accent-600"
      href={href}
      rel="noreferrer"
      target="_blank">
      {label}
      <ArrowUpRight aria-hidden="true" className="h-3.5 w-3.5 opacity-55" />
    </a>
  )
}

/**
 * Glass header shown above the console shell on every breakpoint. It carries the
 * brand mark on the left, and on the right the open-source website and docs
 * links grouped with the display preferences and account menu that used to
 * live in the sidebar footer.
 */
export function ConsoleTopBar({ onOpenNavigation }: ConsoleTopBarProps) {
  const { copy } = useI18n()

  return (
    <header className="site-nav-glass sticky top-0 z-40 flex h-14 items-center">
      <div className="site-nav-shell flex h-full min-w-0 items-center gap-3">
        <RouterLink
          aria-label="Lyra"
          className="flex shrink-0 items-center rounded-md"
          to="/workspace/api-keys">
          <img
            alt="Lyra"
            className="h-6 w-auto select-none dark:brightness-[1.7]"
            draggable={false}
            src="/images/brand/lyra-logo.png"
          />
        </RouterLink>

        <div className="ml-auto flex shrink-0 items-center gap-1">
          <nav
            aria-label={copy('外部链接', 'External links')}
            className="hidden shrink-0 items-center gap-0.5 sm:flex">
            <ExternalLink href={OPEN_SOURCE_SITE_URL} label={copy('官网', 'Website')} />
            <ExternalLink href={OPEN_SOURCE_DOCS_URL} label={copy('文档', 'Docs')} />
          </nav>
          <DisplayPreferencesControl />
          <UserMenuControl />
          <Button
            appearance="subtle"
            aria-label={copy('打开菜单', 'Open menu')}
            className="!h-9 !w-9 !min-w-9 !rounded-full !border-0 !bg-transparent !p-0 !text-ink-700 !shadow-none hover:!bg-accent-50 hover:!text-accent-600 min-[1080px]:!hidden"
            icon={<Navigation24Regular />}
            onClick={onOpenNavigation}
          />
        </div>
      </div>
    </header>
  )
}
