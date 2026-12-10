import type { ProviderCatalogModel } from '@/api/endpoints/workspaceSupply'

export type CatalogGroupMode = 'manufacturer' | 'type'

export type CatalogImportFilter = 'all' | 'unimported' | 'imported'

export type CatalogModelType =
  | 'chat'
  | 'reasoning'
  | 'embedding'
  | 'multimodal'
  | 'audio'
  | 'decision'

export const CATALOG_MODEL_TYPE_ORDER: readonly CatalogModelType[] = [
  'chat',
  'reasoning',
  'embedding',
  'multimodal',
  'audio',
  'decision'
]

export interface CatalogModelGroup {
  key: string
  label: string
  models: ProviderCatalogModel[]
  ids: string[]
  selectableIds: string[]
  importedCount: number
}

export interface BuildCatalogGroupsOptions {
  importedIds?: ReadonlySet<string>
  importFilter?: CatalogImportFilter
}

const AUDIO_NAME_PATTERN = /whisper|tts|audio|cosyvoice|paraformer|speech/i
const EMBEDDING_NAME_PATTERN = /embed|bge-|rerank/i
const MULTIMODAL_NAME_PATTERN =
  /dall-e|gpt-image|imagen|flux|stable-diffusion|sdxl|sora|veo|kling|wanx|cogview|midjourney/i
const REASONING_NAME_PATTERN =
  /(^|[-/:])(o1|o3|o4)([-/:]|$)|deepseek-r1|qwq|qvq|reasoner|thinking/i

/**
 * Classifies an upstream catalog model into an operational capability category
 * using its declared protocols first and canonical slug/name hints second.
 */
export function classifyCatalogModelType(
  model: Pick<ProviderCatalogModel, 'id' | 'name' | 'protocols'>
): CatalogModelType {
  const protocols = model.protocols ?? []
  const idOrName = `${model.id} ${model.name}`
  if (protocols.includes('openai_decisions') || protocols.includes('typesafe_systemone')) {
    return 'decision'
  }
  if (protocols.includes('openai_embeddings') || EMBEDDING_NAME_PATTERN.test(idOrName)) {
    return 'embedding'
  }
  if (AUDIO_NAME_PATTERN.test(idOrName)) {
    return 'audio'
  }
  if (MULTIMODAL_NAME_PATTERN.test(idOrName)) {
    return 'multimodal'
  }
  if (REASONING_NAME_PATTERN.test(idOrName)) {
    return 'reasoning'
  }
  return 'chat'
}

/**
 * Filters upstream catalog models by search query and import state, then aggregates
 * them either by manufacturer family or inferred model type with unimported rows first.
 */
export function buildCatalogGroups(
  models: readonly ProviderCatalogModel[],
  mode: CatalogGroupMode,
  query: string,
  labels: Readonly<Record<string, string>>,
  options: BuildCatalogGroupsOptions = {}
): CatalogModelGroup[] {
  const term = query.trim().toLocaleLowerCase()
  const importedIds = options.importedIds
  const importFilter = options.importFilter ?? 'all'
  const buckets = new Map<string, ProviderCatalogModel[]>()

  for (const model of models) {
    const isImported = Boolean(importedIds?.has(model.id))
    if (importFilter === 'unimported' && isImported) continue
    if (importFilter === 'imported' && !isImported) continue

    const rawManufacturer = model.manufacturer?.trim() || ''
    const groupKey =
      mode === 'type' ? classifyCatalogModelType(model) : rawManufacturer || '__other__'
    const groupLabel = labels[groupKey] ?? (groupKey === '__other__' ? 'Other' : groupKey)
    if (
      term &&
      ![model.id, model.name, rawManufacturer, groupLabel].some(value =>
        value.toLocaleLowerCase().includes(term)
      )
    ) {
      continue
    }
    const existing = buckets.get(groupKey)
    if (existing) {
      existing.push(model)
    } else {
      buckets.set(groupKey, [model])
    }
  }

  const orderedKeys =
    mode === 'type'
      ? CATALOG_MODEL_TYPE_ORDER.filter(key => buckets.has(key))
      : [...buckets.keys()].sort((a, b) => {
          if (a === '__other__') return 1
          if (b === '__other__') return -1
          return a.localeCompare(b)
        })

  return orderedKeys.map(key => {
    const rawModels = buckets.get(key) ?? []
    const groupModels = importedIds
      ? [...rawModels].sort(
          (a, b) => Number(importedIds.has(a.id)) - Number(importedIds.has(b.id))
        )
      : rawModels
    const selectableIds = groupModels
      .filter(item => !importedIds?.has(item.id))
      .map(item => item.id)
    return {
      key,
      label: labels[key] ?? (key === '__other__' ? 'Other' : key),
      models: groupModels,
      ids: groupModels.map(item => item.id),
      selectableIds,
      importedCount: groupModels.length - selectableIds.length
    }
  })
}

/** Computes tri-state selection status for a set of target model IDs. */
export function catalogSelectionState(
  targetIds: readonly string[],
  selected: ReadonlySet<string>
): boolean | 'mixed' {
  if (targetIds.length === 0) return false
  let count = 0
  for (const id of targetIds) {
    if (selected.has(id)) count += 1
  }
  if (count === 0) return false
  if (count === targetIds.length) return true
  return 'mixed'
}

/**
 * Selects all targetIds unless every one of them is already selected,
 * in which case clears all targetIds without touching other groups.
 */
export function toggleCatalogIds(
  selected: ReadonlySet<string>,
  targetIds: readonly string[]
): Set<string> {
  const next = new Set(selected)
  if (targetIds.length === 0) return next
  const allSelected = targetIds.every(id => next.has(id))
  for (const id of targetIds) {
    if (allSelected) {
      next.delete(id)
    } else {
      next.add(id)
    }
  }
  return next
}

/**
 * Inverts selection for targetIds while preserving selections outside targetIds.
 */
export function invertCatalogIds(
  selected: ReadonlySet<string>,
  targetIds: readonly string[]
): Set<string> {
  const next = new Set(selected)
  for (const id of targetIds) {
    if (next.has(id)) {
      next.delete(id)
    } else {
      next.add(id)
    }
  }
  return next
}
