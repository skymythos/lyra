export const PROFILE_PATH = '/workspace/profile'
export const PROFILE_SECURITY_PATH = '/workspace/profile#security'
export const PROFILE_ACCOUNT_LINKING_PATH = '/workspace/profile#account-linking'

export function legacySecurityRedirect(search: string): string {
  return `${PROFILE_PATH}${search}#security`
}

export function appendSearchBeforeHash(path: string, search: URLSearchParams): string {
  const hashIndex = path.indexOf('#')
  const pathname = hashIndex >= 0 ? path.slice(0, hashIndex) : path
  const hash = hashIndex >= 0 ? path.slice(hashIndex) : ''
  const query = search.toString()
  return `${pathname}${query ? `?${query}` : ''}${hash}`
}

export function oauthLinkCompletionPath(redirect: string, search: URLSearchParams): string {
  const target = redirect === PROFILE_PATH ? PROFILE_ACCOUNT_LINKING_PATH : redirect
  return appendSearchBeforeHash(target, search)
}
