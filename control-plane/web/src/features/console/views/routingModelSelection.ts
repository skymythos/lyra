export interface RoutingCatalogModel {
  slug: string
  family: string
  name?: string
  apiProtocols: readonly string[]
  facets?: Readonly<Record<string, readonly string[]>>
}

export interface RoutingModelCandidateFilter {
  excludedSlugs?: readonly string[]
  protocol?: string
  query?: string
  requiredProtocols?: readonly string[]
  scopeSlugs?: readonly string[]
  family?: string
}

export function toRoutingCatalogModel(model: {
  api_protocols?: readonly string[]
  family: string
  name?: string
  slug: string
}): RoutingCatalogModel {
  const apiProtocols = [...(model.api_protocols ?? [])]
  return {
    apiProtocols,
    facets: { protocol: apiProtocols },
    family: model.family,
    name: model.name,
    slug: model.slug
  }
}

export function routingModelsShareProtocol(
  first: RoutingCatalogModel,
  second: RoutingCatalogModel
): boolean {
  return first.apiProtocols.some(protocol => second.apiProtocols.includes(protocol))
}

export function filterRoutingModelCandidates(
  models: readonly RoutingCatalogModel[],
  filter: RoutingModelCandidateFilter
): RoutingCatalogModel[] {
  const scope = filter.scopeSlugs?.length ? new Set(filter.scopeSlugs) : null
  const excluded = new Set(filter.excludedSlugs ?? [])
  const requiredProtocols = new Set(filter.requiredProtocols ?? [])
  const query = filter.query?.trim().toLocaleLowerCase() ?? ''

  return models.filter(model => {
    if (scope && !scope.has(model.slug)) return false
    if (excluded.has(model.slug)) return false
    if (filter.family && model.family !== filter.family) return false
    if (filter.protocol && !model.apiProtocols.includes(filter.protocol)) return false
    if (
      requiredProtocols.size > 0 &&
      !model.apiProtocols.some(protocol => requiredProtocols.has(protocol))
    ) {
      return false
    }
    if (
      query &&
      !model.slug.toLocaleLowerCase().includes(query) &&
      !model.family.toLocaleLowerCase().includes(query)
    ) {
      return false
    }
    return true
  })
}

export function routingModelFamilies(models: readonly RoutingCatalogModel[]): string[] {
  return [...new Set(models.map(model => model.family))].sort((a, b) => a.localeCompare(b))
}

export function routingModelProtocols(models: readonly RoutingCatalogModel[]): string[] {
  return [...new Set(models.flatMap(model => model.apiProtocols))].sort((a, b) =>
    a.localeCompare(b)
  )
}

export function effectiveAllowedModelSlugs(
  allowedModels: readonly string[],
  models: readonly RoutingCatalogModel[]
): string[] {
  return effectiveFamilyModelScopeValues(toFamilyModelScope(allowedModels), models)
}

export function toggleAllowedModelSelection(
  allowedModels: readonly string[],
  models: readonly RoutingCatalogModel[],
  modelSlug: string
): string[] | null {
  const scope = toggleFamilyModelInScope(toFamilyModelScope(allowedModels), models, modelSlug)
  return scope?.kind === 'explicit' ? [...scope.values] : null
}

export function toggleAllowedFamilySelection(
  allowedModels: readonly string[],
  models: readonly RoutingCatalogModel[],
  family: string
): string[] | null {
  const scope = toggleFamilyInScope(toFamilyModelScope(allowedModels), models, family)
  return scope?.kind === 'explicit' ? [...scope.values] : scope?.kind === 'all' ? [] : null
}

function toFamilyModelScope(allowedModels: readonly string[]): FamilyModelScope {
  return allowedModels.length > 0 ? { kind: 'explicit', values: allowedModels } : { kind: 'all' }
}
import {
  effectiveFamilyModelScopeValues,
  toggleFamilyInScope,
  toggleFamilyModelInScope,
  type FamilyModelScope
} from '../../../components/models/familyModelOptions'
