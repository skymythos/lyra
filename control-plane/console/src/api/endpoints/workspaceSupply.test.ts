import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  normalizeProviderBaseURLs,
  providerBaseURLs
} from '../../features/console/views/providerConfiguration'
import { USE_SUPPLY_MOCK } from '../../features/console/views/supplyMockData'

const source = readFileSync(new URL('./workspaceSupply.ts', import.meta.url), 'utf8')
const viewSource = readFileSync(
  new URL('../../features/console/views/SupplyView.tsx', import.meta.url),
  'utf8'
)
const mockSource = readFileSync(
  new URL('../../features/console/views/supplyMockData.ts', import.meta.url),
  'utf8'
)

test('supply mock is disabled without a build-time flag', () => {
  assert.equal(USE_SUPPLY_MOCK, false)
})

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
  assert.doesNotMatch(source, /model-affinities/)
})

test('member catalog uses a distinct safe projection and admin mutations use its numeric model ID', () => {
  const catalog = source
    .split('export interface PlatformModel {')[1]
    .split('export function platformModels')[0]
  assert.match(catalog, /id: string/)
  assert.match(catalog, /model_id: string/)
  assert.match(
    catalog,
    /providers: Array<\{ id: string; name: string; enabled: boolean; protocols\?: string\[\] \}>/
  )
  assert.match(catalog, /max_input_tokens: number/)
  assert.match(catalog, /modalities\?: string\[\]/)
  assert.doesNotMatch(catalog, /offers:/)
  assert.doesNotMatch(catalog, /upstream_model/)
  assert.doesNotMatch(catalog, /\n  input_price:/)
})

