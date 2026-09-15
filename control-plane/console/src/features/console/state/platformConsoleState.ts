// Compatibility adapter for console views while they move to platform state
// so the console views can be migrated incrementally. It delegates all reads
// to react-query hooks against the new endpoints and pipes mutations to the
// real API. Any view that already reads directly from the new
// endpoints/hooks should NOT use this shim.

import { useCallback, useMemo } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'

import type { ToastControl } from '@/api/client'
import * as apis from '@/api/endpoints/console'
import * as featApis from '@/api/endpoints/features'
import * as wsApis from '@/api/endpoints/workspace'
import type {
  ApiKeyStatus,
  LlmRequestLog,
  Member,
  RouteTrace,
  RoutingRule,
  RoutingStatus
} from '@/api/types'
import { usePlatform } from '@/state/PlatformContext'
import { platformPermissions, type PlatformPermissions } from '@/lib/platformPermissions'
import { toLegacyKey } from './apiKeyAdapter'
import { routingAssignmentPayload } from './routingPolicyAssignment'

// ─── Legacy view shape kept while Console pages migrate to API-native types ───
export interface LegacyKeyLimits {
  dayLimitUsd?: number
  d7LimitUsd?: number
  d30LimitUsd?: number
}

export interface LegacyApiKey {
  id: string
  name: string
  ownerName: string
  memberId?: string
  use: string
  daySpendUsd: number
  d7SpendUsd: number
  d30SpendUsd: number
  dayLimitUsd?: number
  d7LimitUsd?: number
  d30LimitUsd?: number
  status: ApiKeyStatus
  requestPrefix: string
  createdAt: string
  lastUsedAt?: string
  autoCreated?: boolean
  canRevealSecret?: boolean
}

export interface LegacyMember {
  id: string
  name: string
  email: string
  role: Member['role']
  monthSpendUsd: number
  status: Member['status']
  joinedAt?: string
  isWorkspaceCreator: boolean
  roleLocked: boolean
}

export interface LegacyModelMetric {
  model: string
  requests: number
  firstTokenMs: number
  fullP95Ms: number
  successRatePercent: number
  inputTokens: number
  outputTokens: number
  costUsd: number
  costUsdExact?: string
}

async function listAllPlatformMembers(): Promise<Member[]> {
  const members: Member[] = []
  let page = 1

  while (true) {
    const result = await wsApis.memberList({
      page,
      page_size: 100
    })
    members.push(...result.items.filter(member => !member.removed_at))
    if (!result.has_next || result.items.length === 0) return members
    page += 1
  }
}

export interface LegacyLlmRequestLog {
  id: string
  time: string
  memberName: string
  apiKeyName: string
  model: string
  clientIp: string | null
  isStream: boolean | null
  requestPath: string | null
  routeTrace: RouteTrace | null
  firstTokenMs: number
  durationMs: number
  originalCostUsd: number | null
  originalCostUsdExact?: string | null
  costUsd: number
  costUsdExact?: string
  ok: boolean
  tokens: LlmRequestLog['tokens']
}

export interface LegacyRoutingRule {
  id: string
  name: string
  status: RoutingStatus
  apiKeyScope: 'all' | 'selected'
  priority: number
  allowedModels: string[]
  fallbackMode: 'auto' | 'explicit'
  fallbackChains: Array<{ primaryModel: string; fallbackModels: string[] }>
  boundApiKeyIds: string[]
  version: number
  updatedAt: string
}

export interface PlatformConsoleView {
  label: string
  timeZone: string
  role: Member['role']
  monthSpendUsd: number | null
  members?: LegacyMember[]
  apiKeyDefaultLimits?: LegacyKeyLimits
  apiKeys: LegacyApiKey[]
  routingRules: LegacyRoutingRule[]
  modelMetrics: LegacyModelMetric[]
  logs: LegacyLlmRequestLog[]
}

// ─── Converters ────────────────────────────────────────────────────────
export function toLegacyMember(m: Member): LegacyMember {
  return {
    id: m.user_id,
    name: m.name,
    email: m.email,
    role: m.role,
    monthSpendUsd: m.month_spend_usd,
    status: m.access_status,
    joinedAt: m.joined_at ?? undefined,
    isWorkspaceCreator: false,
    roleLocked: false
  }
}

