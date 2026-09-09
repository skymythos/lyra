import Page from '@/pages/ConsolePage'
import { PrivateBoundary } from '@/framework/private-boundary'
export default function Route() {
  return (
    <PrivateBoundary mode="auth">
      <Page />
    </PrivateBoundary>
  )
}