test('model dialog requires at least one modality and submits them with the payload', () => {
  assert.match(source, /interface WorkspaceSupplyModel[\s\S]*modalities\?: string\[\]/)
  assert.match(source, /workspaceSupplyUpsertModel\(input: \{[\s\S]*modalities\?: string\[\]/)
  // New models default to text; editing echoes the stored modalities, and the
  // submit path rejects an empty selection before calling the API.
  assert.match(viewSource, /modalities: \['text'\]/)
  assert.match(viewSource, /normalizeModalities\(model\.modalities\)/)
  assert.match(viewSource, /请至少选择一种模态。/)
  assert.match(viewSource, /Select at least one modality\./)
})

test('provider templates endpoint is uncached and the view pre-fills drafts from presets', () => {
  assert.match(source, /workspaceSupplyProviderTemplates\(signal\?: AbortSignal\)/)
  assert.match(source, /'\/api\/v1\/supply\/provider-templates'/)
  assert.match(source, /interface SupplyProviderTemplate[\s\S]*base_urls: ProviderBaseURLs/)
  // The upsert payload carries the vendor so preset providers keep their origin.
  assert.match(source, /vendor\?: string/)
  // The template picker comes before the create drawer, with a fixed custom card.
  assert.match(viewSource, /'workspaceSupplyProviderTemplates'/)
  assert.match(viewSource, /vendor: 'custom'/)
  assert.match(viewSource, /选择供应商模板/)
  assert.match(viewSource, /Choose a provider template/)
  assert.match(viewSource, /uniqueProviderName\(template\.name, providers\)/)
  assert.match(viewSource, /vendor: template\.key/)
  // Preset hints surface in the drawer: API key placeholder and docs link.
  assert.match(viewSource, /createTemplate\?\.key_hint/)
  assert.match(viewSource, /createTemplate\?\.docs_url/)
  // The providers table lists plain names with no vendor icon; VendorIcon
  // renders only in the template picker cards.
  const providersTableSource = viewSource.split('function ProvidersTable')[1]
  assert.doesNotMatch(providersTableSource, /VendorIcon/)
  assert.match(viewSource, /<VendorIcon[\s\S]*?vendor=\{template\.key\}/)
})

test('provider credit requires the domain idempotency key in its request body', () => {
  assert.match(source, /idempotency_key: string/)
  assert.match(source, /workspaceSupplyCreditProvider/)
  assert.match(source, /idempotent: false/)
})

test('supply delete endpoints exist and the dead pricing route is gone', () => {
  assert.match(source, /workspaceSupplyDeleteProvider/)
  assert.match(source, /'\/api\/v1\/supply\/providers\/delete'/)
  assert.match(source, /workspaceSupplyDeleteModel/)
  assert.match(source, /'\/api\/v1\/supply\/models\/delete'/)
  assert.match(source, /workspaceSupplyDeleteOffer/)
  assert.match(source, /'\/api\/v1\/supply\/model-offers\/delete'/)
  assert.doesNotMatch(source, /platform\/models\/pricing/)
  // The view wires delete confirmations for providers, models and offers.
  assert.match(viewSource, /confirmDeleteProvider/)
  assert.match(viewSource, /confirmDeleteModel/)
  assert.match(viewSource, /realSupply\.workspaceSupplyDeleteOffer\(offer\.id,/)
  assert.match(viewSource, /删除供应商/)
  assert.match(viewSource, /Delete provider/)
  // The ledger page filters by provider and time range, then paginates client-side.
  assert.match(viewSource, /LEDGER_PAGE_SIZE = 10/)
  assert.match(viewSource, /setLedgerFilter/)
  assert.match(viewSource, /DateTimeRangePicker/)
  assert.match(viewSource, /ledgerTimeRange/)
  // Calling prices replace the old employee-price copy.
  assert.match(viewSource, /调用价格（\$\/M）/)
  assert.doesNotMatch(viewSource, /员工价/)
  // The standalone model dialog is edit-only: creation is unified into the
  // shared offer dialog, so its submit button always saves.
  assert.match(viewSource, /title=\{copy\('编辑模型', 'Edit model'\)\}/)
  assert.match(viewSource, /\? copy\('保存中…', 'Saving…'\) : copy\('保存', 'Save'\)/)
})

test('the new-model entry opens the exact same dialog as manual add', () => {
  // The supply-models "New model" button opens the shared offer dialog with
  // no pre-picked provider and no divergent mode flag: identical fields and
  // required rules as the provider drawer's manual add.
  assert.match(
    viewSource,
    /function openCreateModel\(\) \{[\s\S]*?setOfferDraft\(\{ \.\.\.emptyOffer\(''\) \}\)/
  )
  assert.doesNotMatch(viewSource, /modelFirst/)
  assert.doesNotMatch(viewSource, /offerModelFirst/)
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
  // Failed requests and operations open the shared centered error dialog;
  // validation guidance stays inline via DialogError.
  assert.match(viewSource, /from '@\/components\/ui\/ErrorDialog'/)
  assert.match(viewSource, /<ErrorDialog error=\{operationError\} onClose=\{\(\) => setOperationError\(null\)\} \/>/)
  assert.match(viewSource, /setOperationError\(requestError\(cause, copy\)\)/)
  assert.match(viewSource, /function isPositiveDecimal/)
  assert.match(viewSource, /amount: creditAmount/)
  assert.doesNotMatch(viewSource, /amount: Number\(creditAmount\)/)
})

test('catalog import uses the implemented route and binds each row to a logical model', () => {
  assert.match(source, /'\/api\/v1\/supply\/providers\/import'/)
  assert.match(source, /apiPost<\{ items: WorkspaceSupplyModel\[\] \}>/)
  assert.match(viewSource, /input_price: model\.input_price \?\? ''/)
  assert.match(viewSource, /model_id: sameSlug \? sameSlug\.id : `new:\$\{sanitizeSlug\(model\.id\)\}`/)
  assert.match(viewSource, /绑定已有模型/)
  // The wizard keeps blank prices editable; the import payload floors them to 0.
  assert.match(viewSource, /input_price: draft\.input_price \|\| '0'/)
})

test('import views retain discovered capabilities and manual offers can narrow their protocols', () => {
  const upsertInput = source
    .split('export function workspaceSupplyUpsertOffer(input: {')[1]
    .split('}) {')[0]
  assert.match(upsertInput, /protocols\?: string\[\]/)
  const importModel = source
    .split('export interface ProviderCatalogImportModel {')[1]
    .split('\n}')[0]
  assert.match(importModel, /protocols\?: string\[\]/)
  assert.match(importModel, /from_catalog\?: boolean/)
  assert.match(importModel, /unverified_protocols\?: string\[\]/)
  assert.doesNotMatch(viewSource, /DEFAULT_OFFER_PROTOCOLS/)
  assert.match(viewSource, /function derivedOfferProtocols\(/)
  assert.match(viewSource, /\/embedding\/i\.test\(upstreamModel\)/)
  assert.match(viewSource, /catalogProtocolSelection\(pending\.catalogModel, pending\.offer\.protocols \?\? \[\]\)/)
  assert.match(viewSource, /catalogProtocolSelection\(model, draft\.protocols\)/)
  assert.equal((viewSource.match(/protocols: model\.protocols,/g) ?? []).length, 2)
  assert.match(viewSource, /filter\(model => !boundUpstream\.has\(model\.id\)\)/)
  assert.match(viewSource, /input_price: model\.input_price \?\? '0'/)
  // The mock import narrows with the same intersection as the mock upsert.
  assert.match(mockSource, /item\.protocols && item\.protocols\.length > 0/)
  assert.match(viewSource, /model\.protocol_evidence\?\.\[protocol\] !== false/)
})

test('staged offers render as an editable table and flag assumed prices until edited', () => {
  // The warning flag is set only when the catalog omitted every price field.
  assert.match(
    viewSource,
    /priceAssumed:\s*model\.input_price == null && model\.output_price == null && model\.cached_input_price == null/
  )
  // Saving from the edit dialog counts as operator review and clears the flag.
  assert.match(viewSource, /priceAssumed: false/)
  // Rows expose an explicit edit entry plus the assumed-price warning badge.
  assert.match(viewSource, /点击设置/)
  assert.match(viewSource, /价格未设置/)
  assert.match(viewSource, /openPendingOffer\(pending\)/)
  // Staged and saved offers share one table that renders nothing when empty.
  assert.match(viewSource, /function OfferTable/)
  assert.match(viewSource, /if \(rows\.length === 0\) return null/)
  // The flag lives on the staged wrapper, never in the submitted offer payload.
  assert.doesNotMatch(viewSource, /offer: \{[^}]*priceAssumed/)
})

test('offer dialog exposes endpoint-shape checkboxes narrowed to the provider families', () => {
  // The offer form renders one checkbox per endpoint shape the selected
  // provider's base URLs can serve.
  assert.match(viewSource, /Endpoint Shape（协议）/)
  assert.match(viewSource, /const ENDPOINT_SHAPE_NAME/)
  assert.match(viewSource, /toggleProtocol/)
  // An empty selection means "auto": the backend stores every protocol the
  // provider endpoints serve; switching providers resets the narrowing.
  assert.match(viewSource, /protocols: \[\]/)
  assert.match(viewSource, /provider_id: data\.optionValue \?\? '', protocols: \[\]/)
  // The last checked shape stays locked so the operator cannot submit an
  // empty explicit list, which would silently mean "auto" again.
  assert.match(viewSource, /disabled=\{checked && selectedProtocols\.length === 1\}/)
  // Staged rows render their selected protocols.
  assert.match(viewSource, /protocols: pending\.offer\.protocols \?\? \[\]/)
  // The Base URL family labels still tag the provider endpoint fields.
  assert.match(viewSource, /const PROTOCOL_FAMILY_LABEL: Record<realSupply\.ProviderProtocolFamily, string>/)
  // The offer table keeps its protocols column, rendered from the stored set.
  assert.match(viewSource, /PROTOCOL_SHORT_LABEL\[protocol\] \?\? protocol/)
  assert.match(viewSource, /protocols: offer\.protocols \?\? \[\]/)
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

test('model protocol exposure preserves omitted, null and empty-list requests', async () => {
  const { workspaceSupplyUpsertModel } = await import('./workspaceSupply')
  const originalFetch = globalThis.fetch
  const bodies: Array<Record<string, unknown>> = []
  globalThis.fetch = async (_input, init) => {
    const body = JSON.parse(String(init?.body)) as Record<string, unknown>
    bodies.push(body)
    return Response.json({ code: 0, data: body })
  }
  const base = { id: '1', slug: 'model', display_name: 'Model', employee_input_price: '0', employee_output_price: '0', employee_cached_input_price: '0' }
  try {
    await workspaceSupplyUpsertModel(base, false)
    const inherited = await workspaceSupplyUpsertModel({ ...base, exposed_protocols: null }, false)
    const disabled = await workspaceSupplyUpsertModel({ ...base, exposed_protocols: [] }, false)
    const selected = await workspaceSupplyUpsertModel({ ...base, exposed_protocols: ['openai_responses'] }, false)
    assert.equal('exposed_protocols' in bodies[0], false)
    assert.equal(inherited.exposed_protocols, null)
    assert.deepEqual(disabled.exposed_protocols, [])
    assert.deepEqual(selected.exposed_protocols, ['openai_responses'])
  } finally {
    globalThis.fetch = originalFetch
  }
})

test('decision price and token limit retain omitted, null, zero and explicit values on wire', async () => {
  const { workspaceSupplyUpsertModel, workspaceSupplyUpsertOffer, workspaceSupplyUpsertProvider } = await import('./workspaceSupply')
  const originalFetch = globalThis.fetch
  const bodies: Array<Record<string, unknown>> = []
  globalThis.fetch = async (_input, init) => {
    const body = JSON.parse(String(init?.body)) as Record<string, unknown>
    bodies.push(body)
    return Response.json({ code: 0, data: body })
  }
  const model = { id:'1', slug:'m', display_name:'M', employee_input_price:'0', employee_output_price:'0', employee_cached_input_price:'0' }
  const offer = { id:'2', model_id:'1', provider_id:'3', upstream_model:'m', input_price:'0', output_price:'0', cached_input_price:'0', weight:1, max_input_tokens:100, max_output_tokens:1, enabled:true, protocols:['openai_decisions'] }
  try {
    await workspaceSupplyUpsertModel(model, false)
    await workspaceSupplyUpsertModel({...model, employee_cache_write_price:null, exposed_protocols:['openai_decisions','typesafe_systemone']}, false)
    await workspaceSupplyUpsertModel({...model, employee_cache_write_price:'0'}, false)
    await workspaceSupplyUpsertOffer({...offer, cache_write_price:'0', max_billable_input_tokens:123}, false)
    await workspaceSupplyUpsertOffer({...offer, cache_write_price:null, max_billable_input_tokens:null}, false)
    await workspaceSupplyUpsertProvider({name:'TypeSafe',slug:'typesafe',base_urls:{typesafe:'https://typesafe.example'},enabled:true}, false)
    assert.equal('employee_cache_write_price' in bodies[0],false)
    assert.equal(bodies[1].employee_cache_write_price,null)
    assert.deepEqual(bodies[1].exposed_protocols,['openai_decisions','typesafe_systemone'])
    assert.equal(bodies[2].employee_cache_write_price,'0')
    assert.equal(bodies[3].cache_write_price,'0')
    assert.equal(bodies[3].max_billable_input_tokens,123)
    assert.equal(bodies[4].cache_write_price,null)
    assert.equal(bodies[4].max_billable_input_tokens,null)
    assert.deepEqual(bodies[5].base_urls,{typesafe:'https://typesafe.example'})
  } finally { globalThis.fetch = originalFetch }
})

test('decision bulk import retains explicit protocols, zero write price and ceiling', async () => {
  const { workspaceSupplyImportProviderCatalog } = await import('./workspaceSupply')
  const originalFetch = globalThis.fetch
  let body: Record<string, unknown> = {}
  globalThis.fetch = async (_input, init) => {
    body = JSON.parse(String(init?.body)) as Record<string, unknown>
    return Response.json({code:0,data:{items:[]}})
  }
  try {
    await workspaceSupplyImportProviderCatalog({provider_id:'3',models:[{
      model_slug:'decision',model_display_name:'Decision',upstream_model:'decision',protocols:['openai_decisions'],
      input_price:'1',output_price:'0',cached_input_price:'0',cache_write_price:'0',max_billable_input_tokens:200,
      weight:1,max_input_tokens:1000,max_output_tokens:1,enabled:true
    }]},false)
    const model = (body.models as Array<Record<string, unknown>>)[0]
    assert.deepEqual(model.protocols,['openai_decisions'])
    assert.equal(model.cache_write_price,'0')
    assert.equal(model.max_billable_input_tokens,200)
  } finally { globalThis.fetch = originalFetch }
})

test('catalog import sends confirmed and manually selected protocols to the control plane', async () => {
  const { workspaceSupplyImportProviderCatalog } = await import('./workspaceSupply')
  const originalFetch = globalThis.fetch
  let payload: { models?: unknown[] } = {}
  globalThis.fetch = async (_input, init) => {
    payload = JSON.parse(String(init?.body)) as typeof payload
    return Response.json({ code: 0, data: { items: [] } })
  }
  try {
    const offer = {
      model_slug: 'mixed-model',
      upstream_model: 'mixed-model',
      from_catalog: true,
      protocols: ['anthropic_messages', 'openai_responses'],
      unverified_protocols: ['openai_responses'],
      input_price: '1',
      output_price: '2',
      cached_input_price: '0',
      weight: 1,
      max_input_tokens: 1000,
      max_output_tokens: 100,
      enabled: true
    }
    await workspaceSupplyImportProviderCatalog({ provider_id: 'p', models: [offer] }, false)
    assert.deepEqual(payload.models, [offer])
  } finally { globalThis.fetch = originalFetch }
})

test('in-memory decision import preserves procurement, ceiling and initial retail price', async () => {
  const mock = await import('../../features/console/views/supplyMockData')
  const provider = await mock.workspaceSupplyUpsertProvider({name:'Decision test',slug:'decision-test',base_urls:{openai:'https://example.test/v1'},api_key:'fixture',enabled:true})
  const result = await mock.workspaceSupplyImportProviderCatalog({provider_id:provider.id,models:[{
    model_slug:'fixture-decision',model_display_name:'Fixture decision',upstream_model:'fixture-decision',protocols:['openai_decisions'],
    input_price:'1',output_price:'0',cached_input_price:'0',cache_write_price:'0',max_billable_input_tokens:200,
    weight:1,max_input_tokens:1000,max_output_tokens:1,enabled:true
  }]})
  assert.equal(result.items[0].employee_cache_write_price,'0')
  assert.equal(result.items[0].offers[0].cache_write_price,'0')
  assert.equal(result.items[0].offers[0].max_billable_input_tokens,200)
  assert.deepEqual(result.items[0].offers[0].protocols,['openai_decisions'])
})

test('atomic decision import sends explicit model modalities and independent retail prices', async () => {
  const { workspaceSupplyImportProviderCatalog } = await import('./workspaceSupply')
  const originalFetch = globalThis.fetch
  let body: Record<string, unknown> = {}
  globalThis.fetch = async (_input, init) => { body = JSON.parse(String(init?.body)); return Response.json({code:0,data:{items:[]}}) }
  try {
    await workspaceSupplyImportProviderCatalog({provider_id:'p',models:[{model_slug:'decision',model_display_name:'Decision',model_modalities:['text','image'],employee_input_price:'0',employee_output_price:'0',employee_cached_input_price:'0',employee_cache_write_price:'0.25',upstream_model:'d',protocols:['openai_decisions'],input_price:'1',output_price:'0',cached_input_price:'0',cache_write_price:'0',max_billable_input_tokens:200,max_input_tokens:1000,max_output_tokens:1,weight:1,enabled:true}]},false)
    const item = (body.models as Array<Record<string, unknown>>)[0]
    assert.deepEqual(item.model_modalities,['text','image'])
    assert.equal(item.employee_cache_write_price,'0.25')
    assert.equal(item.cache_write_price,'0')
    assert.equal(item.max_billable_input_tokens,200)
  } finally { globalThis.fetch=originalFetch }
})

test('text flat write pricing stays separate from decision prices and preserves zero and null', async () => {
  const { workspaceSupplyUpsertModel, workspaceSupplyUpsertOffer, workspaceSupplyImportProviderCatalog } = await import('./workspaceSupply')
  const original = globalThis.fetch
  const bodies: Array<Record<string, unknown>> = []
  globalThis.fetch = async (_input,init) => { const body=JSON.parse(String(init?.body)); bodies.push(body); return Response.json({code:0,data:body}) }
  const model={slug:'text',display_name:'Text',employee_input_price:'1',employee_output_price:'2',employee_cached_input_price:'0'}
  const offer={model_id:'m',provider_id:'p',upstream_model:'text',input_price:'1',output_price:'2',cached_input_price:'0',weight:1,max_input_tokens:100,max_output_tokens:10,enabled:true,protocols:['openai_chat_completions']}
  try {
    await workspaceSupplyUpsertModel(model,false)
    await workspaceSupplyUpsertModel({...model,employee_cache_write_flat_price:'0',employee_cache_write_price:null},false)
    await workspaceSupplyUpsertOffer({...offer,cache_write_pricing_contract:'flat_total_v1',cache_write_flat_price:'0',cache_write_price:null},false)
    await workspaceSupplyImportProviderCatalog({provider_id:'p',models:[{...offer,model_id:'m',employee_cache_write_flat_price:null,cache_write_flat_price:'0.25',cache_write_pricing_contract:'flat_total_v1'}]},false)
    assert.equal('employee_cache_write_flat_price' in bodies[0],false)
    assert.equal(bodies[1].employee_cache_write_flat_price,'0')
    assert.equal(bodies[1].employee_cache_write_price,null)
    assert.equal(bodies[2].cache_write_flat_price,'0')
    assert.equal(bodies[2].cache_write_price,null)
    assert.equal(bodies[2].cache_write_pricing_contract,'flat_total_v1')
    const imported=(bodies[3].models as Array<Record<string,unknown>>)[0]
    assert.equal(imported.employee_cache_write_flat_price,null)
    assert.equal(imported.cache_write_flat_price,'0.25')
  } finally {globalThis.fetch=original}
})

test('flat pricing disable and absent legacy fields remain distinct on the wire', async () => {
  const { workspaceSupplyUpsertOffer } = await import('./workspaceSupply')
  const original = globalThis.fetch
  const bodies: Array<Record<string, unknown>> = []
  globalThis.fetch = async (_input,init) => {const body=JSON.parse(String(init?.body)); bodies.push(body); return Response.json({code:0,data:body})}
  const base={id:'o',model_id:'m',provider_id:'p',upstream_model:'m',input_price:'1',output_price:'1',cached_input_price:'0',weight:1,max_input_tokens:100,max_output_tokens:10,enabled:true}
  try {
    await workspaceSupplyUpsertOffer(base,false)
    await workspaceSupplyUpsertOffer({...base,cache_write_pricing_contract:'',cache_write_flat_price:null},false)
    assert.equal('cache_write_pricing_contract' in bodies[0],false)
    assert.equal('cache_write_flat_price' in bodies[0],false)
    assert.equal(bodies[1].cache_write_pricing_contract,'')
    assert.equal(bodies[1].cache_write_flat_price,null)
  } finally {globalThis.fetch=original}
})

test('TTL import and model updates preserve zero, null and omitted tier prices', async () => {
  const { workspaceSupplyImportProviderCatalog, workspaceSupplyUpsertModel } = await import('./workspaceSupply')
  const original = globalThis.fetch
  const bodies: Array<Record<string, unknown>> = []
  globalThis.fetch = async (_input, init) => { const body = JSON.parse(String(init?.body)); bodies.push(body); return Response.json({code:0,data:body}) }
  try {
    await workspaceSupplyUpsertModel({slug:'text',display_name:'Text',employee_input_price:'0',employee_output_price:'0',employee_cached_input_price:'0',employee_cache_write_5m_price:'0',employee_cache_write_1h_price:null},false)
    await workspaceSupplyImportProviderCatalog({provider_id:'p',models:[{model_slug:'text',upstream_model:'text',protocols:['anthropic_messages','openai_responses'],input_price:'1',output_price:'1',cached_input_price:'0',cache_write_pricing_contract:'ttl_split_v1',cache_write_5m_price:'0',cache_write_1h_price:'1',cache_write_30m_price:'2',cache_write_12h_price:'3',employee_cache_write_5m_price:'0',employee_cache_write_1h_price:'1',employee_cache_write_30m_price:'2',employee_cache_write_12h_price:'3',weight:1,max_input_tokens:100,max_output_tokens:10,enabled:true}]},false)
    assert.equal(bodies[0].employee_cache_write_5m_price,'0')
    assert.equal(bodies[0].employee_cache_write_1h_price,null)
    assert.equal('employee_cache_write_30m_price' in bodies[0],false)
    const imported=(bodies[1].models as Array<Record<string,unknown>>)[0]
    assert.equal(imported.cache_write_pricing_contract,'ttl_split_v1')
    assert.equal(imported.cache_write_5m_price,'0')
    assert.equal(imported.employee_cache_write_12h_price,'3')
  } finally { globalThis.fetch=original }
})
