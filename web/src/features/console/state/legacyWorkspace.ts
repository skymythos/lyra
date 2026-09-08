// Legacy adapter that reproduces the pre-refactor useWorkspace() API surface
// so the console views can be migrated incrementally. It delegates all reads
// to react-query hooks against the new endpoints and pipes mutations to the
// real API. Any view that already reads directly from the new
// endpoints/hooks should NOT use this shim.

import { useCallback, useMemo } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'

import * as apis from '@/api/endpoints/console'
import * as featApis from '@/api/endpoints/features'
import * as wsApis from '@/api/endpoints/workspace'
import type {
  ApiKeyStatus,
  BillingType,
  LlmRequestLog,
  Member,
  RouteTrace,
  RoutingRule,
  RoutingStatus,
  Workspace
} from '@/api/types'
import { useAuth } from '@/state/AuthContext'
import { useWorkspace as useNewWorkspace } from '@/state/WorkspaceContext'
import { workspacePermissions, type WorkspacePermissions } from '@/lib/workspacePermissions'
import { toLegacyKey } from './apiKeyAdapter'
import { toAPIKeyDefaultLimitTemplateInput } from './apiKeyDefaultLimitTemplate'
import { toLegacyBilling, type LegacyBillingState } from './billingAdapter'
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
  billing_type: BillingType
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
  inviteStatus: NonNullable<Member['invite_status']>
  inviteExpiresAt?: string
  inviteLastSentAt?: string
  inviteResendCount: number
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
}

