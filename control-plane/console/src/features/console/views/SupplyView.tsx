import { useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Plus, Pencil, Wallet } from 'lucide-react'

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
import { useWorkspace } from '@/features/console/state/legacyWorkspace'
import { useI18n } from '@/i18n/I18nProvider'
import { createRandomUUID } from '@/lib/randomUUID'
import * as supply from '@/api/endpoints/workspaceSupply'

type Mode = 'providers' | 'models' | 'ledger'
type ProviderDraft = Omit<
  Parameters<typeof supply.workspaceSupplyUpsertProvider>[0],
  'workspace_id'
>
type ModelDraft = Omit<Parameters<typeof supply.workspaceSupplyUpsertModel>[0], 'workspace_id'>
type OfferDraft = Omit<Parameters<typeof supply.workspaceSupplyUpsertOffer>[0], 'workspace_id'>

const panelStyle = { padding: 0, overflow: 'hidden' } as const
const emptyProvider: ProviderDraft = {
  name: '',
  protocol: 'openai',
  base_url: '',
  api_key: '',
  enabled: true
}
const emptyModel: ModelDraft = { slug: '', display_name: '' }
const emptyOffer = (model_id: string): OfferDraft => ({
  model_id,
  provider_id: '',
  upstream_model: '',
  input_price: '0',
  output_price: '0',
  cached_input_price: '0',
  priority: 100,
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
  const { workspace, permissions } = useWorkspace()
  const [providers, setProviders] = useState<supply.WorkspaceSupplyProvider[]>([])
  const [models, setModels] = useState<supply.WorkspaceSupplyModel[]>([])
  const [ledger, setLedger] = useState<supply.WorkspaceSupplyLedgerEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [providerDraft, setProviderDraft] = useState<ProviderDraft | null>(null)
  const [modelDraft, setModelDraft] = useState<ModelDraft | null>(null)
  const [offerDraft, setOfferDraft] = useState<OfferDraft | null>(null)
  const [creditProvider, setCreditProvider] = useState<supply.WorkspaceSupplyProvider | null>(null)
  const [creditAmount, setCreditAmount] = useState('')
  const [creditKey, setCreditKey] = useState('')
  const [saving, setSaving] = useState(false)
  const workspaceIdRef = useRef(workspace.id)
  const requestGeneration = useRef(0)
  const mounted = useRef(true)

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  useEffect(() => {
    workspaceIdRef.current = workspace.id
    requestGeneration.current += 1
    setProviders([])
    setModels([])
    setLedger([])
    setProviderDraft(null)
    setModelDraft(null)
    setOfferDraft(null)
    setCreditProvider(null)
    setCreditAmount('')
    setCreditKey('')
    setError(null)
  }, [workspace.id])

  async function load(
    workspaceId = workspace.id,
    signal?: AbortSignal,
    generation = requestGeneration.current
  ) {
    if (!workspaceId) return
    const current = () =>
      mounted.current &&
      !signal?.aborted &&
      workspaceIdRef.current === workspaceId &&
      requestGeneration.current === generation
    setLoading(true)
    setError(null)
    try {
      const [providerResult, modelResult] = await Promise.all([
        supply.workspaceSupplyProviders(workspaceId, signal),
        supply.workspaceSupplyModels(workspaceId, signal)
      ])
      const entries =
        mode === 'ledger'
          ? (
              await Promise.all(
                providerResult.items.map(provider =>
                  supply.workspaceSupplyLedger({
                    workspace_id: workspaceId,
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
    void load(workspace.id, controller.signal, generation)
    return () => controller.abort()
  }, [workspace.id, mode]) // eslint-disable-line react-hooks/exhaustive-deps

  const providerById = useMemo(
    () => new Map(providers.map(provider => [provider.id, provider])),
    [providers]
  )
  const canManage = permissions.canManageWorkspace
  const title =
    mode === 'providers'
      ? copy('供应商', 'Providers')
      : mode === 'models'
        ? copy('模型与采购', 'Models & procurement')
        : copy('余额流水', 'Balance ledger')

  async function mutate(action: () => Promise<unknown>) {
    if (saving) return
    const mutationWorkspace = workspace.id
    const mutationGeneration = requestGeneration.current
    const currentMutation = () =>
      mounted.current &&
      workspaceIdRef.current === mutationWorkspace &&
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
        setModelDraft(null)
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
            ) : mode === 'models' ? (
              <Button
                appearance="primary"
                icon={<Plus />}
                onClick={() => setModelDraft(emptyModel)}>
                {copy('添加模型', 'Add model')}
              </Button>
            ) : null
          ) : null
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-4">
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
                  '只有工作区管理员可以管理供应商采购。',
                  'Only workspace managers can manage provider procurement.'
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
                    protocol: provider.protocol,
                    base_url: provider.base_url,
                    api_key: '',
                    enabled: provider.enabled
                  })
                }
                onCredit={openCredit}
              />
            ) : null}
            {mode === 'models' ? (
              <ModelsTable
                models={models}
                providers={providers}
                loading={loading}
                canManage={canManage}
                copy={copy}
                onEdit={model =>
                  setModelDraft({
                    id: model.id,
                    slug: model.slug,
                    display_name: model.display_name
                  })
                }
                onOffer={offer => setOfferDraft(offer)}
                onAddOffer={modelId => setOfferDraft(emptyOffer(modelId))}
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
              void mutate(() =>
                supply.workspaceSupplyUpsertProvider({
                  workspace_id: workspace.id,
                  ...providerDraft,
                  ...(providerDraft.api_key ? {} : { api_key: undefined })
                })
              )
            }}>
            <DialogContent className="grid gap-4 sm:grid-cols-2">
              <DialogError error={error} copy={copy} />
              <Field label={copy('名称', 'Name')} required>
                <Input
                  value={providerDraft.name}
                  onChange={(_, data) => setProviderDraft({ ...providerDraft, name: data.value })}
                />
              </Field>
              <Field label={copy('协议', 'Protocol')}>
                <select
                  className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                  value={providerDraft.protocol}
                  onChange={event =>
                    setProviderDraft({
                      ...providerDraft,
                      protocol: event.target.value as ProviderDraft['protocol']
                    })
                  }>
                  <option value="openai">OpenAI</option>
                  <option value="anthropic">Anthropic</option>
                  <option value="gemini">Gemini</option>
                </select>
              </Field>
              <Field className="sm:col-span-2" label={copy('基础 URL', 'Base URL')} required>
                <Input
                  type="url"
                  value={providerDraft.base_url}
                  onChange={(_, data) =>
                    setProviderDraft({ ...providerDraft, base_url: data.value })
                  }
                />
              </Field>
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
              <Checkbox
                checked={providerDraft.enabled}
                onCheckedChange={checked =>
                  setProviderDraft({ ...providerDraft, enabled: checked === true })
                }
                label={copy('启用供应商', 'Enable provider')}
              />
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
        open={modelDraft !== null}
        title={modelDraft?.id ? copy('编辑模型', 'Edit model') : copy('添加模型', 'Add model')}
        onOpenChange={open => !open && !saving && setModelDraft(null)}>
        {modelDraft ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              void mutate(() =>
                supply.workspaceSupplyUpsertModel({ workspace_id: workspace.id, ...modelDraft })
              )
            }}>
            <DialogContent className="grid gap-4">
              <DialogError error={error} copy={copy} />
              <Field label={copy('模型标识', 'Model slug')} required>
                <Input
                  value={modelDraft.slug}
                  onChange={(_, data) => setModelDraft({ ...modelDraft, slug: data.value })}
                />
              </Field>
              <Field label={copy('显示名称', 'Display name')} required>
                <Input
                  value={modelDraft.display_name}
                  onChange={(_, data) => setModelDraft({ ...modelDraft, display_name: data.value })}
                />
              </Field>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                type="button"
                disabled={saving}
                onClick={() => setModelDraft(null)}>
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
            providers={providers}
            copy={copy}
            error={error}
            saving={saving}
            onChange={setOfferDraft}
            onCancel={() => setOfferDraft(null)}
            onSubmit={event => {
              event.preventDefault()
              void mutate(() =>
                supply.workspaceSupplyUpsertOffer({ workspace_id: workspace.id, ...offerDraft })
              )
            }}
          />
        ) : null}
      </SupplyDialog>
      <SupplyDialog
        open={creditProvider !== null}
        title={copy('录入供应商额度', 'Record provider credit')}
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
                  workspace_id: workspace.id,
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
                  '该操作仅记录供应商可用额度，不会发起付款。',
                  'This only records available provider credit and does not initiate a payment.'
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
                {copy('录入额度', 'Record credit')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>
    </>
  )
}

