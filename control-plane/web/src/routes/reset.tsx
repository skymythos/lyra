import Page from '@/pages/PasswordResetPage'
import { PrivateBoundary } from '@/framework/private-boundary'
export default function Route() {
  return (
    <PrivateBoundary mode="open">
      <Page />
    </PrivateBoundary>
  )
}
