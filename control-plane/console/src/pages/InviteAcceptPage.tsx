import { Navigate, useSearchParams } from 'react-router-dom'

/**
 * Compatibility bridge for invitation links sent before the account-level
 * invitations page became the canonical destination.
 */
export default function InviteAcceptPage() {
  const [searchParams] = useSearchParams()
  const token = searchParams.get('token')?.trim() ?? ''
  const destination = token
    ? `/workspace/invitations?token=${encodeURIComponent(token)}`
    : '/workspace/invitations'

  return <Navigate replace to={destination} />
}
