import type { LyraProtocol } from '@/api/endpoints/lyra'
import type { WorkspaceSupplyModel, WorkspaceSupplyProvider } from '@/api/endpoints/workspaceSupply'

export function availableLyraModels(models: WorkspaceSupplyModel[], providers: WorkspaceSupplyProvider[], protocol: LyraProtocol) {
  const enabled = new Set(providers.filter(provider => provider.enabled && provider.api_key_configured && Number(provider.available_balance) > 0).map(provider => provider.id))
  return models.filter(model => !model.slug.startsWith('lyra/') && model.offers.some(offer => offer.enabled && offer.weight > 0 && enabled.has(offer.provider_id) && offer.protocols.includes(protocol)))
}
