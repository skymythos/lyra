export const SUPPORTED_LOCALES = ['zh', 'en'] as const

export type Locale = (typeof SUPPORTED_LOCALES)[number]

export const DEFAULT_LOCALE: Locale = 'en'

export interface LocalizedText {
  zh: string
  en: string
}

const DOCUMENT_LANGUAGE_MAP: Record<Locale, string> = {
  zh: 'zh-CN',
  en: 'en'
}

const INTL_LOCALE_MAP: Record<Locale, string> = {
  zh: 'zh-CN',
  en: 'en-US'
}

export function isLocale(value: string): value is Locale {
  return SUPPORTED_LOCALES.includes(value as Locale)
}

export function resolveInitialLocale(savedLocale: string | null | undefined): Locale {
  return savedLocale && isLocale(savedLocale) ? savedLocale : DEFAULT_LOCALE
}

export function getDocumentLanguage(locale: Locale) {
  return DOCUMENT_LANGUAGE_MAP[locale]
}

export function getIntlLocale(locale: Locale) {
  return INTL_LOCALE_MAP[locale]
}

export function toUserLocale(locale: Locale): 'zh-CN' | 'en-US' {
  return locale === 'zh' ? 'zh-CN' : 'en-US'
}

export function fromUserLocale(locale: 'zh-CN' | 'en-US'): Locale {
  return locale === 'zh-CN' ? 'zh' : 'en'
}

export function getLocalizedText(locale: Locale, value: LocalizedText) {
  return locale === 'zh' ? value.zh : value.en
}