function ProvidersTable({
  providers,
  loading,
  canManage,
  copy,
  onEdit,
  onCredit
}: {
  providers: supply.WorkspaceSupplyProvider[]
  loading: boolean
  canManage: boolean
  copy: (zh: string, en: string) => string
  onEdit: (provider: supply.WorkspaceSupplyProvider) => void
  onCredit: (provider: supply.WorkspaceSupplyProvider) => void
}) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHeaderCell>{copy('供应商', 'Provider')}</TableHeaderCell>
          <TableHeaderCell>{copy('协议', 'Protocol')}</TableHeaderCell>
          <TableHeaderCell>{copy('可用余额', 'Available balance')}</TableHeaderCell>
          <TableHeaderCell>{copy('密钥', 'Key')}</TableHeaderCell>
          <TableHeaderCell>{copy('状态', 'Status')}</TableHeaderCell>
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
              <TableCell>
                <Text weight="semibold" block>
                  {provider.name}
                </Text>
                <Text size={200}>{provider.base_url}</Text>
              </TableCell>
              <TableCell>{provider.protocol}</TableCell>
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
                <StateBadge enabled={provider.enabled} copy={copy} />
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-2">
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Wallet />}
                      onClick={() => onCredit(provider)}>
                      {copy('额度', 'Credit')}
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
  onEdit,
  onOffer,
  onAddOffer
}: {
  models: supply.WorkspaceSupplyModel[]
  providers: supply.WorkspaceSupplyProvider[]
  loading: boolean
  canManage: boolean
  copy: (zh: string, en: string) => string
  onEdit: (model: supply.WorkspaceSupplyModel) => void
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
                        <Text size={200} className="font-mono">
                          {offer.input_price}/{offer.output_price}/{offer.cached_input_price} USD/M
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
                                priority: offer.priority,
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
                  {canManage ? (
                    <Button
                      appearance="subtle"
                      size="small"
                      icon={<Pencil />}
                      onClick={() => onEdit(model)}>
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
            onChange={event => update('provider_id', event.target.value)}>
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
        <Field label={copy('输入价格 (USD/M)', 'Input price (USD/M)')} required>
          <Input
            inputMode="decimal"
            value={draft.input_price}
            onChange={(_, data) => update('input_price', data.value)}
          />
        </Field>
        <Field label={copy('输出价格 (USD/M)', 'Output price (USD/M)')} required>
          <Input
            inputMode="decimal"
            value={draft.output_price}
            onChange={(_, data) => update('output_price', data.value)}
          />
        </Field>
        <Field label={copy('缓存输入价格 (USD/M)', 'Cached input price (USD/M)')} required>
          <Input
            inputMode="decimal"
            value={draft.cached_input_price}
            onChange={(_, data) => update('cached_input_price', data.value)}
          />
        </Field>
        <Field label={copy('优先级', 'Priority')} required>
          <Input
            type="number"
            value={String(draft.priority)}
            onChange={(_, data) => update('priority', Number(data.value))}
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
