import { FAMILY_LOGO, resolveModelFamilyPresentationKey } from '../../content/apigoModels'

const MONOCHROME_LOGO_SOURCES = new Set([
  '/images/llm/openai.svg',
  '/images/llm/anthropic.svg',
  '/images/llm/grok.svg',
  '/images/llm/kimi.svg',
  '/images/llm/zai.svg'
])

export function getFamilyLogoSource(family: string): string | null {
  return FAMILY_LOGO[resolveModelFamilyPresentationKey(family)] ?? null
}

export function isMonochromeFamilyLogo(family: string): boolean {
  const source = getFamilyLogoSource(family)
  return source ? isMonochromeLogoSource(source) : false
}

export function isMonochromeLogoSource(source: string): boolean {
  return MONOCHROME_LOGO_SOURCES.has(source)
}
