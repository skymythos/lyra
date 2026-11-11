import assert from 'node:assert/strict'
import { test } from 'node:test'
import { decisionModelIssue, flatRetailClearIssue, flatRetailEdit, isSupplyPrice } from './decisionValidation'
import type { WorkspaceSupplyOffer } from '@/api/endpoints/workspaceSupply'

const offer = (protocols: string[]) => ({protocols} as WorkspaceSupplyOffer)
test('untouched flat retail is omitted and explicit clear and zero remain distinct', () => {
  assert.equal(flatRetailEdit(null, false), undefined)
  assert.equal(flatRetailEdit(null, true), null)
  assert.equal(flatRetailEdit('0', true), '0')
})
test('clearing flat retail requires known, disabled offer contracts', () => {
  const flat = {cache_write_pricing_contract:'flat_total_v1'} as WorkspaceSupplyOffer
  const disabled = {cache_write_pricing_contract:''} as WorkspaceSupplyOffer
  const legacy = {} as WorkspaceSupplyOffer
  assert.equal(flatRetailClearIssue([flat], null), 'required')
  assert.equal(flatRetailClearIssue([legacy], null), 'unknown')
  assert.equal(flatRetailClearIssue([disabled], null), null)
  assert.equal(flatRetailClearIssue([flat], '0'), null)
  assert.equal(flatRetailClearIssue([flat], undefined), null)
})
test('supply decimal validation matches accepted bounded JSON numeric strings', () => {
  for (const price of ['0','0.00','1','10.0001']) assert.equal(isSupplyPrice(price),true,price)
  for (const price of ['00','01','-1','.5','1.','1e3','1'.repeat(129)]) assert.equal(isSupplyPrice(price),false,price)
})
test('existing decision offers require text, zero retail output and OpenAI write price', () => {
  const base = {offers:[offer(['openai_decisions'])],modalities:['text'],outputPrice:'0.00',cacheWritePrice:'0'}
  assert.equal(decisionModelIssue(base),null)
  assert.equal(decisionModelIssue({...base,modalities:['image']}),'text')
  assert.equal(decisionModelIssue({...base,outputPrice:'1'}),'output')
  assert.equal(decisionModelIssue({...base,cacheWritePrice:null}),'write')
  assert.equal(decisionModelIssue({...base,offers:[offer(['typesafe_systemone'])],cacheWritePrice:null}),null)
  assert.equal(decisionModelIssue({...base,offers:[offer(['openai_responses'])],modalities:['image'],outputPrice:'1',cacheWritePrice:null}),null)
})