export function toLegacyLog(l: LlmRequestLog): LegacyLlmRequestLog {
  return {
    id: l.id,
    time: l.time,
    memberName: l.user_name,
    apiKeyName: l.api_key_name,
    model: l.model,
    clientIp: l.client_ip,
    isStream: l.is_stream,
    requestPath: l.request_path,
    routeTrace: l.route_trace,
    firstTokenMs: l.first_token_ms,
    durationMs: l.duration_ms,
    originalCostUsd: l.original_cost_usd ?? null,
    originalCostUsdExact: l.original_cost_usd_exact,
    costUsd: l.cost_usd,
    costUsdExact: l.cost_usd_exact,
    ok: l.ok,
    tokens: l.tokens
  }
}

export function toLegacyRoutingRule(r: RoutingRule): LegacyRoutingRule {
  return {
    id: r.id,
    name: r.name,
    status: r.status,
    apiKeyScope: r.api_key_scope ?? 'selected',
    priority: r.priority ?? 100,
    allowedModels: r.allowed_models,
    fallbackMode: r.fallback_mode,
    fallbackChains: (r.fallback_chains ?? []).map(chain => ({
      primaryModel: chain.primary_model,
      fallbackModels: chain.fallback_models ?? []
    })),
    boundApiKeyIds: r.bound_api_key_ids ?? [],
    version: r.version,
    updatedAt: r.updated_at
  }
}

function fromLegacyRoutingRule(r: LegacyRoutingRule): Omit<
  RoutingRule,
  'id' | 'version' | 'updated_at' | 'bound_api_key_ids'
> & {
  policy_id?: string
  api_key_ids: string[]
} {
  const assignment = routingAssignmentPayload(
    { scope: r.apiKeyScope, selectedApiKeyIds: r.boundApiKeyIds },
    r.priority
  )
  return {
    policy_id: r.id || undefined,
    name: r.name,
    status: r.status,
    ...assignment,
    allowed_models: r.allowedModels,
    fallback_mode: r.fallbackMode,
    fallback_chains: r.fallbackChains.map(chain => ({
      primary_model: chain.primaryModel,
      fallback_models: chain.fallbackModels
    }))
  }
}

// ─── Console state adapter ─────────────────────────────────────────
export interface ConsoleStateValue {
  platform: PlatformConsoleView
  ready: boolean
  sessionKey: string | null
  loading: boolean
  overviewLoading: boolean
  currentUserRole: Member['role'] | null
  permissions: PlatformPermissions
  isCurrentUserAdmin: boolean
  apiKeyDefaultLimits: LegacyKeyLimits
  createApiKey: (input: {
    name: string
    use?: string
    dayLimitUsd?: number | null
    d7LimitUsd?: number | null
    d30LimitUsd?: number | null
    memberId?: string
    toast?: ToastControl
  }) => Promise<{ key: LegacyApiKey; fullSecret?: string }>
  setApiKeyStatus: (keyId: string, status: ApiKeyStatus, toast?: ToastControl) => Promise<void>
  deleteApiKey: (keyId: string, toast?: ToastControl) => Promise<void>
  updateApiKeyLimits: (keyId: string, limits: LegacyKeyLimits, toast?: ToastControl) => Promise<void>
  saveRoutingRule: (rule: LegacyRoutingRule) => Promise<LegacyRoutingRule>
  deleteRoutingRule: (ruleId: string) => Promise<void>
  setRoutingRuleStatus: (ruleId: string, status: RoutingStatus) => Promise<void>
}

interface UseConsoleStateOptions {
  loadApiKeys?: boolean
}

export function consoleSessionState(input: {
  userId: string | null
  settingsReady: boolean
  loading: boolean
}): { ready: boolean; sessionKey: string | null } {
  const ready = Boolean(input.userId && input.settingsReady && !input.loading)
  return { ready, sessionKey: ready ? input.userId : null }
}

