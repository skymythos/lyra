import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Download, Plus, Pencil, Wallet } from 'lucide-react'
import { Link, useParams } from 'react-router-dom'
import { usePlatform } from '@/state/PlatformContext'

import {
  Badge,
  MessageBar,
  MessageBarBody,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Checkbox, Field, Input } from '@/components/ui/forms'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useConsoleState } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { createRandomUUID } from '@/lib/randomUUID'
import * as supply from '@/api/endpoints/workspaceSupply'
import {
  normalizeProviderBaseURLs,
  providerBaseURLs,
  providerEndpointFields
} from './providerConfiguration'

type Mode = 'providers' | 'models' | 'ledger'
type ProviderDraft = Parameters<typeof supply.workspaceSupplyUpsertProvider>[0]
type OfferDraft = Parameters<typeof supply.workspaceSupplyUpsertOffer>[0]

const panelStyle = { padding: 0, overflow: 'hidden' } as const
const emptyProvider: ProviderDraft = {
  name: '',
  slug: '',
  base_urls: {},
  api_key: '',
  enabled: true
}
const emptyOffer = (model_id: string): OfferDraft => ({
  model_id,
  provider_id: '',
  upstream_model: '',
  input_price: '0',
  output_price: '0',
  cached_input_price: '0',
  protocols: ['openai_chat_completions'],
  weight: 100,
  max_input_tokens: 128000,
  max_output_tokens: 16384,
  enabled: true
})

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function isPositiveDecimal(value: string): boolean {
  return /^\d+(\.\d+)?$/.test(value) && /[1-9]/.test(value)
}

function DialogError({
  error,
  copy
}: {
  error: string | null
  copy: (zh: string, en: string) => string
}) {
  if (!error) return null
  return (
    <MessageBar intent="error">
      <MessageBarBody>
        {copy('请求失败：', 'Request failed: ')}
        {error}
      </MessageBarBody>
    </MessageBar>
  )
}

