import assert from 'node:assert/strict'
import test from 'node:test'
import type { ProviderCatalogModel } from '@/api/endpoints/workspaceSupply'
import {
  buildCatalogGroups,
  catalogSelectionState,
  classifyCatalogModelType,
  invertCatalogIds,
  toggleCatalogIds
} from './catalogModelPicker'

const sampleModels: ProviderCatalogModel[] = [
  { id: 'gpt-5', name: 'GPT-5', protocols: ['openai_chat_completions'], manufacturer: 'OpenAI' },
  {
    id: 'o3-mini',
    name: 'o3-mini',
    protocols: ['openai_responses'],
    manufacturer: 'OpenAI'
  },
  {
    id: 'deepseek-r1',
    name: 'DeepSeek R1',
    protocols: ['openai_chat_completions'],
    manufacturer: 'DeepSeek'
  },
  {
    id: 'text-embedding-3-large',
    name: 'text-embedding-3-large',
    protocols: ['openai_embeddings'],
    manufacturer: 'OpenAI'
  },
  {
    id: 'gpt-image-1',
    name: 'GPT Image 1',
    protocols: ['openai_chat_completions'],
    manufacturer: 'OpenAI'
  },
  {
    id: 'whisper-1',
    name: 'Whisper v1',
    protocols: ['openai_chat_completions'],
    manufacturer: 'OpenAI'
  },
  {
    id: 'decision-guard',
    name: 'Decision Guard',
    protocols: ['openai_decisions'],
    manufacturer: 'ApiGo'
  },
  {
    id: 'custom-unknown',
    name: 'Custom Unknown',
    protocols: ['openai_chat_completions']
  }
]

const typeLabels = {
  chat: 'Chat',
  reasoning: 'Reasoning',
  embedding: 'Embedding',
  multimodal: 'Image & Video',
  audio: 'Audio & Speech',
  decision: 'Decision'
}

test('classifyCatalogModelType covers all six operational categories', () => {
  assert.equal(classifyCatalogModelType(sampleModels[0]), 'chat')
  assert.equal(classifyCatalogModelType(sampleModels[1]), 'reasoning')
  assert.equal(classifyCatalogModelType(sampleModels[2]), 'reasoning')
  assert.equal(classifyCatalogModelType(sampleModels[3]), 'embedding')
  assert.equal(classifyCatalogModelType(sampleModels[4]), 'multimodal')
  assert.equal(classifyCatalogModelType(sampleModels[5]), 'audio')
  assert.equal(classifyCatalogModelType(sampleModels[6]), 'decision')
  assert.equal(classifyCatalogModelType(sampleModels[7]), 'chat')
})

test('buildCatalogGroups orders type buckets, puts Other last for manufacturers, and filters by query', () => {
  const byType = buildCatalogGroups(sampleModels, 'type', '', typeLabels)
  assert.deepEqual(
    byType.map(group => group.key),
    ['chat', 'reasoning', 'embedding', 'multimodal', 'audio', 'decision']
  )
  assert.deepEqual(byType[0].ids, ['gpt-5', 'custom-unknown'])
  assert.deepEqual(byType[1].ids, ['o3-mini', 'deepseek-r1'])

  const byMaker = buildCatalogGroups(sampleModels, 'manufacturer', '', { __other__: 'Other' })
  assert.deepEqual(
    byMaker.map(group => group.key),
    ['ApiGo', 'DeepSeek', 'OpenAI', '__other__']
  )
  assert.equal(byMaker[3].label, 'Other')

  const searched = buildCatalogGroups(sampleModels, 'type', 'deepseek', typeLabels)
  assert.equal(searched.length, 1)
  assert.equal(searched[0].key, 'reasoning')
  assert.deepEqual(searched[0].ids, ['deepseek-r1'])
})

test('buildCatalogGroups tracks imported status, places unimported rows first, and excludes imported IDs from selectableIds', () => {
  const imported = new Set(['gpt-5', 'whisper-1', 'decision-guard'])
  const allGroups = buildCatalogGroups(
    sampleModels,
    'manufacturer',
    '',
    { __other__: 'Other' },
    { importedIds: imported, importFilter: 'all' }
  )
  const openai = allGroups.find(group => group.key === 'OpenAI')
  assert.ok(openai)
  // Unimported OpenAI models appear before imported ones.
  assert.deepEqual(openai.ids, [
    'o3-mini',
    'text-embedding-3-large',
    'gpt-image-1',
    'gpt-5',
    'whisper-1'
  ])
  assert.deepEqual(openai.selectableIds, ['o3-mini', 'text-embedding-3-large', 'gpt-image-1'])
  assert.equal(openai.importedCount, 2)

  // Selecting or inverting a category never adds imported IDs.
  const selectedOpenAI = toggleCatalogIds(new Set(), openai.selectableIds)
  assert.deepEqual([...selectedOpenAI], ['o3-mini', 'text-embedding-3-large', 'gpt-image-1'])
  const invertedOpenAI = invertCatalogIds(new Set(['o3-mini']), openai.selectableIds)
  assert.deepEqual([...invertedOpenAI].sort(), ['gpt-image-1', 'text-embedding-3-large'])

  const unimportedOnly = buildCatalogGroups(
    sampleModels,
    'manufacturer',
    '',
    { __other__: 'Other' },
    { importedIds: imported, importFilter: 'unimported' }
  )
  assert.equal(unimportedOnly.some(group => group.key === 'ApiGo'), false)

  const importedOnly = buildCatalogGroups(
    sampleModels,
    'manufacturer',
    '',
    { __other__: 'Other' },
    { importedIds: imported, importFilter: 'imported' }
  )
  assert.deepEqual(
    importedOnly.map(group => group.key),
    ['ApiGo', 'OpenAI']
  )
  assert.deepEqual(importedOnly[1].selectableIds, [])
})

test('catalogSelectionState, toggleCatalogIds, and invertCatalogIds preserve non-target selections', () => {
  const initial = new Set(['gpt-5', 'decision-guard'])
  assert.equal(catalogSelectionState(['o3-mini', 'deepseek-r1'], initial), false)
  assert.equal(catalogSelectionState(['gpt-5', 'custom-unknown'], initial), 'mixed')
  assert.equal(catalogSelectionState(['decision-guard'], initial), true)

  const toggledOn = toggleCatalogIds(initial, ['gpt-5', 'custom-unknown'])
  assert.deepEqual([...toggledOn].sort(), ['custom-unknown', 'decision-guard', 'gpt-5'])

  const toggledOff = toggleCatalogIds(toggledOn, ['gpt-5', 'custom-unknown'])
  assert.deepEqual([...toggledOff], ['decision-guard'])

  const inverted = invertCatalogIds(new Set(['gpt-5', 'decision-guard']), ['gpt-5', 'custom-unknown'])
  assert.deepEqual([...inverted].sort(), ['custom-unknown', 'decision-guard'])
  // Original set remains unchanged.
  assert.deepEqual([...initial].sort(), ['decision-guard', 'gpt-5'])
})
