export type AuthCardMode = 'login' | 'setup'

// Decides which card the sign-in page renders: a platform that has never been
// bootstrapped gets the one-time administrator initialization card instead of
// the login form. The card swap is unconditional, so initialization cannot be
// skipped or dismissed.
export function resolveAuthCardMode(required: boolean): AuthCardMode {
  return required ? 'setup' : 'login'
}
