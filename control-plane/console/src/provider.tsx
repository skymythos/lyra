import type { ReactNode } from 'react'
import { ConfigProvider } from 'tdesign-react'
import enUS from 'tdesign-react/es/locale/en_US'
import zhCN from 'tdesign-react/es/locale/zh_CN'

import { I18nProvider, useI18n, type Locale } from '@/i18n/I18nProvider'
import { installDevFetchDelay } from '@/lib/devFetchDelay'
import { AuthProvider } from '@/state/AuthContext'
import { PlatformProvider } from '@/state/PlatformContext'
import { QueryProvider } from '@/state/QueryProvider'
import { ThemeProvider } from '@/theme/ThemeProvider'

interface ProviderProps {
  children: ReactNode
  initialLocale?: Locale
}

function ComponentConfig({ children }: { children: ReactNode }) {
  const { locale } = useI18n()
  return <ConfigProvider globalConfig={locale === 'zh' ? zhCN : enUS}>{children}</ConfigProvider>
}

export function Provider({ children, initialLocale }: ProviderProps) {
  installDevFetchDelay()

  return (
    <ThemeProvider>
      <I18nProvider initialLocale={initialLocale}>
        <ComponentConfig>
        <QueryProvider>
          <AuthProvider>
            <PlatformProvider>{children}</PlatformProvider>
          </AuthProvider>
        </QueryProvider>
        </ComponentConfig>
      </I18nProvider>
    </ThemeProvider>
  )
}