function SupplyDialog({
  open,
  title,
  children,
  onOpenChange
}: {
  open: boolean
  title: string
  children: ReactNode
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={(_, data) => onOpenChange(data.open)}>
      <DialogSurface style={{ maxWidth: 620 }}>
        <DialogBody>
          <DialogTitle>{title}</DialogTitle>
          {children}
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

function StateBadge({
  enabled,
  copy
}: {
  enabled: boolean
  copy: (zh: string, en: string) => string
}) {
  return (
    <Badge color={enabled ? 'success' : 'subtle'} appearance="tint">
      {enabled ? copy('启用', 'Enabled') : copy('停用', 'Disabled')}
    </Badge>
  )
}

export default function SupplyView({ mode }: { mode: Mode }) {
  const { copy } = useI18n()
  const { sessionKey } = useConsoleState()
  const { isAdmin } = usePlatform()
  const { providerId } = useParams<{ providerId: string }>()
  const [providers, setProviders] = useState<supply.WorkspaceSupplyProvider[]>([])
  const [models, setModels] = useState<supply.WorkspaceSupplyModel[]>([])
  const [ledger, setLedger] = useState<supply.WorkspaceSupplyLedgerEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [providerDraft, setProviderDraft] = useState<ProviderDraft | null>(null)
  const [offerDraft, setOfferDraft] = useState<OfferDraft | null>(null)
  const [creditProvider, setCreditProvider] = useState<supply.WorkspaceSupplyProvider | null>(null)
  const [catalogProvider, setCatalogProvider] = useState<supply.WorkspaceSupplyProvider | null>(
    null
  )
  const [creditAmount, setCreditAmount] = useState('')
  const [creditKey, setCreditKey] = useState('')
  const [saving, setSaving] = useState(false)
  const platformScopeRef = useRef(sessionKey)
  const requestGeneration = useRef(0)
  const mounted = useRef(true)

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  useEffect(() => {
    platformScopeRef.current = sessionKey
    requestGeneration.current += 1
    setProviders([])
    setModels([])
    setLedger([])
    setProviderDraft(null)
    setOfferDraft(null)
    setCreditProvider(null)
    setCatalogProvider(null)
    setCreditAmount('')
    setCreditKey('')
    setError(null)
  }, [sessionKey])

  async function load(
    platformScope = sessionKey,
    signal?: AbortSignal,
    generation = requestGeneration.current
  ) {
    if (!platformScope) return
    const current = () =>
      mounted.current &&
      !signal?.aborted &&
      platformScopeRef.current === platformScope &&
      requestGeneration.current === generation
    setLoading(true)
    setError(null)
    try {
      const [providerResult, modelResult] = await Promise.all([
        supply.workspaceSupplyProviders(signal),
        supply.workspaceSupplyModels(signal)
      ])
      const entries =
        mode === 'ledger'
          ? (
              await Promise.all(
                providerResult.items.map(provider =>
                  supply.workspaceSupplyLedger({
                    provider_id: provider.id,
                    signal
                  })
                )
              )
            ).flatMap(result => result.items)
          : []
      if (!current()) return
      setProviders(providerResult.items)
      setModels(modelResult.items)
      setLedger(
        entries.sort((left, right) => Date.parse(right.created_at) - Date.parse(left.created_at))
      )
    } catch (cause) {
      if ((cause as { name?: string }).name === 'AbortError' || !current()) return
      setError(errorMessage(cause))
    } finally {
      if (current()) setLoading(false)
    }
  }

  useEffect(() => {
    const controller = new AbortController()
    const generation = requestGeneration.current + 1
    requestGeneration.current = generation
    void load(sessionKey, controller.signal, generation)
    return () => controller.abort()
  }, [sessionKey, mode]) // eslint-disable-line react-hooks/exhaustive-deps

  const providerById = useMemo(
    () => new Map(providers.map(provider => [provider.id, provider])),
    [providers]
  )
  const canManage = isAdmin
  const selectedProvider = providerId ? providerById.get(providerId) : undefined
  const visibleModels = providerId
    ? models
        .filter(model => model.offers.some(offer => offer.provider_id === providerId))
        .map(model => ({
          ...model,
          offers: model.offers.filter(offer => offer.provider_id === providerId)
        }))
    : []
  const visibleProviders = selectedProvider ? [selectedProvider] : providers
  const title =
    mode === 'providers'
      ? copy('供应商', 'Providers')
      : mode === 'models'
        ? copy('模型与采购', 'Models & procurement')
        : copy('余额流水', 'Balance ledger')

  async function mutate(action: () => Promise<unknown>) {
    if (saving) return
    const mutationWorkspace = sessionKey
    const mutationGeneration = requestGeneration.current
    const currentMutation = () =>
      mounted.current &&
      platformScopeRef.current === mutationWorkspace &&
      requestGeneration.current === mutationGeneration
    setSaving(true)
    setError(null)
    try {
      await action()
      if (currentMutation()) {
        await load(mutationWorkspace, undefined, requestGeneration.current)
      }
      if (currentMutation()) {
        setProviderDraft(null)
        setOfferDraft(null)
        setCreditProvider(null)
      }
    } catch (cause) {
      if (currentMutation()) setError(errorMessage(cause))
    } finally {
      if (mounted.current) setSaving(false)
    }
  }

  function openCredit(provider: supply.WorkspaceSupplyProvider) {
    setCreditProvider(provider)
    setCreditAmount('')
    setCreditKey(createRandomUUID())
  }

  return (
    <>
      <ConsolePageHeader
        title={title}
        actions={
          canManage ? (
            mode === 'providers' ? (
              <Button
                appearance="primary"
                icon={<Plus />}
                onClick={() => setProviderDraft(emptyProvider)}>
                {copy('添加供应商', 'Add provider')}
              </Button>
            ) : null
          ) : null
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-4">
          {mode === 'models' ? (
            <div className="flex items-center justify-between gap-4">
              <Link className="text-sm text-ui-brand" to="/workspace/providers">
                {copy('← 供应商', '← Providers')}
              </Link>
              <Text weight="semibold">
                {selectedProvider?.name ?? copy('正在读取供应商…', 'Loading provider…')}
              </Text>
              {selectedProvider ? (
                <Button
                  appearance="secondary"
                  icon={<Download />}
                  onClick={() => setCatalogProvider(selectedProvider)}>
                  {copy('从目录导入', 'Import catalog')}
                </Button>
              ) : null}
            </div>
          ) : null}
          {error ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy('请求失败：', 'Request failed: ')}
                {error}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          {!canManage ? (
            <MessageBar intent="warning">
              <MessageBarBody>
                {copy(
                  '只有平台管理员可以管理供应商采购。',
                  'Only platform administrators can manage provider procurement.'
                )}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          <ConsolePanel style={panelStyle}>
            {mode === 'providers' ? (
              <ProvidersTable
                providers={providers}
                loading={loading}
                canManage={canManage}
                copy={copy}
                onEdit={provider =>
                  setProviderDraft({
                    id: provider.id,
                    name: provider.name,
                    slug: provider.slug,
                    base_urls: providerBaseURLs(provider),
                    api_key: '',
                    enabled: provider.enabled
                  })
                }
                onCredit={openCredit}
                onCatalog={provider => setCatalogProvider(provider)}
              />
            ) : null}
            {mode === 'models' ? (
              <ModelsTable
                models={visibleModels}
                providers={visibleProviders}
                loading={loading}
                canManage={canManage}
                copy={copy}
                onOffer={offer => setOfferDraft(offer)}
                onAddOffer={modelId =>
                  setOfferDraft({
                    ...emptyOffer(modelId),
                    provider_id: providerId ?? '',
                    protocols: [],
                    upstream_model:
                      models
                        .find(model => model.id === modelId)
                        ?.slug.slice((selectedProvider?.slug.length ?? -1) + 1) ?? ''
                  })
                }
              />
            ) : null}
            {mode === 'ledger' ? (
              <LedgerTable
                entries={ledger}
                providers={providerById}
                loading={loading}
                copy={copy}
              />
            ) : null}
          </ConsolePanel>
        </div>
      </ConsoleSection>
      <SupplyDialog
        open={providerDraft !== null}
        title={
          providerDraft?.id
            ? copy('编辑供应商', 'Edit provider')
            : copy('添加供应商', 'Add provider')
        }
        onOpenChange={open => !open && !saving && setProviderDraft(null)}>
        {providerDraft ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              const baseURLs = normalizeProviderBaseURLs(providerDraft.base_urls)
              if (Object.keys(baseURLs).length === 0) {
                setError(copy('请至少填写一个 Base URL。', 'Enter at least one Base URL.'))
                return
              }
              void mutate(() =>
                supply.workspaceSupplyUpsertProvider({
                  ...providerDraft,
                  base_urls: baseURLs,
                  ...(providerDraft.api_key ? {} : { api_key: undefined })
                })
              )
            }}>
            <DialogContent className="grid gap-4 sm:grid-cols-2">
              <DialogError error={error} copy={copy} />
              <Field label={copy('供应商标识', 'Provider identifier')} required>
                <Input
                  required
                  disabled={Boolean(providerDraft.id)}
                  value={providerDraft.slug}
                  onChange={(_, data) => setProviderDraft({ ...providerDraft, slug: data.value })}
                />
              </Field>
              <Field label={copy('名称', 'Name')} required>
                <Input
                  required
                  value={providerDraft.name}
                  onChange={(_, data) => setProviderDraft({ ...providerDraft, name: data.value })}
                />
              </Field>
              <Text className="sm:col-span-2" size={200}>
                {copy(
                  '填写需要使用的 Base URL，至少一项。',
                  'Enter the Base URLs you need, at least one.'
                )}
              </Text>
              {providerEndpointFields.map(({ key, label }) => (
                <Field key={key} className="sm:col-span-2" label={label}>
                  <Input
                    type="url"
                    value={providerDraft.base_urls[key] ?? ''}
                    onChange={(_, data) =>
                      setProviderDraft({
                        ...providerDraft,
                        base_urls: { ...providerDraft.base_urls, [key]: data.value }
                      })
                    }
                  />
                </Field>
              ))}
              <Field
                className="sm:col-span-2"
                label={copy('API Key', 'API key')}
                hint={
                  providerDraft.id
                    ? copy('留空将保留已有密钥。', 'Leave blank to retain the configured key.')
                    : copy('仅在提交时发送。', 'Sent only on submit.')
                }>
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={providerDraft.api_key ?? ''}
                  onChange={(_, data) =>
                    setProviderDraft({ ...providerDraft, api_key: data.value })
                  }
                />
              </Field>
              <Field className="sm:col-span-2" label={copy('余额（USD）', 'Balance (USD)')}>
                <Input
                  readOnly
                  value={
                    providerDraft.id
                      ? (providerById.get(providerDraft.id)?.available_balance ?? '0')
                      : '0'
                  }
                />
              </Field>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                type="button"
                disabled={saving}
                onClick={() => setProviderDraft(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving}>
                {copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>
      <SupplyDialog
        open={offerDraft !== null}
        title={
          offerDraft?.id
            ? copy('编辑供应商报价', 'Edit provider offer')
            : copy('添加供应商报价', 'Add provider offer')
        }
        onOpenChange={open => !open && !saving && setOfferDraft(null)}>
        {offerDraft ? (
          <OfferForm
            draft={offerDraft}
            providers={visibleProviders}
            copy={copy}
            error={error}
            saving={saving}
            onChange={setOfferDraft}
            onCancel={() => setOfferDraft(null)}
            onSubmit={event => {
              event.preventDefault()
              if ((offerDraft.protocols ?? []).length === 0) {
                setError(copy('请至少选择一种模型协议。', 'Select at least one model protocol.'))
                return
              }
              void mutate(() => supply.workspaceSupplyUpsertOffer(offerDraft))
            }}
          />
        ) : null}
      </SupplyDialog>
      <CatalogImportDialog
        provider={catalogProvider}
        logicalModels={models}
        sessionKey={sessionKey}
        copy={copy}
        onClose={() => setCatalogProvider(null)}
        onImported={() => void load(sessionKey)}
      />
      <SupplyDialog
        open={creditProvider !== null}
        title={copy('增加供应商余额', 'Add provider balance')}
        onOpenChange={open => !open && !saving && setCreditProvider(null)}>
        {creditProvider ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              if (!isPositiveDecimal(creditAmount)) {
                setError(copy('请输入大于零的 USD 金额。', 'Enter a positive USD amount.'))
                return
              }
              void mutate(() =>
                supply.workspaceSupplyCreditProvider({
                  provider_id: creditProvider.id,
                  amount: creditAmount,
                  idempotency_key: creditKey
                })
              )
            }}>
            <DialogContent className="grid gap-4">
              <DialogError error={error} copy={copy} />
              <Text>
                {copy('供应商：', 'Provider: ')}
                {creditProvider.name}
              </Text>
              <Field
                label={copy('调整金额（USD）', 'Adjustment (USD)')}
                required
                hint={copy(
                  '该操作仅记录供应商余额，不会发起付款。',
                  'This only records provider balance and does not initiate a payment.'
                )}>
                <Input
                  inputMode="decimal"
                  value={creditAmount}
                  onChange={(_, data) => setCreditAmount(data.value)}
                />
              </Field>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                type="button"
                disabled={saving}
                onClick={() => setCreditProvider(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving}>
                {copy('增加余额', 'Add balance')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>
    </>
  )
}

type CatalogDraft = supply.ProviderCatalogImportModel

function emptyCatalogDraft(model: supply.ProviderCatalogModel): CatalogDraft {
  return {
    model_id: '',
    upstream_model: model.id,
    protocols: [...model.protocols],
    input_price: model.input_price ?? '',
    output_price: model.output_price ?? '',
    cached_input_price: model.cached_input_price ?? '',
    max_input_tokens: model.context_window ?? 0,
    max_output_tokens: 0,
    weight: 100,
    enabled: true
  }
}

function isNonNegativeDecimal(value: string): boolean {
  return /^\d+(\.\d+)?$/.test(value)
}

function CatalogImportDialog({
  provider,
  logicalModels,
  sessionKey,
  copy,
  onClose,
  onImported
}: {
  provider: supply.WorkspaceSupplyProvider | null
  logicalModels: supply.WorkspaceSupplyModel[]
  sessionKey: string | null
  copy: (zh: string, en: string) => string
  onClose: () => void
  onImported: () => void
}) {
  const [catalog, setCatalog] = useState<supply.ProviderCatalogModel[]>([])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [drafts, setDrafts] = useState<Record<string, CatalogDraft>>({})
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  useEffect(() => {
    if (!provider) return
    let active = true
    setCatalog([])
    setSelected(new Set())
    setDrafts({})
    setError(null)
    setLoading(true)
    void supply
      .workspaceSupplyProviderCatalog(provider.id)
      .then(result => {
        if (!active) return
        setCatalog(result.models)
        setDrafts(
          Object.fromEntries(result.models.map(model => [model.id, emptyCatalogDraft(model)]))
        )
        setSelected(
          new Set(result.models.filter(model => model.protocols.length > 0).map(model => model.id))
        )
      })
      .catch(cause => active && setError(errorMessage(cause)))
      .finally(() => active && setLoading(false))
    return () => {
      active = false
    }
  }, [provider?.id, sessionKey])
  const selectedModels = catalog.filter(model => selected.has(model.id))
  const invalid = selectedModels.some(model => {
    const draft = drafts[model.id]
    return (
      !draft ||
      !draft.model_id ||
      draft.protocols.length === 0 ||
      ![draft.input_price, draft.output_price, draft.cached_input_price].every(
        isNonNegativeDecimal
      ) ||
      draft.max_input_tokens <= 0 ||
      draft.max_output_tokens <= 0 ||
      !Number.isSafeInteger(draft.weight) ||
      draft.weight < 0
    )
  })
  const update = <K extends keyof CatalogDraft>(id: string, key: K, value: CatalogDraft[K]) =>
    setDrafts(previous => ({ ...previous, [id]: { ...previous[id], [key]: value } }))
  async function importSelected() {
    if (!provider || selectedModels.length === 0 || invalid || saving) return
    setSaving(true)
    setError(null)
    try {
      await supply.workspaceSupplyImportProviderCatalog({
        provider_id: provider.id,
        models: selectedModels.map(model => drafts[model.id])
      })
      onImported()
      onClose()
    } catch (cause) {
      setError(errorMessage(cause))
    } finally {
      setSaving(false)
    }
  }
  return (
    <SupplyDialog
      open={provider !== null}
      title={
        provider ? `${copy('导入供应商目录', 'Import provider catalog')} · ${provider.name}` : ''
      }
      onOpenChange={open => !open && !saving && onClose()}>
      <DialogContent className="flex max-h-[70vh] flex-col gap-4 overflow-auto">
        <Text size={200}>
          {copy(
            '目录未声明协议的模型不能导入。未知、分层或按时段的价格不会自动设为零，必须为每个价格和 token 上限明确填写。',
            'Models without catalog-declared protocols cannot be imported. Unknown, tiered, or time-dependent prices are never set to zero automatically; enter every price and token limit explicitly.'
          )}
        </Text>
        <DialogError error={error} copy={copy} />
        {loading ? (
          <Text>{copy('正在读取目录…', 'Loading catalog…')}</Text>
        ) : catalog.length === 0 ? (
          <Text>
            {copy('目录中没有可导入的模型。', 'No importable models were found in the catalog.')}
          </Text>
        ) : (
          <div className="flex flex-col gap-4">
            {catalog.map(model => {
              const draft = drafts[model.id]
              const selectable = model.protocols.length > 0
              return (
                <ConsolePanel key={model.id} style={{ padding: 16 }}>
                  <div className="flex items-start gap-3">
                    <Checkbox
                      disabled={!selectable}
                      checked={selected.has(model.id)}
                      onCheckedChange={checked =>
                        setSelected(previous => {
                          const next = new Set(previous)
                          if (checked === true) next.add(model.id)
                          else next.delete(model.id)
                          return next
                        })
                      }
                      label={
                        selectable
                          ? copy(`导入 ${model.name}`, `Import ${model.name}`)
                          : copy(
                              `${model.name}：目录未声明协议，不能导入`,
                              `${model.name}: no catalog-declared protocol; cannot import`
                            )
                      }
                    />
                    <div>
                      <Text className="font-mono" weight="semibold">
                        {model.id}
                      </Text>
                      <Text size={200} block>
                        {copy('目录协议：', 'Catalog protocols: ')}
                        {model.protocols.join(', ') || copy('无', 'none')}
                      </Text>
                    </div>
                  </div>
                  {selected.has(model.id) && draft ? (
                    <div className="mt-3 grid gap-3 sm:grid-cols-3">
                      <Field
                        className="sm:col-span-3"
                        label={copy('绑定到逻辑模型', 'Bind to logical model')}
                        required>
                        <select
                          required
                          className="h-9 w-full rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                          value={draft.model_id}
                          onChange={event => update(model.id, 'model_id', event.target.value)}>
                          <option value="">
                            {copy('选择已有逻辑模型', 'Select an existing logical model')}
                          </option>
                          {logicalModels.map(logicalModel => (
                            <option key={logicalModel.id} value={logicalModel.id}>
                              {logicalModel.slug} · {logicalModel.display_name}
                            </option>
                          ))}
                        </select>
                        <Text size={200} className="mt-1">
                          {copy(
                            '需要新的逻辑模型时，请先在模型目录创建，再返回此处绑定。',
                            'For a new logical model, create it in the model catalog first, then return here to bind it.'
                          )}
                        </Text>
                      </Field>
                      <Field label={copy('采购输入 USD/M', 'Procurement input USD/M')} required>
                        <Input
                          inputMode="decimal"
                          value={draft.input_price}
                          onChange={(_, data) => update(model.id, 'input_price', data.value)}
                        />
                      </Field>
                      <Field label={copy('采购输出 USD/M', 'Procurement output USD/M')} required>
                        <Input
                          inputMode="decimal"
                          value={draft.output_price}
                          onChange={(_, data) => update(model.id, 'output_price', data.value)}
                        />
                      </Field>
                      <Field label={copy('采购缓存 USD/M', 'Procurement cached USD/M')} required>
                        <Input
                          inputMode="decimal"
                          value={draft.cached_input_price}
                          onChange={(_, data) => update(model.id, 'cached_input_price', data.value)}
                        />
                      </Field>
                      <Field label={copy('最大输入 tokens', 'Max input tokens')} required>
                        <Input
                          type="number"
                          min="1"
                          value={draft.max_input_tokens ? String(draft.max_input_tokens) : ''}
                          onChange={(_, data) =>
                            update(model.id, 'max_input_tokens', Number(data.value))
                          }
                        />
                      </Field>
                      <Field label={copy('最大输出 tokens', 'Max output tokens')} required>
                        <Input
                          type="number"
                          min="1"
                          value={draft.max_output_tokens ? String(draft.max_output_tokens) : ''}
                          onChange={(_, data) =>
                            update(model.id, 'max_output_tokens', Number(data.value))
                          }
                        />
                      </Field>
                      <Field
                        label={copy('权重', 'Weight')}
                        required
                        hint={copy(
                          '权重为 0 时不参与新请求分配或兜底；已有有效绑定不会因其他正权重调整而漂移。',
                          'Weight 0 excludes this offer from new-request allocation and fallback; existing valid bindings do not drift when other positive weights change.'
                        )}>
                        <Input
                          type="number"
                          min="0"
                          value={String(draft.weight)}
                          onChange={(_, data) => update(model.id, 'weight', Number(data.value))}
                        />
                      </Field>
                    </div>
                  ) : null}
                </ConsolePanel>
              )
            })}
          </div>
        )}
      </DialogContent>
      <DialogActions>
        <Button appearance="secondary" disabled={saving} onClick={onClose}>
          {copy('取消', 'Cancel')}
        </Button>
        <Button
          appearance="primary"
          disabled={saving || loading || selected.size === 0 || invalid}
          onClick={() => void importSelected()}>
          {copy(`导入 ${selected.size} 个模型`, `Import ${selected.size} models`)}
        </Button>
      </DialogActions>
    </SupplyDialog>
  )
}

function ProvidersTable({
  providers,
  loading,
  canManage,
  copy,
  onEdit,
  onCredit,
  onCatalog
}: {
  providers: supply.WorkspaceSupplyProvider[]
  loading: boolean
  canManage: boolean
  copy: (zh: string, en: string) => string
  onEdit: (provider: supply.WorkspaceSupplyProvider) => void
  onCredit: (provider: supply.WorkspaceSupplyProvider) => void
  onCatalog: (provider: supply.WorkspaceSupplyProvider) => void
}) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHeaderCell>{copy('标识', 'Identifier')}</TableHeaderCell>
          <TableHeaderCell>{copy('名称', 'Name')}</TableHeaderCell>
          <TableHeaderCell>Base URL</TableHeaderCell>
          <TableHeaderCell>{copy('可用余额', 'Available balance')}</TableHeaderCell>
          <TableHeaderCell>{copy('密钥', 'Key')}</TableHeaderCell>
          <TableHeaderCell />
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={6} text={copy('正在加载…', 'Loading…')} />
        ) : providers.length === 0 ? (
          <EmptyRow columns={6} text={copy('尚未添加供应商。', 'No providers yet.')} />
        ) : (
          providers.map(provider => (
            <TableRow key={provider.id}>
              <TableCell className="whitespace-nowrap font-mono">{provider.slug}</TableCell>
              <TableCell>
                <Text weight="semibold">{provider.name}</Text>
              </TableCell>
              <TableCell>
                <div className="flex flex-col gap-1">
                  {providerEndpointFields.map(({ key, label }) => {
                    const url = providerBaseURLs(provider)[key]
                    return url ? (
                      <Text key={key} size={200} className="whitespace-nowrap">
                        {label.replace(' Base URL', '')} · {url}
                      </Text>
                    ) : null
                  })}
                </div>
              </TableCell>
              <TableCell className="font-mono">{provider.available_balance} USD</TableCell>
              <TableCell>
                <Badge
                  appearance="tint"
                  color={provider.api_key_configured ? 'success' : 'warning'}>
                  {provider.api_key_configured
                    ? copy('已配置', 'Configured')
                    : copy('未配置', 'Not configured')}
                </Badge>
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-2">
                  <Link
                    className="inline-flex items-center text-sm text-ui-brand"
                    to={`/workspace/providers/${encodeURIComponent(provider.id)}/models`}>
                    {copy('已接入模型', 'Connected models')}
                  </Link>
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Download />}
                      onClick={() => onCatalog(provider)}>
                      {copy('目录', 'Catalog')}
                    </Button>
                  ) : null}
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Wallet />}
                      onClick={() => onCredit(provider)}>
                      {copy('增加余额', 'Add balance')}
                    </Button>
                  ) : null}
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Pencil />}
                      onClick={() => onEdit(provider)}>
                      {copy('编辑', 'Edit')}
                    </Button>
                  ) : null}
                </div>
              </TableCell>
            </TableRow>
          ))
        )}
      </TableBody>
    </Table>
  )
}

