import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import {
  ArrowDown,
  ArrowUp,
  KeyRound,
  Layers3,
  Pencil,
  Plus,
  RefreshCcw,
  Route,
  Save,
  Trash2,
  X
} from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'

import {
  Badge,
  Card,
  Link,
  Spinner,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Combobox, Dropdown, Option } from '@/components/ui/select'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import { Tooltip } from '@/components/ui/tooltip'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { Toast } from '@/features/console/components/Toast'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { TablePager } from '@/features/console/components/TablePager'
import { RoutingPolicyDetails } from '@/features/console/components/RoutingPolicyDetails'
import { RoutingSectionHeading } from '@/features/console/components/RoutingSectionHeading'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { DataTableViewport } from '@/components/table/DataTable'
import {
  dataTableClassName,
  viewportFillingDataTableStyle,
  viewportFillingTableCardStyle
} from '@/components/table/dataTableStyles'
import { FamilyModelPicker } from '@/components/models/FamilyModelPicker'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import * as featureApis from '@/api/endpoints/features'
import type { LegacyRoutingRule } from '@/features/console/state/platformConsoleState'
import { toLegacyRoutingRule, useConsoleState } from '@/features/console/state/platformConsoleState'
import { useCatalogModels } from '@/hooks/useCatalog'
import { useI18n } from '@/i18n/I18nProvider'
import { getIntlLocale } from '@/i18n/locale'
import { MAX_FALLBACK_MODELS_PER_CHAIN, routingPolicyFormReducer } from './routingPolicyFormState'
import {
  filterRoutingModelCandidates,
  routingModelsShareProtocol,
  routingModelProtocols,
  toRoutingCatalogModel,
  type RoutingCatalogModel
} from './routingModelSelection'
import {
  changeRoutingAPIKeyScope,
  filterRoutingAPIKeys,
  toggleRoutingAPIKey,
  type RoutingPolicyAssignmentState
} from '../state/routingPolicyAssignment'
import { ROUTING_POLICY_QUERY_KEY, routingPolicyIdFromSearch } from '../state/routingPolicyLink'

type RoutingDrawerMode = 'create' | 'view' | 'edit'

function errorMessage(error: unknown, fallback: string) {
  return error instanceof Error && error.message ? error.message : fallback
}

function routingProtocolLabel(protocol: string) {
  const labels: Record<string, string> = {
    anthropic_messages: 'Anthropic Messages',
    gemini_generate_content: 'Gemini Generate Content',
    openai_chat_completions: 'OpenAI Chat Completions',
    openai_embeddings: 'OpenAI Embeddings',
    openai_responses: 'OpenAI Responses'
  }
  return labels[protocol] ?? protocol
}

function RoutingModelScopeSummary({ models }: { models: readonly string[] }) {
  const { copy } = useI18n()

  if (models.length === 0) {
    return (
      <Badge appearance="outline" color="brand" size="small" style={{ whiteSpace: 'nowrap' }}>
        {copy('全部模型', 'All models')}
      </Badge>
    )
  }

  const accessibleLabel = copy(
    `允许 ${models.length} 个模型：${models.join('、')}`,
    `${models.length} allowed models: ${models.join(', ')}`
  )
  const previewModels = models.slice(0, 5)
  const remainingPreviewCount = models.length - previewModels.length
  const tooltipLabel = copy(
    `已允许 ${models.length} 个模型：${previewModels.join('、')}${
      remainingPreviewCount > 0 ? `，另有 ${remainingPreviewCount} 个；编辑策略可查看完整范围` : ''
    }`,
    `${models.length} allowed models: ${previewModels.join(', ')}${
      remainingPreviewCount > 0
        ? `, plus ${remainingPreviewCount} more; edit the policy to view the full scope`
        : ''
    }`
  )

  return (
    <Tooltip content={tooltipLabel} relationship="description">
      <div
        aria-label={accessibleLabel}
        tabIndex={0}
        style={{
          alignItems: 'center',
          display: 'flex',
          gap: 6,
          maxWidth: '100%',
          minWidth: 0,
          whiteSpace: 'nowrap'
        }}>
        <Text
          size={200}
          style={{
            display: 'block',
            flex: '1 1 auto',
            fontFamily: tokens.fontFamilyMonospace,
            minWidth: 0,
            overflow: 'hidden',
            textOverflow: 'ellipsis',
            whiteSpace: 'nowrap'
          }}>
          {models[0]}
        </Text>
        {models.length > 1 ? (
          <Badge
            appearance="outline"
            color="brand"
            size="small"
            style={{ flexShrink: 0, whiteSpace: 'nowrap' }}>
            +{models.length - 1}
          </Badge>
        ) : null}
      </div>
    </Tooltip>
  )
}

