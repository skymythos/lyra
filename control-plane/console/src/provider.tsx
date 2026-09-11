import type { ReactNode } from 'react'

import { I18nProvider, type Locale } from '@/i18n/I18nProvider'
import { installDevFetchDelay } from '@/lib/devFetchDelay'
import { AuthProvider } from '@/state/AuthContext'
import { PlatformProvider } from '@/state/PlatformContext'
import { QueryProvider } from '@/state/QueryProvider'
import { ThemeProvider } from '@/theme/ThemeProvider'

interface ProviderProps {
  children: ReactNode
  initialLocale?: Locale
}

export function Provider({ children, initialLocale }: ProviderProps) {
  installDevFetchDelay()

  return (
    <ThemeProvider>
      <I18nProvider initialLocale={initialLocale}>
        <QueryProvider>
          <AuthProvider>
            <PlatformProvider>{children}</PlatformProvider>
          </AuthProvider>
        </QueryProvider>
      </I18nProvider>
    </ThemeProvider>
  )
}