function ModelsTable({
  models,
  providers,
  loading,
  canManage,
  copy,
  onOffer,
  onAddOffer
}: {
  models: supply.WorkspaceSupplyModel[]
  providers: supply.WorkspaceSupplyProvider[]
  loading: boolean
  canManage: boolean
  copy: (zh: string, en: string) => string
  onOffer: (offer: OfferDraft) => void
  onAddOffer: (id: string) => void
}) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHeaderCell>{copy('模型', 'Model')}</TableHeaderCell>
          <TableHeaderCell>{copy('供应商报价', 'Provider offers')}</TableHeaderCell>
          <TableHeaderCell />
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={3} text={copy('正在加载…', 'Loading…')} />
        ) : models.length === 0 ? (
          <EmptyRow columns={3} text={copy('尚未添加模型。', 'No models yet.')} />
        ) : (
          models.map(model => (
            <TableRow key={model.id}>
              <TableCell>
                <Text weight="semibold" block>
                  {model.display_name}
                </Text>
                <Text size={200} className="font-mono">
                  {model.slug}
                </Text>
              </TableCell>
              <TableCell>
                {model.offers.length ? (
                  <div className="flex flex-col gap-2">
                    {model.offers.map(offer => (
                      <div key={offer.id} className="flex flex-wrap items-center gap-2">
                        <Text>
                          {offer.provider_name} · {offer.upstream_model}
                        </Text>
                        <Text size={200}>{offer.protocols.join(', ')}</Text>
                        <Text size={200} className="font-mono">
                          {copy('采购', 'Procurement')} {offer.input_price}/{offer.output_price}/
                          {offer.cached_input_price} USD/M
                        </Text>
                        <StateBadge enabled={offer.enabled} copy={copy} />
                        {canManage ? (
                          <Button
                            appearance="subtle"
                            size="small"
                            onClick={() =>
                              onOffer({
                                id: offer.id,
                                model_id: offer.model_id,
                                provider_id: offer.provider_id,
                                upstream_model: offer.upstream_model,
                                input_price: offer.input_price,
                                output_price: offer.output_price,
                                cached_input_price: offer.cached_input_price,
                                protocols: offer.protocols,
                                weight: offer.weight,
                                max_input_tokens: offer.max_input_tokens,
                                max_output_tokens: offer.max_output_tokens,
                                enabled: offer.enabled
                              })
                            }>
                            {copy('编辑', 'Edit')}
                          </Button>
                        ) : null}
                      </div>
                    ))}
                  </div>
                ) : (
                  <Text size={200}>{copy('暂无报价', 'No offers')}</Text>
                )}
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-2">
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Plus />}
                      disabled={!providers.length}
                      onClick={() => onAddOffer(model.id)}>
                      {copy('添加报价', 'Add offer')}
                    </Button>
                  ) : null}
                </div>
              </TableCell>
            </TableRow>
          ))
        )}
      </TableBody>
    </Table>
  )
}

