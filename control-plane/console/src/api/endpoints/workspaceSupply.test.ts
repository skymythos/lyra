import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const source = readFileSync(new URL('./workspaceSupply.ts', import.meta.url), 'utf8')
const viewSource = readFileSync(
  new URL('../../features/console/views/SupplyView.tsx', import.meta.url),
  'utf8'
)

test('workspace supply endpoints keep externally encoded IDs and money as strings', () => {
  assert.match(source, /id: string/)
  assert.match(source, /available_balance: string/)
  assert.match(source, /settled_cost: string/)
  assert.match(source, /amount: string/)
})

test('workspace supply reads are explicitly scoped, uncached, and abortable', () => {
  assert.match(source, /workspaceSupplyProviders\(workspace_id: string, signal\?: AbortSignal\)/)
  assert.match(source, /workspaceSupplyModels\(workspace_id: string, signal\?: AbortSignal\)/)
  assert.match(source, /cache: 'no-store', signal/)
  assert.match(source, /withWorkspace: false/)
})

test('provider credit requires the domain idempotency key in its request body', () => {
  assert.match(source, /idempotency_key: string/)
  assert.match(source, /workspaceSupplyCreditProvider/)
  assert.match(source, /idempotent: false/)
})

test('supply view invalidates drafts and in-flight reads when its workspace or mode changes', () => {
  assert.match(viewSource, /requestGeneration\.current \+= 1/)
  assert.match(viewSource, /setProviderDraft\(null\)/)
  assert.match(viewSource, /setModelDraft\(null\)/)
  assert.match(viewSource, /setOfferDraft\(null\)/)
  assert.match(viewSource, /setCreditProvider\(null\)/)
  assert.match(viewSource, /!signal\?\.aborted/)
  assert.match(viewSource, /requestGeneration\.current === generation/)
})

test('supply dialogs render operation errors and do not coerce decimal credits', () => {
  assert.match(viewSource, /function DialogError/)
  assert.match(viewSource, /<DialogError error=\{error\} copy=\{copy\} \/>/)
  assert.match(viewSource, /function isPositiveDecimal/)
  assert.match(viewSource, /amount: creditAmount/)
  assert.doesNotMatch(viewSource, /amount: Number\(creditAmount\)/)
})
