import { Navigate, useSearchParams } from 'react-router-dom'

import { normalizeSafeRedirect } from '@/lib/safeRedirect'

// The one-time administrator initialization now lives on the sign-in card.
// Keep the historical path as a compatibility redirect for bookmarks.
export default function Route() {
  const [params] = useSearchParams()
  const redirect = encodeURIComponent(normalizeSafeRedirect(params.get('redirect')))
  return <Navigate replace to={`/login?redirect=${redirect}`} />
}
