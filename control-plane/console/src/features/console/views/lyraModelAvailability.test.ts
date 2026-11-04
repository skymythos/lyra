import assert from 'node:assert/strict'
import test from 'node:test'
import type { WorkspaceSupplyModel, WorkspaceSupplyOffer, WorkspaceSupplyProvider } from '@/api/endpoints/workspaceSupply'
import { availableLyraModels } from './lyraModelAvailability'

const protocol = 'openai_chat_completions'
const provider: WorkspaceSupplyProvider = { id: 'p', name: 'Provider', protocol: 'openai', slug: 'p', vendor: '', protocols: [], base_url: '', api_key_configured: true, enabled: true, available_balance: '0.000000000000000001', created_at: '', updated_at: '' }
const offer: WorkspaceSupplyOffer = { id: 'o', model_id: 'm', provider_id: 'p', provider_name: 'Provider', protocols: [protocol], upstream_model: 'm', input_price: '0', output_price: '0', cached_input_price: '0', weight: 1, max_input_tokens: 0, max_output_tokens: 0, enabled: true, created_at: '', updated_at: '' }
const model: WorkspaceSupplyModel = { id: 'm', slug: 'model', display_name: 'Model', employee_input_price: '0', employee_output_price: '0', employee_cached_input_price: '0', offers: [offer], created_at: '', updated_at: '' }

const choices = (models: WorkspaceSupplyModel[], providers: WorkspaceSupplyProvider[]) => availableLyraModels(models, providers, protocol).map(item => item.slug)

test('only funded, enabled and credentialed providers make their offers available', () => {
  assert.deepEqual(choices([model], [provider]), ['model'])
  for (const changes of [{ enabled: false }, { api_key_configured: false }, { available_balance: '0.000000000000000000' }, { available_balance: '-0.01' }]) {
    assert.deepEqual(choices([model], [{ ...provider, ...changes }]), [])
  }
  assert.deepEqual(choices([model], []), [])
})

test('a model requires a matching enabled, positive-weight offer, and excludes Lyra models', () => {
  for (const changes of [{ enabled: false }, { weight: 0 }, { weight: -1 }, { protocols: ['anthropic_messages'] }, { provider_id: 'other' }]) {
    assert.deepEqual(choices([{ ...model, offers: [{ ...offer, ...changes }] }], [provider]), [])
  }
  assert.deepEqual(choices([{ ...model, slug: 'lyra/nested' }], [provider]), [])
  assert.deepEqual(choices([{ ...model, offers: [{ ...offer, enabled: false }, offer] }], [provider]), ['model'])
})
