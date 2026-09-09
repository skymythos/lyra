export const MAX_FALLBACK_MODELS_PER_CHAIN = 7

export interface RoutingPolicyFallbackChain {
  primaryModel: string
  fallbackModels: string[]
}

export interface RoutingPolicyFormState {
  allowedModels: string[]
  fallbackChains: RoutingPolicyFallbackChain[]
}

export type RoutingPolicyFormAction =
  | { type: 'reset'; state: RoutingPolicyFormState }
  | { type: 'clearAllowedModels' }
  | { type: 'setAllowedModels'; models: string[] }
  | { type: 'addAllowedModel'; model: string }
  | { type: 'addAllowedModels'; models: string[] }
  | { type: 'removeAllowedModel'; model: string }
  | { type: 'removeAllowedModels'; models: string[] }
  | { type: 'addFallbackChain'; primaryModel: string }
  | { type: 'removeFallbackChain'; primaryModel: string }
  | { type: 'addFallbackModel'; primaryModel: string; model: string }
  | { type: 'removeFallbackModel'; primaryModel: string; model: string }
  | {
      type: 'moveFallbackModel'
      primaryModel: string
      index: number
      direction: -1 | 1
    }

export function fallbackPrimaryCandidates(
  allowedModels: string[],
  catalogModels: string[],
  fallbackChains: RoutingPolicyFallbackChain[]
): string[] {
  const source = allowedModels.length > 0 ? allowedModels : catalogModels
  const configured = new Set(fallbackChains.map(chain => chain.primaryModel))
  return source.filter(model => !configured.has(model))
}

export function routingPolicyFormReducer(
  state: RoutingPolicyFormState,
  action: RoutingPolicyFormAction
): RoutingPolicyFormState {
  switch (action.type) {
    case 'reset':
      return action.state
    case 'clearAllowedModels':
      if (state.allowedModels.length === 0) return state
      return { ...state, allowedModels: [] }
    case 'setAllowedModels': {
      const allowedModels = action.models
        .map(model => model.trim())
        .filter((model, index, models) => model && models.indexOf(model) === index)
      if (
        allowedModels.length === state.allowedModels.length &&
        allowedModels.every((model, index) => model === state.allowedModels[index])
      ) {
        return state
      }
      return { ...state, allowedModels }
    }
    case 'addAllowedModel': {
      const model = action.model.trim()
      if (!model || state.allowedModels.includes(model)) return state
      return {
        ...state,
        allowedModels: [...state.allowedModels, model]
      }
    }
    case 'addAllowedModels': {
      const additions = action.models
        .map(model => model.trim())
        .filter((model, index, models) => model && models.indexOf(model) === index)
        .filter(model => !state.allowedModels.includes(model))
      if (additions.length === 0) return state
      return {
        ...state,
        allowedModels: [...state.allowedModels, ...additions]
      }
    }
    case 'removeAllowedModel': {
      if (!state.allowedModels.includes(action.model) || state.allowedModels.length === 1) {
        return state
      }
      const allowedModels = state.allowedModels.filter(model => model !== action.model)
      return {
        ...state,
        allowedModels
      }
    }
    case 'removeAllowedModels': {
      const removals = new Set(action.models)
      if (!state.allowedModels.some(model => removals.has(model))) return state
      const allowedModels = state.allowedModels.filter(model => !removals.has(model))
      if (allowedModels.length === 0) return state
      return {
        ...state,
        allowedModels
      }
    }
    case 'addFallbackChain': {
      const primaryModel = action.primaryModel.trim()
      if (
        !primaryModel ||
        (state.allowedModels.length > 0 && !state.allowedModels.includes(primaryModel)) ||
        state.fallbackChains.some(chain => chain.primaryModel === primaryModel)
      ) {
        return state
      }
      return {
        ...state,
        fallbackChains: [...state.fallbackChains, { primaryModel, fallbackModels: [] }]
      }
    }
    case 'removeFallbackChain':
      if (!state.fallbackChains.some(chain => chain.primaryModel === action.primaryModel)) {
        return state
      }
      return {
        ...state,
        fallbackChains: state.fallbackChains.filter(
          chain => chain.primaryModel !== action.primaryModel
        )
      }
    case 'addFallbackModel': {
      const model = action.model.trim()
      if (
        !model ||
        model === action.primaryModel ||
        (state.allowedModels.length > 0 && !state.allowedModels.includes(model))
      ) {
        return state
      }
      let changed = false
      const fallbackChains = state.fallbackChains.map(chain => {
        if (
          chain.primaryModel !== action.primaryModel ||
          chain.fallbackModels.includes(model) ||
          chain.fallbackModels.length >= MAX_FALLBACK_MODELS_PER_CHAIN
        ) {
          return chain
        }
        changed = true
        return { ...chain, fallbackModels: [...chain.fallbackModels, model] }
      })
      return changed ? { ...state, fallbackChains } : state
    }
    case 'removeFallbackModel': {
      let changed = false
      const fallbackChains = state.fallbackChains.map(chain => {
        if (
          chain.primaryModel !== action.primaryModel ||
          !chain.fallbackModels.includes(action.model)
        ) {
          return chain
        }
        changed = true
        return {
          ...chain,
          fallbackModels: chain.fallbackModels.filter(model => model !== action.model)
        }
      })
      return changed ? { ...state, fallbackChains } : state
    }
    case 'moveFallbackModel': {
      let changed = false
      const fallbackChains = state.fallbackChains.map(chain => {
        if (chain.primaryModel !== action.primaryModel) return chain
        const nextIndex = action.index + action.direction
        if (action.index < 0 || nextIndex < 0 || nextIndex >= chain.fallbackModels.length) {
          return chain
        }
        const fallbackModels = [...chain.fallbackModels]
        ;[fallbackModels[action.index], fallbackModels[nextIndex]] = [
          fallbackModels[nextIndex],
          fallbackModels[action.index]
        ]
        changed = true
        return { ...chain, fallbackModels }
      })
      return changed ? { ...state, fallbackChains } : state
    }
  }
}
