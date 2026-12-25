import { formatUsdExact } from '@/lib/formatCurrency'

export function compactRequestId(id: string): string {
  if (id.length <= 22) return id
  return `${id.slice(0, 8)}…${id.slice(-8)}`
}

export function totalTokenCount(tokens: {
  input: number
  output: number
  cached: number
  reasoning: number
  cache_write?: number
  cache_write_5m?: number
  cache_write_1h?: number
}): number {
  return (
    tokens.input +
    tokens.output +
    tokens.cached +
    tokens.reasoning +
    (tokens.cache_write ?? 0) +
    (tokens.cache_write_5m ?? 0) +
    (tokens.cache_write_1h ?? 0)
  )
}

export function formatDetailedUsd(value: number, exact?: string | null): string {
  const exactFormatted = formatUsdExact(exact)
  if (exactFormatted) return exactFormatted

  return `$${new Intl.NumberFormat('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: Math.abs(value) < 0.01 && value !== 0 ? 8 : 6
  }).format(value)}`
}
