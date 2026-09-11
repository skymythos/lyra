export function canRevealAPIKeySecret(isAdmin: boolean, capability: boolean | undefined): boolean {
  return typeof capability === 'boolean' ? capability : isAdmin
}
