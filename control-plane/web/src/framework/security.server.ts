export function securityHeaders(nonce?: string, hashes: string[] = []) {
  const scripts = [
    "'self'",
    ...(nonce ? [`'nonce-${nonce}'`] : hashes.map(hash => `'sha256-${hash}'`)),
    'https://js.stripe.com',
    'https://*.js.stripe.com',
    'https://checkout.stripe.com',
    'https://maps.googleapis.com',
    'https://challenges.cloudflare.com'
  ].join(' ')
  return {
    'Content-Security-Policy': `default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; form-action 'self' https://checkout.stripe.com; script-src ${scripts}; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https://*.stripe.com https://*.link.com; font-src 'self' data:; connect-src 'self' https://challenges.cloudflare.com https://api.stripe.com https://checkout.stripe.com https://maps.googleapis.com https://link.com https://*.link.com; frame-src https://challenges.cloudflare.com https://js.stripe.com https://*.js.stripe.com https://hooks.stripe.com https://checkout.stripe.com https://link.com https://*.link.com https://www.youtube-nocookie.com; worker-src 'self' blob:`,
    'X-Content-Type-Options': 'nosniff',
    'X-Frame-Options': 'DENY',
    'Referrer-Policy': 'no-referrer',
    'Permissions-Policy':
      'accelerometer=(), autoplay=(), camera=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), usb=(), clipboard-write=(self)'
  }
}
