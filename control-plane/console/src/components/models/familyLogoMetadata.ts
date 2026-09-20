import { FAMILY_LOGO, resolveModelFamilyPresentationKey } from '../../content/apigoModels'

const MONOCHROME_LOGO_SOURCES = new Set([
  '/images/llm/openai.svg',
  '/images/llm/anthropic.svg',
  '/images/llm/grok.svg',
  '/images/llm/kimi.svg',
  '/images/llm/zai.svg',
  '/images/llm/meta.svg',
  '/images/llm/baidu.svg',
  '/images/llm/tencent.svg',
  '/images/llm/microsoft.svg'
])

export function getFamilyLogoSource(family: string): string | null {
  const key = resolveModelFamilyPresentationKey(family)
  const exact = FAMILY_LOGO[key]
  if (exact) return exact

  const normalized = key.trim().toLocaleLowerCase()
  if (!normalized) return null
  for (const [name, source] of Object.entries(FAMILY_LOGO)) {
    if (!source) continue
    const known = name.toLocaleLowerCase()
    if (normalized === known || normalized.startsWith(`${known} `)) return source
  }
  return null
}

export function isMonochromeFamilyLogo(family: string): boolean {
  const source = getFamilyLogoSource(family)
  return source ? isMonochromeLogoSource(source) : false
}

export function isMonochromeLogoSource(source: string): boolean {
  return MONOCHROME_LOGO_SOURCES.has(source)
}
