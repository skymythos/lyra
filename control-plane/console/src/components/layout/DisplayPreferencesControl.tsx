import './DisplayPreferencesControl.styles.css'
import { Button } from '@/components/ui/button'
import { Menu, MenuItemRadio, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { mergeClasses } from '@/components/ui/utils'
import { Globe2, Monitor, Moon, Sun } from 'lucide-react'
import type { ReactNode } from 'react'

import { useI18n, type CopyFn, type Locale } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { AppThemeSurface } from '@/components/providers/AppThemeSurface'
import { useAuth } from '@/state/AuthContext'
import { useTheme, type ThemeMode } from '@/theme/ThemeProvider'

const LOCALE_OPTIONS: Array<{
  value: Locale
  short: string
  native: string
  caption: string
}> = [
  { value: 'zh', short: '中', native: '中文', caption: '简体中文' },
  { value: 'en', short: 'EN', native: 'English', caption: 'English (US)' }
]

const useStyles = () =>
  ({
    surface: 'apigo-components-layout-displaypreferencescontrol-0-surface'
  }) as const

function getThemeOptions(copy: CopyFn): Array<{
  value: ThemeMode
  label: string
  caption: string
  icon: ReactNode
}> {
  return [
    {
      value: 'light',
      label: copy('浅色', 'Light'),
      caption: copy('始终浅色', 'Always light'),
      icon: <Sun className="h-4 w-4" />
    },
    {
      value: 'dark',
      label: copy('深色', 'Dark'),
      caption: copy('始终深色', 'Always dark'),
      icon: <Moon className="h-4 w-4" />
    },
    {
      value: 'auto',
      label: copy('自动', 'Auto'),
      caption: copy('按当地时间', 'Local time'),
      icon: <Monitor className="h-4 w-4" />
    }
  ]
}

function useLocaleSelection() {
  const { copy, locale, setLocale } = useI18n()
  const { isAuthenticated, updateLocale } = useAuth()

  const selectLocale = (nextLocale: Locale) => {
    setLocale(nextLocale)
    if (isAuthenticated) {
      // The Website locale is a local user choice. Persisting it to the account is best-effort
      // and must never roll the interface back when the API is unavailable.
      void updateLocale(toUserLocale(nextLocale)).catch(() => undefined)
    }
  }

  return { copy, locale, selectLocale }
}

export function DisplayPreferencesControl() {
  const { copy, locale, selectLocale } = useLocaleSelection()
  const { mode, setMode, effective } = useTheme()
  const styles = useStyles()
  const activeLocale = LOCALE_OPTIONS.find(option => option.value === locale) ?? LOCALE_OPTIONS[0]
  const siteLocaleOptions = [
    activeLocale,
    ...LOCALE_OPTIONS.filter(option => option.value !== activeLocale.value)
  ]
  const themeOptions = getThemeOptions(copy)
  const activeTheme = themeOptions.find(option => option.value === mode) ?? themeOptions[2]
  const effectiveIcon =
    effective === 'dark' ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />
  const localeIcon = (
    <span
      aria-hidden="true"
      className="inline-flex h-4 min-w-4 items-center justify-center text-[10px] font-bold leading-none tracking-[-0.03em]">
      {activeLocale.short}
    </span>
  )
  const triggerClassName =
    '!h-9 !w-9 !min-w-9 !rounded-full !border-0 !bg-transparent !p-0 !text-ink-700 !shadow-none hover:!bg-accent-50 hover:!text-accent-600'
  const menuClassName = 'min-w-[168px] max-w-[calc(100vw-24px)]'

  return (
    <AppThemeSurface style={{ background: 'transparent', display: 'inline-flex', gap: 4 }}>
      <Menu
        checkedValues={{ theme: [mode] }}
        positioning={{ align: 'end', offset: 8, position: 'below' }}
        onCheckedValueChange={(_, data) => {
          const nextMode = data.checkedItems[0]
          if (nextMode === 'light' || nextMode === 'dark' || nextMode === 'auto') {
            setMode(nextMode)
          }
        }}>
        <MenuTrigger disableButtonEnhancement>
          <Button
            appearance="subtle"
            aria-label={`${copy('主题', 'Theme')} · ${activeTheme.label}`}
            className={triggerClassName}
            icon={effectiveIcon}
            title={`${copy('主题', 'Theme')} · ${activeTheme.label}`}
          />
        </MenuTrigger>
        <MenuPopover className={mergeClasses(styles.surface, menuClassName)}>
          <MenuList>
            {themeOptions.map(option => (
              <MenuItemRadio
                icon={<span>{option.icon}</span>}
                key={option.value}
                name="theme"
                value={option.value}>
                {option.label}
              </MenuItemRadio>
            ))}
          </MenuList>
        </MenuPopover>
      </Menu>

      <Menu
        checkedValues={{ locale: [locale] }}
        positioning={{ align: 'end', offset: 8, position: 'below' }}
        onCheckedValueChange={(_, data) => {
          const nextLocale = data.checkedItems[0]
          if (LOCALE_OPTIONS.some(option => option.value === nextLocale)) {
            selectLocale(nextLocale as Locale)
          }
        }}>
        <MenuTrigger disableButtonEnhancement>
          <Button
            appearance="subtle"
            aria-label={`${copy('语言', 'Language')} · ${activeLocale.native}`}
            className={triggerClassName}
            icon={localeIcon}
            title={`${copy('语言', 'Language')} · ${activeLocale.native}`}
          />
        </MenuTrigger>
        <MenuPopover className={mergeClasses(styles.surface, menuClassName)}>
          <MenuList>
            {siteLocaleOptions.map(option => (
              <MenuItemRadio key={option.value} name="locale" value={option.value}>
                {option.native}
              </MenuItemRadio>
            ))}
          </MenuList>
        </MenuPopover>
      </Menu>
    </AppThemeSurface>
  )
}

export function ConsoleDisplayPreferences() {
  const { copy, locale, selectLocale } = useLocaleSelection()
  const { mode, setMode, effective } = useTheme()
  const styles = useStyles()
  const activeLocale = LOCALE_OPTIONS.find(option => option.value === locale) ?? LOCALE_OPTIONS[0]
  const themeOptions = getThemeOptions(copy)
  const activeTheme = themeOptions.find(option => option.value === mode) ?? themeOptions[2]
  const effectiveIcon =
    effective === 'dark' ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />
  const triggerClassName =
    '!min-w-0 !flex-1 !justify-start !gap-2 !border !border-ink-200 !bg-[var(--surface)] !text-ink-700 !shadow-none hover:!border-accent-300 hover:!bg-[var(--surface-2)]'
  const menuClassName = 'w-[220px] max-w-[calc(100vw-24px)]'

  return (
    <div className="flex w-full gap-2">
      <Menu
        checkedValues={{ theme: [mode] }}
        positioning={{ align: 'start', offset: 8, position: 'above' }}
        onCheckedValueChange={(_, data) => {
          const nextMode = data.checkedItems[0]
          if (nextMode === 'light' || nextMode === 'dark' || nextMode === 'auto') {
            setMode(nextMode)
          }
        }}>
        <MenuTrigger disableButtonEnhancement>
          <Button
            appearance="subtle"
            aria-label={`${copy('主题', 'Theme')} · ${activeTheme.label}`}
            className={triggerClassName}
            icon={effectiveIcon}
            title={`${copy('主题', 'Theme')} · ${activeTheme.label}`}>
            <span className="truncate">{activeTheme.label}</span>
          </Button>
        </MenuTrigger>
        <MenuPopover className={mergeClasses(styles.surface, menuClassName)}>
          <MenuList>
            {themeOptions.map(option => (
              <MenuItemRadio
                icon={<span>{option.icon}</span>}
                key={option.value}
                name="theme"
                secondaryContent={option.caption}
                value={option.value}>
                {option.label}
              </MenuItemRadio>
            ))}
          </MenuList>
        </MenuPopover>
      </Menu>

      <Menu
        checkedValues={{ locale: [locale] }}
        positioning={{ align: 'end', offset: 8, position: 'above' }}
        onCheckedValueChange={(_, data) => {
          const nextLocale = data.checkedItems[0]
          if (LOCALE_OPTIONS.some(option => option.value === nextLocale)) {
            selectLocale(nextLocale as Locale)
          }
        }}>
        <MenuTrigger disableButtonEnhancement>
          <Button
            appearance="subtle"
            aria-label={`${copy('语言', 'Language')} · ${activeLocale.native}`}
            className={triggerClassName}
            icon={<Globe2 className="h-4 w-4" />}
            title={`${copy('语言', 'Language')} · ${activeLocale.native}`}>
            <span className="truncate">{activeLocale.native}</span>
          </Button>
        </MenuTrigger>
        <MenuPopover className={mergeClasses(styles.surface, menuClassName)}>
          <MenuList>
            {LOCALE_OPTIONS.map(option => (
              <MenuItemRadio
                icon={<span className="text-xs font-bold tracking-wide">{option.short}</span>}
                key={option.value}
                name="locale"
                secondaryContent={option.caption}
                value={option.value}>
                {option.native}
              </MenuItemRadio>
            ))}
          </MenuList>
        </MenuPopover>
      </Menu>
    </div>
  )
}
