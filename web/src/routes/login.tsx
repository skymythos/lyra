import Page from '@/pages/LoginPage'
import { PrivateBoundary } from '@/framework/private-boundary'
export default function Route() {
  return (
    <PrivateBoundary mode="guest">
      <Page />
    </PrivateBoundary>
  )
}