export function useConsoleState(options: UseConsoleStateOptions = {}): ConsoleStateValue {
  const { role, userId, settings, loading: platformLoading } = usePlatform()
  const qc = useQueryClient()
  const { ready, sessionKey } = consoleSessionState({
    userId,
    settingsReady: settings !== null,
    loading: platformLoading
  })
  const permissions = useMemo(() => platformPermissions({ role: role ?? 'member' }), [role])
  const queryScope = permissions.scope

  const keysQuery = useQuery({
    queryKey: ['apikey/list', sessionKey, queryScope],
    queryFn: () => apis.apikeyList({ page: 1, page_size: 100 }).then(r => r.items),
    enabled: ready && options.loadApiKeys !== false
  })
  const membersQuery = useQuery({
    queryKey: ['member/list', sessionKey, permissions.role],
    queryFn: () => listAllPlatformMembers(),
    enabled: ready && permissions.canViewTeamUsage
  })
  const metricsQuery = useQuery({
    queryKey: ['usage/model_metrics', sessionKey, queryScope, 'month'],
    queryFn: () => apis.usageModelMetrics({ range: 'month' }).then(r => r.items),
    enabled: ready
  })
  const usageSummaryQuery = useQuery({
    queryKey: ['usage/summary', sessionKey, queryScope, 'month'],
    queryFn: () => apis.usageSummary({ range: 'month' }),
    enabled: ready
  })
  const routingQuery = useQuery({
    queryKey: ['routing/policy/list', sessionKey],
    queryFn: () => featApis.routingPolicyList({ page: 1, page_size: 100 }).then(r => r.items),
    enabled: ready && permissions.canManageWorkspace
  })
  const overviewLoading =
    platformLoading ||
    (ready &&
      [keysQuery, membersQuery, metricsQuery, usageSummaryQuery].some(
        query => query.isLoading && query.data == null
      ))

  const invalidatePlatform = useCallback(() => {
    qc.invalidateQueries({ queryKey: ['apikey/list', sessionKey] })
    qc.invalidateQueries({ queryKey: ['member/list', sessionKey] })
    qc.invalidateQueries({ queryKey: ['billing/records', sessionKey] })
    qc.invalidateQueries({ queryKey: ['platform/settings'] })
  }, [qc, sessionKey])

  const platformView: PlatformConsoleView = useMemo(() => {
    const legacyKeys = (keysQuery.data ?? []).map(toLegacyKey)
    const legacyMembers = (membersQuery.data ?? []).map(toLegacyMember)
    const legacyMetrics = (metricsQuery.data ?? [])
      .filter(m => m.model.trim() !== '')
      .map(m => ({
        model: m.model,
        requests: m.requests,
        firstTokenMs: m.first_token_ms_p50,
        fullP95Ms: m.full_p95_ms,
        successRatePercent: m.success_rate_percent,
        inputTokens: m.input_tokens,
        outputTokens: m.output_tokens,
        costUsd: m.cost_usd
      }))
    return {
      label: settings?.label ?? '…',
      timeZone: settings?.timezone ?? 'Asia/Shanghai',
      role: role ?? 'member',
      monthSpendUsd: usageSummaryQuery.data?.cost_usd ?? null,
      members: permissions.canViewTeamUsage ? legacyMembers : undefined,
      apiKeyDefaultLimits: settings?.api_key_default_limits
        ? {
            dayLimitUsd: settings.api_key_default_limits.day_limit_usd ?? undefined,
            d7LimitUsd: settings.api_key_default_limits.d7_limit_usd ?? undefined,
            d30LimitUsd: settings.api_key_default_limits.d30_limit_usd ?? undefined
          }
        : undefined,
      apiKeys: legacyKeys,
      routingRules: (routingQuery.data ?? []).map(toLegacyRoutingRule),
      modelMetrics: legacyMetrics,
      logs: []
    }
  }, [
    settings,
    role,
    permissions,
    keysQuery.data,
    membersQuery.data,
    metricsQuery.data,
    usageSummaryQuery.data,
    routingQuery.data
  ])

  const currentUserRole: Member['role'] | null = useMemo(() => {
    return ready ? role : null
  }, [ready, role])

  // ─── Mutations ────────────────────────────────────────────────────────
  const createApiKey: ConsoleStateValue['createApiKey'] = useCallback(
    async input => {
      const limits: {
        day_limit_usd?: number | null
        d7_limit_usd?: number | null
        d30_limit_usd?: number | null
      } = {}
      if (input.dayLimitUsd !== undefined) limits.day_limit_usd = input.dayLimitUsd
      if (input.d7LimitUsd !== undefined) limits.d7_limit_usd = input.d7LimitUsd
      if (input.d30LimitUsd !== undefined) limits.d30_limit_usd = input.d30LimitUsd
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only platform admins can assign API keys')
      }
      if (!input.memberId) {
        throw new Error('Select a member before assigning an API key')
      }
      const res = await apis.apikeyCreate(
        {
          name: input.name,
          use: input.use,
          user_id: input.memberId,
          limits
        },
        input.toast
      )
      invalidatePlatform()
      return { key: toLegacyKey(res.key), fullSecret: res.full_secret }
    },
    [invalidatePlatform, permissions.canAssignApiKeys]
  )

  const setApiKeyStatus = useCallback(
    async (keyId: string, status: ApiKeyStatus, toast?: ToastControl) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only platform admins can change API key status')
      }
      await apis.apikeySetStatus({ key_id: keyId, status }, toast)
      invalidatePlatform()
    },
    [invalidatePlatform, permissions.canAssignApiKeys]
  )

  const deleteApiKey = useCallback(
    async (keyId: string, toast?: ToastControl) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only platform admins can delete API keys')
      }
      await apis.apikeyDelete({ key_id: keyId }, toast)
      invalidatePlatform()
    },
    [invalidatePlatform, permissions.canAssignApiKeys]
  )

  const updateApiKeyLimits = useCallback(
    async (keyId: string, limits: LegacyKeyLimits, toast?: ToastControl) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only platform admins can change API key limits')
      }
      await apis.apikeyUpdateLimits(
        {
          key_id: keyId,
          limits: {
            day_limit_usd: limits.dayLimitUsd ?? null,
            d7_limit_usd: limits.d7LimitUsd ?? null,
            d30_limit_usd: limits.d30LimitUsd ?? null
          }
        },
        toast
      )
      invalidatePlatform()
      qc.invalidateQueries({ queryKey: ['apikey/get', sessionKey, keyId] })
    },
    [sessionKey, invalidatePlatform, permissions.canAssignApiKeys, qc]
  )

  const saveRoutingRule = useCallback(
    async (rule: LegacyRoutingRule) => {
      const payload = fromLegacyRoutingRule(rule)
      const existing = (routingQuery.data ?? []).find(r => r.id === rule.id)
      try {
        const saved = existing
          ? await featApis.routingPolicyUpdate({ ...payload, policy_id: rule.id })
          : await featApis.routingPolicyCreate(payload)
        return toLegacyRoutingRule(saved)
      } finally {
        // Platform persists the policy before rebuilding derived Gateway cfg.
        // Re-read even on a propagation error so the UI never hides committed PG state.
        qc.invalidateQueries({ queryKey: ['routing/policy/list', sessionKey] })
        qc.invalidateQueries({ queryKey: ['apikey/list', sessionKey] })
      }
    },
    [sessionKey, routingQuery.data, qc]
  )

  const setRoutingRuleStatus = useCallback(
    async (ruleId: string, status: RoutingStatus) => {
      try {
        await featApis.routingPolicySetStatus({
          policy_id: ruleId,
          status
        })
      } finally {
        qc.invalidateQueries({ queryKey: ['routing/policy/list', sessionKey] })
        qc.invalidateQueries({ queryKey: ['apikey/list', sessionKey] })
      }
    },
    [sessionKey, qc]
  )

  const deleteRoutingRule = useCallback(
    async (ruleId: string) => {
      try {
        await featApis.routingPolicyDelete({
          policy_id: ruleId
        })
      } finally {
        qc.invalidateQueries({ queryKey: ['routing/policy/list', sessionKey] })
        qc.invalidateQueries({ queryKey: ['apikey/list', sessionKey] })
      }
    },
    [sessionKey, qc]
  )

  return {
    platform: platformView,
    ready,
    sessionKey,
    loading: platformLoading,
    overviewLoading,
    currentUserRole,
    permissions,
    isCurrentUserAdmin: permissions.canManageWorkspace,
    apiKeyDefaultLimits: platformView.apiKeyDefaultLimits ?? {},
    createApiKey,
    setApiKeyStatus,
    deleteApiKey,
    updateApiKeyLimits,
    saveRoutingRule,
    deleteRoutingRule,
    setRoutingRuleStatus
  }
}
