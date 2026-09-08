export type RouteSkeletonKind =
  'article' | 'auth' | 'chat' | 'marketing' | 'model-detail' | 'models' | 'news' | 'workspace'

export function routeSkeletonKind(pathname: string): RouteSkeletonKind {
  if (pathname.startsWith('/workspace') || pathname.startsWith('/console')) return 'workspace'
  if (pathname === '/chat') return 'chat'
  if (
    pathname === '/login' ||
    pathname.startsWith('/auth/') ||
    pathname === '/enterprise/apply' ||
    pathname === '/enterprise/register'
  ) {
    return 'auth'
  }
  if (/^\/models\/[^/]+/.test(pathname)) return 'model-detail'
  if (pathname === '/models') return 'models'
  if (/^\/news\/[^/]+/.test(pathname) || pathname.startsWith('/legal/')) return 'article'
  if (pathname === '/news') return 'news'
  return 'marketing'
}
