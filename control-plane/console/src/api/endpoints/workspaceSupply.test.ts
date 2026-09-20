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
const mockSource = readFileSync(
  new URL('../../features/console/views/supplyMockData.ts', import.meta.url),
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
  assert.doesNotMatch(source, /model-affinities/)
})

test('member catalog uses a distinct safe projection and admin mutations use its numeric model ID', () => {
  const catalog = source
    .split('export interface PlatformModel {')[1]
    .split('export function platformModels')[0]
  assert.match(catalog, /id: string/)
  assert.match(catalog, /model_id: string/)
  assert.match(catalog, /providers: Array<\{ id: string; name: string; enabled: boolean \}>/)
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

test('offer upsert and catalog import accept an optional protocol narrowing', () => {
  // Both inputs carry an optional protocols field: a non-empty list narrows
  // the URL-derived full set server-side, empty keeps every protocol.
  const upsertInput = source
    .split('export function workspaceSupplyUpsertOffer(input: {')[1]
    .split('}) {')[0]
  assert.match(upsertInput, /protocols\?: string\[\]/)
  const importModel = source
    .split('export interface ProviderCatalogImportModel {')[1]
    .split('\n}')[0]
  assert.match(importModel, /protocols\?: string\[\]/)
  assert.doesNotMatch(viewSource, /DEFAULT_OFFER_PROTOCOLS/)
  // Import drafts prefill with the provider-derived set (including the
  // embedding narrowing the backend applies), the wizard can narrow it per
  // model, and the payload carries the explicit selection.
  assert.match(viewSource, /function derivedOfferProtocols\(/)
  assert.match(viewSource, /\/embedding\/i\.test\(upstreamModel\)/)
  assert.match(viewSource, /derivedOfferProtocols\(providerBaseURLs\(provider\), model\.id\)/)
  assert.match(viewSource, /protocols: draft\.protocols,/)
  assert.match(viewSource, /filter\(model => !boundUpstream\.has\(model\.id\)\)/)
  assert.match(viewSource, /input_price: model\.input_price \?\? '0'/)
  // The mock import narrows with the same intersection as the mock upsert.
  assert.match(mockSource, /item\.protocols && item\.protocols\.length > 0/)
  // The wizard never derives from upstream capability declarations; only the
  // provider's base URLs define the default selection.
  assert.doesNotMatch(
    viewSource,
    /model\.protocols\.length \? model\.protocols : provider\.protocols/
  )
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
  // Staged drafts keep an explicitly narrowed set; otherwise the table
  // falls back to the provider-derived display set.
  assert.match(viewSource, /pending\.offer\.protocols && pending\.offer\.protocols\.length > 0/)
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
