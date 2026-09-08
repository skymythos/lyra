import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode
} from 'react'

import {
  getDocumentLanguage,
  getLocalizedText,
  resolveInitialLocale,
  SUPPORTED_LOCALES,
  type Locale
} from './locale'

export type { Locale } from './locale'

const STORAGE_KEY = 'tidemind.locale'
const LOCALE_SEQUENCE = [...SUPPORTED_LOCALES]

export type CopyFn = (zh: string, en: string) => string

interface I18nContextValue {
  locale: Locale
  setLocale: (locale: Locale) => void
  toggleLocale: () => void
  copy: CopyFn
}

const I18nContext = createContext<I18nContextValue | null>(null)

interface I18nProviderProps {
  children: ReactNode
  initialLocale?: Locale
}

export function I18nProvider({ children, initialLocale }: I18nProviderProps) {
  const [locale, setStoredLocale] = useState<Locale>(initialLocale ?? 'en')
  const [ready, setReady] = useState(false)

  const setLocale = useCallback((next: Locale) => {
    const path = window.location.pathname
    const base = path.replace(/^\/zh(?=\/|$)/, '') || '/'
    const localized =
      /^\/(?:models(?:\/|$)|pricing$|enterprise$|token-factory$|legal\/)/.test(base) || base === '/'
    if (localized) {
      const target = next === 'zh' ? '/zh' + (base === '/' ? '' : base) : base
      if (target !== path) {
        window.location.assign(target + window.location.search + window.location.hash)
        return
      }
    }
    setStoredLocale(next)
  }, [])

  useEffect(() => {
    try {
      setStoredLocale(
        initialLocale ?? resolveInitialLocale(window.localStorage.getItem(STORAGE_KEY))
      )
    } catch {
      setStoredLocale(initialLocale ?? 'en')
    }
    setReady(true)
  }, [initialLocale])

  useEffect(() => {
    if (!ready) return
    try {
      window.localStorage.setItem(STORAGE_KEY, locale)
    } catch {
      /* Unavailable storage does not affect the page language. */
    }
    document.documentElement.lang = getDocumentLanguage(locale)
  }, [locale, ready])

  const toggleLocale = useCallback(() => {
    setLocale(LOCALE_SEQUENCE[(LOCALE_SEQUENCE.indexOf(locale) + 1) % LOCALE_SEQUENCE.length])
  }, [locale, setLocale])

  const copy = useCallback(
    (zh: string, en: string) => {
      return getLocalizedText(locale, { zh, en })
    },
    [locale]
  )

  const value = useMemo<I18nContextValue>(
    () => ({
      locale,
      setLocale,
      toggleLocale,
      copy
    }),
    [copy, locale, toggleLocale, setLocale]
  )

  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
}

export function useI18n() {
  const context = useContext(I18nContext)

  if (!context) {
    throw new Error('useI18n must be used within I18nProvider')
  }

  return context
}
