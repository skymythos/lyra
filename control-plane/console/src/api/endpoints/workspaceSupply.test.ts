import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  normalizeProviderBaseURLs,
  providerBaseURLs
} from '../../features/console/views/providerConfiguration'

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

test('supply reads are platform-scoped, uncached and abortable', () => {
  assert.match(source, /workspaceSupplyProviders\(signal\?: AbortSignal\)/)
  assert.match(source, /workspaceSupplyModels\(signal\?: AbortSignal\)/)
  assert.match(source, /cache: 'no-store', signal/)
  assert.doesNotMatch(source, /workspace_id/)
})

test('logical model prices and provider offer procurement fields stay separated', () => {
  const offerInterface = source
    .split('export interface WorkspaceSupplyOffer {')[1]
    .split('export interface WorkspaceSupplyModel {')[0]
  assert.match(source, /interface WorkspaceSupplyModel[\s\S]*employee_input_price: string/)
  assert.match(offerInterface, /weight: number/)
  assert.doesNotMatch(offerInterface, /employee_input_price/)
  assert.doesNotMatch(offerInterface, /priority: number/)
  assert.match(source, /workspaceSupplyResetModelAffinity/)
  assert.match(source, /'\/api\/v1\/supply\/model-affinities\/reset'/)
})

test('member catalog uses a distinct safe projection and admin mutations use its numeric model ID', () => {
  const catalog = source
    .split('export interface PlatformModel {')[1]
    .split('export function platformModels')[0]
  assert.match(catalog, /id: string/)
  assert.match(catalog, /model_id: string/)
  assert.match(catalog, /providers: Array<\{ id: string; name: string; enabled: boolean \}>/)
  assert.match(catalog, /max_input_tokens: number/)
  assert.doesNotMatch(catalog, /offers:/)
  assert.doesNotMatch(catalog, /upstream_model/)
  assert.doesNotMatch(catalog, /\n  input_price:/)
})

test('provider credit requires the domain idempotency key in its request body', () => {
  assert.match(source, /idempotency_key: string/)
  assert.match(source, /workspaceSupplyCreditProvider/)
  assert.match(source, /idempotent: false/)
})

test('supply view invalidates drafts and in-flight reads when its workspace or mode changes', () => {
  assert.match(viewSource, /requestGeneration\.current \+= 1/)
  assert.match(viewSource, /setProviderDraft\(null\)/)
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

test('catalog import uses the implemented route and requires an explicit logical model binding', () => {
  assert.match(source, /'\/api\/v1\/supply\/providers\/import'/)
  assert.match(source, /apiPost<\{ items: WorkspaceSupplyModel\[\] \}>/)
  assert.match(viewSource, /input_price: model\.input_price \?\? ''/)
  assert.match(viewSource, /model_id: ''/)
  assert.match(viewSource, /选择已有逻辑模型/)
  assert.doesNotMatch(viewSource, /input_price: model\.input_price \?\? '0'/)
})

test('catalog import never expands protocols beyond the catalog declaration', () => {
  assert.match(viewSource, /protocols: \[\.\.\.model\.protocols\]/)
  assert.match(viewSource, /filter\(model => model\.protocols\.length > 0\)/)
  assert.doesNotMatch(
    viewSource,
    /model\.protocols\.length \? model\.protocols : provider\.protocols/
  )
})

test('provider base URLs remain independent and trim empty optional endpoints', () => {
  assert.deepEqual(
    normalizeProviderBaseURLs({
      openai: ' https://openai.example/v1 ',
      anthropic: 'https://anthropic.example',
      gemini: ' '
    }),
    {
      openai: 'https://openai.example/v1',
      anthropic: 'https://anthropic.example'
    }
  )
})

test('legacy provider URL maps only to its actual family and explicit maps win', () => {
  assert.deepEqual(
    providerBaseURLs({ protocol: 'anthropic', base_url: 'https://legacy.example' }),
    { anthropic: 'https://legacy.example' }
  )
  assert.deepEqual(
    providerBaseURLs({
      protocol: 'openai',
      base_url: 'https://legacy.example',
      base_urls: { gemini: 'https://gemini.example' }
    }),
    { gemini: 'https://gemini.example' }
  )
  assert.deepEqual(
    providerBaseURLs({ protocol: 'openai', base_url: 'https://legacy.example', base_urls: {} }),
    {}
  )
})
