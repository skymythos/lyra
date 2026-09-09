import type { AuthUser, OAuthBinding, OAuthProvider } from '@/api/types'

export function accountHasPassword(user: AuthUser): boolean {
  return user.has_password !== false
}

export function providerBinding(user: AuthUser, provider: OAuthProvider): OAuthBinding | undefined {
  return user.oauth_bindings.find(binding => binding.provider === provider)
}

export function loginMethodCount(user: AuthUser): number {
  return (accountHasPassword(user) ? 1 : 0) + user.oauth_bindings.length
}

export function canUnlinkProvider(user: AuthUser, provider: OAuthProvider): boolean {
  return Boolean(providerBinding(user, provider)) && loginMethodCount(user) > 1
}
