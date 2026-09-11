import { BootstrapBoundary } from '@/framework/bootstrap-boundary'
import { PrivateBoundary } from '@/framework/private-boundary'
import Page from '@/pages/SetupPage'

export default function Route() {
  return (
    <PrivateBoundary mode="guest">
      <BootstrapBoundary setup>
        <Page />
      </BootstrapBoundary>
    </PrivateBoundary>
  )
}
