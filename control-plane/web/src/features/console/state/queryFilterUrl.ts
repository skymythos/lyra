export function readQueryParam(params: URLSearchParams, key: string): string {
  return params.get(key)?.trim() ?? ''
}

export function readEnumQueryParam<const T extends string>(
  params: URLSearchParams,
  key: string,
  allowed: readonly T[],
  fallback: T
): T {
  const value = readQueryParam(params, key)
  return allowed.includes(value as T) ? (value as T) : fallback
}

export function replaceManagedQueryParams(
  current: URLSearchParams,
  values: Record<string, string | undefined>,
  omitValues: readonly string[] = []
): URLSearchParams {
  const next = new URLSearchParams(current)

  Object.entries(values).forEach(([key, rawValue]) => {
    const value = rawValue?.trim() ?? ''
    if (!value || omitValues.includes(value)) {
      next.delete(key)
      return
    }
    next.set(key, value)
  })

  return next
}
