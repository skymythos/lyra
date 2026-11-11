import assert from 'node:assert/strict'
import { test } from 'node:test'
import { requiredCacheWriteTtls, ttlPricesValid, ttlRetailClearUnsafe } from './cacheWriteTtl'
import type { WorkspaceSupplyOffer } from '@/api/endpoints/workspaceSupply'

test('TTL contracts require both prices for every actual upstream tier', () => {
  assert.deepEqual(requiredCacheWriteTtls(['anthropic_messages', 'openai_responses']), ['5m', '1h', '30m', '12h'])
  assert.equal(requiredCacheWriteTtls(['openai_chat_completions', 'anthropic_messages']), null)
  assert.equal(requiredCacheWriteTtls([]), null)
  const purchase = { cache_write_5m_price:'0', cache_write_1h_price:'1' }
  const retail = { employee_cache_write_5m_price:'0', employee_cache_write_1h_price:'2' }
  assert.equal(ttlPricesValid(['anthropic_messages'], purchase, retail), true)
  assert.equal(ttlPricesValid(['anthropic_messages', 'openai_responses'], purchase, retail), false)
  assert.equal(ttlPricesValid(['anthropic_messages'], purchase, {...retail, employee_cache_write_1h_price:null}), false)
})

test('clearing tier retail is safe only when no relevant or unknown contract exists', () => {
  const offer = (contract: string | undefined, protocols: string[]) => ({cache_write_pricing_contract:contract, protocols} as WorkspaceSupplyOffer)
  assert.equal(ttlRetailClearUnsafe([offer('ttl_split_v1',['anthropic_messages'])], '5m'), true)
  assert.equal(ttlRetailClearUnsafe([offer('ttl_split_v1',['anthropic_messages'])], '30m'), false)
  assert.equal(ttlRetailClearUnsafe([offer('ttl_split_v1',[])], '30m'), true)
  assert.equal(ttlRetailClearUnsafe([offer(undefined,[])], '5m'), true)
  assert.equal(ttlRetailClearUnsafe([offer('future_mode',[])], '5m'), true)
  assert.equal(ttlRetailClearUnsafe([offer('flat_total_v1',['openai_chat_completions'])], '5m'), false)
})
