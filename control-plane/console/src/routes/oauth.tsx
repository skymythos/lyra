import Page from '@/pages/OAuthCallbackPage'
import { PrivateBoundary } from '@/framework/private-boundary'
export default function Route() {
  return (
    <PrivateBoundary mode="open">
      <Page />
    </PrivateBoundary>
  )
}
