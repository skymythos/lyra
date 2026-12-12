import { useQuery } from '@tanstack/react-query'

interface ConsoleConfig {
  site_url: string
  turnstile_site_key: string
}

export function useConsoleConfig() {
  return useQuery({
    queryKey: ['console-config'],
    staleTime: Infinity,
    queryFn: async ({ signal }): Promise<ConsoleConfig> => {
      const response = await fetch('/api/v1/console/config', { signal, cache: 'no-store' })
      if (!response.ok) throw new Error('Failed to load console configuration')
      const data: unknown = await response.json()
      if (
        typeof data !== 'object' ||
        data === null ||
        !('site_url' in data) ||
        typeof data.site_url !== 'string' ||
        !('turnstile_site_key' in data) ||
        typeof data.turnstile_site_key !== 'string'
      ) {
        throw new Error('Invalid console configuration')
      }
      return { site_url: data.site_url, turnstile_site_key: data.turnstile_site_key }
    }
  })
}
