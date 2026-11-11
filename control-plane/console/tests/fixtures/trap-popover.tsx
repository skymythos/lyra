import * as React from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nProvider } from '../../src/i18n/I18nProvider'
import { DateTimeRangePicker } from '../../src/features/console/components/DateTimeRangePicker'
import { ProviderModelPicker } from '../../src/features/console/chat/ProviderModelPicker'
import { Dialog, DialogSurface, DialogTitle } from '../../src/components/ui/dialog'
import type { ChatProviderGroup, ChatSelection } from '../../src/api/endpoints/chat'
import 'tdesign-react/dist/tdesign.css'
import '../../src/styles/globals.css'
const groups: ChatProviderGroup[] = [
  {
    id: 'provider-a',
    name: 'Provider A',
    models: [
      { slug: 'alpha-one', name: 'Alpha One', manufacturer: 'Alpha' },
      { slug: 'alpha-two', name: 'Alpha Two', manufacturer: 'Alpha' }
    ]
  },
  {
    id: 'provider-b',
    name: 'Provider B',
    models: [
      { slug: 'beta-one', name: 'Beta One', manufacturer: 'Beta' },
      { slug: 'beta-two', name: 'Beta Two', manufacturer: 'Beta' }
    ]
  }
]
function Fixture() {
  const [selection, setSelection] = React.useState<ChatSelection>({
    providerId: 'provider-a',
    modelSlug: 'alpha-one'
  })
  const [outer, setOuter] = React.useState(false)
  const [range, setRange] = React.useState({
    preset: '1h' as const,
    from: '2026-11-11T00:00:00Z',
    to: '2026-11-11T01:00:00Z'
  })
  const controls = (
    <>
      <DateTimeRangePicker value={range} onChange={setRange} />
      <ProviderModelPicker
        groups={groups}
        value={selection}
        onChange={setSelection}
        ariaLabel="Choose model"
      />
    </>
  )
  return (
    <>
      <output data-testid="selection">
        {selection.providerId}:{selection.modelSlug}
      </output>
      <button onClick={() => setOuter(true)}>Open outer</button>
      {controls}
      <Dialog open={outer} onOpenChange={(_, data) => setOuter(data.open)}>
        <DialogSurface>
          <DialogTitle>Outer dialog</DialogTitle>
          {controls}
        </DialogSurface>
      </Dialog>
    </>
  )
}
const query = new QueryClient({ defaultOptions: { queries: { retry: false } } })
createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <QueryClientProvider client={query}>
      <I18nProvider initialLocale="en">
        <Fixture />
      </I18nProvider>
    </QueryClientProvider>
  </React.StrictMode>
)
