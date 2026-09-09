import { apiGet, apiPost } from '../client'

/** IDs and decimal amounts are strings because the supply API must not lose precision in JavaScript. */
export interface WorkspaceSupplyProvider {
  id: string
  workspace_id: string
  name: string
  protocol: 'openai' | 'anthropic' | 'gemini'
  base_url: string
  api_key_configured: boolean
  enabled: boolean
  available_balance: string
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyOffer {
  id: string
  model_id: string
  provider_id: string
  provider_name: string
  protocol: string
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  priority: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyModel {
  id: string
  workspace_id: string
  slug: string
  display_name: string
  offers: WorkspaceSupplyOffer[]
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyLedgerEntry {
  id: string
  workspace_id: string
  provider_id: string
  kind: string
  amount: string
  balance_after: string
  settled_cost: string
  idempotency_key: string
  reservation_id: string
  created_at: string
}

export function workspaceSupplyProviders(workspace_id: string, signal?: AbortSignal) {
  return apiGet<{ items: WorkspaceSupplyProvider[] }>(
    '/api/v1/workspace/providers',
    { workspace_id },
    { withWorkspace: false, cache: 'no-store', signal }
  )
}

export function workspaceSupplyModels(workspace_id: string, signal?: AbortSignal) {
  return apiGet<{ items: WorkspaceSupplyModel[] }>(
    '/api/v1/workspace/models',
    { workspace_id },
    { withWorkspace: false, cache: 'no-store', signal }
  )
}

export function workspaceSupplyLedger(input: {
  workspace_id: string
  provider_id: string
  signal?: AbortSignal
}) {
  return apiGet<{ items: WorkspaceSupplyLedgerEntry[] }>(
    '/api/v1/workspace/providers/ledger',
    { workspace_id: input.workspace_id, provider_id: input.provider_id },
    { withWorkspace: false, cache: 'no-store', signal: input.signal }
  )
}

export function workspaceSupplyUpsertProvider(input: {
  workspace_id: string
  id?: string
  name: string
  protocol: WorkspaceSupplyProvider['protocol']
  base_url: string
  api_key?: string
  enabled: boolean
}) {
  return apiPost<WorkspaceSupplyProvider>('/api/v1/workspace/providers/upsert', input, {
    withWorkspace: false
  })
}

export function workspaceSupplyCreditProvider(input: {
  workspace_id: string
  provider_id: string
  amount: string
  idempotency_key: string
}) {
  return apiPost<WorkspaceSupplyLedgerEntry>('/api/v1/workspace/providers/credit', input, {
    withWorkspace: false,
    idempotent: false
  })
}

export function workspaceSupplyUpsertModel(input: {
  workspace_id: string
  id?: string
  slug: string
  display_name: string
}) {
  return apiPost<WorkspaceSupplyModel>('/api/v1/workspace/models/upsert', input, {
    withWorkspace: false
  })
}

export function workspaceSupplyUpsertOffer(input: {
  workspace_id: string
  id?: string
  model_id: string
  provider_id: string
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  priority: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
}) {
  return apiPost<WorkspaceSupplyOffer>('/api/v1/workspace/model-offers/upsert', input, {
    withWorkspace: false
  })
}
