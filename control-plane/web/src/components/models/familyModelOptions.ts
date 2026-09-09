export interface FamilyModelOption {
  slug: string
  family: string
  name?: string
  facets?: Readonly<Record<string, readonly string[]>>
}

export interface FamilyModelGroup<T extends FamilyModelOption = FamilyModelOption> {
  family: string
  models: T[]
}

function normalizedSearchValue(value: string | undefined) {
  return (value ?? '').trim().toLocaleLowerCase()
}

export function groupModelsByFamily<T extends FamilyModelOption>(
  models: readonly T[],
  query = ''
): FamilyModelGroup<T>[] {
  const normalizedQuery = normalizedSearchValue(query)
  const seenSlugs = new Set<string>()
  const groups = new Map<string, T[]>()

  models.forEach(model => {
    if (seenSlugs.has(model.slug)) return
    seenSlugs.add(model.slug)

    const familyMatches = normalizedSearchValue(model.family).includes(normalizedQuery)
    const modelMatches = [model.slug, model.name].some(value =>
      normalizedSearchValue(value).includes(normalizedQuery)
    )
    if (normalizedQuery && !familyMatches && !modelMatches) return

    groups.set(model.family, [...(groups.get(model.family) ?? []), model])
  })

  return [...groups.entries()].map(([family, familyModels]) => ({
    family,
    models: familyModels
  }))
}

export function filterModelsByFacets<T extends FamilyModelOption>(
  models: readonly T[],
  facetValues: Readonly<Record<string, string>>
): T[] {
  const activeFacets = Object.entries(facetValues).filter(([, value]) => Boolean(value))
  if (activeFacets.length === 0) return [...models]
  return models.filter(model =>
    activeFacets.every(([key, value]) => model.facets?.[key]?.includes(value))
  )
}

export type FamilyModelScope = { kind: 'all' } | { kind: 'explicit'; values: readonly string[] }

export function effectiveFamilyModelScopeValues(
  scope: FamilyModelScope,
  models: readonly FamilyModelOption[]
): string[] {
  return scope.kind === 'all' ? models.map(model => model.slug) : [...scope.values]
}

export function toggleFamilyModelInScope(
  scope: FamilyModelScope,
  models: readonly FamilyModelOption[],
  modelSlug: string
): FamilyModelScope | null {
  const values = effectiveFamilyModelScopeValues(scope, models)
  if (!values.includes(modelSlug)) {
    return { kind: 'explicit', values: [...values, modelSlug] }
  }
  if (values.length === 1) return null
  return { kind: 'explicit', values: values.filter(value => value !== modelSlug) }
}

export function toggleFamilyInScope(
  scope: FamilyModelScope,
  models: readonly FamilyModelOption[],
  family: string,
  candidateModels: readonly FamilyModelOption[] = models
): FamilyModelScope | null {
  const familyValues = candidateModels
    .filter(model => model.family === family)
    .map(model => model.slug)
  if (familyValues.length === 0) return scope

  const values = effectiveFamilyModelScopeValues(scope, models)
  const selected = new Set(values)
  if (familyValues.every(value => selected.has(value))) {
    const nextValues = values.filter(value => !familyValues.includes(value))
    return nextValues.length > 0 ? { kind: 'explicit', values: nextValues } : null
  }

  familyValues.forEach(value => selected.add(value))
  return { kind: 'explicit', values: [...selected] }
}