function LedgerTable({
  entries,
  providers,
  loading,
  copy
}: {
  entries: supply.WorkspaceSupplyLedgerEntry[]
  providers: Map<string, supply.WorkspaceSupplyProvider>
  loading: boolean
  copy: (zh: string, en: string) => string
}) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHeaderCell>{copy('时间', 'Time')}</TableHeaderCell>
          <TableHeaderCell>{copy('供应商', 'Provider')}</TableHeaderCell>
          <TableHeaderCell>{copy('类型', 'Type')}</TableHeaderCell>
          <TableHeaderCell>{copy('变动', 'Delta')}</TableHeaderCell>
          <TableHeaderCell>{copy('结算实际费', 'Settled cost')}</TableHeaderCell>
          <TableHeaderCell>{copy('余额', 'Balance')}</TableHeaderCell>
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={6} text={copy('正在加载…', 'Loading…')} />
        ) : entries.length === 0 ? (
          <EmptyRow columns={6} text={copy('暂无余额流水。', 'No balance entries.')} />
        ) : (
          entries.map(entry => (
            <TableRow key={`${entry.provider_id}:${entry.id}`}>
              <TableCell>{new Date(entry.created_at).toLocaleString()}</TableCell>
              <TableCell>{providers.get(entry.provider_id)?.name ?? entry.provider_id}</TableCell>
              <TableCell>{entry.kind}</TableCell>
              <TableCell className="font-mono">{entry.amount}</TableCell>
              <TableCell className="font-mono">{entry.settled_cost}</TableCell>
              <TableCell className="font-mono">{entry.balance_after}</TableCell>
            </TableRow>
          ))
        )}
      </TableBody>
    </Table>
  )
}

