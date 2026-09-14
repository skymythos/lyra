import assert from 'node:assert/strict'
import test from 'node:test'
import type { PlatformModel } from '@/api/endpoints/workspaceSupply'
import { compareDecimal, filterCatalog, priceLabel } from './platformModelCatalog'

const model = (slug: string, provider: string, protocol: string, input: number, price: string): PlatformModel => ({
  id: slug, model_id: `${slug}-id`, display_name: slug, protocols: [protocol],
  providers: [{ id: provider, name: provider, enabled: true }], provider_count: 1,
  max_input_tokens: input, max_output_tokens: 4096,
  employee_input_price: price, employee_output_price: '2', employee_cached_input_price: '0.25', enabled: true
})
const models = [
  model('alpha/shared', 'alpha', 'openai_responses', 128000, '9007199254740992.000000001'),
  model('beta/shared', 'beta', 'anthropic_messages', 64000, '9007199254740992.000000002'),
  model('beta/small', 'beta', 'openai_responses', 8000, '0.000000001')
]
const empty = { search: '', providers: [], protocols: [], modalities: [], minInput: 0, sort: 'id' as const, descending: false }

test('catalog intersects provider, protocol, capacity and canonical model search', () => {
  assert.deepEqual(filterCatalog(models, { ...empty, search: 'SHARED', providers: ['beta'], protocols: ['anthropic_messages'], minInput: 64000 }).map(m => m.id), ['beta/shared'])
  assert.equal(filterCatalog(models, { ...empty, providers: ['beta'], protocols: ['openai_responses'], minInput: 16000 }).length, 0)
  assert.equal(filterCatalog(models, { ...empty, search: 'responses' }).length, 2)
  assert.equal(filterCatalog(models, { ...empty, providers: ['alpha', 'beta'] }).length, 3)
})

test('modality filter matches any selected modality and treats missing as text-only', () => {
  const multimodal = [
    { ...models[0], modalities: ['text', 'image'] },
    { ...models[1], modalities: ['audio'] },
    models[2]
  ]
  assert.deepEqual(filterCatalog(multimodal, { ...empty, modalities: ['image'] }).map(m => m.id), ['alpha/shared'])
  assert.deepEqual(
    filterCatalog(multimodal, { ...empty, modalities: ['text', 'audio'] }).map(m => m.id),
    ['alpha/shared', 'beta/shared', 'beta/small']
  )
  assert.equal(filterCatalog(multimodal, { ...empty, modalities: ['video'] }).length, 0)
  // Unknown stored values never match; an all-unknown list falls back to text.
  assert.equal(filterCatalog([{ ...models[0], modalities: ['hologram'] }], { ...empty, modalities: ['text'] }).length, 1)
})

test('price sorting and formatting preserve amounts beyond floating-point precision', () => {
  assert.ok(compareDecimal('9007199254740992.000000001', '9007199254740992.000000002') < 0)
  assert.equal(compareDecimal('0001.20', '1.2000'), 0)
  assert.equal(priceLabel('0.000000001'), '$0.000000001')
  assert.equal(priceLabel('1.500000000'), '$1.50')
  assert.equal(priceLabel(''), '—')
  assert.deepEqual(filterCatalog(models, { ...empty, sort: 'employee_input_price', descending: true }).map(m => m.id), ['beta/shared', 'alpha/shared', 'beta/small'])
})

test('capacity filter excludes unknown values and does not mutate the source array', () => {
  const original = models.map(m => m.id)
  filterCatalog(models, { ...empty, sort: 'employee_input_price' })
  assert.deepEqual(models.map(m => m.id), original)
  assert.equal(filterCatalog([{ ...models[0], max_input_tokens: 0 }], { ...empty, minInput: 16000 }).length, 0)
})
