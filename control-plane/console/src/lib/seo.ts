import { useEffect } from 'react'
import { useConsoleConfig } from './consoleConfig'

const DEFAULT_SOCIAL_IMAGE_PATH = '/apigo-logo.png'
const DEFAULT_ROBOTS =
  'index, follow, max-image-preview:large, max-snippet:-1, max-video-preview:large'

/** Open-source project website linked from the console header and drawer. */
export const OPEN_SOURCE_SITE_URL = 'https://opensource.apigo.ai'

/**
 * Docs are published on the project domain as a single tree today; switch to a
 * locale-aware path here once a separate Chinese docs tree exists.
 */
export const OPEN_SOURCE_DOCS_URL = `${OPEN_SOURCE_SITE_URL}/docs/`

function getSiteUrl(configuredSiteUrl?: string) {
  return configuredSiteUrl || window.location.origin
}

function upsertMeta(selector: string, attributes: Record<string, string>) {
  let element = document.head.querySelector<HTMLMetaElement>(selector)

  if (!element) {
    element = document.createElement('meta')
    document.head.appendChild(element)
  }

  Object.entries(attributes).forEach(([key, value]) => {
    element?.setAttribute(key, value)
  })
}

function upsertLink(rel: string, href: string) {
  let element = document.head.querySelector<HTMLLinkElement>(`link[rel="${rel}"]`)

  if (!element) {
    element = document.createElement('link')
    element.rel = rel
    document.head.appendChild(element)
  }

  element.href = href
}

interface PageMetaOptions {
  title: string
  description: string
  path: string
  type?: 'article' | 'website'
  robots?: typeof DEFAULT_ROBOTS | 'noindex, nofollow'
}

export function usePageMeta({
  title,
  description,
  path,
  type = 'website',
  robots = DEFAULT_ROBOTS
}: PageMetaOptions) {
  const { data: consoleConfig } = useConsoleConfig()
  const configuredSiteUrl = consoleConfig?.site_url
  useEffect(() => {
    document.title = title

    const siteUrl = getSiteUrl(configuredSiteUrl)
    const localizedPath = /^\/zh(?:\/|$)/.test(window.location.pathname)
      ? '/zh' + (path === '/' ? '' : path)
      : path
    const absoluteUrl = `${siteUrl}${localizedPath}`
    const socialImageUrl = `${siteUrl}${DEFAULT_SOCIAL_IMAGE_PATH}`

    upsertMeta('meta[name="description"]', { name: 'description', content: description })
    upsertMeta('meta[name="robots"]', { name: 'robots', content: robots })
    upsertMeta('meta[property="og:title"]', { property: 'og:title', content: title })
    upsertMeta('meta[property="og:description"]', {
      property: 'og:description',
      content: description
    })
    upsertMeta('meta[property="og:type"]', { property: 'og:type', content: type })
    upsertMeta('meta[property="og:url"]', { property: 'og:url', content: absoluteUrl })
    upsertMeta('meta[property="og:site_name"]', { property: 'og:site_name', content: 'ApiGo' })
    upsertMeta('meta[property="og:image"]', {
      property: 'og:image',
      content: socialImageUrl
    })
    upsertMeta('meta[property="og:image:alt"]', {
      property: 'og:image:alt',
      content: 'ApiGo'
    })
    upsertMeta('meta[name="twitter:card"]', {
      name: 'twitter:card',
      content: 'summary'
    })
    upsertMeta('meta[name="twitter:title"]', { name: 'twitter:title', content: title })
    upsertMeta('meta[name="twitter:description"]', {
      name: 'twitter:description',
      content: description
    })
    upsertMeta('meta[name="twitter:image"]', {
      name: 'twitter:image',
      content: socialImageUrl
    })
    upsertLink('canonical', absoluteUrl)
  }, [configuredSiteUrl, description, path, robots, title, type])
}