export default function RoutingView() {
  const { copy, locale } = useI18n()
  const {
    platform,
    ready,
    sessionKey,
    saveRoutingRule,
    deleteRoutingRule,
    setRoutingRuleStatus,
    permissions
  } = useConsoleState()
  const modelsQuery = useCatalogModels()
  const [searchParams, setSearchParams] = useSearchParams()
  const targetPolicyId = routingPolicyIdFromSearch(`?${searchParams.toString()}`)
  const handledTargetRef = useRef<string | null>(null)

  const [drawerOpen, setDrawerOpen] = useState(false)
  const [drawerMode, setDrawerMode] = useState<RoutingDrawerMode>('create')
  const [editingRule, setEditingRule] = useState<LegacyRoutingRule | null>(null)
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false)
  const [ruleToDelete, setRuleToDelete] = useState<LegacyRoutingRule | null>(null)
  const [toastMsg, setToastMsg] = useState('')
  const [opError, setOpError] = useState('')
  const [saving, setSaving] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)

  const [formName, setFormName] = useState('')
  const [formFallbackMode, setFormFallbackMode] = useState<'auto' | 'explicit'>('auto')
  const [routingForm, dispatchRoutingForm] = useReducer(routingPolicyFormReducer, {
    allowedModels: [],
    fallbackChains: []
  })
  const [formAssignment, setFormAssignment] = useState<RoutingPolicyAssignmentState>({
    scope: 'selected',
    selectedApiKeyIds: []
  })
  const [formApiKeySearch, setFormApiKeySearch] = useState('')
  const [formPriority, setFormPriority] = useState(100)

  const formAllowedModels = routingForm.allowedModels
  const formFallbackChains = routingForm.fallbackChains

  const rulesQuery = useQuery({
    queryKey: ['routing/policy/list', sessionKey, page, pageSize],
    queryFn: () =>
      featureApis.routingPolicyList({
        page,
        page_size: pageSize
      }),
    enabled: ready
  })
  const rules = useMemo(
    () => (rulesQuery.data?.items ?? []).map(toLegacyRoutingRule),
    [rulesQuery.data?.items]
  )
  const targetPolicyQuery = useQuery({
    queryKey: ['routing/policy/get', sessionKey, targetPolicyId],
    queryFn: () =>
      featureApis.routingPolicyGet({
        policy_id: targetPolicyId!
      }),
    enabled: ready && Boolean(targetPolicyId),
    retry: false
  })
  const rulesTotal = rulesQuery.data?.total ?? 0
  const catalogModels = useMemo(
    () => [...(modelsQuery.data ?? [])].sort((a, b) => a.slug.localeCompare(b.slug)),
    [modelsQuery.data]
  )
  const routingCatalogModels = useMemo<RoutingCatalogModel[]>(
    () => catalogModels.map(toRoutingCatalogModel),
    [catalogModels]
  )
  const routableCatalogModels = useMemo(
    () => routingCatalogModels.filter(model => model.apiProtocols.length > 0),
    [routingCatalogModels]
  )
  const catalogSlugs = useMemo(
    () => new Set(catalogModels.map(model => model.slug)),
    [catalogModels]
  )
  const catalogModelsBySlug = useMemo(
    () => new Map(routingCatalogModels.map(model => [model.slug, model])),
    [routingCatalogModels]
  )
  const allowedModelPickerModels = useMemo<RoutingCatalogModel[]>(
    () => [
      ...routableCatalogModels,
      ...formAllowedModels
        .filter(model => !routableCatalogModels.some(catalogModel => catalogModel.slug === model))
        .map(model => ({
          apiProtocols: catalogModelsBySlug.get(model)?.apiProtocols ?? [],
          facets: {
            protocol: catalogModelsBySlug.get(model)?.apiProtocols ?? []
          },
          slug: model,
          family: catalogModelsBySlug.has(model)
            ? copy('缺少路由协议', 'Missing routing protocol')
            : copy('目录中已不存在', 'Missing from catalog')
        }))
    ],
    [catalogModelsBySlug, copy, formAllowedModels, routableCatalogModels]
  )
  const modelPickerFacets = useMemo(
    () => [
      {
        allLabel: copy('全部兼容协议', 'All protocols'),
        key: 'protocol',
        label: copy('API 协议筛选', 'API protocol filter'),
        options: routingModelProtocols(routingCatalogModels).map(value => ({
          label: routingProtocolLabel(value),
          value
        }))
      }
    ],
    [copy, routingCatalogModels]
  )
  const formFallbackPrimaryCandidates = useMemo(
    () =>
      filterRoutingModelCandidates(routableCatalogModels, {
        excludedSlugs: formFallbackChains.map(chain => chain.primaryModel),
        scopeSlugs: formAllowedModels
      }),
    [formAllowedModels, formFallbackChains, routableCatalogModels]
  )
  const fallbackCandidatesByPrimary = useMemo(() => {
    const candidates = new Map<string, RoutingCatalogModel[]>()
    formFallbackChains.forEach(chain => {
      const primary = catalogModelsBySlug.get(chain.primaryModel)
      if (!primary || primary.apiProtocols.length === 0) {
        candidates.set(chain.primaryModel, [])
        return
      }
      candidates.set(
        chain.primaryModel,
        filterRoutingModelCandidates(routingCatalogModels, {
          excludedSlugs: [chain.primaryModel, ...chain.fallbackModels],
          requiredProtocols: primary.apiProtocols,
          scopeSlugs: formAllowedModels
        })
      )
    })
    return candidates
  }, [catalogModelsBySlug, formAllowedModels, formFallbackChains, routingCatalogModels])
  const formApiKeyIds = formAssignment.selectedApiKeyIds
  const selectedApiKeys = useMemo(
    () => platform.apiKeys.filter(apiKey => formApiKeyIds.includes(apiKey.id)),
    [formApiKeyIds, platform.apiKeys]
  )
  const filteredApiKeys = useMemo(
    () => filterRoutingAPIKeys(platform.apiKeys, formApiKeySearch),
    [formApiKeySearch, platform.apiKeys]
  )

  const openCreateDrawer = () => {
    setDrawerMode('create')
    setEditingRule(null)
    setFormName('')
    setFormFallbackMode('auto')
    dispatchRoutingForm({ type: 'reset', state: { allowedModels: [], fallbackChains: [] } })
    setFormAssignment({ scope: 'selected', selectedApiKeyIds: [] })
    setFormApiKeySearch('')
    setFormPriority(100)
    setDrawerOpen(true)
  }

  const openRuleDrawer = useCallback((rule: LegacyRoutingRule, mode: 'view' | 'edit') => {
    setDrawerMode(mode)
    setEditingRule(rule)
    setFormName(rule.name)
    setFormFallbackMode(rule.fallbackMode)
    dispatchRoutingForm({
      type: 'reset',
      state: { allowedModels: rule.allowedModels, fallbackChains: rule.fallbackChains }
    })
    setFormAssignment({ scope: rule.apiKeyScope, selectedApiKeyIds: rule.boundApiKeyIds })
    setFormApiKeySearch('')
    setFormPriority(rule.priority)
    setDrawerOpen(true)
  }, [])

  const openViewDrawer = useCallback(
    (rule: LegacyRoutingRule) => openRuleDrawer(rule, 'view'),
    [openRuleDrawer]
  )

  const openEditDrawer = useCallback(
    (rule: LegacyRoutingRule) => openRuleDrawer(rule, 'edit'),
    [openRuleDrawer]
  )

  const clearTargetPolicy = useCallback(() => {
    if (!searchParams.has(ROUTING_POLICY_QUERY_KEY)) return
    const next = new URLSearchParams(searchParams)
    next.delete(ROUTING_POLICY_QUERY_KEY)
    setSearchParams(next, { replace: true })
  }, [searchParams, setSearchParams])

  const closeDrawer = useCallback(() => {
    setDrawerOpen(false)
    clearTargetPolicy()
  }, [clearTargetPolicy])

  useEffect(() => {
    if (!targetPolicyId) {
      handledTargetRef.current = null
      return
    }
    if (!targetPolicyQuery.isSuccess && !targetPolicyQuery.isError) return

    let cancelled = false
    queueMicrotask(() => {
      if (cancelled) return

      const targetKey = `${sessionKey}:${targetPolicyId}`
      if (handledTargetRef.current === targetKey) return
      handledTargetRef.current = targetKey

      const policy = targetPolicyQuery.data?.policy
      if (targetPolicyQuery.isError || !policy) {
        setOpError(
          copy(
            `未找到路由策略 ${targetPolicyId}，它可能已被删除。`,
            `Routing policy ${targetPolicyId} was not found or may have been deleted.`
          )
        )
        clearTargetPolicy()
        return
      }

      openViewDrawer(toLegacyRoutingRule(policy))
    })

    return () => {
      cancelled = true
    }
  }, [
    clearTargetPolicy,
    copy,
    openViewDrawer,
    targetPolicyId,
    targetPolicyQuery.data?.policy,
    targetPolicyQuery.isError,
    targetPolicyQuery.isSuccess,
    sessionKey
  ])

  const fallbackCandidatesForChain = (primaryModel: string) => {
    return fallbackCandidatesByPrimary.get(primaryModel) ?? []
  }

  const addFallbackChain = (primaryModel: string) => {
    if (!formFallbackPrimaryCandidates.some(model => model.slug === primaryModel)) {
      setToastMsg(
        copy('请从当前模型范围中选择主模型', 'Choose a primary from the current model scope')
      )
      return
    }
    if (formFallbackChains.some(chain => chain.primaryModel === primaryModel)) {
      setToastMsg(copy('该主模型已有回退链', 'This primary model already has a fallback chain'))
      return
    }
    dispatchRoutingForm({ type: 'addFallbackChain', primaryModel })
  }

  const addModelToFallback = (primaryModel: string, model: string) => {
    const chain = formFallbackChains.find(item => item.primaryModel === primaryModel)
    if (!chain) return
    if (!fallbackCandidatesForChain(primaryModel).some(candidate => candidate.slug === model)) {
      setToastMsg(
        copy(
          '请从当前模型范围和筛选结果中选择协议兼容的回退模型',
          'Choose a protocol-compatible fallback from the current scope'
        )
      )
      return
    }
    if (model === primaryModel) {
      setToastMsg(copy('主模型不能回退到自身', 'A primary model cannot fall back to itself'))
      return
    }
    if (chain.fallbackModels.includes(model)) {
      setToastMsg(copy('模型已在回退链中', 'Model is already in the fallback chain'))
      return
    }
    if (chain.fallbackModels.length >= MAX_FALLBACK_MODELS_PER_CHAIN) {
      setToastMsg(
        copy(
          `每条回退链最多 ${MAX_FALLBACK_MODELS_PER_CHAIN} 个模型`,
          `Each fallback chain supports up to ${MAX_FALLBACK_MODELS_PER_CHAIN} models`
        )
      )
      return
    }
    dispatchRoutingForm({ type: 'addFallbackModel', primaryModel, model })
  }

  const removeFallbackChain = (primaryModel: string) => {
    dispatchRoutingForm({ type: 'removeFallbackChain', primaryModel })
  }

  const moveFallback = (primaryModel: string, index: number, direction: -1 | 1) => {
    dispatchRoutingForm({ type: 'moveFallbackModel', primaryModel, index, direction })
  }

  const toggleAssignedApiKey = (apiKeyId: string) => {
    setFormAssignment(current => toggleRoutingAPIKey(current, apiKeyId))
    setFormApiKeySearch('')
  }

  const handleSave = async () => {
    if (!formName.trim()) {
      setToastMsg(copy('请输入策略名称', 'Name is required'))
      return
    }
    if (formAssignment.scope === 'selected' && formApiKeyIds.length === 0) {
      setToastMsg(copy('请至少选择一把 API Key', 'Select at least one API key'))
      return
    }
    if (!Number.isInteger(formPriority) || formPriority < 1 || formPriority > 1000) {
      setToastMsg(
        copy('优先级必须是 1 到 1000 的整数', 'Priority must be an integer from 1 to 1000')
      )
      return
    }
    if (
      formFallbackMode === 'explicit' &&
      formAllowedModels.length > 0 &&
      formFallbackChains.some(
        chain =>
          !formAllowedModels.includes(chain.primaryModel) ||
          chain.fallbackModels.some(model => !formAllowedModels.includes(model))
      )
    ) {
      setToastMsg(
        copy(
          '存在不在模型范围内的主模型或回退模型，请将其加入范围或从回退规则中移除',
          'A primary or fallback model is outside the model scope. Add it to the scope or remove it from the fallback rule.'
        )
      )
      return
    }
    if (
      formFallbackMode === 'explicit' &&
      formFallbackChains.some(chain => {
        const primary = catalogModelsBySlug.get(chain.primaryModel)
        if (!primary || primary.apiProtocols.length === 0) return true
        return chain.fallbackModels.some(model => {
          const target = catalogModelsBySlug.get(model)
          return !target || !routingModelsShareProtocol(primary, target)
        })
      })
    ) {
      setToastMsg(
        copy(
          '存在未登记或 API 协议不兼容的回退模型，请调整后再保存',
          'A fallback model is unregistered or API-protocol incompatible. Fix it before saving.'
        )
      )
      return
    }
    if (
      formFallbackMode === 'explicit' &&
      (formFallbackChains.length === 0 ||
        formFallbackChains.some(chain => chain.fallbackModels.length === 0))
    ) {
      setToastMsg(
        copy(
          '自定义模式下至少创建一条回退链，且每条链至少包含一个回退模型',
          'Create at least one fallback chain, with at least one fallback model in each chain'
        )
      )
      return
    }

    const rule: LegacyRoutingRule = {
      id: editingRule?.id || '',
      name: formName.trim(),
      status: editingRule?.status || 'active',
      apiKeyScope: formAssignment.scope,
      priority: formPriority,
      allowedModels: formAllowedModels,
      fallbackMode: formFallbackMode,
      fallbackChains: formFallbackMode === 'explicit' ? formFallbackChains : [],
      boundApiKeyIds: formAssignment.scope === 'all' ? [] : formApiKeyIds,
      version: editingRule?.version || 1,
      updatedAt: new Date().toISOString()
    }

    setSaving(true)
    let savedRule: LegacyRoutingRule
    try {
      savedRule = await saveRoutingRule(rule)
    } catch (error: unknown) {
      setOpError(errorMessage(error, copy('策略保存失败', 'Policy save failed')))
      setSaving(false)
      return
    }

    setEditingRule(savedRule)
    setToastMsg(
      editingRule
        ? copy('策略与 API Key 范围已更新', 'Policy and API key scope updated')
        : copy('策略已创建并生效', 'Policy created and activated')
    )
    closeDrawer()
    setSaving(false)
  }

  const handleToggleStatus = async (rule: LegacyRoutingRule) => {
    const newStatus = rule.status === 'active' ? 'paused' : 'active'
    try {
      await setRoutingRuleStatus(rule.id, newStatus)
      setToastMsg(
        newStatus === 'active'
          ? copy('策略已启用', 'Policy activated')
          : copy('策略已暂停', 'Policy paused')
      )
    } catch (error: unknown) {
      setOpError(errorMessage(error, copy('状态修改失败', 'Status change failed')))
    }
  }

  const handleDelete = async () => {
    if (!ruleToDelete) return
    try {
      await deleteRoutingRule(ruleToDelete.id)
      setToastMsg(
        copy('策略已删除，相关 API Key 已解除绑定', 'Policy deleted and API keys unbound')
      )
      setDeleteDialogOpen(false)
      setRuleToDelete(null)
    } catch (error: unknown) {
      setOpError(errorMessage(error, copy('删除失败', 'Delete failed')))
    }
  }

  return (
    <>
      <ConsolePageHeader
        title={copy('路由策略', 'Routing Policies')}
        actions={
          permissions.canManageWorkspace ? (
            <Button appearance="primary" icon={<Plus />} onClick={openCreateDrawer}>
              {copy('创建策略', 'Create Policy')}
            </Button>
          ) : undefined
        }
      />

      <ConsoleSection fillViewport>
        <ConsolePanel style={viewportFillingTableCardStyle}>
          {rulesQuery.isLoading && rulesQuery.data == null ? (
            <div style={{ display: 'flex', flex: 1, minHeight: 0, padding: 16 }}>
              <ConsoleTableSkeleton
                columns={5}
                label={copy('正在加载路由策略', 'Loading routing policies')}
                rows={6}
              />
            </div>
          ) : rulesQuery.isError && rulesQuery.data == null ? (
            <div
              style={{
                display: 'flex',
                flex: 1,
                minHeight: 200,
                alignItems: 'center',
                justifyContent: 'center',
                flexDirection: 'column',
                padding: '48px 24px',
                textAlign: 'center'
              }}>
              <Text style={{ color: tokens.colorPaletteRedForeground1 }}>
                {copy('路由策略加载失败。', 'Could not load routing policies.')}
              </Text>
              <Button appearance="secondary" size="small" onClick={() => void rulesQuery.refetch()}>
                {copy('重试', 'Retry')}
              </Button>
            </div>
          ) : rules.length === 0 ? (
            <div
              style={{
                display: 'flex',
                flex: 1,
                minHeight: 200,
                alignItems: 'center',
                justifyContent: 'center',
                padding: '48px 24px',
                textAlign: 'center'
              }}>
              <Text size={400} style={{ color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '暂无路由策略。创建后即可绑定 API Key 并配置回退链。',
                  'No routing policies yet. Create one to bind API keys and configure fallback.'
                )}
              </Text>
            </div>
          ) : (
            <DataTableViewport style={viewportFillingDataTableStyle}>
              <Table
                className={dataTableClassName('table-fixed')}
                style={{ minWidth: 1080 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[13%]">{copy('名称', 'Name')}</TableHeaderCell>
                    <TableHeaderCell className="w-[8%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[21%]">
                      {copy('模型范围', 'Model Scope')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[9%]">
                      {copy('回退模式', 'Fallback Mode')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[8%]">{copy('优先级', 'Priority')}</TableHeaderCell>
                    <TableHeaderCell className="w-[14%]">
                      {copy('API Key 范围', 'API Key Scope')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[13%]">{copy('更新时间', 'Updated')}</TableHeaderCell>
                    <TableHeaderCell className="w-[14%]">
                      {copy('操作', 'Actions')}
                    </TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {rules.map(rule => (
                    <TableRow key={rule.id}>
                      <TableCell>
                        <Link
                          as="button"
                          aria-label={copy(`查看策略 ${rule.name}`, `View policy ${rule.name}`)}
                          onClick={() => openViewDrawer(rule)}
                          style={{ fontWeight: tokens.fontWeightSemibold }}>
                          {rule.name}
                        </Link>
                      </TableCell>
                      <TableCell>
                        <Badge
                          appearance="tint"
                          color={rule.status === 'active' ? 'success' : 'danger'}>
                          {rule.status === 'active'
                            ? copy('启用', 'Active')
                            : copy('暂停', 'Paused')}
                        </Badge>
                      </TableCell>
                      <TableCell className="overflow-hidden">
                        <RoutingModelScopeSummary models={rule.allowedModels} />
                      </TableCell>
                      <TableCell>
                        <Badge color={rule.fallbackMode === 'auto' ? 'brand' : 'important'}>
                          {rule.fallbackMode === 'auto'
                            ? copy('自动', 'Auto')
                            : copy('自定义', 'Custom')}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <Badge appearance="outline">{rule.priority}</Badge>
                      </TableCell>
                      <TableCell>
                        <Text size={200}>
                          {rule.apiKeyScope === 'all'
                            ? copy('全部（含后续新增）', 'All, including future keys')
                            : copy(
                                `固定 ${rule.boundApiKeyIds.length} 把`,
                                `${rule.boundApiKeyIds.length} selected keys`
                              )}
                        </Text>
                      </TableCell>
                      <TableCell>
                        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                          {new Date(rule.updatedAt).toLocaleString(getIntlLocale(locale))}
                        </Text>
                      </TableCell>
                      <TableCell>
                        {permissions.canManageWorkspace ? (
                          <div className="flex items-center gap-3">
                            <Button
                              aria-label={copy(`编辑策略 ${rule.name}`, `Edit policy ${rule.name}`)}
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => openEditDrawer(rule)}>
                              {copy('编辑', 'Edit')}
                            </Button>
                            <Button
                              aria-label={
                                rule.status === 'active'
                                  ? copy(`暂停策略 ${rule.name}`, `Pause policy ${rule.name}`)
                                  : copy(`启用策略 ${rule.name}`, `Activate policy ${rule.name}`)
                              }
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => handleToggleStatus(rule)}>
                              {rule.status === 'active'
                                ? copy('暂停', 'Pause')
                                : copy('启用', 'Activate')}
                            </Button>
                            <Button
                              aria-label={copy(
                                `删除策略 ${rule.name}`,
                                `Delete policy ${rule.name}`
                              )}
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => {
                                setRuleToDelete(rule)
                                setDeleteDialogOpen(true)
                              }}>
                              {copy('删除', 'Delete')}
                            </Button>
                          </div>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </DataTableViewport>
          )}
          <TablePager
            page={page}
            pageSize={pageSize}
            total={rulesTotal}
            onPage={setPage}
            onPageSize={setPageSize}
            onRefresh={() => void rulesQuery.refetch()}
            isRefreshing={rulesQuery.isFetching}
          />
        </ConsolePanel>
      </ConsoleSection>

      <OverlayDrawer
        className="routing-policy-drawer"
        open={drawerOpen}
        onOpenChange={(_, data) => {
          if (saving || data.open) return
          closeDrawer()
        }}
        position="end"
        size="large"
        style={{ maxWidth: '100vw', overflow: 'hidden', width: 'min(1080px, 100vw)' }}>
        <div
          className="routing-policy-drawer-shell"
          style={{
            display: 'flex',
            flexDirection: 'column',
            height: '100dvh',
            maxHeight: '100dvh',
            minWidth: 0,
            overflow: 'hidden'
          }}>
          <header
            style={{
              borderBottom: `1px solid ${tokens.colorNeutralStroke2}`,
              padding: '22px 24px 18px'
            }}>
            <Text block size={600} weight="semibold">
              {drawerMode === 'view'
                ? (editingRule?.name ?? copy('路由策略详情', 'Routing policy details'))
                : drawerMode === 'edit'
                  ? copy('编辑路由策略', 'Edit routing policy')
                  : copy('创建路由策略', 'Create routing policy')}
            </Text>
            <Text block size={200} style={{ color: tokens.colorNeutralForeground3, marginTop: 4 }}>
              {drawerMode === 'view'
                ? copy(
                    '路由策略详情：查看模型范围、回退顺序，以及该策略应用到哪些 API Key。',
                    'Routing policy details: review model access, fallback order, and which API keys use this policy.'
                  )
                : copy(
                    '定义模型范围、回退顺序，以及该策略应用到哪些 API Key。',
                    'Define model access, fallback order, and which API keys use this policy.'
                  )}
            </Text>
          </header>

          <div
            className="routing-policy-drawer-scroll"
            style={{
              flex: 1,
              overflowY: 'auto',
              padding: '24px'
            }}>
            {drawerMode === 'view' && editingRule ? (
              <RoutingPolicyDetails
                apiKeys={platform.apiKeys}
                rule={editingRule}
                platformScope={sessionKey}
              />
            ) : (
              <div className="routing-policy-form-layout">
                <div className="routing-policy-form-main">
                  <section style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
                    <RoutingSectionHeading
                      icon={<Route size={17} />}
                      title={copy('基础信息', 'Policy details')}
                      description={copy(
                        '使用易识别的名称说明这条策略的用途。',
                        'Use a recognizable name for this policy.'
                      )}
                    />
                    <Field label={copy('策略名称', 'Policy name')} required>
                      <Input
                        autoFocus
                        value={formName}
                        onChange={(_, data) => setFormName(data.value)}
                        placeholder={copy(
                          '例如：生产环境高可用',
                          'e.g. Production high availability'
                        )}
                      />
                    </Field>
                    <Field
                      label={copy('优先级', 'Priority')}
                      hint={copy(
                        '数值越大越优先；相同数值时，固定 Key 范围优先于全部 Key。',
                        'Higher values win. At the same value, selected keys win over all keys.'
                      )}
                      required>
                      <Input
                        type="number"
                        min={1}
                        max={1000}
                        value={String(formPriority)}
                        onChange={(_, data) => setFormPriority(Number(data.value))}
                      />
                    </Field>
                  </section>

                  <section
                    style={{
                      borderTop: `1px solid ${tokens.colorNeutralStroke2}`,
                      display: 'flex',
                      flexDirection: 'column',
                      gap: 16,
                      paddingTop: 24
                    }}>
                    <RoutingSectionHeading
                      icon={<Layers3 size={17} />}
                      title={copy('模型范围', 'Model access')}
                      description={copy(
                        '不填写表示所有模型都可调用；添加模型后则作为调用白名单。',
                        'Leave empty to allow all models, or add models to create an allowlist.'
                      )}
                    />
                    <Field
                      label={copy('允许模型（可选）', 'Allowed models (optional)')}
                      hint={copy(
                        '在同一个下拉中可按模型家族批量调整，也可搜索并逐个增删模型。',
                        'Use this single picker to bulk-toggle families or search and toggle individual models.'
                      )}>
                      <FamilyModelPicker
                        ariaLabel={copy('选择允许模型', 'Choose allowed models')}
                        models={allowedModelPickerModels}
                        placeholder={copy('选择允许模型', 'Choose allowed models')}
                        selection={{
                          mode: 'multiple',
                          value:
                            formAllowedModels.length === 0
                              ? { kind: 'all' }
                              : { kind: 'explicit', values: formAllowedModels },
                          onChange: scope => {
                            if (scope.kind === 'all') {
                              dispatchRoutingForm({ type: 'clearAllowedModels' })
                              setToastMsg(
                                copy(
                                  '模型范围已切换为全部目录模型',
                                  'Model scope switched to all catalog models'
                                )
                              )
                            } else {
                              dispatchRoutingForm({
                                type: 'setAllowedModels',
                                models: [...scope.values]
                              })
                            }
                          },
                          onRejectEmpty: () =>
                            setToastMsg(
                              copy(
                                '至少保留一个允许模型；如需放开范围，请选择“全部目录模型”',
                                'Keep at least one allowed model, or choose “All catalog models” to open the scope'
                              )
                            )
                        }}
                      />
                    </Field>
                    <div
                      aria-live="polite"
                      style={{ alignItems: 'center', display: 'flex', gap: 8 }}>
                      <Badge appearance="tint">
                        {formAllowedModels.length === 0
                          ? copy('全部目录模型', 'All catalog models')
                          : copy(
                              `${formAllowedModels.length} 个允许模型`,
                              `${formAllowedModels.length} allowed models`
                            )}
                      </Badge>
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {formAllowedModels.length === 0
                          ? copy(
                              '模型范围为空，故障回退也可使用全部目录模型。',
                              'The scope is empty, so fallback can use the full catalog.'
                            )
                          : copy(
                              '故障回退只能从这些模型中选择。',
                              'Fallback can only use models in this scope.'
                            )}
                      </Text>
                    </div>
                    {formAllowedModels.some(
                      model =>
                        !routableCatalogModels.some(catalogModel => catalogModel.slug === model)
                    ) ? (
                      <Text
                        role="status"
                        size={200}
                        style={{ color: tokens.colorPaletteRedForeground1 }}>
                        {copy(
                          '当前范围包含目录中已不存在或缺少路由协议的模型；请在选择器中移除后再保存。',
                          'This scope contains models missing from the catalog or routing protocols. Remove them in the picker before saving.'
                        )}
                      </Text>
                    ) : null}
                  </section>

                  <section
                    style={{
                      borderTop: `1px solid ${tokens.colorNeutralStroke2}`,
                      display: 'flex',
                      flexDirection: 'column',
                      gap: 16,
                      paddingTop: 24
                    }}>
                    <RoutingSectionHeading
                      icon={<RefreshCcw size={17} />}
                      title={copy('故障回退', 'Fallback')}
                      description={copy(
                        '自动选择可用模型，或为每个主模型定义独立回退顺序。',
                        'Let the gateway choose, or define an ordered fallback chain for each primary model.'
                      )}
                    />
                    <Field label={copy('回退模式', 'Fallback mode')} required>
                      <Dropdown
                        selectedOptions={[formFallbackMode]}
                        value={
                          formFallbackMode === 'auto'
                            ? copy('自动选择', 'Automatic')
                            : copy('自定义回退', 'Custom fallback')
                        }
                        onOptionSelect={(_, data) =>
                          setFormFallbackMode(data.optionValue as 'auto' | 'explicit')
                        }>
                        <Option value="auto">
                          {copy(
                            '自动选择（在当前模型范围中选择）',
                            'Automatic (choose within the current model scope)'
                          )}
                        </Option>
                        <Option value="explicit">
                          {copy(
                            '自定义回退（按主模型分别配置）',
                            'Custom fallback (configure each primary separately)'
                          )}
                        </Option>
                      </Dropdown>
                    </Field>
                    {formFallbackMode === 'explicit' ? (
                      <>
                        <Field
                          label={copy('新增回退规则', 'Add fallback rule')}
                          hint={copy(
                            '打开选择器后，可按模型家族和协议筛选；选择主模型即创建规则。',
                            'Open the picker to filter by family and protocol. Selecting a primary creates its rule.'
                          )}
                          required>
                          <FamilyModelPicker
                            ariaLabel={copy('选择主模型', 'Choose a primary model')}
                            models={formFallbackPrimaryCandidates}
                            placeholder={copy(
                              '搜索并选择主模型',
                              'Search and choose a primary model'
                            )}
                            selection={{
                              mode: 'single',
                              value: '',
                              onChange: addFallbackChain
                            }}
                            facets={modelPickerFacets}
                          />
                        </Field>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                          {formFallbackChains.length === 0 ? (
                            <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                              {copy(
                                '尚未配置子规则。请先选择模型 A，再设置它的回退列表。',
                                'No fallback rules yet. Choose model A, then configure its fallback list.'
                              )}
                            </Text>
                          ) : (
                            formFallbackChains.map(chain => (
                              <Card
                                key={chain.primaryModel}
                                style={{
                                  display: 'flex',
                                  flexDirection: 'column',
                                  gap: 12,
                                  padding: 16
                                }}>
                                <div style={{ alignItems: 'center', display: 'flex', gap: 8 }}>
                                  <div style={{ flex: 1, minWidth: 0 }}>
                                    <Text
                                      block
                                      size={200}
                                      style={{ color: tokens.colorNeutralForeground3 }}>
                                      {copy('主模型', 'Primary model')}
                                    </Text>
                                    <Text
                                      block
                                      weight="semibold"
                                      style={{ fontFamily: tokens.fontFamilyMonospace }}>
                                      {chain.primaryModel}
                                    </Text>
                                    {!catalogModelsBySlug.has(chain.primaryModel) ? (
                                      <Badge
                                        appearance="tint"
                                        color="danger"
                                        size="small"
                                        style={{ marginTop: 4 }}>
                                        {copy('目录中已不存在', 'Missing from catalog')}
                                      </Badge>
                                    ) : null}
                                    {formAllowedModels.length > 0 &&
                                    !formAllowedModels.includes(chain.primaryModel) ? (
                                      <Badge
                                        appearance="tint"
                                        color="danger"
                                        size="small"
                                        style={{ marginTop: 4 }}>
                                        {copy('不在模型范围内', 'Outside model scope')}
                                      </Badge>
                                    ) : null}
                                  </div>
                                  <Badge appearance="tint">
                                    {chain.fallbackModels.length}/{MAX_FALLBACK_MODELS_PER_CHAIN}
                                  </Badge>
                                  <Button
                                    aria-label={copy(
                                      `删除 ${chain.primaryModel} 的回退链`,
                                      `Delete fallback chain for ${chain.primaryModel}`
                                    )}
                                    appearance="subtle"
                                    icon={<Trash2 />}
                                    size="small"
                                    onClick={() => removeFallbackChain(chain.primaryModel)}
                                  />
                                </div>

                                <Field
                                  hint={copy(
                                    `候选必须在当前模型范围内并与主模型协议兼容。可在选择器内按模型家族和协议筛选，当前 ${fallbackCandidatesForChain(chain.primaryModel).length} 个可选。`,
                                    `Candidates must be in scope and share a protocol with the primary. Filter by family and protocol inside the picker; ${fallbackCandidatesForChain(chain.primaryModel).length} available.`
                                  )}
                                  label={copy('回退模型', 'Fallback models')}>
                                  <FamilyModelPicker
                                    ariaLabel={copy(
                                      `为 ${chain.primaryModel} 选择回退模型`,
                                      `Choose a fallback model for ${chain.primaryModel}`
                                    )}
                                    disabled={
                                      chain.fallbackModels.length >= MAX_FALLBACK_MODELS_PER_CHAIN
                                    }
                                    models={fallbackCandidatesForChain(chain.primaryModel)}
                                    placeholder={
                                      chain.fallbackModels.length >= MAX_FALLBACK_MODELS_PER_CHAIN
                                        ? copy('已达到回退模型上限', 'Fallback limit reached')
                                        : copy(
                                            '搜索并选择协议兼容模型',
                                            'Search and choose a compatible model'
                                          )
                                    }
                                    selection={{
                                      mode: 'single',
                                      value: '',
                                      onChange: model =>
                                        addModelToFallback(chain.primaryModel, model)
                                    }}
                                    facets={modelPickerFacets}
                                  />
                                </Field>

                                {chain.fallbackModels.length === 0 ? (
                                  <Text
                                    size={200}
                                    style={{ color: tokens.colorNeutralForeground3 }}>
                                    {copy(
                                      '为该主模型添加至少一个回退模型。',
                                      'Add at least one fallback model for this primary.'
                                    )}
                                  </Text>
                                ) : (
                                  <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                                    {chain.fallbackModels.map((model, index) => (
                                      <div
                                        key={model}
                                        style={{
                                          alignItems: 'center',
                                          background: tokens.colorNeutralBackground2,
                                          borderRadius: tokens.borderRadiusMedium,
                                          display: 'flex',
                                          gap: 8,
                                          minHeight: 44,
                                          padding: '6px 8px'
                                        }}>
                                        <Badge appearance="filled" color="brand" shape="circular">
                                          {index + 1}
                                        </Badge>
                                        <Text
                                          size={200}
                                          style={{
                                            flex: 1,
                                            fontFamily: tokens.fontFamilyMonospace
                                          }}>
                                          {model}
                                        </Text>
                                        {!catalogSlugs.has(model) ? (
                                          <Badge appearance="tint" color="danger" size="small">
                                            {copy('目录中已不存在', 'Missing from catalog')}
                                          </Badge>
                                        ) : null}
                                        {formAllowedModels.length > 0 &&
                                        !formAllowedModels.includes(model) ? (
                                          <Badge appearance="tint" color="danger" size="small">
                                            {copy('不在模型范围内', 'Outside model scope')}
                                          </Badge>
                                        ) : null}
                                        {(() => {
                                          const primary = catalogModelsBySlug.get(
                                            chain.primaryModel
                                          )
                                          const target = catalogModelsBySlug.get(model)
                                          if (
                                            !primary ||
                                            !target ||
                                            routingModelsShareProtocol(primary, target)
                                          ) {
                                            return null
                                          }
                                          return (
                                            <Badge appearance="tint" color="danger" size="small">
                                              {copy('协议不兼容', 'Incompatible protocol')}
                                            </Badge>
                                          )
                                        })()}
                                        <Button
                                          aria-label={copy('上移', 'Move up')}
                                          appearance="subtle"
                                          disabled={index === 0}
                                          icon={<ArrowUp />}
                                          size="small"
                                          onClick={() =>
                                            moveFallback(chain.primaryModel, index, -1)
                                          }
                                        />
                                        <Button
                                          aria-label={copy('下移', 'Move down')}
                                          appearance="subtle"
                                          disabled={index === chain.fallbackModels.length - 1}
                                          icon={<ArrowDown />}
                                          size="small"
                                          onClick={() => moveFallback(chain.primaryModel, index, 1)}
                                        />
                                        <Button
                                          aria-label={copy(`移除 ${model}`, `Remove ${model}`)}
                                          appearance="subtle"
                                          icon={<X />}
                                          size="small"
                                          onClick={() =>
                                            dispatchRoutingForm({
                                              type: 'removeFallbackModel',
                                              primaryModel: chain.primaryModel,
                                              model
                                            })
                                          }
                                        />
                                      </div>
                                    ))}
                                  </div>
                                )}
                              </Card>
                            ))
                          )}
                        </div>
                      </>
                    ) : (
                      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy(
                          '自动路由会在允许模型中选择；未限制模型范围时可使用全部目录模型。',
                          'Automatic routing selects from allowed models. Without a model restriction, it can use the full catalog.'
                        )}
                      </Text>
                    )}
                  </section>
                </div>

                <section
                  className="routing-policy-api-keys"
                  style={{
                    border: `1px solid ${tokens.colorNeutralStroke2}`,
                    borderRadius: tokens.borderRadiusMedium,
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 16,
                    padding: 16
                  }}>
                  <div style={{ alignItems: 'flex-start', display: 'flex', gap: 12 }}>
                    <div style={{ flex: 1, minWidth: 0 }}>
                      <RoutingSectionHeading
                        icon={<KeyRound size={17} />}
                        title={copy('应用到 API Key', 'Apply to API keys')}
                        description={copy(
                          '选择动态全部范围，或搜索并固定选择几把 Key。',
                          'Use a dynamic all-key scope, or search and select specific keys.'
                        )}
                      />
                    </div>
                    <Badge appearance="tint">
                      {formAssignment.scope === 'all'
                        ? copy('动态全部', 'Dynamic all')
                        : copy(`${formApiKeyIds.length} 把`, `${formApiKeyIds.length} selected`)}
                    </Badge>
                  </div>
                  <Field label={copy('Key 范围', 'Key scope')} required>
                    <Dropdown
                      selectedOptions={[formAssignment.scope]}
                      value={
                        formAssignment.scope === 'all'
                          ? copy(
                              '全部 API Key（包含后续新增）',
                              'All API keys, including future keys'
                            )
                          : copy('固定选择 API Key', 'Selected API keys')
                      }
                      onOptionSelect={(_, data) =>
                        setFormAssignment(current =>
                          changeRoutingAPIKeyScope(
                            current,
                            data.optionValue as RoutingPolicyAssignmentState['scope']
                          )
                        )
                      }>
                      <Option value="all">
                        {copy(
                          '全部 API Key（包含后续新增）',
                          'All API keys, including future keys'
                        )}
                      </Option>
                      <Option value="selected">
                        {copy('只应用到固定选择的 Key', 'Only selected API keys')}
                      </Option>
                    </Dropdown>
                  </Field>

                  {formAssignment.scope === 'all' ? (
                    <div
                      style={{
                        background: tokens.colorNeutralBackground2,
                        border: `1px solid ${tokens.colorNeutralStroke2}`,
                        borderRadius: tokens.borderRadiusMedium,
                        padding: 12
                      }}>
                      <Text size={200}>
                        {copy(
                          '该策略会动态匹配当前及以后在此 Workspace 新增的所有 API Key，无需再次编辑。',
                          'This policy dynamically matches every current and future API key in this platform.'
                        )}
                      </Text>
                    </div>
                  ) : (
                    <>
                      <Field
                        label={copy('搜索并选择 API Key', 'Search and select API keys')}
                        hint={copy(
                          '可按名称、Key 前缀或归属人搜索；选择已属于其他固定规则的 Key 会将它移到当前规则。',
                          'Search by name, key prefix, or owner. Selecting a key from another selected rule moves it here.'
                        )}
                        required>
                        <Combobox
                          multiselect
                          placeholder={copy('搜索 API Key', 'Search API keys')}
                          selectedOptions={formApiKeyIds}
                          value={formApiKeySearch}
                          onChange={event => setFormApiKeySearch(event.currentTarget.value)}
                          onOptionSelect={(_, data) => {
                            if (data.optionValue) toggleAssignedApiKey(data.optionValue)
                          }}>
                          {filteredApiKeys.map(apiKey => (
                            <Option
                              key={apiKey.id}
                              text={`${apiKey.name} ${apiKey.requestPrefix} ${apiKey.ownerName}`}
                              value={apiKey.id}>
                              {apiKey.name} · {apiKey.requestPrefix} · {apiKey.ownerName}
                            </Option>
                          ))}
                        </Combobox>
                      </Field>
                      {selectedApiKeys.length === 0 ? (
                        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                          {platform.apiKeys.length === 0
                            ? copy(
                                '当前 Workspace 暂无 API Key。',
                                'This workspace has no API keys.'
                              )
                            : copy('尚未选择 API Key。', 'No API keys selected.')}
                        </Text>
                      ) : (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                          {selectedApiKeys.map(apiKey => (
                            <Button
                              key={apiKey.id}
                              appearance="secondary"
                              icon={<X size={14} />}
                              iconPosition="after"
                              size="small"
                              onClick={() => toggleAssignedApiKey(apiKey.id)}>
                              {apiKey.name} · {apiKey.requestPrefix}
                            </Button>
                          ))}
                        </div>
                      )}
                    </>
                  )}

                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '若一把 Key 同时命中多条启用规则，优先级数值更大的规则生效；同值时固定范围优先。',
                      'If multiple active rules match, the higher priority wins; selected scope wins ties.'
                    )}
                  </Text>
                </section>
              </div>
            )}
          </div>

          <footer
            style={{
              alignItems: 'center',
              borderTop: `1px solid ${tokens.colorNeutralStroke2}`,
              display: 'flex',
              gap: 12,
              justifyContent: 'flex-end',
              padding: '16px 24px'
            }}>
            {drawerMode === 'view' ? (
              <>
                <Button onClick={closeDrawer}>{copy('关闭', 'Close')}</Button>
                {permissions.canManageWorkspace ? (
                  <Button
                    appearance="primary"
                    icon={<Pencil />}
                    onClick={() => setDrawerMode('edit')}>
                    {copy('编辑策略', 'Edit policy')}
                  </Button>
                ) : null}
              </>
            ) : (
              <>
                <Button disabled={saving} onClick={closeDrawer}>
                  {copy('取消', 'Cancel')}
                </Button>
                <Button
                  appearance="primary"
                  disabled={saving}
                  icon={saving ? <Spinner size="tiny" /> : <Save />}
                  onClick={handleSave}>
                  {saving
                    ? copy('保存中', 'Saving')
                    : editingRule
                      ? copy('保存更改', 'Save changes')
                      : copy('创建策略', 'Create policy')}
                </Button>
              </>
            )}
          </footer>
        </div>
      </OverlayDrawer>

      <Dialog open={deleteDialogOpen} onOpenChange={(_, data) => setDeleteDialogOpen(data.open)}>
        <DialogSurface>
          <DialogBody>
            <DialogTitle>{copy('删除策略', 'Delete policy')}</DialogTitle>
            <DialogContent>
              {copy(
                `确定删除“${ruleToDelete?.name ?? ''}”吗？相关 API Key 会立即解除绑定。`,
                `Delete “${ruleToDelete?.name ?? ''}”? Associated API keys will be unbound immediately.`
              )}
            </DialogContent>
            <DialogActions>
              <Button onClick={() => setDeleteDialogOpen(false)}>{copy('取消', 'Cancel')}</Button>
              <Button appearance="primary" onClick={handleDelete}>
                {copy('删除', 'Delete')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      {toastMsg ? <Toast message={toastMsg} onDismiss={() => setToastMsg('')} visible /> : null}
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
    </>
  )
}