async function listAllWorkspaceMembers(workspaceId: string): Promise<Member[]> {
  const members: Member[] = []
  let page = 1

  while (true) {
    const result = await wsApis.memberList({
      workspace_id: workspaceId,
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
  discountedCostUsd: number
  discountedCostUsdExact?: string
  costUsd: number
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

export interface LegacyWorkspace {
  id: string
  label: string
  timeZone: string
  type: 'personal' | 'enterprise'
  role: Member['role']
  balanceUsd: number
  monthSpendUsd: number
  members?: LegacyMember[]
  apiKeyDefaultLimits?: LegacyKeyLimits
  apiKeys: LegacyApiKey[]
  routingRules: LegacyRoutingRule[]
  modelMetrics: LegacyModelMetric[]
  logs: LegacyLlmRequestLog[]
  billing: LegacyBillingState
}

// ─── Converters ────────────────────────────────────────────────────────
export function toLegacyMember(m: Member): LegacyMember {
  return {
    id: m.id,
    name: m.name,
    email: m.email,
    role: m.role,
    monthSpendUsd: m.month_spend_usd,
    status: m.status,
    joinedAt: m.joined_at ?? undefined,
    inviteStatus:
      m.invite_status ??
      (m.status === 'active' ? 'accepted' : m.status === 'suspended' ? 'suspended' : 'pending'),
    inviteExpiresAt: m.invite_expires_at ?? undefined,
    inviteLastSentAt: m.invite_last_sent_at ?? undefined,
    inviteResendCount: m.invite_resend_count ?? 0,
    isWorkspaceCreator: m.is_workspace_creator ?? false,
    roleLocked: m.role_locked ?? m.is_workspace_creator ?? false
  }
}

export function toLegacyLog(l: LlmRequestLog): LegacyLlmRequestLog {
  return {
    id: l.id,
    time: l.time,
    memberName: l.member_name,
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
    discountedCostUsd: l.discounted_cost_usd ?? l.cost_usd,
    discountedCostUsdExact: l.discounted_cost_usd_exact ?? l.cost_usd_exact,
    costUsd: l.cost_usd,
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

function fromLegacyRoutingRule(
  r: LegacyRoutingRule,
  workspaceId: string
): Omit<RoutingRule, 'id' | 'workspace_id' | 'version' | 'updated_at' | 'bound_api_key_ids'> & {
  workspace_id: string
  policy_id?: string
  api_key_ids: string[]
} {
  const assignment = routingAssignmentPayload(
    { scope: r.apiKeyScope, selectedApiKeyIds: r.boundApiKeyIds },
    r.priority
  )
  return {
    workspace_id: workspaceId,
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

// ─── Hook: useWorkspace() shim ─────────────────────────────────────────
export interface WorkspaceContextValue {
  workspaces: LegacyWorkspace[]
  activeWorkspaceId: string
  workspace: LegacyWorkspace
  loading: boolean
  overviewLoading: boolean
  setActiveWorkspace: (id: string) => void
  currentUserRole: Member['role'] | null
  permissions: WorkspacePermissions
  isCurrentUserAdmin: boolean
  apiKeyDefaultLimits: LegacyKeyLimits
  createApiKey: (input: {
    name: string
    use?: string
    dayLimitUsd?: number | null
    d7LimitUsd?: number | null
    d30LimitUsd?: number | null
    ownerName?: string
    memberId?: string
    ownerKind?: 'member' | 'workspace'
    autoCreated?: boolean
  }) => Promise<{ key: LegacyApiKey; fullSecret?: string }>
  setApiKeyStatus: (keyId: string, status: ApiKeyStatus) => Promise<void>
  deleteApiKey: (keyId: string) => Promise<void>
  updateApiKeyLimits: (keyId: string, limits: LegacyKeyLimits) => Promise<void>
  setAPIKeyDefaultLimits: (limits: LegacyKeyLimits) => Promise<void>
  addMember: (input: {
    name?: string
    email: string
    role: 'manager' | 'member'
  }) => Promise<{ member: LegacyMember; emailSent: boolean } | null>
  resendInvite: (memberId: string) => Promise<void>
  updateMemberRole: (memberId: string, role: 'admin' | 'manager' | 'member') => Promise<void>
  setMemberStatus: (memberId: string, status: 'active' | 'suspended') => Promise<void>
  removeMember: (memberId: string) => Promise<{ revokedKeyCount: number }>
  /**
   * Force-refetch every workspace-scoped query (balance, records, keys, …).
   * Call after external state changes we've made — e.g. a Stripe top-up
   * confirmed by the PaymentElement.
   */
  refreshWorkspace: () => void
  setBalanceAlert: (
    input: {
      amountUsd: number
      intervalHours?: number | null
      maxCount?: number | null
    },
    workspaceId?: string
  ) => Promise<void>
  setBillingContact: (contact: { billingEmail?: string; taxId?: string }) => Promise<void>
  saveRoutingRule: (rule: LegacyRoutingRule) => Promise<LegacyRoutingRule>
  deleteRoutingRule: (ruleId: string) => Promise<void>
  setRoutingRuleStatus: (ruleId: string, status: RoutingStatus) => Promise<void>
}

interface UseWorkspaceOptions {
  loadApiKeys?: boolean
}

export function useWorkspace(options: UseWorkspaceOptions = {}): WorkspaceContextValue {
  const { user } = useAuth()
  const {
    workspaces: newWorkspaces,
    workspace: activeWs,
    setActiveWorkspace,
    loading: workspaceLoading
  } = useNewWorkspace()
  const qc = useQueryClient()

  const currentWorkspaceId = activeWs?.id ?? newWorkspaces[0]?.id ?? ''
  const permissions = useMemo(
    () =>
      activeWs
        ? workspacePermissions(activeWs)
        : workspacePermissions({ type: 'personal', role: 'owner' }),
    [activeWs]
  )
  const queryScope = permissions.scope

  const keysQuery = useQuery({
    queryKey: ['apikey/list', currentWorkspaceId, queryScope],
    queryFn: () =>
      apis
        .apikeyList({ workspace_id: currentWorkspaceId, page: 1, page_size: 100 })
        .then(r => r.items),
    enabled: Boolean(currentWorkspaceId) && options.loadApiKeys !== false
  })
  const membersQuery = useQuery({
    queryKey: ['member/list', currentWorkspaceId, permissions.role],
    queryFn: () => listAllWorkspaceMembers(currentWorkspaceId),
    enabled:
      Boolean(currentWorkspaceId) &&
      activeWs?.type === 'enterprise' &&
      permissions.canViewTeamUsage,
    refetchInterval: query =>
      query.state.data?.some(member => member.status === 'invited') ? 15_000 : false
  })
  const metricsQuery = useQuery({
    queryKey: ['usage/model_metrics', currentWorkspaceId, queryScope, 'month'],
    queryFn: () =>
      apis
        .usageModelMetrics({ workspace_id: currentWorkspaceId, range: 'month' })
        .then(r => r.items),
    enabled: Boolean(currentWorkspaceId)
  })
  const selfUsageQuery = useQuery({
    queryKey: ['usage/summary', currentWorkspaceId, queryScope, 'month'],
    queryFn: () => apis.usageSummary({ workspace_id: currentWorkspaceId, range: 'month' }),
    enabled: Boolean(currentWorkspaceId) && permissions.scope === 'self'
  })
  const routingQuery = useQuery({
    queryKey: ['routing/policy/list', currentWorkspaceId],
    queryFn: () => featApis.routingPolicyList(currentWorkspaceId).then(r => r.items),
    enabled: Boolean(currentWorkspaceId) && permissions.canManageWorkspace
  })
  const overviewLoading =
    workspaceLoading ||
    (Boolean(activeWs) &&
      [keysQuery, membersQuery, metricsQuery, selfUsageQuery].some(
        query => query.isLoading && query.data == null
      ))

  const invalidateWorkspace = useCallback(() => {
    qc.invalidateQueries({ queryKey: ['apikey/list', currentWorkspaceId] })
    qc.invalidateQueries({ queryKey: ['member/list', currentWorkspaceId] })
    qc.invalidateQueries({ queryKey: ['billing/records', currentWorkspaceId] })
    qc.invalidateQueries({ queryKey: ['workspace/list'] })
  }, [qc, currentWorkspaceId])

  const workspaceView: LegacyWorkspace | null = useMemo(() => {
    if (!activeWs) return null
    const legacyKeys = (keysQuery.data ?? []).map(toLegacyKey)
    const legacyMembers = (membersQuery.data ?? []).map(toLegacyMember)
    const legacyMetrics = (metricsQuery.data ?? []).map(m => ({
      model: m.model,
      requests: m.requests,
      firstTokenMs: m.first_token_ms_p50,
      fullP95Ms: m.full_p95_ms,
      successRatePercent: m.success_rate_percent,
      inputTokens: m.input_tokens,
      outputTokens: m.output_tokens,
      costUsd: m.cost_usd
    }))
    const billing = toLegacyBilling(
      {
        workspace_id: activeWs.id,
        balance_usd: permissions.canViewBilling ? (activeWs.balance_usd ?? 0) : 0,
        month_spend_usd: permissions.canViewBilling ? (activeWs.month_spend_usd ?? 0) : 0,
        balance_alert_usd: 0,
        estimated_days_left: null,
        currency: 'USD'
      },
      null,
      null
    )
    return {
      id: activeWs.id,
      label: activeWs.label,
      timeZone: activeWs.timezone,
      type: activeWs.type,
      role: permissions.role,
      balanceUsd: 0,
      monthSpendUsd:
        permissions.scope === 'self'
          ? (selfUsageQuery.data?.cost_usd ?? 0)
          : (activeWs.month_spend_usd ?? 0),
      members: activeWs.type === 'enterprise' ? legacyMembers : undefined,
      apiKeyDefaultLimits: activeWs.api_key_default_limits
        ? {
            dayLimitUsd: activeWs.api_key_default_limits.day_limit_usd ?? undefined,
            d7LimitUsd: activeWs.api_key_default_limits.d7_limit_usd ?? undefined,
            d30LimitUsd: activeWs.api_key_default_limits.d30_limit_usd ?? undefined
          }
        : undefined,
      apiKeys: legacyKeys,
      routingRules: (routingQuery.data ?? []).map(toLegacyRoutingRule),
      modelMetrics: legacyMetrics,
      logs: [],
      billing
    }
  }, [
    activeWs,
    permissions,
    keysQuery.data,
    membersQuery.data,
    metricsQuery.data,
    selfUsageQuery.data,
    routingQuery.data
  ])

  // Fall back placeholders so views can render before workspace is chosen.
  const workspaceViewOrEmpty: LegacyWorkspace = workspaceView ?? {
    id: '',
    label: '…',
    timeZone: 'Asia/Shanghai',
    type: 'personal',
    role: 'owner',
    balanceUsd: 0,
    monthSpendUsd: 0,
    apiKeys: [],
    routingRules: [],
    modelMetrics: [],
    logs: [],
    billing: {
      balanceUsd: 0,
      monthSpendUsd: 0,
      creditLimitUsd: null,
      creditUsedUsd: null,
      availableUsd: null,
      balanceAlertUsd: 0,
      balanceAlertNotificationIntervalHours: null,
      balanceAlertNotificationMaxCount: null,
      balanceAlertNotificationIntervalUsesPlatformDefault: false,
      balanceAlertNotificationMaxCountUsesPlatformDefault: false,
      estimatedDaysLeft: null,
      defaultCardLast4: '',
      billingEmail: '',
      taxId: ''
    }
  }

  const currentUserRole: Member['role'] | null = useMemo(() => {
    if (!activeWs) return null
    if (activeWs.type === 'personal') return null
    return activeWs.role ?? null
  }, [activeWs])

  const workspacesLegacy: LegacyWorkspace[] = useMemo(() => {
    return newWorkspaces.map((w: Workspace) => ({
      id: w.id,
      label: w.label,
      timeZone: w.timezone,
      type: w.type,
      role: w.role,
      balanceUsd: workspacePermissions(w).canViewBilling ? (w.balance_usd ?? 0) : 0,
      monthSpendUsd: w.month_spend_usd ?? 0,
      apiKeys: [],
      routingRules: [],
      modelMetrics: [],
      logs: [],
      billing: {
        balanceUsd: workspacePermissions(w).canViewBilling ? (w.balance_usd ?? 0) : 0,
        monthSpendUsd: workspacePermissions(w).canViewBilling ? (w.month_spend_usd ?? 0) : 0,
        creditLimitUsd: null,
        creditUsedUsd: null,
        availableUsd: null,
        balanceAlertUsd: 0,
        balanceAlertNotificationIntervalHours: null,
        balanceAlertNotificationMaxCount: null,
        balanceAlertNotificationIntervalUsesPlatformDefault: false,
        balanceAlertNotificationMaxCountUsesPlatformDefault: false,
        estimatedDaysLeft: null,
        defaultCardLast4: '',
        billingEmail: '',
        taxId: ''
      }
    }))
  }, [newWorkspaces])

  // ─── Mutations ────────────────────────────────────────────────────────
  const createApiKey: WorkspaceContextValue['createApiKey'] = useCallback(
    async input => {
      const limits: {
        day_limit_usd?: number | null
        d7_limit_usd?: number | null
        d30_limit_usd?: number | null
      } = {}
      if (input.dayLimitUsd !== undefined) limits.day_limit_usd = input.dayLimitUsd
      if (input.d7LimitUsd !== undefined) limits.d7_limit_usd = input.d7LimitUsd
      if (input.d30LimitUsd !== undefined) limits.d30_limit_usd = input.d30LimitUsd
      if (activeWs?.type === 'enterprise' && !permissions.canAssignApiKeys) {
        throw new Error('Only workspace Admins can assign API keys')
      }
      if (activeWs?.type === 'enterprise' && input.ownerKind !== 'workspace' && !input.memberId) {
        throw new Error('Select a member before assigning an API key')
      }
      const memberId =
        activeWs?.type === 'enterprise' && input.ownerKind !== 'workspace'
          ? input.memberId
          : undefined
      const res = await apis.apikeyCreate({
        workspace_id: currentWorkspaceId,
        name: input.name,
        use: input.use,
        billing_type: 'credit_balance',
        member_id: memberId,
        owner_kind: input.ownerKind,
        limits
      })
      invalidateWorkspace()
      return { key: toLegacyKey(res.key), fullSecret: res.full_secret }
    },
    [activeWs?.type, currentWorkspaceId, invalidateWorkspace, permissions.canAssignApiKeys]
  )

  const setApiKeyStatus = useCallback(
    async (keyId: string, status: ApiKeyStatus) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only workspace Admins can change API key status')
      }
      await apis.apikeySetStatus({ workspace_id: currentWorkspaceId, key_id: keyId, status })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace, permissions.canAssignApiKeys]
  )

  const deleteApiKey = useCallback(
    async (keyId: string) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only workspace Admins can delete API keys')
      }
      await apis.apikeyDelete({ workspace_id: currentWorkspaceId, key_id: keyId })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace, permissions.canAssignApiKeys]
  )

  const updateApiKeyLimits = useCallback(
    async (keyId: string, limits: LegacyKeyLimits) => {
      if (!permissions.canAssignApiKeys) {
        throw new Error('Only workspace Admins can change API key limits')
      }
      await apis.apikeyUpdateLimits({
        workspace_id: currentWorkspaceId,
        key_id: keyId,
        limits: {
          day_limit_usd: limits.dayLimitUsd ?? null,
          d7_limit_usd: limits.d7LimitUsd ?? null,
          d30_limit_usd: limits.d30LimitUsd ?? null
        }
      })
      invalidateWorkspace()
      qc.invalidateQueries({ queryKey: ['apikey/get', currentWorkspaceId, keyId] })
    },
    [currentWorkspaceId, invalidateWorkspace, permissions.canAssignApiKeys, qc]
  )

  const setAPIKeyDefaultLimits = useCallback(
    async (limits: LegacyKeyLimits) => {
      await wsApis.workspaceUpdate({
        workspace_id: currentWorkspaceId,
        api_key_default_limits: toAPIKeyDefaultLimitTemplateInput(limits)
      })
      qc.invalidateQueries({ queryKey: ['workspace/list'] })
    },
    [currentWorkspaceId, qc]
  )

  const addMember: WorkspaceContextValue['addMember'] = useCallback(
    async ({ name, email, role }) => {
      if (activeWs?.type !== 'enterprise') return null
      const res = await wsApis.memberInvite({
        workspace_id: currentWorkspaceId,
        email,
        name,
        role
      })
      invalidateWorkspace()
      return {
        member: toLegacyMember(res.member),
        emailSent: res.email_queued
      }
    },
    [activeWs, currentWorkspaceId, invalidateWorkspace]
  )

  const resendInvite = useCallback(
    async (memberId: string) => {
      await wsApis.memberResendInvite({ workspace_id: currentWorkspaceId, member_id: memberId })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  const updateMemberRole = useCallback(
    async (memberId: string, role: 'admin' | 'manager' | 'member') => {
      await wsApis.memberUpdate({
        workspace_id: currentWorkspaceId,
        member_id: memberId,
        role
      })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  const setMemberStatus = useCallback(
    async (memberId: string, status: 'active' | 'suspended') => {
      await wsApis.memberUpdate({
        workspace_id: currentWorkspaceId,
        member_id: memberId,
        status
      })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  const removeMember = useCallback(
    async (memberId: string) => {
      const result = await wsApis.memberRemove({
        workspace_id: currentWorkspaceId,
        member_id: memberId
      })
      invalidateWorkspace()
      return { revokedKeyCount: result.revoked_key_count }
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  const setBalanceAlert = useCallback(
    async (
      input: {
        amountUsd: number
        intervalHours?: number | null
        maxCount?: number | null
      },
      workspaceId?: string
    ) => {
      await apis.billingAlertSet({
        workspace_id: workspaceId ?? currentWorkspaceId,
        balance_alert_usd: input.amountUsd,
        balance_alert_notification_interval_hours: input.intervalHours,
        balance_alert_notification_max_count: input.maxCount
      })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  const setBillingContact = useCallback(
    async (contact: { billingEmail?: string; taxId?: string }) => {
      await apis.billingContactUpdate({
        workspace_id: currentWorkspaceId,
        billing_email: contact.billingEmail,
        tax_id: contact.taxId
      })
      invalidateWorkspace()
    },
    [currentWorkspaceId, invalidateWorkspace]
  )

  void user
  const saveRoutingRule = useCallback(
    async (rule: LegacyRoutingRule) => {
      const payload = fromLegacyRoutingRule(rule, currentWorkspaceId)
      const existing = (routingQuery.data ?? []).find(r => r.id === rule.id)
      try {
        const saved = existing
          ? await featApis.routingPolicyUpdate({ ...payload, policy_id: rule.id })
          : await featApis.routingPolicyCreate(payload)
        return toLegacyRoutingRule(saved)
      } finally {
        // Platform persists the policy before rebuilding derived Gateway cfg.
        // Re-read even on a propagation error so the UI never hides committed PG state.
        qc.invalidateQueries({ queryKey: ['routing/policy/list', currentWorkspaceId] })
        qc.invalidateQueries({ queryKey: ['apikey/list', currentWorkspaceId] })
      }
    },
    [currentWorkspaceId, routingQuery.data, qc]
  )

  const setRoutingRuleStatus = useCallback(
    async (ruleId: string, status: RoutingStatus) => {
      try {
        await featApis.routingPolicySetStatus({
          workspace_id: currentWorkspaceId,
          policy_id: ruleId,
          status
        })
      } finally {
        qc.invalidateQueries({ queryKey: ['routing/policy/list', currentWorkspaceId] })
        qc.invalidateQueries({ queryKey: ['apikey/list', currentWorkspaceId] })
      }
    },
    [currentWorkspaceId, qc]
  )

  const deleteRoutingRule = useCallback(
    async (ruleId: string) => {
      try {
        await featApis.routingPolicyDelete({
          workspace_id: currentWorkspaceId,
          policy_id: ruleId
        })
      } finally {
        qc.invalidateQueries({ queryKey: ['routing/policy/list', currentWorkspaceId] })
        qc.invalidateQueries({ queryKey: ['apikey/list', currentWorkspaceId] })
      }
    },
    [currentWorkspaceId, qc]
  )

  return {
    workspaces: workspacesLegacy,
    activeWorkspaceId: currentWorkspaceId,
    workspace: workspaceViewOrEmpty,
    loading: workspaceLoading,
    overviewLoading,
    setActiveWorkspace,
    currentUserRole,
    permissions,
    isCurrentUserAdmin: permissions.canManageWorkspace,
    apiKeyDefaultLimits: workspaceViewOrEmpty.apiKeyDefaultLimits ?? {},
    createApiKey,
    setApiKeyStatus,
    deleteApiKey,
    updateApiKeyLimits,
    setAPIKeyDefaultLimits,
    addMember,
    resendInvite,
    updateMemberRole,
    setMemberStatus,
    removeMember,
    refreshWorkspace: invalidateWorkspace,
    setBalanceAlert,
    setBillingContact,
    saveRoutingRule,
    deleteRoutingRule,
    setRoutingRuleStatus
  }
}
