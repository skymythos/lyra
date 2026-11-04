import { apiGet, apiPost } from '../client'

export type LyraMode = 'composition' | 'auto'
export type LyraProtocol = 'openai_chat_completions' | 'openai_responses' | 'anthropic_messages'
export interface LyraComposition { candidate_models: string[]; synthesizer_model: string }
export interface LyraModel {
  slug: string
  name: string
  description: string
  mode: LyraMode
  enabled: boolean
  version: number
  api_protocols: LyraProtocol[]
  candidate_models?: string[]
  synthesizer_model?: string
  protocol_compositions?: Partial<Record<LyraProtocol, LyraComposition>>
  router_models?: Partial<Record<LyraProtocol, string>>
}
export type LyraModelInput = Omit<LyraModel, 'version' | 'candidate_models' | 'synthesizer_model'>
export function lyraModels(signal?: AbortSignal) {
  return apiGet<{ items: LyraModel[]; total: number }>('/api/v1/lyra/models', {}, { cache: 'no-store', signal })
}
export function lyraModelDetail(slug: string, signal?: AbortSignal) {
  return apiGet<{ model: LyraModel }>('/api/v1/lyra/models/detail', { slug }, { cache: 'no-store', signal })
}
export function upsertLyraModel(input: LyraModelInput) {
  return apiPost<LyraModel>('/api/v1/lyra/models/upsert', input)
}
export function setLyraModelStatus(slug: string, enabled: boolean) {
  return apiPost<LyraModel>('/api/v1/lyra/models/status', { slug, enabled })
}

export interface LyraExecution {
  execution_id: string
  model: string
  mode: string
  status: string
  api_key_id: string
  actor_user_id: string
  started_at: string
  finished_at: string | null
  input_tokens: number
  output_tokens: number
  total_tokens: number
  cost_usd: string
  report_json?: unknown
}
export function lyraExecutions(signal?: AbortSignal, pagination: { page?: number; page_size?: number } = {}) {
  return apiGet<{ items: LyraExecution[]; total: number; page: number; page_size: number }>('/api/v1/lyra/executions', pagination, { cache: 'no-store', signal })
}
export function lyraExecutionDetail(execution_id: string, signal?: AbortSignal) {
  return apiGet<{ execution: LyraExecution }>('/api/v1/lyra/executions/detail', { execution_id }, { cache: 'no-store', signal })
}