function EmptyRow({ columns, text }: { columns: number; text: string }) {
  return (
    <TableRow>
      <TableCell colSpan={columns}>
        <Text className="py-8 text-center text-ui-muted-foreground" block>
          {text}
        </Text>
      </TableCell>
    </TableRow>
  )
}

function ProtocolCheckboxes({
  value,
  options,
  copy,
  onChange
}: {
  value: string[]
  options: string[]
  copy: (zh: string, en: string) => string
  onChange: (protocols: string[]) => void
}) {
  if (options.length === 0)
    return (
      <Text size={200}>
        {copy('请先配置供应商的 Base URL。', 'Configure the provider Base URLs first.')}
      </Text>
    )
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-2">
      {options.map(protocol => (
        <Checkbox
          key={protocol}
          checked={value.includes(protocol)}
          onCheckedChange={checked =>
            onChange(
              checked === true
                ? [...value.filter(item => item !== protocol), protocol]
                : value.filter(item => item !== protocol)
            )
          }
          label={protocol}
        />
      ))}
    </div>
  )
}

function OfferForm({
  draft,
  providers,
  copy,
  error,
  saving,
  onChange,
  onCancel,
  onSubmit
}: {
  draft: OfferDraft
  providers: supply.WorkspaceSupplyProvider[]
  copy: (zh: string, en: string) => string
  error: string | null
  saving: boolean
  onChange: (draft: OfferDraft) => void
  onCancel: () => void
  onSubmit: (event: FormEvent<HTMLFormElement>) => void
}) {
  const update = <K extends keyof OfferDraft>(key: K, value: OfferDraft[K]) =>
    onChange({ ...draft, [key]: value })
  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <DialogContent className="grid gap-4 sm:grid-cols-2">
        <DialogError error={error} copy={copy} />
        <Field label={copy('供应商', 'Provider')} required>
          <select
            required
            className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
            value={draft.provider_id}
            onChange={event => {
              const provider = providers.find(item => item.id === event.target.value)
              onChange({
                ...draft,
                provider_id: event.target.value,
                protocols: (draft.protocols ?? []).filter(protocol =>
                  provider?.protocols.includes(protocol)
                )
              })
            }}>
            <option value="">{copy('选择供应商', 'Select provider')}</option>
            {providers.map(provider => (
              <option key={provider.id} value={provider.id}>
                {provider.name}
              </option>
            ))}
          </select>
        </Field>
        <Field label={copy('上游模型', 'Upstream model')} required>
          <Input
            value={draft.upstream_model}
            onChange={(_, data) => update('upstream_model', data.value)}
          />
        </Field>
        <Field className="sm:col-span-2" label={copy('模型协议', 'Model protocols')}>
          <ProtocolCheckboxes
            value={draft.protocols ?? []}
            options={providers.find(provider => provider.id === draft.provider_id)?.protocols ?? []}
            copy={copy}
            onChange={protocols => update('protocols', protocols)}
          />
        </Field>
        <Field label={copy('采购输入价格 (USD/M)', 'Procurement input price (USD/M)')} required>
          <Input
            inputMode="decimal"
            value={draft.input_price}
            onChange={(_, data) => update('input_price', data.value)}
          />
        </Field>
        <Field label={copy('采购输出价格 (USD/M)', 'Procurement output price (USD/M)')} required>
          <Input
            inputMode="decimal"
            value={draft.output_price}
            onChange={(_, data) => update('output_price', data.value)}
          />
        </Field>
        <Field
          label={copy('采购缓存读取价格 (USD/M)', 'Procurement cache read price (USD/M)')}
          required>
          <Input
            inputMode="decimal"
            value={draft.cached_input_price}
            onChange={(_, data) => update('cached_input_price', data.value)}
          />
        </Field>
        <Field
          label={copy('权重', 'Weight')}
          required
          hint={copy(
            '权重为 0 时不参与新请求分配或兜底；已有有效绑定不会因其他正权重调整而漂移。',
            'Weight 0 excludes this offer from new-request allocation and fallback; existing valid bindings do not drift when other positive weights change.'
          )}>
          <Input
            type="number"
            min="0"
            value={String(draft.weight)}
            onChange={(_, data) => update('weight', Number(data.value))}
          />
        </Field>
        <Field label={copy('最大输入 tokens', 'Max input tokens')} required>
          <Input
            type="number"
            min="1"
            value={String(draft.max_input_tokens)}
            onChange={(_, data) => update('max_input_tokens', Number(data.value))}
          />
        </Field>
        <Field label={copy('最大输出 tokens', 'Max output tokens')} required>
          <Input
            type="number"
            min="1"
            value={String(draft.max_output_tokens)}
            onChange={(_, data) => update('max_output_tokens', Number(data.value))}
          />
        </Field>
        <Checkbox
          className="sm:col-span-2"
          checked={draft.enabled}
          onCheckedChange={checked => update('enabled', checked === true)}
          label={copy('启用报价', 'Enable offer')}
        />
      </DialogContent>
      <DialogActions>
        <Button appearance="secondary" type="button" disabled={saving} onClick={onCancel}>
          {copy('取消', 'Cancel')}
        </Button>
        <Button appearance="primary" type="submit" disabled={saving}>
          {copy('保存', 'Save')}
        </Button>
      </DialogActions>
    </form>
  )
}
