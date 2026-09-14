import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import {
  ChevronDown,
  ChevronRight,
  Copy,
  CopyPlus,
  Download,
  Gauge,
  History,
  Plus,
  Trash2,
  Wallet
} from 'lucide-react'
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { usePlatform } from '@/state/PlatformContext'

import {
  Badge,
  MessageBar,
  MessageBarBody,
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
import { Checkbox, Field, Input, SearchBox, Switch, Textarea } from '@/components/ui/forms'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle,
  DrawerBody,
  DrawerFooter,
  DrawerHeader,
  DrawerHeaderTitle,
  OverlayDrawer
} from '@/components/ui/dialog'
import { Tooltip } from '@/components/ui/tooltip'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Menu, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useConsoleState } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { createRandomUUID } from '@/lib/randomUUID'
import { ApiError } from '@/api/errors'
import * as realSupply from '@/api/endpoints/workspaceSupply'
import * as mockSupply from './supplyMockData'
import { MockConflictError, USE_SUPPLY_MOCK } from './supplyMockData'
import {
  normalizeProviderBaseURLs,
  providerBaseURLs,
  providerEndpointFields
} from './providerConfiguration'
import { normalizeModalities } from './modelModalities'
import ModalityCheckboxes from './ModalityCheckboxes'

type Mode = 'providers' | 'models' | 'ledger'
type Copy = (zh: string, en: string) => string
type Provider = realSupply.WorkspaceSupplyProvider
type Model = realSupply.WorkspaceSupplyModel
type Offer = realSupply.WorkspaceSupplyOffer
type LedgerEntry = realSupply.WorkspaceSupplyLedgerEntry
type ProviderDraft = Parameters<typeof realSupply.workspaceSupplyUpsertProvider>[0]
type OfferDraft = Parameters<typeof realSupply.workspaceSupplyUpsertOffer>[0]
type ModelDraft = Parameters<typeof realSupply.workspaceSupplyUpsertModel>[0]

// A model staged inside the create-provider drawer: the catalog
// entry plus its editable offer draft. offer.model_id is either an existing
// logical model id or `new:<slug>` for a model created at submit time; the
// synthetic offer id marks the draft as pending so the offer dialog writes
// back into this list instead of calling the API.
type PendingOffer = {
  key: string
  displayName: string
  offer: OfferDraft & { id: string }
  // True while the zero prices came from catalog fallbacks rather than
  // operator input; cleared once the draft is saved from the edit dialog.
  // Never sent to the backend.
  priceAssumed?: boolean
}

// Provider id used by pending offer drafts before the provider exists.
const PENDING_PROVIDER_ID = '__pending__'

// The mock module mirrors the real API surface; this pick keeps the real
// call sites intact so flipping USE_SUPPLY_MOCK to false restores live data.
type SupplyApi = Pick<
  typeof realSupply,
  | 'workspaceSupplyProviders'
  | 'workspaceSupplyProviderTemplates'
  | 'workspaceSupplyModels'
  | 'workspaceSupplyLedger'
  | 'workspaceSupplyUpsertProvider'
  | 'workspaceSupplyCreditProvider'
  | 'workspaceSupplyUpsertModel'
  | 'workspaceSupplyUpsertOffer'
  | 'workspaceSupplySetOfferEnabled'
  | 'workspaceSupplyProviderCatalog'
  | 'workspaceSupplyImportProviderCatalog'
>
const supply: SupplyApi = USE_SUPPLY_MOCK ? mockSupply : realSupply

const LOW_BALANCE_THRESHOLD = 10
const LEDGER_PAGE_SIZE = 10

// Fallbacks for upstream catalogs that omit pricing (a bare /v1/models
// listing, e.g. Kimi): prices default to zero for later editing and token
// windows get sane defaults so the offer draft validates instead of blocking
// creation. Offer protocols are derived server-side from the provider's
// configured Base URLs, so the console never collects or sends them.
const DEFAULT_MAX_INPUT_TOKENS = 128000
const DEFAULT_MAX_OUTPUT_TOKENS = 16384

const panelStyle = { padding: 0, overflow: 'hidden' } as const
const emptyProvider: ProviderDraft = {
  name: '',
  slug: '',
  vendor: 'custom',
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
  weight: 100,
  max_input_tokens: 128000,
  max_output_tokens: 16384,
  enabled: true
})

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

// The backend-provided reason for a failed request: an ApiError carries the
// server's own message (e.g. a 42201 validation reason); only network-level
// failures (fetch threw without a response) fall through to errorMessage().
function requestReason(cause: unknown): string {
  return cause instanceof ApiError && cause.message ? cause.message : errorMessage(cause)
}

// Wrap a caught exception with the request-failed prefix; validation messages
// are full sentences already and must not get this prefix.
function requestError(cause: unknown, copy: Copy): string {
  return copy('请求失败：', 'Request failed: ') + requestReason(cause)
}

function isPositiveDecimal(value: string): boolean {
  return /^\d+(\.\d+)?$/.test(value) && /[1-9]/.test(value)
}

function isNonNegativeDecimal(value: string): boolean {
  return /^\d+(\.\d+)?$/.test(value)
}

// Slugify a provider name; fall back to a random suffix when the name has no
// latin/digit characters at all (e.g. a pure Chinese name).
function slugifyProviderName(name: string): string {
  const base = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
  return base || `provider-${Math.random().toString(36).slice(2, 8)}`
}

// Guarantee uniqueness against the loaded providers by appending -2, -3, …
// on collision. Editing keeps the original slug untouched.
function uniqueProviderSlug(base: string, providers: Provider[]): string {
  const taken = new Set(providers.map(provider => provider.slug))
  if (!taken.has(base)) return base
  let index = 2
  while (taken.has(`${base}-${index}`)) index += 1
  return `${base}-${index}`
}

// Provider names are unique backend-side as well; pre-fill from a template
// with a " 2", " 3", … suffix on collision so the submit never 409s.
function uniqueProviderName(base: string, providers: Provider[]): string {
  const taken = new Set(providers.map(provider => provider.name))
  if (!taken.has(base)) return base
  let index = 2
  while (taken.has(`${base} ${index}`)) index += 1
  return `${base} ${index}`
}

function formatPrice(value: string): string {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed.toFixed(4) : value
}

function formatTokenLimit(value: number): string {
  if (value >= 1_000_000) {
    const millions = Math.round(value / 100_000) / 10
    return `${Number.isInteger(millions) ? millions : millions.toFixed(1)}M`
  }
  if (value >= 1000) {
    const thousands = Math.round(value / 100) / 10
    return `${Number.isInteger(thousands) ? thousands : thousands.toFixed(1)}k`
  }
  return String(value)
}

const PROTOCOL_FAMILY_LABEL: Record<realSupply.ProviderProtocolFamily, string> = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  gemini: 'Gemini'
}

// Short badges for offer table rows, where full protocol names would not fit.
const PROTOCOL_SHORT_LABEL: Record<string, string> = {
  openai_chat_completions: 'chat',
  openai_responses: 'responses',
  openai_embeddings: 'embeddings',
  anthropic_messages: 'anthropic',
  gemini_generate_content: 'gemini'
}

// Every protocol the console knows, grouped and ordered by family.
const FAMILY_PROTOCOLS: Record<realSupply.ProviderProtocolFamily, string[]> = {
  openai: ['openai_chat_completions', 'openai_responses', 'openai_embeddings'],
  anthropic: ['anthropic_messages'],
  gemini: ['gemini_generate_content']
}

// Display-only mirror of the backend derivation (DeriveOfferProtocols): an
// offer serves every protocol of the provider's configured Base URL families,
// narrowed to embeddings when the upstream model name says so. Used for
// staged drafts that have no server-computed protocol set yet.
function derivedOfferProtocols(
  baseURLs: realSupply.ProviderBaseURLs,
  upstreamModel: string
): string[] {
  const families = configuredFamilies(baseURLs)
  const protocols = providerEndpointFields.flatMap(field =>
    families.has(field.key) ? FAMILY_PROTOCOLS[field.key] : []
  )
  if (/embedding/i.test(upstreamModel) && protocols.includes('openai_embeddings')) {
    return ['openai_embeddings']
  }
  return protocols
}

// Families the provider can actually serve: those with a non-empty Base URL.
function configuredFamilies(baseURLs: realSupply.ProviderBaseURLs): Set<realSupply.ProviderProtocolFamily> {
  return new Set(
    Object.keys(normalizeProviderBaseURLs(baseURLs)) as realSupply.ProviderProtocolFamily[]
  )
}

// Mock-only disabled-reason codes, mapped to bilingual operator text.
const PROVIDER_STATUS_REASON: Record<string, { zh: string; en: string }> = {
  manual: { zh: '手动停用', en: 'Disabled manually' },
  zero_balance: {
    zh: '余额为 0，自动退出选路',
    en: 'Zero balance; removed from routing automatically'
  },
  key_missing: {
    zh: '未配置 API Key，已暂停选路',
    en: 'No API key configured; paused from routing'
  }
}

function providerFamilies(provider: Provider): realSupply.ProviderProtocolFamily[] {
  return providerEndpointFields
    .map(({ key }) => key)
    .filter(key => Boolean(providerBaseURLs(provider)[key]))
}

function offerDraftFrom(offer: Offer): OfferDraft {
  return {
    id: offer.id,
    model_id: offer.model_id,
    provider_id: offer.provider_id,
    upstream_model: offer.upstream_model,
    input_price: offer.input_price,
    output_price: offer.output_price,
    cached_input_price: offer.cached_input_price,
    weight: offer.weight,
    max_input_tokens: offer.max_input_tokens,
    max_output_tokens: offer.max_output_tokens,
    enabled: offer.enabled
  }
}

const LEDGER_KIND_META: Record<string, { color: 'success' | 'warning' | 'informative' | 'subtle'; zh: string; en: string }> = {
  credit: { color: 'success', zh: '充值', en: 'Credit' },
  reserve: { color: 'warning', zh: '预扣', en: 'Reserve' },
  settle: { color: 'informative', zh: '结算', en: 'Settle' },
  release: { color: 'subtle', zh: '释放', en: 'Release' }
}

function LedgerKindBadge({ kind, copy }: { kind: string; copy: Copy }) {
  const meta = LEDGER_KIND_META[kind] ?? { color: 'subtle' as const, zh: kind, en: kind }
  return (
    <Badge appearance="tint" color={meta.color}>
      {copy(meta.zh, meta.en)}
    </Badge>
  )
}

// Compact table of a provider's offers, staged drafts and saved alike: each
// row opens the offer dialog on click, the pencil button is the explicit edit
// entry, and × is a separate remove action. priceAssumed marks staged drafts
// whose zero prices came from catalog fallbacks, nudging the operator to
// review them before creating. Empty lists render nothing.
type OfferTableRow = {
  key: string
  displayName: string
  upstreamModel: string
  protocols: string[]
  inputPrice: string
  outputPrice: string
  priceAssumed: boolean
}

function OfferTable({
  copy,
  rows,
  removeLabel,
  onEdit,
  onRemove
}: {
  copy: Copy
  rows: OfferTableRow[]
  removeLabel: string
  onEdit: (key: string) => void
  onRemove: (key: string) => void
}) {
  if (rows.length === 0) return null
  return (
    <div className="overflow-x-auto rounded-ui-md border border-ui-border">
      <Table size="small" className="table-fixed">
        <TableHeader>
          <TableRow>
            <TableHeaderCell className="w-[30%]">{copy('模型', 'Model')}</TableHeaderCell>
            <TableHeaderCell className="w-[20%]">{copy('协议', 'Protocols')}</TableHeaderCell>
            <TableHeaderCell className="w-[18%] whitespace-nowrap">
              {copy('价格 入/出', 'Price in/out')}
            </TableHeaderCell>
            <TableHeaderCell className="w-[12%]">{copy('状态', 'Status')}</TableHeaderCell>
            <TableHeaderCell className="w-[20%]">{copy('操作', 'Actions')}</TableHeaderCell>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map(row => (
            <TableRow
              key={row.key}
              title={copy('点击设置报价', 'Click to set the offer')}
              className="cursor-pointer"
              onClick={() => onEdit(row.key)}>
              <TableCell>
                <Text weight="semibold" size={200}>
                  {row.displayName}
                </Text>
                {row.upstreamModel !== row.displayName ? (
                  <Text block size={200} className="font-mono text-ui-muted-foreground">
                    {row.upstreamModel}
                  </Text>
                ) : null}
              </TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {row.protocols.map(protocol => (
                    <Badge key={protocol} appearance="outline" color="informative" size="small">
                      {PROTOCOL_SHORT_LABEL[protocol] ?? protocol}
                    </Badge>
                  ))}
                </div>
              </TableCell>
              <TableCell className="font-mono whitespace-nowrap">
                <Text size={200}>
                  ${formatPrice(row.inputPrice)} / ${formatPrice(row.outputPrice)}
                </Text>
              </TableCell>
              <TableCell>
                {row.priceAssumed ? (
                  <Badge appearance="tint" color="warning" size="small">
                    {copy('价格未设置', 'Price not set')}
                  </Badge>
                ) : null}
              </TableCell>
              <TableCell>
                <div className="flex items-center gap-1 whitespace-nowrap">
                  <Button
                    type="button"
                    variant="link"
                    size="small"
                    className="h-auto px-0 hover:no-underline hover:opacity-80"
                    onClick={event => {
                      event.stopPropagation()
                      onEdit(row.key)
                    }}>
                    {copy('设置报价', 'Set pricing')}
                  </Button>
                  <Button
                    type="button"
                    variant="link"
                    size="small"
                    className="h-auto px-0 hover:no-underline hover:opacity-80"
                    aria-label={removeLabel}
                    onClick={event => {
                      event.stopPropagation()
                      onRemove(row.key)
                    }}>
                    {copy('移除', 'Remove')}
                  </Button>
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  )
}

function LedgerAmount({ amount }: { amount: string }) {
  const negative = amount.startsWith('-')
  const zero = Number(amount) === 0
  return (
    <Text
      className={
        negative
          ? 'font-mono text-ui-destructive'
          : zero
            ? 'font-mono text-ui-muted-foreground'
            : 'font-mono text-[var(--colorStatusSuccessForeground1)]'
      }>
      {negative ? '' : '+'}
      {formatPrice(amount)}
    </Text>
  )
}

// DialogError renders local validation guidance verbatim inside dialogs and
// drawers. Failed requests and operations open the shared centered
// ErrorDialog instead (see operationError in the view components).
function DialogError({ error }: { error: string | null; copy: Copy }) {
  if (!error) return null
  return (
    <MessageBar intent="error">
      <MessageBarBody>{error}</MessageBarBody>
    </MessageBar>
  )
}

function SupplyDialog({
  open,
  title,
  children,
  wide = false,
  onOpenChange
}: {
  open: boolean
  title: string
  children: ReactNode
  wide?: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={(_, data) => onOpenChange(data.open)}>
      <DialogSurface style={{ maxWidth: wide ? 960 : 620 }}>
        <DialogBody>
          <DialogTitle>{title}</DialogTitle>
          {children}
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

// Brand background for a template/vendor icon; anything unrecognized
// (including 'custom') falls back to a neutral square with the initial.
const VENDOR_ICON_BACKGROUND: Record<string, string> = {
  openai: '#10a37f',
  anthropic: '#d97757',
  gemini: '#1a73e8',
  deepseek: '#4d6bfe'
}

function VendorIcon({ vendor, label }: { vendor: string; label: string }) {
  const initial = (label.trim() || vendor || '?')[0].toUpperCase()
  const background = VENDOR_ICON_BACKGROUND[vendor] ?? 'var(--colorNeutralBackground3, #616161)'
  return (
    <span
      aria-hidden
      className="flex h-8 w-8 shrink-0 items-center justify-center rounded-ui-md text-sm font-semibold text-white"
      style={{ backgroundColor: background }}>
      {initial}
    </span>
  )
}

function EmptyRow({ columns, children }: { columns: number; children: ReactNode }) {
  return (
    <TableRow>
      <TableCell colSpan={columns}>
        <div className="flex flex-col items-center gap-3 py-10 text-center text-ui-muted-foreground">
          {children}
        </div>
      </TableCell>
    </TableRow>
  )
}

export default function SupplyView({ mode }: { mode: Mode }) {
  const { copy, locale } = useI18n()
  const { sessionKey } = useConsoleState()
  const { isAdmin } = usePlatform()
  const { providerId } = useParams<{ providerId: string }>()
  const navigate = useNavigate()
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const canManage = isAdmin

  const [providers, setProviders] = useState<Provider[]>([])
  const [models, setModels] = useState<Model[]>([])
  const [ledger, setLedger] = useState<LedgerEntry[]>([])
  // Built-in provider presets from GET /supply/provider-templates; an empty
  // list (older backend or fetch failure) skips the template picker entirely.
  const [templates, setTemplates] = useState<realSupply.SupplyProviderTemplate[]>([])
  // Template picker shown before the create drawer when presets exist.
  const [templatePickerOpen, setTemplatePickerOpen] = useState(false)
  // The preset the current create draft came from; drives the API key hint
  // placeholder and the docs link. Null for custom and edit flows.
  const [createTemplate, setCreateTemplate] = useState<realSupply.SupplyProviderTemplate | null>(
    null
  )
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Overlay-scoped errors: validation guidance inside the provider drawer or
  // a dialog surfaces there, not in the page-level banner behind the overlay.
  const [providerError, setProviderError] = useState<string | null>(null)
  const [dialogError, setDialogError] = useState<string | null>(null)
  // Failed requests and operations open the shared centered error dialog.
  const [operationError, setOperationError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [toast, setToast] = useState<{
    message: string
    visible: boolean
    tone: 'success' | 'info' | 'danger'
  }>({ message: '', visible: false, tone: 'success' })

  // Provider tab state.
  const [providerSearch, setProviderSearch] = useState('')
  const [protocolFilter, setProtocolFilter] = useState<'all' | realSupply.ProviderProtocolFamily>(
    'all'
  )
  const [providerDraft, setProviderDraft] = useState<ProviderDraft | null>(null)
  const [providerFieldErrors, setProviderFieldErrors] = useState<{
    name?: string
    slug?: string
    baseUrls?: string
    apiKey?: string
  }>({})
  const [expandedEndpoints, setExpandedEndpoints] = useState<Set<string>>(new Set())
  const [disableTarget, setDisableTarget] = useState<Provider | null>(null)
  const [creditProvider, setCreditProvider] = useState<Provider | null>(null)
  const [creditAmount, setCreditAmount] = useState('')
  const [creditKey, setCreditKey] = useState('')
  const [ledgerProviderId, setLedgerProviderId] = useState<string | null>(null)
  // Ledger page provider filter and current page (client-side pagination).
  const [ledgerFilter, setLedgerFilter] = useState<string>('all')
  const [ledgerPage, setLedgerPage] = useState(1)

  // Models tab state.
  const [modelSearch, setModelSearch] = useState('')
  // The provider filter lives in the URL (?provider=xx, or the legacy
  // /workspace/providers/:id/models deep link) so sidebar highlighting and
  // "clear filter" behave correctly.
  const urlProviderId = providerId ?? searchParams.get('provider')
  const [providerFilter, setProviderFilter] = useState<string>(urlProviderId ?? 'all')
  useEffect(() => {
    setProviderFilter(urlProviderId ?? 'all')
  }, [urlProviderId])
  const [supplyFilter, setSupplyFilter] = useState<'all' | 'none'>('all')
  const [expandedModels, setExpandedModels] = useState<Set<string>>(new Set())
  const [highlightModels, setHighlightModels] = useState<Set<string>>(new Set())
  const [offerDraft, setOfferDraft] = useState<OfferDraft | null>(null)
  const [modelDraft, setModelDraft] = useState<ModelDraft | null>(null)
  // The catalog wizard opens from either page, with or without a preselected
  // provider; stayInDialog keeps the operator inside the provider dialog
  // after the import instead of navigating to the models page.
  const [catalogWizard, setCatalogWizard] = useState<{
    open: boolean
    providerId?: string
    stayInDialog?: boolean
  }>({
    open: false
  })
  // Freshly created provider awaiting the "next step: import models" prompt.
  const [createdProvider, setCreatedProvider] = useState<Provider | null>(null)
  // Provider whose offers are about to be cleared from its edit dialog.
  const [clearOffersProvider, setClearOffersProvider] = useState<Provider | null>(null)
  // Provider / model awaiting the delete confirmation dialog.
  const [deleteProviderTarget, setDeleteProviderTarget] = useState<Provider | null>(null)
  const [deleteModelTarget, setDeleteModelTarget] = useState<Model | null>(null)
  // Single offer awaiting the remove confirmation (tag × in the drawer, or a
  // failed row in the connectivity-test drawer).
  const [removeOfferTarget, setRemoveOfferTarget] = useState<{
    model: Model
    offer: Offer
  } | null>(null)
  // Dirty-check snapshot for the provider drawer; closing with unsaved edits
  // asks for confirmation first.
  const [providerSnapshot, setProviderSnapshot] = useState<ProviderDraft | null>(null)
  const [discardProviderOpen, setDiscardProviderOpen] = useState(false)
  // Duplicate-provider dialog state (mock only).
  const [duplicateTarget, setDuplicateTarget] = useState<Provider | null>(null)
  const [duplicateName, setDuplicateName] = useState('')
  const [duplicateWithOffers, setDuplicateWithOffers] = useState(true)
  // Connectivity-test drawer target (mock only).
  const [testProvider, setTestProvider] = useState<Provider | null>(null)
  // Create-drawer "fetch upstream models" flow: the fetched
  // candidate catalog with its checkbox selection, and the staged per-model
  // offer drafts rendered as pending tags.
  const [createCatalog, setCreateCatalog] = useState<realSupply.ProviderCatalogModel[] | null>(null)
  const [createCatalogLoading, setCreateCatalogLoading] = useState(false)
  const [createCatalogSelected, setCreateCatalogSelected] = useState<Set<string>>(new Set())
  const [pendingOffers, setPendingOffers] = useState<PendingOffer[]>([])
  const [pendingEditKey, setPendingEditKey] = useState<string | null>(null)
  // Fetch failures surface as a centered error dialog, not the drawer banner.
  const [fetchCatalogError, setFetchCatalogError] = useState<string | null>(null)
  // The mock store can echo a configured key back; the real API never does,
  // so the reveal row stays masked outside mock mode.
  const [revealedKey, setRevealedKey] = useState<string | null>(null)
  const [keyRevealed, setKeyRevealed] = useState(false)

  const mounted = useRef(true)
  const requestGeneration = useRef(0)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  // A workspace switch invalidates every draft and in-flight read.
  useEffect(() => {
    requestGeneration.current += 1
    setProviders([])
    setModels([])
    setLedger([])
    setTemplates([])
    setTemplatePickerOpen(false)
    setCreateTemplate(null)
    setProviderDraft(null)
    setOfferDraft(null)
    setModelDraft(null)
    setCreditProvider(null)
    setCatalogWizard({ open: false })
    setCreatedProvider(null)
    setClearOffersProvider(null)
    setRemoveOfferTarget(null)
    setProviderSnapshot(null)
    setDiscardProviderOpen(false)
    setDuplicateTarget(null)
    setTestProvider(null)
    setCreateCatalog(null)
    setCreateCatalogLoading(false)
    setCreateCatalogSelected(new Set())
    setPendingOffers([])
    setPendingEditKey(null)
    setRevealedKey(null)
    setKeyRevealed(false)
    setDisableTarget(null)
    setLedgerProviderId(null)
    setLedgerFilter('all')
    setLedgerPage(1)
    setError(null)
    setProviderError(null)
    setDialogError(null)
    setFetchCatalogError(null)
  }, [sessionKey])

  const showToast = useCallback(
    (message: string, tone: 'success' | 'info' | 'danger' = 'success') =>
      setToast({ message, visible: true, tone }),
    []
  )

  const load = useCallback(
    async (signal?: AbortSignal) => {
      const generation = requestGeneration.current
      const current = () =>
        mounted.current && !signal?.aborted && requestGeneration.current === generation
      setLoading(true)
      setError(null)
      try {
        // Templates are optional chrome for the create flow: a failure or an
        // older backend without the endpoint must not block the main data.
        const templatesPromise = supply
          .workspaceSupplyProviderTemplates(signal)
          .catch(() => ({ templates: [] }))
        const [providerResult, modelResult, templateResult] = await Promise.all([
          supply.workspaceSupplyProviders(signal),
          supply.workspaceSupplyModels(signal),
          templatesPromise
        ])
        const entries =
          mode === 'ledger'
            ? (
                await Promise.all(
                  providerResult.items.map(provider =>
                    supply.workspaceSupplyLedger({ provider_id: provider.id, signal })
                  )
                )
              ).flatMap(result => result.items)
            : []
        if (!current()) return
        setProviders(providerResult.items)
        setModels(modelResult.items)
        setTemplates(templateResult.templates)
        setLedger(
          entries.sort((left, right) => Date.parse(right.created_at) - Date.parse(left.created_at))
        )
      } catch (cause) {
        if ((cause as { name?: string }).name === 'AbortError' || !current()) return
        setError(requestError(cause, copy))
      } finally {
        if (current()) setLoading(false)
      }
    },
    [mode, copy]
  )

  useEffect(() => {
    if (!sessionKey && !USE_SUPPLY_MOCK) return
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load, sessionKey])

  const providerById = useMemo(
    () => new Map(providers.map(provider => [provider.id, provider])),
    [providers]
  )

  // Ledger page: provider filter + client-side pagination over the merged,
  // time-sorted entries of every provider.
  const LEDGER_PAGE_SIZE = 20
  const filteredLedger = useMemo(
    () =>
      ledgerFilter === 'all'
        ? ledger
        : ledger.filter(entry => entry.provider_id === ledgerFilter),
    [ledger, ledgerFilter]
  )
  const ledgerPageCount = Math.max(1, Math.ceil(filteredLedger.length / LEDGER_PAGE_SIZE))
  const ledgerPageSafe = Math.min(ledgerPage, ledgerPageCount)
  const pagedLedger = filteredLedger.slice(
    (ledgerPageSafe - 1) * LEDGER_PAGE_SIZE,
    ledgerPageSafe * LEDGER_PAGE_SIZE
  )

  // Base URL families currently filled in the provider draft.
  const createDraftFamilies = providerDraft
    ? Object.keys(normalizeProviderBaseURLs(providerDraft.base_urls))
    : []
  // The fetch button accepts any filled Base URL in mock mode (the mock
  // derives its catalog from every family); the real catalog-preview endpoint
  // only probes an OpenAI Base URL.
  const createDraftOpenAiUrl = providerDraft
    ? (normalizeProviderBaseURLs(providerDraft.base_urls).openai ?? '')
    : ''
  // Fetching without an API key only earns an upstream 401, so the button
  // stays disabled until both are filled; the hint names what is missing and
  // doubles as the disabled-button tooltip and the guard message.
  const createCatalogMissingUrl = USE_SUPPLY_MOCK
    ? createDraftFamilies.length === 0
    : !createDraftOpenAiUrl
  const createCatalogMissingKey = !(providerDraft?.api_key ?? '').trim()
  const createCatalogHint =
    createCatalogMissingUrl && createCatalogMissingKey
      ? copy(
          '请先填写 API 地址和 API Key。',
          'Fill in the API address and API key first.'
        )
      : createCatalogMissingUrl
        ? USE_SUPPLY_MOCK
          ? copy('先在上方填写至少一个 API 地址。', 'Fill in at least one API address above first.')
          : copy('先在上方填写 OpenAI Base URL。', 'Fill in the OpenAI Base URL above first.')
        : createCatalogMissingKey
          ? copy('请先填写 API Key。', 'Fill in the API key first.')
          : null
  const createCatalogDisabled = createCatalogHint !== null

  // Offers of the provider currently open in the edit dialog, with their
  // logical model attached, rendered as removable tags (new-api style).
  const providerDraftId = providerDraft?.id ?? null
  const providerDraftOffers = useMemo(
    () =>
      providerDraftId
        ? models.flatMap(model =>
            model.offers
              .filter(offer => offer.provider_id === providerDraftId)
              .map(offer => ({ model, offer }))
          )
        : [],
    [models, providerDraftId]
  )

  // The staged offer being edited in the offer dialog (create-provider flow).
  const pendingEdit = pendingEditKey
    ? (pendingOffers.find(item => item.key === pendingEditKey) ?? null)
    : null
  // A stand-in provider row so the offer dialog can render the not-yet-saved
  // provider in its (disabled) provider select.
  const pendingPseudoProvider: Provider | null =
    pendingEdit && providerDraft
      ? {
          id: PENDING_PROVIDER_ID,
          name: providerDraft.name || copy('新供应商', 'New provider'),
          protocol: (createDraftFamilies[0] as realSupply.ProviderProtocolFamily) ?? 'openai',
          base_urls: normalizeProviderBaseURLs(providerDraft.base_urls),
          slug: '',
          vendor: providerDraft.vendor ?? 'custom',
          protocols: [],
          base_url: '',
          api_key_configured: false,
          enabled: true,
          available_balance: '0',
          created_at: '',
          updated_at: ''
        }
      : null
  // A stand-in model row when the staged offer targets a logical model that
  // only gets created at submit time (`new:<slug>`).
  const offerDialogModel: Model | undefined = offerDraft
    ? (models.find(model => model.id === offerDraft.model_id) ??
      (pendingEdit
        ? {
            id: offerDraft.model_id,
            slug: offerDraft.model_id.startsWith('new:')
              ? offerDraft.model_id.slice(4)
              : offerDraft.model_id,
            display_name: pendingEdit.displayName,
            employee_input_price: '0',
            employee_output_price: '0',
            employee_cached_input_price: '0',
            offers: [],
            created_at: '',
            updated_at: ''
          }
        : undefined))
    : undefined

  function patchProvider(id: string, patch: Partial<Provider>) {
    setProviders(previous =>
      previous.map(provider => (provider.id === id ? { ...provider, ...patch } : provider))
    )
  }

  function patchOffer(modelId: string, offerId: string, patch: Partial<Offer>) {
    setModels(previous =>
      previous.map(model =>
        model.id === modelId
          ? {
              ...model,
              offers: model.offers.map(offer =>
                offer.id === offerId ? { ...offer, ...patch } : offer
              )
            }
          : model
      )
    )
  }

  // ─── Provider mutations ────────────────────────────────────────────────

  // Staged catalog/pending drafts belong to one drawer session; opening or
  // closing the drawer always starts from a clean slate.
  function resetCreateCatalogState() {
    setCreateCatalog(null)
    setCreateCatalogLoading(false)
    setCreateCatalogSelected(new Set())
    setPendingOffers([])
    setPendingEditKey(null)
    setProviderError(null)
    setCreateTemplate(null)
  }

  function openCreateProvider() {
    // With presets loaded the template picker comes first; without them the
    // blank custom drawer opens directly.
    if (templates.length > 0) {
      setTemplatePickerOpen(true)
      return
    }
    openProviderDrawer({ ...emptyProvider, base_urls: {} }, null)
  }

  // Template picked (or the fixed custom card): pre-fill name, vendor and
  // base URLs from the preset, then open the drawer.
  function pickProviderTemplate(template: realSupply.SupplyProviderTemplate | null) {
    setTemplatePickerOpen(false)
    if (!template) {
      openProviderDrawer({ ...emptyProvider, base_urls: {} }, null)
      return
    }
    const name = uniqueProviderName(template.name, providers)
    openProviderDrawer(
      {
        ...emptyProvider,
        name,
        slug: uniqueProviderSlug(slugifyProviderName(name), providers),
        vendor: template.key,
        base_urls: { ...template.base_urls }
      },
      template
    )
  }

  function openProviderDrawer(
    draft: ProviderDraft,
    template: realSupply.SupplyProviderTemplate | null
  ) {
    setProviderFieldErrors({})
    setExpandedEndpoints(new Set())
    setRevealedKey(null)
    setKeyRevealed(false)
    setError(null)
    resetCreateCatalogState()
    setCreateTemplate(template)
    setProviderSnapshot(draft)
    setProviderDraft(draft)
  }

  function openEditProvider(provider: Provider) {
    setProviderFieldErrors({})
    setExpandedEndpoints(new Set())
    setRevealedKey(null)
    setKeyRevealed(false)
    setError(null)
    resetCreateCatalogState()
    setCreateTemplate(null)
    const draft: ProviderDraft = {
      id: provider.id,
      name: provider.name,
      slug: provider.slug,
      // Echo the vendor back so the upsert never blanks it.
      vendor: provider.vendor,
      base_urls: providerBaseURLs(provider),
      api_key: '',
      enabled: provider.enabled
    }
    setProviderSnapshot(draft)
    setProviderDraft(draft)
  }

  // Shallow dirty check against the snapshot taken when the drawer opened;
  // base URLs compare after trimming empty optional endpoints.
  const providerDirty = Boolean(
    providerDraft &&
      providerSnapshot &&
      (JSON.stringify({
        ...providerDraft,
        base_urls: normalizeProviderBaseURLs(providerDraft.base_urls)
      }) !==
        JSON.stringify({
          ...providerSnapshot,
          base_urls: normalizeProviderBaseURLs(providerSnapshot.base_urls)
        }) ||
        // Staged models are unsaved work too: closing with pending tags asks first.
        pendingOffers.length > 0)
  )

  function requestCloseProvider() {
    if (saving) return
    if (providerDirty) setDiscardProviderOpen(true)
    else {
      resetCreateCatalogState()
      setProviderDraft(null)
    }
  }

  // ─── Create-drawer upstream catalog ─────────────────────────────────────

  async function fetchCreateCatalog() {
    if (!providerDraft || providerDraft.id || createCatalogLoading) return
    setFetchCatalogError(null)
    if (createCatalogDisabled) {
      // The button is already disabled in this state; this guard exists so a
      // stale click never sends a request missing the Base URL or API key.
      setFetchCatalogError(
        createCatalogHint ??
          copy('请先填写 API 地址和 API Key。', 'Fill in the API address and API key first.')
      )
      return
    }
    setCreateCatalogLoading(true)
    setProviderError(null)
    try {
      const result = USE_SUPPLY_MOCK
        ? await mockSupply.workspaceSupplyCatalogByProtocols(createDraftFamilies)
        : await realSupply.workspaceSupplyCatalogPreview(
            createDraftOpenAiUrl,
            providerDraft.api_key?.trim() ?? ''
          )
      setCreateCatalog(result.models)
      // Default to importing everything the upstream offers.
      setCreateCatalogSelected(new Set(result.models.map(model => model.id)))
    } catch (cause) {
      // The reason (e.g. "provider catalog returned HTTP 401") goes to the
      // centered error dialog; the drawer banner stays for form-level errors.
      setFetchCatalogError(requestReason(cause))
    } finally {
      setCreateCatalogLoading(false)
    }
  }

  // Build the staged offer draft for one catalog entry, binding to an
  // existing logical model on slug match (the import wizard's rule). Catalogs
  // that omit pricing get the shared defaults so the draft validates at
  // create time.
  function pendingDraftFrom(model: realSupply.ProviderCatalogModel): PendingOffer {
    const sameSlug = models.find(item => item.slug === model.id)
    return {
      key: model.id,
      displayName: model.name,
      priceAssumed:
        model.input_price == null && model.output_price == null && model.cached_input_price == null,
      offer: {
        id: `pending:${model.id}`,
        model_id: sameSlug ? sameSlug.id : `new:${sanitizeSlug(model.id)}`,
        provider_id: PENDING_PROVIDER_ID,
        upstream_model: model.id,
        input_price: model.input_price ?? '0',
        output_price: model.output_price ?? '0',
        cached_input_price: model.cached_input_price ?? '0',
        weight: 1,
        max_input_tokens: model.context_window ?? DEFAULT_MAX_INPUT_TOKENS,
        max_output_tokens: model.context_window
          ? Math.min(16384, model.context_window)
          : DEFAULT_MAX_OUTPUT_TOKENS,
        enabled: true
      }
    }
  }

  function confirmCreateCatalog() {
    if (!createCatalog) return
    const catalogIds = new Set(createCatalog.map(model => model.id))
    setPendingOffers(previous => [
      // Entries from an earlier fetch (other protocol families) stay untouched.
      ...previous.filter(item => !catalogIds.has(item.key)),
      ...createCatalog
        .filter(model => createCatalogSelected.has(model.id))
        // Re-confirming a model keeps the edits already made to its draft.
        .map(model => previous.find(item => item.key === model.id) ?? pendingDraftFrom(model))
    ])
    setCreateCatalog(null)
  }

  function openPendingOffer(pending: PendingOffer) {
    setDialogError(null)
    setPendingEditKey(pending.key)
    setOfferDraft(pending.offer)
  }

  async function submitProvider() {
    if (!providerDraft || saving) return
    const baseURLs = normalizeProviderBaseURLs(providerDraft.base_urls)
    const fieldErrors: typeof providerFieldErrors = {}
    if (!providerDraft.name.trim())
      fieldErrors.name = copy('名称必填。', 'Name is required.')
    else if (providerDraft.name.length > 120)
      fieldErrors.name = copy('名称不能超过 120 个字符。', 'Name must be 120 characters or fewer.')
    if (Object.keys(baseURLs).length === 0)
      fieldErrors.baseUrls = copy('请至少填写一个协议地址。', 'Enter at least one Base URL.')
    if (!providerDraft.id && !providerDraft.api_key)
      fieldErrors.apiKey = copy('新建供应商必须填写 API Key。', 'An API key is required for a new provider.')
    setProviderFieldErrors(fieldErrors)
    if (Object.values(fieldErrors).some(Boolean)) return

    // Staged models are validated up front so the create loop below cannot
    // fail halfway on a field the operator never saw.
    if (!providerDraft.id) {
      const invalid = pendingOffers.find(item => validateOfferDraft(item.offer) !== null)
      if (invalid) {
        setProviderError(
          copy(
            `待导入模型「${invalid.displayName}」的报价未通过校验，点对应行检查后再创建。`,
            `The staged offer for "${invalid.displayName}" is invalid; click its row to review before creating.`
          )
        )
        return
      }
    }

    setSaving(true)
    setProviderError(null)
    const isCreate = !providerDraft.id
    try {
      const saved = await supply.workspaceSupplyUpsertProvider({
        ...providerDraft,
        // Editing keeps the original slug; creating derives one from the name.
        slug: providerDraft.id
          ? providerDraft.slug
          : uniqueProviderSlug(slugifyProviderName(providerDraft.name), providers),
        base_urls: baseURLs,
        ...(providerDraft.api_key ? {} : { api_key: undefined })
      })
      if (isCreate && pendingOffers.length > 0) {
        // Close the loop in one submit: create or reuse a logical model per
        // staged entry (same-slug binding, like the import wizard), then
        // create the offer on the freshly created provider.
        const freshModels = (await supply.workspaceSupplyModels()).items
        let imported = 0
        for (const pending of pendingOffers) {
          let modelId = pending.offer.model_id
          if (modelId.startsWith('new:')) {
            const slug = modelId.slice(4)
            const sameSlug = freshModels.find(item => item.slug === slug)
            if (sameSlug) {
              modelId = sameSlug.id
            } else {
              const created = await supply.workspaceSupplyUpsertModel({
                slug,
                display_name: pending.displayName,
                employee_input_price: pending.offer.input_price || '0.0000',
                employee_output_price: pending.offer.output_price || '0.0000',
                employee_cached_input_price: pending.offer.cached_input_price || '0.0000'
              })
              freshModels.push(created)
              modelId = created.id
            }
          }
          const offerBody: OfferDraft = { ...pending.offer, provider_id: saved.id, model_id: modelId }
          delete (offerBody as Partial<OfferDraft>).id
          await supply.workspaceSupplyUpsertOffer(offerBody)
          imported += 1
        }
        await load()
        resetCreateCatalogState()
        setProviderDraft(null)
        setProviderSnapshot(null)
        showToast(
          copy(
            `已创建供应商并导入 ${imported} 个模型`,
            `Created the provider and imported ${imported} models`
          )
        )
        return
      }
      await load()
      setProviderDraft(null)
      setProviderSnapshot(null)
      setCreateTemplate(null)
      if (isCreate) {
        // New-api style loop: after creating a provider, guide the operator
        // straight into importing that provider's models.
        setCreatedProvider(saved)
      } else {
        showToast(copy('供应商已保存', 'Provider saved'))
      }
    } catch (cause) {
      if (cause instanceof MockConflictError) {
        setProviderFieldErrors({
          [cause.field]:
            cause.field === 'slug'
              ? copy('该标识已被其他供应商占用。', 'This slug is already used by another provider.')
              : copy('该名称已被其他供应商占用。', 'This name is already used by another provider.')
        })
      } else {
        setOperationError(requestError(cause, copy))
      }
    } finally {
      setSaving(false)
    }
  }

  async function setProviderEnabled(provider: Provider, enabled: boolean) {
    patchProvider(provider.id, { enabled })
    try {
      await supply.workspaceSupplyUpsertProvider({
        id: provider.id,
        name: provider.name,
        slug: provider.slug,
        base_urls: providerBaseURLs(provider),
        enabled
      })
    } catch (cause) {
      patchProvider(provider.id, { enabled: !enabled })
      setOperationError(copy('操作失败，已回滚：', 'Failed, rolled back: ') + errorMessage(cause))
    }
  }

  function requestToggleProvider(provider: Provider, enabled: boolean) {
    if (!canManage) return
    if (enabled) void setProviderEnabled(provider, true)
    else {
      setError(null)
      setDisableTarget(provider)
    }
  }

  async function confirmDisableProvider() {
    if (!disableTarget || saving) return
    const target = disableTarget
    setSaving(true)
    await setProviderEnabled(target, false)
    setSaving(false)
    setDisableTarget(null)
    showToast(copy(`已停用「${target.name}」`, `Disabled "${target.name}"`), 'info')
  }

  async function submitCredit() {
    if (!creditProvider || saving) return
    if (!isPositiveDecimal(creditAmount) || !/^\d+(\.\d{1,2})?$/.test(creditAmount)) {
      setDialogError(copy('请输入大于零、最多两位小数的 USD 金额。', 'Enter a positive USD amount with at most 2 decimals.'))
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      await supply.workspaceSupplyCreditProvider({
        provider_id: creditProvider.id,
        amount: creditAmount,
        idempotency_key: creditKey
      })
      await load()
      showToast(copy('充值成功，余额已更新', 'Balance credited'))
      setCreditProvider(null)
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  // ─── Offer / model mutations ───────────────────────────────────────────

  async function saveOfferWeight(modelId: string, offer: Offer, weight: number) {
    patchOffer(modelId, offer.id, { weight })
    try {
      await supply.workspaceSupplyUpsertOffer({ ...offerDraftFrom(offer), weight })
    } catch (cause) {
      patchOffer(modelId, offer.id, { weight: offer.weight })
      setOperationError(
        copy('权重保存失败，已回滚：', 'Weight save failed, rolled back: ') + errorMessage(cause)
      )
    }
  }

  async function setOfferEnabled(modelId: string, offer: Offer, enabled: boolean) {
    patchOffer(modelId, offer.id, { enabled })
    try {
      await supply.workspaceSupplySetOfferEnabled({ id: offer.id, enabled })
    } catch (cause) {
      patchOffer(modelId, offer.id, { enabled: !enabled })
      setOperationError(copy('操作失败，已回滚：', 'Failed, rolled back: ') + errorMessage(cause))
    }
  }

  // Removal always goes through the removeOfferTarget confirmation dialog
  // first. Offers referenced by reservation history cannot be deleted; the
  // backend reason then surfaces in this dialog.
  async function confirmRemoveOffer() {
    if (!removeOfferTarget || saving) return
    const { offer } = removeOfferTarget
    setSaving(true)
    setDialogError(null)
    try {
      if (USE_SUPPLY_MOCK) {
        await mockSupply.workspaceSupplyDeleteOffer({ id: offer.id })
      } else {
        await realSupply.workspaceSupplyDeleteOffer(offer.id)
      }
      await load()
      setRemoveOfferTarget(null)
      showToast(copy('已移除该模型供应', 'Offer removed'))
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  async function confirmDeleteProvider() {
    if (!deleteProviderTarget || saving) return
    setSaving(true)
    setDialogError(null)
    try {
      await realSupply.workspaceSupplyDeleteProvider(deleteProviderTarget.id)
      await load()
      setDeleteProviderTarget(null)
      showToast(copy('已删除供应商', 'Provider deleted'))
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  async function confirmDeleteModel() {
    if (!deleteModelTarget || saving) return
    setSaving(true)
    setDialogError(null)
    try {
      await realSupply.workspaceSupplyDeleteModel(deleteModelTarget.id)
      await load()
      setDeleteModelTarget(null)
      showToast(copy('已删除模型', 'Model deleted'))
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  async function confirmClearOffers() {
    if (!clearOffersProvider || saving) return
    const providerId = clearOffersProvider.id
    const targets = models.flatMap(model =>
      model.offers.filter(offer => offer.provider_id === providerId)
    )
    setSaving(true)
    setDialogError(null)
    try {
      for (const offer of targets) {
        if (USE_SUPPLY_MOCK) {
          await mockSupply.workspaceSupplyDeleteOffer({ id: offer.id })
        } else {
          await realSupply.workspaceSupplyDeleteOffer(offer.id)
        }
      }
      await load()
      setClearOffersProvider(null)
      showToast(copy(`已清除 ${targets.length} 条模型供应`, `Cleared ${targets.length} offers`))
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  async function toggleRevealKey() {
    if (!providerDraft?.id) return
    if (keyRevealed) {
      setKeyRevealed(false)
      return
    }
    if (revealedKey === null) {
      try {
        const { api_key } = await mockSupply.workspaceSupplyProviderKey({
          provider_id: providerDraft.id
        })
        setRevealedKey(api_key)
      } catch (cause) {
        setOperationError(requestError(cause, copy))
        return
      }
    }
    setKeyRevealed(true)
  }

  async function copyCurrentKey() {
    if (!providerDraft?.id) return
    let key = revealedKey
    if (key === null && USE_SUPPLY_MOCK) {
      try {
        key = (
          await mockSupply.workspaceSupplyProviderKey({ provider_id: providerDraft.id })
        ).api_key
        setRevealedKey(key)
      } catch (cause) {
        setOperationError(requestError(cause, copy))
        return
      }
    }
    if (!key) return
    try {
      await navigator.clipboard.writeText(key)
      showToast(copy('密钥已复制', 'Key copied'))
    } catch {
      setOperationError(copy('复制失败，请手动复制', 'Copy failed; copy it manually'))
    }
  }

  function validateOfferDraft(draft: OfferDraft): string | null {
    if (!draft.provider_id) return copy('请选择供应商。', 'Select a provider.')
    if (!draft.upstream_model.trim()) return copy('请填写上游模型名。', 'Enter the upstream model.')
    if (![draft.input_price, draft.output_price, draft.cached_input_price].every(isNonNegativeDecimal))
      return copy('采购价必须是非负数字。', 'Procurement prices must be non-negative numbers.')
    if (draft.max_input_tokens <= 0 || draft.max_output_tokens <= 0)
      return copy('Token 窗口必须是正整数。', 'Token windows must be positive integers.')
    if (!Number.isSafeInteger(draft.weight) || draft.weight < 0)
      return copy('权重必须是非负整数。', 'Weight must be a non-negative integer.')
    return null
  }

  async function submitOffer() {
    if (!offerDraft || saving) return
    const validation = validateOfferDraft(offerDraft)
    if (validation) {
      setDialogError(validation)
      return
    }
    // A staged draft (create-provider flow) writes back into the pending
    // list instead of calling the API; it is persisted by submitProvider.
    if (pendingEditKey) {
      setPendingOffers(previous =>
        previous.map(item =>
          item.key === pendingEditKey
            ? { ...item, offer: offerDraft as PendingOffer['offer'], priceAssumed: false }
            : item
        )
      )
      setOfferDraft(null)
      setPendingEditKey(null)
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      await supply.workspaceSupplyUpsertOffer(offerDraft)
      await load()
      setOfferDraft(null)
      showToast(copy('报价已保存', 'Offer saved'))
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  async function submitModel() {
    if (!modelDraft || saving) return
    if (!modelDraft.id) {
      // Create mode: the slug becomes the addressable model identifier.
      if (!/^[a-z0-9][a-z0-9.-]*$/.test(modelDraft.slug)) {
        setDialogError(
          copy(
            '模型标识必填，仅允许小写字母、数字、点和横线。',
            'A slug is required; lowercase letters, digits, dots and dashes only.'
          )
        )
        return
      }
      if (models.some(model => model.slug === modelDraft.slug)) {
        setDialogError(copy('该模型标识已存在。', 'This model slug already exists.'))
        return
      }
    }
    if (!modelDraft.display_name.trim()) {
      setDialogError(copy('展示名必填。', 'A display name is required.'))
      return
    }
    if (
      ![
        modelDraft.employee_input_price,
        modelDraft.employee_output_price,
        modelDraft.employee_cached_input_price
      ].every(isNonNegativeDecimal)
    ) {
      setDialogError(copy('调用价格必须是非负数字。', 'Calling prices must be non-negative numbers.'))
      return
    }
    if (!modelDraft.modalities || modelDraft.modalities.length === 0) {
      setDialogError(copy('请至少选择一种模态。', 'Select at least one modality.'))
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      await supply.workspaceSupplyUpsertModel(modelDraft)
      await load()
      setModelDraft(null)
      showToast(
        modelDraft.id
          ? copy('调用价格已保存', 'Calling prices saved')
          : copy('模型已创建', 'Model created')
      )
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  function openCreateModel() {
    setDialogError(null)
    setModelDraft({
      slug: '',
      display_name: '',
      employee_input_price: '0',
      employee_output_price: '0',
      employee_cached_input_price: '0',
      modalities: ['text']
    })
  }

  function openCredit(provider: Provider) {
    setCreditProvider(provider)
    setCreditAmount('')
    setCreditKey(createRandomUUID())
    setDialogError(null)
  }

  // Mock-only: duplicate a provider, optionally with all of its offers.
  function openDuplicate(provider: Provider) {
    setDialogError(null)
    setDuplicateName(copy(`${provider.name} 副本`, `${provider.name} copy`))
    setDuplicateWithOffers(true)
    setDuplicateTarget(provider)
  }

  async function confirmDuplicate() {
    if (!duplicateTarget || saving) return
    if (!duplicateName.trim()) {
      setDialogError(copy('名称必填。', 'Name is required.'))
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      const created = await mockSupply.workspaceSupplyDuplicateProvider({
        id: duplicateTarget.id,
        name: duplicateName.trim(),
        copy_offers: duplicateWithOffers
      })
      await load()
      setDuplicateTarget(null)
      showToast(
        copy(
          `已复制为「${created.name}」，余额与密钥需重新配置`,
          `Duplicated as "${created.name}"; balance and API key need reconfiguration`
        )
      )
    } catch (cause) {
      if (cause instanceof MockConflictError) {
        setDialogError(
          copy('该名称已被其他供应商占用。', 'This name is already used by another provider.')
        )
      } else {
        setOperationError(requestError(cause, copy))
      }
    } finally {
      setSaving(false)
    }
  }

  // Mock-only: click the balance cell to re-query the upstream balance.
  async function refreshBalance(provider: Provider) {
    try {
      const updated = await mockSupply.workspaceSupplyRefreshBalance({ provider_id: provider.id })
      patchProvider(provider.id, {
        available_balance: updated.available_balance,
        updated_at: updated.updated_at
      })
      showToast(
        copy(`余额已刷新：$${formatPrice(updated.available_balance)}`, `Balance refreshed: $${formatPrice(updated.available_balance)}`)
      )
    } catch (cause) {
      setOperationError(copy('刷新失败：', 'Refresh failed: ') + errorMessage(cause))
    }
  }

  function onCatalogImported(modelIds: string[], providerId: string) {
    const stayInDialog = catalogWizard.stayInDialog
    setCatalogWizard({ open: false })
    void load()
    if (stayInDialog) {
      // Opened from the provider edit dialog: stay put so the refreshed
      // model tags are visible right away instead of navigating away.
      showToast(copy(`已导入 ${modelIds.length} 个模型`, `Imported ${modelIds.length} models`))
      return
    }
    // Land on the models page filtered by the provider so the result is
    // visible immediately; the highlight/toast ride along via location state.
    navigate(`/workspace/supply-models?provider=${encodeURIComponent(providerId)}`, {
      state: { importedModels: modelIds }
    })
  }

  const importedModels = (location.state as { importedModels?: string[] } | null)?.importedModels
  useEffect(() => {
    if (!importedModels || importedModels.length === 0) return
    setHighlightModels(new Set(importedModels))
    showToast(copy(`已导入 ${importedModels.length} 个模型`, `Imported ${importedModels.length} models`))
    navigate(location.pathname, { replace: true, state: null })
    const handle = window.setTimeout(
      () => mounted.current && setHighlightModels(new Set()),
      6000
    )
    return () => window.clearTimeout(handle)
    // Fires once per import navigation; location identity changes after the state is cleared.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [importedModels])

  // ─── Derived view data ─────────────────────────────────────────────────

  const filteredProviders = useMemo(() => {
    const keyword = providerSearch.trim().toLowerCase()
    return providers.filter(provider => {
      if (protocolFilter !== 'all' && !providerFamilies(provider).includes(protocolFilter))
        return false
      if (!keyword) return true
      return (
        provider.name.toLowerCase().includes(keyword) ||
        provider.slug.toLowerCase().includes(keyword)
      )
    })
  }, [providers, providerSearch, protocolFilter])

  // Sort order is captured when the model set changes (load, filter, add or
  // remove) so that toggling an offer's enabled state never reorders rows
  // underneath the user's cursor.
  const modelOrderCache = useRef<{ key: string; ids: string[] }>({ key: '', ids: [] })
  const filteredModels = useMemo(() => {
    const keyword = modelSearch.trim().toLowerCase()
    const scoped =
      providerFilter === 'all'
        ? models
        : models
            .filter(model => model.offers.some(offer => offer.provider_id === providerFilter))
            .map(model => ({
              ...model,
              offers: model.offers.filter(offer => offer.provider_id === providerFilter)
            }))
    const matched = keyword
      ? scoped.filter(
          model =>
            model.slug.toLowerCase().includes(keyword) ||
            model.display_name.toLowerCase().includes(keyword)
        )
      : scoped
    const bySupply =
      supplyFilter === 'none' ? matched.filter(model => model.offers.length === 0) : matched
    const setKey = bySupply
      .map(model => model.id)
      .sort()
      .join('|')
    if (modelOrderCache.current.key !== setKey) {
      const enabledCount = (model: Model) => model.offers.filter(offer => offer.enabled).length
      modelOrderCache.current = {
        key: setKey,
        ids: [...bySupply]
          .sort(
            (left, right) =>
              enabledCount(right) - enabledCount(left) || left.slug.localeCompare(right.slug)
          )
          .map(model => model.id)
      }
    }
    const byId = new Map(bySupply.map(model => [model.id, model]))
    return modelOrderCache.current.ids
      .map(id => byId.get(id))
      .filter((model): model is Model => Boolean(model))
  }, [models, modelSearch, providerFilter, supplyFilter])

  // Per-model breakdown of what disabling the provider affects (B#17).
  const disableAffected = disableTarget
    ? models
        .map(model => ({
          model,
          count: model.offers.filter(
            offer => offer.provider_id === disableTarget.id && offer.enabled
          ).length
        }))
        .filter(item => item.count > 0)
    : []
  const disableAffectedOffers = disableAffected.reduce((sum, item) => sum + item.count, 0)

  // Per-model breakdown of what "clear all" removes (enabled or not).
  const clearAffected = clearOffersProvider
    ? models
        .map(model => ({
          model,
          count: model.offers.filter(offer => offer.provider_id === clearOffersProvider.id).length
        }))
        .filter(item => item.count > 0)
    : []

  const offerCounts = useMemo(() => {
    const counts = new Map<string, number>()
    models.forEach(model =>
      model.offers.forEach(offer =>
        counts.set(offer.provider_id, (counts.get(offer.provider_id) ?? 0) + 1)
      )
    )
    return counts
  }, [models])

  const title =
    mode === 'ledger'
      ? copy('供应商账本', 'Provider ledger')
      : mode === 'models'
        ? copy('模型管理', 'Supply models')
        : copy('供应商管理', 'Providers')

  return (
    <>
      <ConsolePageHeader
        title={title}
        actions={
          !canManage ? null : mode === 'providers' ? (
            <Button appearance="primary" icon={<Plus />} onClick={openCreateProvider}>
              {copy('新建供应商', 'Add provider')}
            </Button>
          ) : mode === 'models' ? (
            <>
              <Button appearance="secondary" icon={<Plus />} onClick={openCreateModel}>
                {copy('新建模型', 'New model')}
              </Button>
              <Tooltip
                content={
                  providers.length === 0
                    ? copy('先创建并启用一个供应商。', 'Create and enable a provider first.')
                    : copy('从供应商目录导入模型。', 'Import models from a provider catalog.')
                }>
                <span>
                  <Button
                    appearance="primary"
                    icon={<Download />}
                    disabled={providers.length === 0}
                    onClick={() => setCatalogWizard({ open: true, providerId: providerFilter !== 'all' ? providerFilter : undefined })}>
                    {copy('导入模型', 'Import models')}
                  </Button>
                </span>
              </Tooltip>
            </>
          ) : null
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-4">
          {mode === 'models' ? (
            <Text size={200} className="text-ui-muted-foreground">
              {copy(
                '管理模型的供货渠道、采购价与对内结算价；全局模型目录在「全局模型」页。',
                'Manage each model’s suppliers, procurement prices and internal settlement prices; the global model catalog lives on the "Global models" page.'
              )}
            </Text>
          ) : null}
          {USE_SUPPLY_MOCK ? (
            <MessageBar intent="info">
              <MessageBarBody>
                {copy(
                  '演示环境：数据仅存于浏览器内存，刷新即重置。',
                  'Demo environment: data lives in browser memory only and resets on refresh.'
                )}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          {error ? (
            <MessageBar intent="error">
              <MessageBarBody>{error}</MessageBarBody>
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
          {mode === 'ledger' ? (
            <>
              <div className="flex flex-wrap items-center gap-3 pt-1">
                <select
                  className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                  value={ledgerFilter}
                  onChange={event => {
                    setLedgerFilter(event.target.value)
                    setLedgerPage(1)
                  }}>
                  <option value="all">{copy('全部供应商', 'All providers')}</option>
                  {providers.map(provider => (
                    <option key={provider.id} value={provider.id}>
                      {provider.name}
                    </option>
                  ))}
                </select>
                <Text size={200} className="text-ui-muted-foreground">
                  {copy(`共 ${filteredLedger.length} 条流水`, `${filteredLedger.length} entries`)}
                </Text>
              </div>
              <ConsolePanel style={panelStyle}>
                <LedgerTable entries={pagedLedger} providers={providerById} loading={loading} copy={copy} />
              </ConsolePanel>
              <div className="flex items-center justify-end gap-2">
                <Button
                  appearance="subtle"
                  size="small"
                  disabled={ledgerPageSafe <= 1}
                  onClick={() => setLedgerPage(ledgerPageSafe - 1)}>
                  {copy('上一页', 'Previous')}
                </Button>
                <Text size={200} className="text-ui-muted-foreground">
                  {copy(`第 ${ledgerPageSafe} / ${ledgerPageCount} 页`, `Page ${ledgerPageSafe} / ${ledgerPageCount}`)}
                </Text>
                <Button
                  appearance="subtle"
                  size="small"
                  disabled={ledgerPageSafe >= ledgerPageCount}
                  onClick={() => setLedgerPage(ledgerPageSafe + 1)}>
                  {copy('下一页', 'Next')}
                </Button>
              </div>
            </>
          ) : mode === 'providers' ? (
            <>
              <div className="flex flex-wrap items-center gap-3 pt-1">
                <SearchBox
                  className="w-64"
                  placeholder={copy('搜索名称或标识', 'Search name or slug')}
                  value={providerSearch}
                  onChange={(_, data) => setProviderSearch(data.value)}
                />
                <select
                  className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                  value={protocolFilter}
                  onChange={event =>
                    setProtocolFilter(
                      event.target.value as 'all' | realSupply.ProviderProtocolFamily
                    )
                  }>
                  <option value="all">{copy('全部协议', 'All protocols')}</option>
                  {providerEndpointFields.map(({ key }) => (
                    <option key={key} value={key}>
                      {PROTOCOL_FAMILY_LABEL[key]}
                    </option>
                  ))}
                </select>
              </div>
              <ConsolePanel style={panelStyle}>
                <ProvidersTable
                  providers={filteredProviders}
                  offerCounts={offerCounts}
                  templates={templates}
                  loading={loading}
                  searching={providerSearch.trim() !== '' || protocolFilter !== 'all'}
                  canManage={canManage}
                  copy={copy}
                  onEdit={openEditProvider}
                  onCredit={openCredit}
                  onLedger={provider => setLedgerProviderId(provider.id)}
                  onCatalog={provider =>
                    setCatalogWizard({ open: true, providerId: provider.id })
                  }
                  onViewOffers={provider =>
                    navigate(`/workspace/supply-models?provider=${encodeURIComponent(provider.id)}`)
                  }
                  onToggle={requestToggleProvider}
                  onTest={provider => setTestProvider(provider)}
                  onDuplicate={openDuplicate}
                  onDelete={provider => {
                    setDialogError(null)
                    setDeleteProviderTarget(provider)
                  }}
                  onRefreshBalance={provider => void refreshBalance(provider)}
                  onCreate={openCreateProvider}
                />
              </ConsolePanel>
            </>
          ) : (
            <>
              <div className="flex flex-wrap items-center gap-3 pt-1">
                <SearchBox
                  className="w-64"
                  placeholder={copy('搜索模型', 'Search models')}
                  value={modelSearch}
                  onChange={(_, data) => setModelSearch(data.value)}
                />
                <select
                  className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                  value={providerFilter}
                  onChange={event => {
                    const next = event.target.value
                    // Keep the URL in sync so sidebar highlighting stays on
                    // "Supply models" and the filter survives a reload.
                    navigate(
                      next === 'all'
                        ? '/workspace/supply-models'
                        : `/workspace/supply-models?provider=${encodeURIComponent(next)}`
                    )
                  }}>
                  <option value="all">{copy('全部供应商', 'All providers')}</option>
                  {providers.map(provider => (
                    <option key={provider.id} value={provider.id}>
                      {provider.name}
                    </option>
                  ))}
                </select>
                <select
                  className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                  value={supplyFilter}
                  onChange={event => setSupplyFilter(event.target.value as 'all' | 'none')}>
                  <option value="all">{copy('全部供货状态', 'Any supply state')}</option>
                  <option value="none">{copy('无报价', 'No supply')}</option>
                </select>
                {providerFilter !== 'all' ? (
                  <span className="inline-flex items-center gap-2">
                    <Text size={200} className="text-ui-muted-foreground">
                      {copy(
                        `当前只看「${providerById.get(providerFilter)?.name ?? providerFilter}」的报价`,
                        `Showing offers from "${providerById.get(providerFilter)?.name ?? providerFilter}" only`
                      )}
                    </Text>
                    <Button
                      appearance="subtle"
                      size="small"
                      onClick={() => navigate('/workspace/supply-models')}>
                      {copy('清除筛选', 'Clear filter')}
                    </Button>
                  </span>
                ) : null}
              </div>
              <ConsolePanel style={panelStyle}>
                <ModelsTable
                  models={filteredModels}
                  providers={providers}
                  loading={loading}
                  searching={modelSearch.trim() !== ''}
                  filteredProviderId={providerFilter !== 'all' ? providerFilter : null}
                  canManage={canManage}
                  copy={copy}
                  expanded={expandedModels}
                  highlighted={highlightModels}
                  onToggleExpand={modelId =>
                    setExpandedModels(previous => {
                      const next = new Set(previous)
                      if (next.has(modelId)) next.delete(modelId)
                      else next.add(modelId)
                      return next
                    })
                  }
                  onEditModel={model => {
                    setDialogError(null)
                    setModelDraft({
                      id: model.id,
                      slug: model.slug,
                      display_name: model.display_name,
                      employee_input_price: model.employee_input_price,
                      employee_output_price: model.employee_output_price,
                      employee_cached_input_price: model.employee_cached_input_price,
                      modalities: normalizeModalities(model.modalities)
                    })
                  }}
                  onDeleteModel={model => {
                    setDialogError(null)
                    setDeleteModelTarget(model)
                  }}
                  onDeleteOffer={(model, offer) => {
                    setDialogError(null)
                    setRemoveOfferTarget({ model, offer })
                  }}
                  onAddOffer={model => {
                    setDialogError(null)
                    setOfferDraft({
                      ...emptyOffer(model.id),
                      upstream_model: model.slug
                    })
                  }}
                  onEditOffer={offer => {
                    setDialogError(null)
                    setOfferDraft(offerDraftFrom(offer))
                  }}
                  onToggleOffer={setOfferEnabled}
                  onSaveWeight={saveOfferWeight}
                  onImport={() =>
                    setCatalogWizard({
                      open: true,
                      providerId: providerFilter !== 'all' ? providerFilter : undefined
                    })
                  }
                  onCreateProvider={openCreateProvider}
                />
              </ConsolePanel>
            </>
          )}
        </div>
      </ConsoleSection>

      {/* Provider create/edit drawer (new-api style, slides in from the right) */}
      <OverlayDrawer
        position="end"
        size="large"
        open={providerDraft !== null}
        onOpenChange={(_, data) => {
          if (!data.open) requestCloseProvider()
        }}>
        {providerDraft ? (
          <form
            className="flex min-h-0 flex-1 flex-col"
            onSubmit={event => {
              event.preventDefault()
              void submitProvider()
            }}>
            <DrawerHeader>
              <DrawerHeaderTitle>
                {providerDraft.id
                  ? copy('编辑供应商', 'Edit provider')
                  : copy('新建供应商', 'Add provider')}
              </DrawerHeaderTitle>
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  '配置供应商的基本信息、API 凭证与模型供应。',
                  'Configure the basics, API credentials and model supply.'
                )}
              </Text>
            </DrawerHeader>
            <DrawerBody>
              <div className="flex flex-col gap-6">
                <DialogError error={providerError} copy={copy} />

                {/* Basics: name and enable switch. */}
                <section className="flex flex-col gap-3">
                  <div>
                    <Text weight="semibold">{copy('基本信息', 'Basics')}</Text>
                    <Text block size={200} className="text-ui-muted-foreground">
                      {copy(
                        '供应商的展示名称与启用状态。',
                        'Display name and availability of this provider.'
                      )}
                    </Text>
                  </div>
                  <Field
                    label={copy('名称', 'Name')}
                    required
                    validationState={providerFieldErrors.name ? 'error' : undefined}
                    validationMessage={providerFieldErrors.name}>
                    <Input
                      required
                      value={providerDraft.name}
                      onChange={(_, data) =>
                        setProviderDraft({ ...providerDraft, name: data.value })
                      }
                    />
                  </Field>
                  {providerFieldErrors.slug ? (
                    <Text className="text-ui-destructive" size={200} role="alert">
                      {providerFieldErrors.slug}
                    </Text>
                  ) : null}
                  {providerDraft.id ? (
                    <Field label={copy('余额（USD，只读）', 'Balance (USD, read-only)')}>
                      <Input
                        readOnly
                        value={formatPrice(
                          providerById.get(providerDraft.id)?.available_balance ?? '0'
                        )}
                      />
                    </Field>
                  ) : null}
                  <Field label={copy('启用', 'Enabled')}>
                    <Switch
                      checked={providerDraft.enabled}
                      onChange={(_, data) =>
                        setProviderDraft({ ...providerDraft, enabled: data.checked })
                      }
                    />
                  </Field>
                </section>

                {/* Credentials: API addresses (at least one) and the API key. */}
                <section className="flex flex-col gap-3">
                  <div className="flex flex-col gap-2">
                    <Text weight="semibold" size={200}>
                      {copy('API 地址', 'API addresses')}
                      <span className="text-ui-destructive"> *</span>
                    </Text>
                    <Text size={200} className="text-ui-muted-foreground">
                      {copy(
                        '自定义 API 基础 URL。官方渠道有内置地址，仅第三方代理或特殊端点需要填写。',
                        'Custom API base URL. Official channels have built-in endpoints; only third-party proxies or special endpoints need one.'
                      )}
                    </Text>
                    {providerFieldErrors.baseUrls ? (
                      <Text className="text-ui-destructive" size={200} role="alert">
                        {providerFieldErrors.baseUrls}
                      </Text>
                    ) : null}
                    {providerEndpointFields.map(({ key, label }) => {
                      const visible =
                        expandedEndpoints.has(key) || Boolean(providerDraft.base_urls[key])
                      if (!visible)
                        return (
                          <div key={key}>
                            <Button
                              type="button"
                              appearance="subtle"
                              size="small"
                              icon={<Plus />}
                              onClick={() =>
                                setExpandedEndpoints(previous => new Set(previous).add(key))
                              }>
                              {copy(`添加 ${label}`, `Add ${label}`)}
                            </Button>
                          </div>
                        )
                      return (
                        <Field key={key} label={label}>
                          <div className="flex items-center gap-2">
                            <Input
                              type="url"
                              className="flex-1"
                              value={providerDraft.base_urls[key] ?? ''}
                              onChange={(_, data) =>
                                setProviderDraft({
                                  ...providerDraft,
                                  base_urls: { ...providerDraft.base_urls, [key]: data.value }
                                })
                              }
                            />
                            <Button
                              type="button"
                              appearance="subtle"
                              size="small"
                              icon={<Trash2 />}
                              aria-label={copy(`删除 ${label}`, `Remove ${label}`)}
                              onClick={() => {
                                // Clear the value and collapse the field back to its add button.
                                setProviderDraft({
                                  ...providerDraft,
                                  base_urls: { ...providerDraft.base_urls, [key]: '' }
                                })
                                setExpandedEndpoints(previous => {
                                  const next = new Set(previous)
                                  next.delete(key)
                                  return next
                                })
                              }}
                            />
                          </div>
                        </Field>
                      )
                    })}
                  </div>
                  {providerDraft.id ? (
                    <Field
                      label={copy('当前密钥', 'Current key')}
                      hint={
                        USE_SUPPLY_MOCK
                          ? undefined
                          : copy(
                              '出于安全考虑，服务端不回显已保存的密钥。',
                              'For security, the server never returns a saved key.'
                            )
                      }>
                      <div className="flex items-center gap-2">
                        <Input
                          readOnly
                          className="flex-1 font-mono"
                          value={
                            !providerById.get(providerDraft.id)?.api_key_configured
                              ? copy('未配置', 'Not configured')
                              : keyRevealed && revealedKey
                                ? revealedKey
                                : '••••••••••••••••••••'
                          }
                        />
                        {USE_SUPPLY_MOCK &&
                        providerById.get(providerDraft.id)?.api_key_configured ? (
                          <Button
                            type="button"
                            appearance="subtle"
                            size="small"
                            onClick={() => void toggleRevealKey()}>
                            {keyRevealed
                              ? copy('隐藏密钥', 'Hide key')
                              : copy('显示密钥', 'Show key')}
                          </Button>
                        ) : null}
                        <Button
                          type="button"
                          appearance="subtle"
                          size="small"
                          icon={<Copy />}
                          disabled={
                            !USE_SUPPLY_MOCK ||
                            !providerById.get(providerDraft.id)?.api_key_configured
                          }
                          onClick={() => void copyCurrentKey()}>
                          {copy('复制', 'Copy')}
                        </Button>
                      </div>
                    </Field>
                  ) : null}
                  <Field
                    label={copy('API Key', 'API key')}
                    required={!providerDraft.id}
                    validationState={providerFieldErrors.apiKey ? 'error' : undefined}
                    validationMessage={providerFieldErrors.apiKey}
                    hint={
                      providerDraft.id
                        ? copy('留空将保留已有密钥。', 'Leave blank to retain the configured key.')
                        : undefined
                    }>
                    <Input
                      type="password"
                      autoComplete="new-password"
                      placeholder={
                        providerDraft.id &&
                        providerById.get(providerDraft.id)?.api_key_configured
                          ? copy('已配置，输入以更换', 'Configured; type to replace')
                          : !providerDraft.id && createTemplate?.key_hint
                            ? createTemplate.key_hint
                            : undefined
                      }
                      value={providerDraft.api_key ?? ''}
                      onChange={(_, data) =>
                        setProviderDraft({ ...providerDraft, api_key: data.value })
                      }
                    />
                  </Field>
                  {!providerDraft.id && createTemplate?.docs_url ? (
                    <a
                      href={createTemplate.docs_url}
                      target="_blank"
                      rel="noreferrer"
                      className="self-start text-sm text-ui-primary underline">
                      {copy('如何获取 API Key？', 'How do I get an API key?')}
                    </a>
                  ) : null}
                </section>

                {/* Models: one editable row per offer, staged or saved. */}
                <section className="flex flex-col gap-3">
                  <div className="flex items-start justify-between gap-2">
                    <div>
                      <Text weight="semibold">{copy('模型', 'Models')}</Text>
                    </div>
                    {providerDraft.id ? (
                      <div className="flex shrink-0 items-center gap-1">
                        <Tooltip
                          content={copy(
                            '打开导入向导，从该供应商拉取模型目录。',
                            'Open the import wizard and fetch this provider’s catalog.'
                          )}>
                          <Button
                            type="button"
                            appearance="subtle"
                            size="small"
                            icon={<Download />}
                            onClick={() =>
                              setCatalogWizard({
                                open: true,
                                providerId: providerDraft.id,
                                stayInDialog: true
                              })
                            }>
                            {copy('从上游获取', 'Fetch from upstream')}
                          </Button>
                        </Tooltip>
                        <Button
                          type="button"
                          appearance="subtle"
                          size="small"
                          icon={<Trash2 />}
                          disabled={providerDraftOffers.length === 0}
                          onClick={() => {
                            setDialogError(null)
                            setClearOffersProvider(
                              providerById.get(providerDraft.id ?? '') ?? null
                            )
                          }}>
                          {copy('清除全部', 'Clear all')}
                        </Button>
                      </div>
                    ) : null}
                  </div>
                  {providerDraft.id ? (
                    <OfferTable
                      copy={copy}
                      rows={providerDraftOffers.map(({ model, offer }) => ({
                        key: offer.id,
                        displayName: model.display_name,
                        upstreamModel: offer.upstream_model,
                        protocols: offer.protocols ?? [],
                        inputPrice: offer.input_price,
                        outputPrice: offer.output_price,
                        priceAssumed: false
                      }))}
                      removeLabel={copy('删除报价', 'Remove offer')}
                      onEdit={key => {
                        const hit = providerDraftOffers.find(item => item.offer.id === key)
                        if (!hit) return
                        setDialogError(null)
                        setOfferDraft(offerDraftFrom(hit.offer))
                      }}
                      // The × opens a confirmation dialog instead of
                      // deleting the offer outright.
                      onRemove={key => {
                        const hit = providerDraftOffers.find(item => item.offer.id === key)
                        if (!hit) return
                        setDialogError(null)
                        setRemoveOfferTarget(hit)
                      }}
                    />
                  ) : (
                    <div className="flex flex-col gap-3">
                      <div>
                        {createCatalogDisabled ? (
                          <Tooltip content={createCatalogHint ?? ''}>
                            <span>
                              <Button
                                type="button"
                                appearance="secondary"
                                size="small"
                                icon={<Download />}
                                disabled>
                                {copy('自动获取上游模型', 'Fetch upstream models')}
                              </Button>
                            </span>
                          </Tooltip>
                        ) : (
                          <Button
                            type="button"
                            appearance="secondary"
                            size="small"
                            icon={<Download />}
                            disabled={createCatalogLoading}
                            onClick={() => void fetchCreateCatalog()}>
                            {createCatalogLoading
                              ? copy('正在获取…', 'Fetching…')
                              : copy('自动获取上游模型', 'Fetch upstream models')}
                          </Button>
                        )}
                      </div>
                      <OfferTable
                        copy={copy}
                        rows={pendingOffers.map(pending => ({
                          key: pending.key,
                          displayName: pending.displayName,
                          upstreamModel: pending.offer.upstream_model,
                          protocols: derivedOfferProtocols(
                            providerDraft?.base_urls ?? {},
                            pending.offer.upstream_model
                          ),
                          inputPrice: pending.offer.input_price,
                          outputPrice: pending.offer.output_price,
                          priceAssumed: pending.priceAssumed ?? false
                        }))}
                        removeLabel={copy('移除待导入模型', 'Remove staged model')}
                        onEdit={key => {
                          const pending = pendingOffers.find(item => item.key === key)
                          if (pending) openPendingOffer(pending)
                        }}
                        // Drafts are unsaved, so × removes them outright.
                        onRemove={key =>
                          setPendingOffers(previous =>
                            previous.filter(item => item.key !== key)
                          )
                        }
                      />
                    </div>
                  )}
                </section>
              </div>
            </DrawerBody>
            <DrawerFooter>
              <Button
                appearance="secondary"
                type="button"
                disabled={saving}
                onClick={requestCloseProvider}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving}>
                {saving
                  ? copy('保存中…', 'Saving…')
                  : providerDraft.id
                    ? copy('保存', 'Save')
                    : copy('创建', 'Create')}
              </Button>
            </DrawerFooter>
          </form>
        ) : null}
      </OverlayDrawer>

      {/* Provider template picker: presets plus a fixed custom card. */}
      <SupplyDialog
        open={templatePickerOpen}
        title={copy('选择供应商模板', 'Choose a provider template')}
        wide
        onOpenChange={open => !open && setTemplatePickerOpen(false)}>
        <DialogContent>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {templates.map(template => (
              <button
                key={template.key}
                type="button"
                className="flex items-start gap-3 rounded-ui-md border border-ui-border p-4 text-left transition-colors hover:bg-ui-muted"
                onClick={() => pickProviderTemplate(template)}>
                <VendorIcon vendor={template.key} label={template.name} />
                <div className="flex min-w-0 flex-col gap-1">
                  <Text weight="semibold">{template.name}</Text>
                  <Text size={200} className="text-ui-muted-foreground">
                    {template.description[toUserLocale(locale)] ??
                      template.description['en-US'] ??
                      ''}
                  </Text>
                </div>
              </button>
            ))}
            <button
              type="button"
              className="flex items-start gap-3 rounded-ui-md border border-ui-border p-4 text-left transition-colors hover:bg-ui-muted"
              onClick={() => pickProviderTemplate(null)}>
              <VendorIcon vendor="custom" label={copy('自定义', 'Custom')} />
              <div className="flex min-w-0 flex-col gap-1">
                <Text weight="semibold">{copy('自定义', 'Custom')}</Text>
                <Text size={200} className="text-ui-muted-foreground">
                  {copy(
                    '手动填写 API 地址与密钥，接入任意兼容供应商。',
                    'Enter the API address and key manually to connect any compatible provider.'
                  )}
                </Text>
              </div>
            </button>
          </div>
        </DialogContent>
      </SupplyDialog>

      {/* Disable provider confirmation */}
      <SupplyDialog
        open={disableTarget !== null}
        title={copy('停用供应商', 'Disable provider')}
        onOpenChange={open => !open && !saving && setDisableTarget(null)}>
        {disableTarget ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              {disableAffected.length === 0 ? (
                <Text>
                  {copy(
                    `「${disableTarget.name}」暂无启用中的报价，停用只影响后续新报价。确定停用？`,
                    `"${disableTarget.name}" has no enabled offers; disabling only affects future ones. Continue?`
                  )}
                </Text>
              ) : (
                <>
                  <Text>
                    {copy(
                      `停用后「${disableTarget.name}」的 ${disableAffectedOffers} 条启用中报价将立即退出选路：`,
                      `Disabling "${disableTarget.name}" immediately removes its ${disableAffectedOffers} enabled offers from routing:`
                    )}
                  </Text>
                  <div className="flex max-h-40 flex-col gap-1 overflow-y-auto rounded-ui-md border border-ui-border p-2">
                    {disableAffected.map(({ model, count }) => (
                      <Text key={model.id} size={200}>
                        {model.display_name}
                        <span className="text-ui-muted-foreground">
                          {copy(`（${count} 条启用中报价）`, ` (${count} enabled offers)`)}
                        </span>
                      </Text>
                    ))}
                  </div>
                  <Text size={200} className="text-ui-muted-foreground">
                    {copy('充值或重新启用后恢复。', 'Top up or re-enable to restore.')}
                  </Text>
                </>
              )}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={saving}
                onClick={() => setDisableTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button variant="destructive" disabled={saving} onClick={() => void confirmDisableProvider()}>
                {saving ? copy('停用中…', 'Disabling…') : copy('停用', 'Disable')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Clear-all offers confirmation (from the provider edit dialog) */}
      <SupplyDialog
        open={clearOffersProvider !== null}
        title={copy('清除全部模型', 'Clear all models')}
        onOpenChange={open => !open && !saving && setClearOffersProvider(null)}>
        {clearOffersProvider ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <DialogError error={dialogError} copy={copy} />
              <Text>
                {copy(
                  `将移除「${clearOffersProvider.name}」的 ${clearAffected.reduce((sum, item) => sum + item.count, 0)} 条模型供应：`,
                  `This removes all ${clearAffected.reduce((sum, item) => sum + item.count, 0)} offers of "${clearOffersProvider.name}":`
                )}
              </Text>
              <div className="flex max-h-40 flex-col gap-1 overflow-y-auto rounded-ui-md border border-ui-border p-2">
                {clearAffected.map(({ model, count }) => (
                  <Text key={model.id} size={200}>
                    {model.display_name}
                    <span className="text-ui-muted-foreground">
                      {copy(`（${count} 条报价）`, ` (${count} offers)`)}
                    </span>
                  </Text>
                ))}
              </div>
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  '移除后这些模型立即失去该供应商的供货，可从「从上游获取」重新导入。',
                  'These models lose this supplier immediately; re-import via "Fetch from upstream".'
                )}
              </Text>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={saving}
                onClick={() => setClearOffersProvider(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                variant="destructive"
                disabled={saving}
                onClick={() => void confirmClearOffers()}>
                {saving ? copy('清除中…', 'Clearing…') : copy('清除全部', 'Clear all')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Single-offer removal confirmation (tag × / failed test row) */}
      <SupplyDialog
        open={removeOfferTarget !== null}
        title={copy('移除模型供应', 'Remove offer')}
        onOpenChange={open => !open && !saving && setRemoveOfferTarget(null)}>
        {removeOfferTarget ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <DialogError error={dialogError} copy={copy} />
              <Text>
                {copy(
                  `将移除「${removeOfferTarget.model.display_name}」经由 ${removeOfferTarget.offer.provider_name} 的报价（上游模型 ${removeOfferTarget.offer.upstream_model}）。该模型将立即失去这条供货渠道，确定移除？`,
                  `Remove the offer of "${removeOfferTarget.model.display_name}" via ${removeOfferTarget.offer.provider_name} (upstream ${removeOfferTarget.offer.upstream_model})? The model loses this supply channel immediately.`
                )}
              </Text>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={saving}
                onClick={() => setRemoveOfferTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                variant="destructive"
                disabled={saving}
                onClick={() => void confirmRemoveOffer()}>
                {saving ? copy('移除中…', 'Removing…') : copy('移除', 'Remove')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Delete provider confirmation */}
      <SupplyDialog
        open={deleteProviderTarget !== null}
        title={copy('删除供应商', 'Delete provider')}
        onOpenChange={open => !open && !saving && setDeleteProviderTarget(null)}>
        {deleteProviderTarget ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <DialogError error={dialogError} copy={copy} />
              {(offerCounts.get(deleteProviderTarget.id) ?? 0) > 0 ? (
                <Text>
                  {copy(
                    `「${deleteProviderTarget.name}」下仍存在 ${offerCounts.get(deleteProviderTarget.id) ?? 0} 条报价，请先删除全部报价。`,
                    `"${deleteProviderTarget.name}" still has ${offerCounts.get(deleteProviderTarget.id) ?? 0} offers. Delete every offer first.`
                  )}
                </Text>
              ) : (
                <Text>
                  {copy(
                    `将删除供应商「${deleteProviderTarget.name}」。该操作不可撤销，确定删除？`,
                    `Delete provider "${deleteProviderTarget.name}"? This cannot be undone.`
                  )}
                </Text>
              )}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={saving}
                onClick={() => setDeleteProviderTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                variant="destructive"
                disabled={saving || (offerCounts.get(deleteProviderTarget.id) ?? 0) > 0}
                onClick={() => void confirmDeleteProvider()}>
                {saving ? copy('删除中…', 'Deleting…') : copy('删除', 'Delete')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Delete model confirmation */}
      <SupplyDialog
        open={deleteModelTarget !== null}
        title={copy('删除模型', 'Delete model')}
        onOpenChange={open => !open && !saving && setDeleteModelTarget(null)}>
        {deleteModelTarget ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <DialogError error={dialogError} copy={copy} />
              {deleteModelTarget.offers.length > 0 ? (
                <Text>
                  {copy(
                    `「${deleteModelTarget.display_name}」下仍存在 ${deleteModelTarget.offers.length} 条报价，请先删除全部报价。`,
                    `"${deleteModelTarget.display_name}" still has ${deleteModelTarget.offers.length} offers. Delete every offer first.`
                  )}
                </Text>
              ) : (
                <Text>
                  {copy(
                    `将删除模型「${deleteModelTarget.display_name}」（${deleteModelTarget.slug}）。该操作不可撤销，确定删除？`,
                    `Delete model "${deleteModelTarget.display_name}" (${deleteModelTarget.slug})? This cannot be undone.`
                  )}
                </Text>
              )}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                disabled={saving}
                onClick={() => setDeleteModelTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                variant="destructive"
                disabled={saving || deleteModelTarget.offers.length > 0}
                onClick={() => void confirmDeleteModel()}>
                {saving ? copy('删除中…', 'Deleting…') : copy('删除', 'Delete')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Discard unsaved provider edits confirmation */}
      <SupplyDialog
        open={discardProviderOpen}
        title={copy('放弃修改？', 'Discard changes?')}        onOpenChange={open => !open && setDiscardProviderOpen(false)}>
        <DialogContent className="flex flex-col gap-3">
          <Text>
            {copy(
              '供应商表单有未保存的修改，关闭将丢弃这些修改。',
              'The provider form has unsaved changes; closing discards them.'
            )}
          </Text>
        </DialogContent>
        <DialogActions>
          <Button appearance="secondary" onClick={() => setDiscardProviderOpen(false)}>
            {copy('继续编辑', 'Keep editing')}
          </Button>
          <Button
            variant="destructive"
            onClick={() => {
              setDiscardProviderOpen(false)
              resetCreateCatalogState()
              setProviderDraft(null)
              setProviderSnapshot(null)
            }}>
            {copy('放弃修改', 'Discard')}
          </Button>
        </DialogActions>
      </SupplyDialog>

      {/* Duplicate provider dialog (mock only) */}
      <SupplyDialog
        open={duplicateTarget !== null}
        title={copy('复制供应商', 'Duplicate provider')}
        onOpenChange={open => !open && !saving && setDuplicateTarget(null)}>
        {duplicateTarget ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              void confirmDuplicate()
            }}>
            <DialogContent className="grid gap-4">
              <DialogError error={dialogError} copy={copy} />
              <Field label={copy('新名称', 'New name')} required>
                <Input
                  required
                  value={duplicateName}
                  onChange={(_, data) => setDuplicateName(data.value)}
                />
              </Field>
              <Checkbox
                checked={duplicateWithOffers}
                onCheckedChange={checked => setDuplicateWithOffers(checked === true)}
                label={copy('同时复制全部模型报价', 'Also copy all model offers')}
              />
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  '副本的余额归零，API Key 需重新填写。',
                  'The copy starts with a zero balance and needs a new API key.'
                )}
              </Text>
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                type="button"
                disabled={saving}
                onClick={() => setDuplicateTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving}>
                {saving ? copy('复制中…', 'Duplicating…') : copy('复制', 'Duplicate')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>

      {/* Credit dialog */}
      <SupplyDialog
        open={creditProvider !== null}
        title={copy('充值', 'Top up balance')}
        onOpenChange={open => !open && !saving && setCreditProvider(null)}>
        {creditProvider ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              void submitCredit()
            }}>
            <DialogContent className="grid gap-4">
              <DialogError error={dialogError} copy={copy} />
              <Text>
                {copy('供应商：', 'Provider: ')}
                {creditProvider.name}
                {copy('（当前余额 $', ' (current balance $')}
                {formatPrice(creditProvider.available_balance)}
                {copy('）', ')')}
              </Text>
              <Field
                label={copy('充值金额（USD）', 'Top-up amount (USD)')}
                required
                hint={copy(
                  '仅登记余额，不产生真实付款；充值后该供应商的报价立即恢复选路资格。',
                  'Records balance only — no real payment; the provider’s offers rejoin routing right after top-up.'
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
                {saving ? copy('充值中…', 'Crediting…') : copy('充值', 'Top up')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>

      {/* Ledger drawer */}
      <LedgerDrawer
        providerId={ledgerProviderId}
        providers={providers}
        copy={copy}
        onClose={() => setLedgerProviderId(null)}
      />

      {/* Connectivity-test drawer (mock only) */}
      <ProviderTestDrawer
        provider={testProvider}
        models={models}
        copy={copy}
        onClose={() => setTestProvider(null)}
        onRemoveOffer={(model, offer) => {
          setDialogError(null)
          setRemoveOfferTarget({ model, offer })
        }}
        onSummary={(ok, fail) =>
          showToast(
            copy(`测试完成：${ok} 成功 ${fail} 失败`, `Test finished: ${ok} succeeded, ${fail} failed`),
            fail > 0 ? 'info' : 'success'
          )
        }
      />

      {/* Next-step guidance after creating a provider */}
      <SupplyDialog
        open={createdProvider !== null}
        title={copy('供应商已创建', 'Provider created')}
        onOpenChange={open => !open && setCreatedProvider(null)}>
        {createdProvider ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <Text>
                {copy(
                  `「${createdProvider.name}」已创建成功。下一步：从该供应商导入模型并配置报价，模型才会上架参与选路。`,
                  `"${createdProvider.name}" was created. Next step: import its models and set prices so they go live for routing.`
                )}
              </Text>
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" onClick={() => setCreatedProvider(null)}>
                {copy('稍后再说', 'Later')}
              </Button>
              <Button
                appearance="primary"
                icon={<Download />}
                onClick={() => {
                  const providerId = createdProvider.id
                  setCreatedProvider(null)
                  setCatalogWizard({ open: true, providerId })
                }}>
                {copy('导入模型', 'Import models')}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Catalog import wizard */}
      <CatalogImportWizard
        open={catalogWizard.open}
        providers={providers}
        initialProviderId={catalogWizard.providerId}
        logicalModels={models}
        copy={copy}
        onClose={() => setCatalogWizard({ open: false })}
        onImported={onCatalogImported}
      />

      {/* Fetch-failure error dialog for "Fetch upstream models": centered
          modal per UX request, instead of the in-drawer banner */}
      <ErrorDialog
        error={fetchCatalogError}
        title={copy('获取上游模型失败', 'Failed to fetch upstream models')}
        onClose={() => setFetchCatalogError(null)}
      />

      {/* Upstream model picker for the create-provider drawer */}
      <SupplyDialog
        open={createCatalog !== null}
        title={copy('选择要导入的模型', 'Select models to import')}
        onOpenChange={open => !open && setCreateCatalog(null)}>
        {createCatalog ? (
          <>
            <DialogContent className="flex flex-col gap-3">
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  '按已填写的 API 地址探测到的上游模型；确认后作为待导入标签加入抽屉。',
                  'Upstream models detected from the API addresses above; confirming adds them as staged tags in the drawer.'
                )}
              </Text>
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  '上游未提供价格时按 0 创建，可稍后在模型管理中修改；协议由已填写的 API 地址自动派生，上下文窗口缺省时按默认值创建。',
                  'When the upstream omits prices, offers are created at 0 — editable later in model management; protocols derive from the configured API addresses and missing context windows fall back to defaults.'
                )}
              </Text>
              {createCatalog.length === 0 ? (
                <Text>{copy('未从上游发现可用模型。', 'No models discovered upstream.')}</Text>
              ) : (
                <>
                  <Checkbox
                    checked={
                      createCatalog.length > 0 &&
                      createCatalogSelected.size === createCatalog.length
                    }
                    onCheckedChange={checked =>
                      setCreateCatalogSelected(
                        checked === true
                          ? new Set(createCatalog.map(model => model.id))
                          : new Set()
                      )
                    }
                    label={copy('全选', 'Select all')}
                  />
                  <div className="flex max-h-64 flex-col gap-2 overflow-y-auto rounded-ui-md border border-ui-border p-3">
                    {createCatalog.map(model => (
                      <Checkbox
                        key={model.id}
                        checked={createCatalogSelected.has(model.id)}
                        onCheckedChange={checked =>
                          setCreateCatalogSelected(previous => {
                            const next = new Set(previous)
                            if (checked === true) next.add(model.id)
                            else next.delete(model.id)
                            return next
                          })
                        }
                        label={`${model.name}（${model.id}）`}
                      />
                    ))}
                  </div>
                </>
              )}
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" onClick={() => setCreateCatalog(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                disabled={createCatalogSelected.size === 0}
                onClick={confirmCreateCatalog}>
                {copy(
                  `导入所选（${createCatalogSelected.size}）`,
                  `Import selected (${createCatalogSelected.size})`
                )}
              </Button>
            </DialogActions>
          </>
        ) : null}
      </SupplyDialog>

      {/* Offer create/edit dialog (also edits staged drafts of the
          create-provider flow, which write back without an API call) */}
      <SupplyDialog
        open={offerDraft !== null}
        title={
          pendingEdit
            ? copy('编辑待导入报价', 'Edit staged offer')
            : offerDraft?.id
              ? copy('编辑供应商报价', 'Edit provider offer')
              : copy('添加供应商报价', 'Add provider offer')
        }
        onOpenChange={open => {
          if (open || saving) return
          setOfferDraft(null)
          setPendingEditKey(null)
        }}>
        {offerDraft ? (
          <OfferForm
            draft={offerDraft}
            model={offerDialogModel}
            providers={pendingPseudoProvider ? [...providers, pendingPseudoProvider] : providers}
            copy={copy}
            error={dialogError}
            saving={saving}
            onChange={setOfferDraft}
            onCancel={() => {
              setOfferDraft(null)
              setPendingEditKey(null)
            }}
            onSubmit={event => {
              event.preventDefault()
              void submitOffer()
            }}
          />
        ) : null}
      </SupplyDialog>

      {/* Model create / employee pricing dialog */}
      <SupplyDialog
        open={modelDraft !== null}
        title={
          modelDraft?.id
            ? copy('编辑模型', 'Edit model')
            : copy('新建模型', 'New model')
        }
        onOpenChange={open => !open && !saving && setModelDraft(null)}>
        {modelDraft ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              void submitModel()
            }}>
            <DialogContent className="grid gap-4 sm:grid-cols-3">
              <DialogError error={dialogError} copy={copy} />
              <Text className="sm:col-span-3" size={200}>
                {copy(
                  '调用价格是对内统一结算价，修改不影响各供应商进货价。',
                  'Calling prices are the internal settlement rate; changing them does not affect provider procurement prices.'
                )}
              </Text>
              {modelDraft.id ? (
                <Field className="sm:col-span-3" label={copy('模型标识（只读）', 'Model slug (read-only)')}>
                  <Input readOnly value={modelDraft.slug} />
                </Field>
              ) : (
                <Field
                  className="sm:col-span-3"
                  label={copy('模型标识', 'Model slug')}
                  required
                  hint={copy(
                    '小写字母、数字、点和横线；创建后不可修改。',
                    'Lowercase letters, digits, dots and dashes; cannot be changed later.'
                  )}>
                  <Input
                    required
                    value={modelDraft.slug}
                    onChange={(_, data) =>
                      setModelDraft({ ...modelDraft, slug: data.value })
                    }
                  />
                </Field>
              )}
              <Field className="sm:col-span-3" label={copy('展示名', 'Display name')} required>
                <Input
                  required
                  value={modelDraft.display_name}
                  onChange={(_, data) =>
                    setModelDraft({ ...modelDraft, display_name: data.value })
                  }
                />
              </Field>
              <Field className="sm:col-span-3" label={copy('模态', 'Modalities')}>
                <ModalityCheckboxes
                  value={modelDraft.modalities ?? []}
                  copy={copy}
                  onChange={modalities => setModelDraft({ ...modelDraft, modalities })}
                />
              </Field>
              <Field label={copy('输入 USD/M', 'Input USD/M')} required>
                <Input
                  inputMode="decimal"
                  value={modelDraft.employee_input_price}
                  onChange={(_, data) =>
                    setModelDraft({ ...modelDraft, employee_input_price: data.value })
                  }
                />
              </Field>
              <Field label={copy('输出 USD/M', 'Output USD/M')} required>
                <Input
                  inputMode="decimal"
                  value={modelDraft.employee_output_price}
                  onChange={(_, data) =>
                    setModelDraft({ ...modelDraft, employee_output_price: data.value })
                  }
                />
              </Field>
              <Field label={copy('缓存 USD/M', 'Cached USD/M')} required>
                <Input
                  inputMode="decimal"
                  value={modelDraft.employee_cached_input_price}
                  onChange={(_, data) =>
                    setModelDraft({ ...modelDraft, employee_cached_input_price: data.value })
                  }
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
                {saving
                  ? copy('保存中…', 'Saving…')
                  : modelDraft.id
                    ? copy('保存', 'Save')
                    : copy('创建', 'Create')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>

      <Toast
        message={toast.message}
        visible={toast.visible}
        tone={toast.tone}
        onDismiss={() => setToast(previous => ({ ...previous, visible: false }))}
      />
      <ErrorDialog error={operationError} onClose={() => setOperationError(null)} />
    </>
  )
}

// ─── Tab1: providers table ────────────────────────────────────────────────

function ProvidersTable({
  providers,
  offerCounts,
  templates,
  loading,
  searching,
  canManage,
  copy,
  onEdit,
  onCredit,
  onLedger,
  onCatalog,
  onViewOffers,
  onToggle,
  onTest,
  onDuplicate,
  onRefreshBalance,
  onCreate,
  onDelete
}: {
  providers: Provider[]
  offerCounts: Map<string, number>
  templates: realSupply.SupplyProviderTemplate[]
  loading: boolean
  searching: boolean
  canManage: boolean
  copy: Copy
  onEdit: (provider: Provider) => void
  onCredit: (provider: Provider) => void
  onLedger: (provider: Provider) => void
  onCatalog: (provider: Provider) => void
  onViewOffers: (provider: Provider) => void
  onToggle: (provider: Provider, enabled: boolean) => void
  onTest: (provider: Provider) => void
  onDuplicate: (provider: Provider) => void
  onRefreshBalance: (provider: Provider) => void
  onCreate: () => void
  onDelete: (provider: Provider) => void
}) {
  return (
    <Table className="table-fixed">
      <TableHeader>
        <TableRow>
          <TableHeaderCell className="w-[22%]">{copy('名称', 'Name')}</TableHeaderCell>
          <TableHeaderCell className="w-[16%]">{copy('协议', 'Protocols')}</TableHeaderCell>
          <TableHeaderCell className="w-[16%]">
            {copy('余额（USD）', 'Balance (USD)')}
          </TableHeaderCell>
          <TableHeaderCell className="w-[14%]">{copy('状态', 'Status')}</TableHeaderCell>
          <TableHeaderCell className="w-[32%]">
            {copy('操作', 'Actions')}
          </TableHeaderCell>
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={5}>
            <Text>{copy('正在加载…', 'Loading…')}</Text>
          </EmptyRow>
        ) : providers.length === 0 ? (
          <EmptyRow columns={5}>
            {searching ? (
              <Text>{copy('没有匹配的供应商。', 'No providers match the filters.')}</Text>
            ) : (
              <>
                <Text>
                  {copy(
                    '还没有供应商。新建一个，或从既有供应商导入模型目录。',
                    'No providers yet. Create one, or import a model catalog from an existing provider.'
                  )}
                </Text>
                {canManage ? (
                  <Button appearance="primary" size="small" icon={<Plus />} onClick={onCreate}>
                    {copy('新建供应商', 'Add provider')}
                  </Button>
                ) : null}
              </>
            )}
          </EmptyRow>
        ) : (
          providers.map(provider => {
            const lowBalance = Number(provider.available_balance) < LOW_BALANCE_THRESHOLD
            const offerCount = offerCounts.get(provider.id) ?? 0
            // Mock-only reason code explaining why a disabled provider is out
            // of routing; surfaced as a tooltip on the status badge.
            const reason = !provider.enabled && provider.status_reason
              ? PROVIDER_STATUS_REASON[provider.status_reason]
              : undefined
            // Vendor tag next to the name: preset vendors get their template
            // icon and name; anything else reads as a custom provider.
            const vendorTemplate =
              provider.vendor && provider.vendor !== 'custom'
                ? templates.find(template => template.key === provider.vendor)
                : undefined
            const isPresetVendor = provider.vendor !== '' && provider.vendor !== 'custom'
            return (
              <TableRow key={provider.id} className={provider.enabled ? '' : 'opacity-60'}>
                <TableCell className="overflow-hidden">
                  <span className="flex items-center gap-2">
                    {isPresetVendor ? (
                      <VendorIcon
                        vendor={provider.vendor}
                        label={vendorTemplate?.name ?? provider.vendor}
                      />
                    ) : null}
                    <Text weight="semibold" className="truncate">
                      {provider.name}
                    </Text>
                  </span>
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap gap-1">
                    {providerFamilies(provider).map(family => (
                      <Badge key={family} appearance="tint" color="brand">
                        {PROTOCOL_FAMILY_LABEL[family]}
                      </Badge>
                    ))}
                  </div>
                </TableCell>
                <TableCell>
                  <div className="flex items-center gap-2">
                    <Tooltip
                      content={`$${formatPrice(provider.available_balance)}${
                        USE_SUPPLY_MOCK ? copy(' · 点击刷新', ' · Click to refresh') : ''
                      }`}>
                      {USE_SUPPLY_MOCK ? (
                        <button
                          type="button"
                          className="min-w-[72px] cursor-pointer rounded-ui-sm px-1 text-left font-mono text-sm tabular-nums hover:bg-ui-muted"
                          aria-label={copy('刷新余额', 'Refresh balance')}
                          onClick={() => onRefreshBalance(provider)}>
                          ${Number(provider.available_balance).toFixed(2)}
                        </button>
                      ) : (
                        <Text className="inline-block min-w-[72px] text-left font-mono tabular-nums">
                          ${Number(provider.available_balance).toFixed(2)}
                        </Text>
                      )}
                    </Tooltip>
                    {lowBalance ? (
                      <Tooltip
                        content={copy(
                          '余额低于警戒线，该家报价可能随时退出选路，充值后恢复。',
                          'Below the warning threshold; offers may drop out of routing any time and recover after top-up.'
                        )}>
                        <Badge appearance="tint" color="warning">
                          {copy('余额不足', 'Low balance')}
                        </Badge>
                      </Tooltip>
                    ) : null}
                  </div>
                </TableCell>
                <TableCell>
                  <div className="flex items-center gap-2">
                    <Switch
                      checked={provider.enabled}
                      disabled={!canManage}
                      aria-label={copy('启用供应商', 'Enable provider')}
                      onChange={(_, data) => onToggle(provider, data.checked)}
                    />
                    {reason ? (
                      <Tooltip
                        content={`${copy(reason.zh, reason.en)} · ${new Date(provider.updated_at).toLocaleString()}`}>
                        <Badge appearance="tint" color="danger">
                          {copy('已停用', 'Disabled')}
                        </Badge>
                      </Tooltip>
                    ) : null}
                  </div>
                </TableCell>
                <TableCell>
                  <div className="flex items-center gap-3 whitespace-nowrap">
                    <Button
                      variant="link"
                      size="small"
                      className="h-auto px-0 hover:no-underline hover:opacity-80"
                      onClick={() => onViewOffers(provider)}>
                      {copy(`报价 (${offerCount})`, `Suppliers (${offerCount})`)}
                    </Button>
                    <Button
                      variant="link"
                      size="small"
                      className="h-auto px-0 hover:no-underline hover:opacity-80"
                      disabled={!canManage}
                      onClick={() => onEdit(provider)}>
                      {copy('编辑', 'Edit')}
                    </Button>
                    <Button
                      variant="link"
                      size="small"
                      className="h-auto px-0 hover:no-underline hover:opacity-80"
                      disabled={!canManage}
                      onClick={() => onCatalog(provider)}>
                      {copy('导入模型', 'Import models')}
                    </Button>
                    <Menu>
                      <MenuTrigger asChild>
                        <Button
                          variant="link"
                          size="small"
                          className="h-auto px-0 hover:no-underline hover:opacity-80"
                          aria-label={copy('更多操作', 'More actions')}>
                          {copy('更多', 'More')}
                        </Button>
                      </MenuTrigger>
                      <MenuPopover>
                        <MenuList>
                          {USE_SUPPLY_MOCK ? (
                            <MenuItem icon={<Gauge />} onSelect={() => onTest(provider)}>
                              {copy('测试', 'Test')}
                            </MenuItem>
                          ) : null}
                          {USE_SUPPLY_MOCK && canManage ? (
                            <MenuItem icon={<CopyPlus />} onSelect={() => onDuplicate(provider)}>
                              {copy('复制', 'Duplicate')}
                            </MenuItem>
                          ) : null}
                          <MenuItem
                            icon={<Wallet />}
                            disabled={!canManage}
                            onSelect={() => onCredit(provider)}>
                            {copy('充值', 'Top up')}
                          </MenuItem>
                          <MenuItem icon={<History />} onSelect={() => onLedger(provider)}>
                            {copy('流水', 'Ledger')}
                          </MenuItem>
                          {offerCount > 0 ? (
                            <MenuItem
                              icon={<Download />}
                              disabled={!canManage}
                              onSelect={() => onCatalog(provider)}>
                              {copy('导入模型', 'Import models')}
                            </MenuItem>
                          ) : null}
                          <MenuItem
                            icon={<Trash2 />}
                            disabled={!canManage}
                            onSelect={() => onDelete(provider)}>
                            {copy('删除', 'Delete')}
                          </MenuItem>
                        </MenuList>
                      </MenuPopover>
                    </Menu>
                  </div>
                </TableCell>
              </TableRow>
            )
          })
        )}
      </TableBody>
    </Table>
  )
}

// ─── Tab2: models & offers master-detail table ────────────────────────────

function WeightEditor({
  value,
  disabled,
  copy,
  onSave
}: {
  value: number
  disabled: boolean
  copy: Copy
  onSave: (weight: number) => Promise<void>
}) {
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(String(value))
  const [busy, setBusy] = useState(false)
  const [invalid, setInvalid] = useState(false)
  if (!editing)
    return (
      <Tooltip
        content={copy(
          '点击直接编辑权重；0 等同于停用，但报价仍保留在列表里',
          'Click to edit the weight inline; 0 works like disabling but keeps the offer listed'
        )}
        relationship="label">
        <button
          type="button"
          disabled={disabled}
          className="cursor-text rounded-ui-sm px-1 font-mono text-sm underline decoration-dotted underline-offset-4 hover:bg-ui-muted disabled:cursor-not-allowed"
          onClick={() => {
            setDraft(String(value))
            setInvalid(false)
            setEditing(true)
          }}>
          {value}
        </button>
      </Tooltip>
    )
  const commit = async () => {
    const next = Number(draft)
    // Invalid input stays in edit mode with a red border and a hint instead
    // of being silently dropped.
    if (!Number.isSafeInteger(next) || next < 0 || draft.trim() === '') {
      setInvalid(true)
      return
    }
    if (next === value) {
      setEditing(false)
      return
    }
    setBusy(true)
    await onSave(next)
    setBusy(false)
    setEditing(false)
  }
  return (
    <span className="inline-flex flex-col gap-0.5">
      <Input
        autoFocus
        type="number"
        min="0"
        disabled={busy}
        value={draft}
        style={{
          width: 72,
          borderColor: invalid ? 'var(--ui-destructive, #d13438)' : undefined
        }}
        onChange={(_, data) => {
          setDraft(data.value)
          setInvalid(false)
        }}
        onBlur={() => void commit()}
        onKeyDown={event => {
          if (event.key === 'Enter') void commit()
          if (event.key === 'Escape') setEditing(false)
        }}
      />
      {invalid ? (
        <Text size={200} className="text-ui-destructive" role="alert">
          {copy('需为非负整数', 'Non-negative integer required')}
        </Text>
      ) : null}
    </span>
  )
}

function ModelsTable({
  models,
  providers,
  loading,
  searching,
  filteredProviderId,
  canManage,
  copy,
  expanded,
  highlighted,
  onToggleExpand,
  onEditModel,
  onDeleteModel,
  onAddOffer,
  onEditOffer,
  onDeleteOffer,
  onToggleOffer,
  onSaveWeight,
  onImport,
  onCreateProvider
}: {
  models: Model[]
  providers: Provider[]
  loading: boolean
  searching: boolean
  filteredProviderId: string | null
  canManage: boolean
  copy: Copy
  expanded: Set<string>
  highlighted: Set<string>
  onToggleExpand: (modelId: string) => void
  onEditModel: (model: Model) => void
  onDeleteModel: (model: Model) => void
  onAddOffer: (model: Model) => void
  onEditOffer: (offer: Offer) => void
  onDeleteOffer: (model: Model, offer: Offer) => void
  onToggleOffer: (modelId: string, offer: Offer, enabled: boolean) => Promise<void>
  onSaveWeight: (modelId: string, offer: Offer, weight: number) => Promise<void>
  onImport: () => void
  onCreateProvider: () => void
}) {
  const enabledProviders = providers.filter(provider => provider.enabled)
  const filteredProvider = filteredProviderId
    ? providers.find(provider => provider.id === filteredProviderId)
    : undefined
  return (
    <Table className="table-fixed">
      <TableHeader>
        <TableRow>
          <TableHeaderCell className="w-[34%]">{copy('模型', 'Model')}</TableHeaderCell>
          <TableHeaderCell className="w-[30%]">
            {copy('调用价格（$/M）', 'Calling price ($/M)')}
            <Text size={100} className="text-ui-muted-foreground" block>
              {copy('对内统一结算价', 'Internal settlement rate')}
            </Text>
          </TableHeaderCell>
          <TableHeaderCell className="w-[12%]">{copy('供货数', 'Supply')}</TableHeaderCell>
          <TableHeaderCell className="w-[24%]">{copy('操作', 'Actions')}</TableHeaderCell>
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={4}>
            <Text>{copy('正在加载…', 'Loading…')}</Text>
          </EmptyRow>
        ) : models.length === 0 ? (
          <EmptyRow columns={4}>
            {searching ? (
              <Text>{copy('没有匹配的模型。', 'No models match the search.')}</Text>
            ) : providers.length === 0 ? (
              <>
                <Text>
                  {copy(
                    '还没有供应商。先创建一个供应商，再导入它的模型。',
                    'No providers yet. Create a provider first, then import its models.'
                  )}
                </Text>
                {canManage ? (
                  <Button appearance="primary" size="small" icon={<Plus />} onClick={onCreateProvider}>
                    {copy('创建供应商', 'Create provider')}
                  </Button>
                ) : null}
              </>
            ) : (
              <>
                <Text>
                  {filteredProvider
                    ? copy(
                        `「${filteredProvider.name}」还没有模型报价。导入它的模型目录即可上架。`,
                        `"${filteredProvider.name}" has no offers yet. Import its catalog to go live.`
                      )
                    : copy(
                        '还没有模型报价。从某个供应商导入模型目录即可上架。',
                        'No supply models yet. Import a provider catalog to go live.'
                      )}
                </Text>
                {canManage ? (
                  <Button appearance="primary" size="small" icon={<Download />} onClick={onImport}>
                    {copy('导入模型', 'Import models')}
                  </Button>
                ) : null}
              </>
            )}
          </EmptyRow>
        ) : (
          models.map(model => {
            const supplyCount = model.offers.filter(offer => offer.enabled).length
            const isOpen = expanded.has(model.id)
            const dimmed = supplyCount === 0
            return [
              <TableRow
                key={model.id}
                className={
                  (highlighted.has(model.id) ? 'bg-ui-primary/10 ' : '') +
                  (dimmed ? 'opacity-60 ' : '') +
                  'cursor-pointer'
                }
                onClick={() => onToggleExpand(model.id)}>
                <TableCell>
                  <div className="flex items-center gap-2">
                    <Button
                      appearance="subtle"
                      size="small"
                      className="h-6 w-6 px-0"
                      aria-label={isOpen ? copy('收起', 'Collapse') : copy('展开', 'Expand')}
                      icon={isOpen ? <ChevronDown /> : <ChevronRight />}
                      onClick={event => {
                        event.stopPropagation()
                        onToggleExpand(model.id)
                      }}
                    />
                    <div>
                      <Text weight="semibold" block>
                        {model.display_name}
                      </Text>
                      <Text size={200} className="font-mono text-ui-muted-foreground">
                        {model.slug}
                      </Text>
                    </div>
                  </div>
                </TableCell>
                <TableCell>
                  <Text size={200} className="font-mono whitespace-nowrap">
                    {copy('入', 'in')} ${formatPrice(model.employee_input_price)} /{' '}
                    {copy('出', 'out')} ${formatPrice(model.employee_output_price)} /{' '}
                    {copy('缓存', 'cache')} ${formatPrice(model.employee_cached_input_price)}
                  </Text>
                </TableCell>
                <TableCell>
                  {supplyCount > 0 ? (
                    <Badge appearance="tint" color="informative">
                      {copy(`${supplyCount} 家供货`, `${supplyCount} suppliers`)}
                    </Badge>
                  ) : (
                    <Badge appearance="tint" color="subtle">
                      {copy('无供货', 'No supply')}
                    </Badge>
                  )}
                </TableCell>
                <TableCell>
                  <div className="flex gap-3">
                    <Button
                      variant="link"
                      size="small"
                      className="h-auto px-0 hover:no-underline hover:opacity-80"
                      disabled={!canManage}
                      onClick={event => {
                        event.stopPropagation()
                        onEditModel(model)
                      }}>
                      {copy('编辑', 'Edit')}
                    </Button>
                    <Button
                      variant="link"
                      size="small"
                      className="h-auto px-0 hover:no-underline hover:opacity-80"
                      aria-label={copy('删除模型', 'Delete model')}
                      disabled={!canManage}
                      onClick={event => {
                        event.stopPropagation()
                        onDeleteModel(model)
                      }}>
                      {copy('删除', 'Delete')}
                    </Button>
                  </div>
                </TableCell>
              </TableRow>,
              isOpen ? (
                <TableRow key={`${model.id}-offers`} appearance="none" className="bg-ui-muted/30 hover:bg-ui-muted/30">
                  <TableCell colSpan={4}>
                    <div className="flex flex-col gap-1 px-2 py-1">
                      <div className="grid grid-cols-[14fr_20fr_24fr_13fr_8fr_8fr_13fr] items-center gap-3 px-1 py-1 text-xs text-ui-muted-foreground">
                        <span>{copy('供应商', 'Provider')}</span>
                        <span>{copy('上游模型名', 'Upstream model')}</span>
                        <span>{copy('采购价 入/出/缓存（$/M）', 'Procurement in/out/cache ($/M)')}</span>
                        <span>{copy('窗口 入/出', 'Window in/out')}</span>
                        <span>{copy('权重', 'Weight')}</span>
                        <span>{copy('状态', 'Status')}</span>
                        <span>{copy('操作', 'Actions')}</span>
                      </div>
                      {model.offers.length === 0 ? (
                        <Text size={200} className="px-1 py-1 text-ui-muted-foreground">
                          {copy('暂无报价。', 'No offers yet.')}
                        </Text>
                      ) : (
                        model.offers.map(offer => (
                          <div
                            key={offer.id}
                            className={`grid grid-cols-[14fr_20fr_24fr_13fr_8fr_8fr_13fr] items-center gap-3 rounded-ui-md px-1 py-1 text-left hover:bg-ui-muted/60${offer.enabled ? '' : ' opacity-60'}`}>
                            <Text size={200} className="min-w-0 truncate">
                              {offer.provider_name}
                            </Text>
                            <Text size={200} className="min-w-0 truncate font-mono">
                              {offer.upstream_model}
                            </Text>
                            <Text size={200} className="min-w-0 truncate font-mono">
                              ${formatPrice(offer.input_price)} / ${formatPrice(offer.output_price)}{' '}
                              / ${formatPrice(offer.cached_input_price)}
                            </Text>
                            <Text size={200} className="min-w-0 font-mono whitespace-nowrap">
                              {formatTokenLimit(offer.max_input_tokens)}/
                              {formatTokenLimit(offer.max_output_tokens)}
                            </Text>
                            <div className="min-w-0">
                              <WeightEditor
                                key={`${offer.id}:${offer.weight}`}
                                value={offer.weight}
                                disabled={!canManage}
                                copy={copy}
                                onSave={weight => onSaveWeight(model.id, offer, weight)}
                              />
                            </div>
                            <div className="min-w-0">
                              <Switch
                                checked={offer.enabled}
                                disabled={!canManage}
                                aria-label={copy('启用报价', 'Enable offer')}
                                onChange={(_, data) =>
                                  void onToggleOffer(model.id, offer, data.checked)
                                }
                              />
                            </div>
                            <div className="flex min-w-0 items-center gap-3 whitespace-nowrap">
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                disabled={!canManage}
                                onClick={() => onEditOffer(offer)}>
                                {copy('编辑', 'Edit')}
                              </Button>
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                aria-label={copy('删除报价', 'Delete offer')}
                                disabled={!canManage}
                                onClick={() => onDeleteOffer(model, offer)}>
                                {copy('删除', 'Delete')}
                              </Button>
                            </div>
                          </div>
                        ))
                      )}
                      <div className="px-1 pt-1">
                        {!canManage || enabledProviders.length === 0 ? (
                          <Tooltip
                            content={copy(
                              '先创建并启用一个供应商。',
                              'Create and enable a provider first.'
                            )}>
                            <span>
                              <Button
                                appearance="subtle"
                                size="small"
                                icon={<Plus />}
                                disabled
                                onClick={() => onAddOffer(model)}>
                                {copy('添加供应商报价', 'Add provider offer')}
                              </Button>
                            </span>
                          </Tooltip>
                        ) : (
                          <Button
                            appearance="subtle"
                            size="small"
                            icon={<Plus />}
                            onClick={() => onAddOffer(model)}>
                            {copy('添加供应商报价', 'Add provider offer')}
                          </Button>
                        )}
                      </div>
                    </div>
                  </TableCell>
                </TableRow>
              ) : null
            ]
          })
        )}
      </TableBody>
    </Table>
  )
}

// ─── Ledger drawer (Tab1 row action) ──────────────────────────────────────

function LedgerDrawer({
  providerId,
  providers,
  copy,
  onClose
}: {
  providerId: string | null
  providers: Provider[]
  copy: Copy
  onClose: () => void
}) {
  const provider = providerId ? providers.find(item => item.id === providerId) : undefined
  const [entries, setEntries] = useState<LedgerEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [limit, setLimit] = useState(LEDGER_PAGE_SIZE)

  useEffect(() => {
    if (!providerId) return
    let active = true
    setEntries([])
    setLimit(LEDGER_PAGE_SIZE)
    setError(null)
    setLoading(true)
    supply
      .workspaceSupplyLedger({ provider_id: providerId })
      .then(result => active && setEntries(result.items))
      .catch(cause => active && setError(requestError(cause, copy)))
      .finally(() => active && setLoading(false))
    return () => {
      active = false
    }
  }, [providerId])

  const monthAgo = Date.now() - 30 * 24 * 3_600_000
  const credited30 = entries
    .filter(entry => entry.kind === 'credit' && Date.parse(entry.created_at) >= monthAgo)
    .reduce((sum, entry) => sum + Number(entry.amount), 0)
  const settled30 = entries
    .filter(entry => entry.kind === 'settle' && Date.parse(entry.created_at) >= monthAgo)
    .reduce((sum, entry) => sum + Number(entry.settled_cost || 0), 0)
  const visible = entries.slice(0, limit)

  return (
    <OverlayDrawer
      position="end"
      size="large"
      open={providerId !== null}
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}>
      <DrawerHeader>
        <DrawerHeaderTitle>
          {provider ? `${copy('余额流水', 'Balance ledger')} · ${provider.name}` : ''}
        </DrawerHeaderTitle>
        {provider ? (
          <Text size={200} className="text-ui-muted-foreground">
            {copy(
              `当前余额 $${formatPrice(provider.available_balance)} · 近 30 天充值 $${credited30.toFixed(2)} · 消耗 $${settled30.toFixed(2)}`,
              `Balance $${formatPrice(provider.available_balance)} · 30d credited $${credited30.toFixed(2)} · 30d spent $${settled30.toFixed(2)}`
            )}
          </Text>
        ) : null}
      </DrawerHeader>
      <DrawerBody>
        {error ? <ErrorDialog error={error} onClose={() => setError(null)} /> : null}
        <Table className="table-fixed">
          <TableHeader>
            <TableRow>
              <TableHeaderCell className="w-[24%]">{copy('时间', 'Time')}</TableHeaderCell>
              <TableHeaderCell className="w-[16%]">{copy('类型', 'Type')}</TableHeaderCell>
              <TableHeaderCell className="w-[20%]">{copy('金额', 'Amount')}</TableHeaderCell>
              <TableHeaderCell className="w-[20%]">
                {copy('结算实际费', 'Settled cost')}
              </TableHeaderCell>
              <TableHeaderCell className="w-[20%]">
                {copy('结算后余额', 'Balance after')}
              </TableHeaderCell>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading ? (
              <EmptyRow columns={5}>
                <Text>{copy('正在加载…', 'Loading…')}</Text>
              </EmptyRow>
            ) : visible.length === 0 ? (
              <EmptyRow columns={5}>
                <Text>{copy('暂无余额流水。', 'No balance entries.')}</Text>
              </EmptyRow>
            ) : (
              visible.map(entry => (
                <TableRow key={entry.id}>
                  <TableCell className="whitespace-nowrap">
                    {new Date(entry.created_at).toLocaleString()}
                  </TableCell>
                  <TableCell>
                    <LedgerKindBadge kind={entry.kind} copy={copy} />
                  </TableCell>
                  <TableCell>
                    {/* Settle rows move no balance themselves; show the actual
                        settled cost as the delta so reconciliation reads right. */}
                    <LedgerAmount
                      amount={
                        entry.kind === 'settle' && entry.settled_cost
                          ? `-${entry.settled_cost}`
                          : entry.amount
                      }
                    />
                  </TableCell>
                  <TableCell className="font-mono">
                    {entry.settled_cost ? formatPrice(entry.settled_cost) : '—'}
                  </TableCell>
                  <TableCell className="font-mono">
                    {formatPrice(entry.balance_after)}
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
        {entries.length > limit ? (
          <div className="flex justify-center py-3">
            <Button appearance="secondary" size="small" onClick={() => setLimit(limit + LEDGER_PAGE_SIZE)}>
              {copy(`加载更多（剩余 ${entries.length - limit} 条）`, `Load more (${entries.length - limit} left)`)}
            </Button>
          </div>
        ) : null}
      </DrawerBody>
    </OverlayDrawer>
  )
}

// ─── Connectivity-test drawer (mock only) ─────────────────────────────────

type OfferTestState =
  | { status: 'idle' }
  | { status: 'testing' }
  | { status: 'ok'; latency_ms: number }
  | { status: 'fail'; error: string; error_detail?: string }

// Bilingual labels for the deterministic mock failure codes; unknown codes
// fall through to the raw string so new mock cases stay visible.
const OFFER_TEST_ERROR_LABEL: Record<string, [string, string]> = {
  provider_disabled: ['供应商已停用', 'Provider disabled'],
  zero_balance: ['余额为 0', 'Zero balance'],
  model_not_found: ['上游模型不存在', 'Upstream model not found']
}

function ProviderTestDrawer({
  provider,
  models,
  copy,
  onClose,
  onRemoveOffer,
  onSummary
}: {
  provider: Provider | null
  models: Model[]
  copy: Copy
  onClose: () => void
  onRemoveOffer: (model: Model, offer: Offer) => void
  onSummary: (ok: number, fail: number) => void
}) {
  const rows = useMemo(() => {
    if (!provider) return []
    const list: { model: Model; offer: Offer }[] = []
    for (const model of models) {
      for (const offer of model.offers) {
        if (offer.provider_id === provider.id) list.push({ model, offer })
      }
    }
    return list
  }, [provider, models])
  const [states, setStates] = useState<Record<string, OfferTestState>>({})
  const [expandedErrors, setExpandedErrors] = useState<Set<string>>(new Set())
  const [running, setRunning] = useState(false)
  const generation = useRef(0)

  // Reopening (or switching provider) resets every row back to idle.
  useEffect(() => {
    generation.current += 1
    setStates({})
    setExpandedErrors(new Set())
    setRunning(false)
  }, [provider?.id])

  const runOne = async (offer: Offer) => {
    const gen = generation.current
    setStates(current => ({ ...current, [offer.id]: { status: 'testing' } }))
    const result = await mockSupply.workspaceSupplyTestOffer({ offer_id: offer.id })
    if (generation.current === gen) {
      setStates(current => ({
        ...current,
        [offer.id]: result.ok
          ? { status: 'ok', latency_ms: result.latency_ms ?? 0 }
          : {
              status: 'fail',
              error: result.error ?? 'unknown',
              error_detail: result.error_detail
            }
      }))
    }
    return result
  }

  // Run every offer sequentially so the progress counter advances visibly.
  const runAll = async () => {
    const gen = generation.current
    setRunning(true)
    let ok = 0
    let fail = 0
    for (const { offer } of rows) {
      const result = await runOne(offer)
      if (generation.current !== gen) return
      if (result.ok) ok += 1
      else fail += 1
    }
    setRunning(false)
    onSummary(ok, fail)
  }

  const errorLabel = (code: string) => {
    const label = OFFER_TEST_ERROR_LABEL[code]
    return label ? copy(label[0], label[1]) : code
  }

  const tested = rows.filter(({ offer }) => {
    const state = states[offer.id]
    return state?.status === 'ok' || state?.status === 'fail'
  }).length

  return (
    <OverlayDrawer
      position="end"
      size="large"
      open={provider !== null}
      onOpenChange={(_, data) => {
        if (!data.open) onClose()
      }}>
      <DrawerHeader>
        <DrawerHeaderTitle>
          {provider ? `${copy('连通性测试', 'Connectivity test')} · ${provider.name}` : ''}
        </DrawerHeaderTitle>
        {provider ? (
          <Text size={200} className="text-ui-muted-foreground">
            {copy(
              `共 ${rows.length} 条报价，已测 ${tested} 条。测试只探测上游连通性，不产生费用。`,
              `${rows.length} offers, ${tested} tested. Tests only probe upstream connectivity and are free of charge.`
            )}
          </Text>
        ) : null}
      </DrawerHeader>
      <DrawerBody>
        <Table className="table-fixed">
          <TableHeader>
            <TableRow>
              <TableHeaderCell className="w-[26%]">{copy('模型展示名', 'Model display name')}</TableHeaderCell>
              <TableHeaderCell className="w-[30%]">{copy('上游模型名', 'Upstream model')}</TableHeaderCell>
              <TableHeaderCell className="w-[26%]">{copy('状态', 'Status')}</TableHeaderCell>
              <TableHeaderCell className="w-[18%]">{copy('操作', 'Actions')}</TableHeaderCell>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.length === 0 ? (
              <EmptyRow columns={4}>
                <Text>
                  {copy(
                    '该供应商还没有任何报价，先导入模型。',
                    'This provider has no offers yet; import models first.'
                  )}
                </Text>
              </EmptyRow>
            ) : (
              rows.map(({ model, offer }) => {
                const state = states[offer.id]
                const failed = state?.status === 'fail'
                const expanded = expandedErrors.has(offer.id)
                return (
                  <TableRow key={offer.id}>
                    <TableCell>
                      <Text weight="semibold">{model.slug}</Text>
                    </TableCell>
                    <TableCell className="font-mono">{offer.upstream_model}</TableCell>
                    <TableCell>
                      {state?.status === 'testing' ? (
                        <span className="flex items-center gap-2">
                          <Spinner size="tiny" />
                          <Text size={200}>{copy('测试中…', 'Testing…')}</Text>
                        </span>
                      ) : state?.status === 'ok' ? (
                        <Badge color="success" appearance="tint">
                          {copy(`成功 · ${state.latency_ms} ms`, `OK · ${state.latency_ms} ms`)}
                        </Badge>
                      ) : failed ? (
                        <div className="flex flex-col items-start gap-1">
                          <Badge color="danger" appearance="tint">
                            {errorLabel(state.error)}
                          </Badge>
                          {expanded && state.error_detail ? (
                            <Text size={200} className="whitespace-pre-wrap text-ui-muted-foreground">
                              {state.error_detail}
                            </Text>
                          ) : null}
                        </div>
                      ) : (
                        <Text size={200} className="text-ui-muted-foreground">
                          {copy('未测试', 'Not tested')}
                        </Text>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex items-center gap-3 whitespace-nowrap">
                        <Button
                          variant="link"
                          size="small"
                          className="h-auto px-0 hover:no-underline hover:opacity-80"
                          disabled={running || state?.status === 'testing'}
                          onClick={() => void runOne(offer)}>
                          {copy('测试', 'Test')}
                        </Button>
                        {failed ? (
                          <>
                            {state.error_detail ? (
                              <Button
                                variant="link"
                                size="small"
                                className="h-auto px-0 hover:no-underline hover:opacity-80"
                                onClick={() =>
                                  setExpandedErrors(current => {
                                    const next = new Set(current)
                                    if (next.has(offer.id)) next.delete(offer.id)
                                    else next.add(offer.id)
                                    return next
                                  })
                                }>
                                {expanded ? copy('收起', 'Collapse') : copy('详情', 'Details')}
                              </Button>
                            ) : null}
                            <Button
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => onRemoveOffer(model, offer)}>
                              {copy('移除该报价', 'Remove offer')}
                            </Button>
                          </>
                        ) : null}
                      </div>
                    </TableCell>
                  </TableRow>
                )
              })
            )}
          </TableBody>
        </Table>
      </DrawerBody>
      <DrawerFooter>
        <Button
          appearance="primary"
          disabled={running || rows.length === 0}
          onClick={() => void runAll()}>
          {running
            ? copy(`测试中… ${tested}/${rows.length}`, `Testing… ${tested}/${rows.length}`)
            : copy('全部测试', 'Test all')}
        </Button>
      </DrawerFooter>
    </OverlayDrawer>
  )
}

// ─── Full-page ledger (legacy /workspace/provider-ledger route) ───────────

function LedgerTable({
  entries,
  providers,
  loading,
  copy
}: {
  entries: LedgerEntry[]
  providers: Map<string, Provider>
  loading: boolean
  copy: Copy
}) {
  return (
    <Table className="table-fixed">
      <TableHeader>
        <TableRow>
          <TableHeaderCell className="w-[20%]">{copy('时间', 'Time')}</TableHeaderCell>
          <TableHeaderCell className="w-[22%]">{copy('供应商', 'Provider')}</TableHeaderCell>
          <TableHeaderCell className="w-[14%]">{copy('类型', 'Type')}</TableHeaderCell>
          <TableHeaderCell className="w-[16%]">{copy('变动', 'Delta')}</TableHeaderCell>
          <TableHeaderCell className="w-[14%]">{copy('结算实际费', 'Settled cost')}</TableHeaderCell>
          <TableHeaderCell className="w-[14%]">{copy('余额', 'Balance')}</TableHeaderCell>
        </TableRow>
      </TableHeader>
      <TableBody>
        {loading ? (
          <EmptyRow columns={6}>
            <Text>{copy('正在加载…', 'Loading…')}</Text>
          </EmptyRow>
        ) : entries.length === 0 ? (
          <EmptyRow columns={6}>
            <Text>{copy('暂无余额流水。', 'No balance entries.')}</Text>
          </EmptyRow>
        ) : (
          entries.map(entry => (
            <TableRow key={`${entry.provider_id}:${entry.id}`}>
              <TableCell className="whitespace-nowrap">
                {new Date(entry.created_at).toLocaleString()}
              </TableCell>
              <TableCell>{providers.get(entry.provider_id)?.name ?? entry.provider_id}</TableCell>
              <TableCell>
                <LedgerKindBadge kind={entry.kind} copy={copy} />
              </TableCell>
              <TableCell>
                <LedgerAmount
                  amount={
                    entry.kind === 'settle' && entry.settled_cost
                      ? `-${entry.settled_cost}`
                      : entry.amount
                  }
                />
              </TableCell>
              <TableCell className="font-mono">
                {entry.settled_cost ? formatPrice(entry.settled_cost) : '—'}
              </TableCell>
              <TableCell className="font-mono">
                {formatPrice(entry.balance_after)}
              </TableCell>
            </TableRow>
          ))
        )}
      </TableBody>
    </Table>
  )
}

// ─── Catalog import three-step wizard ─────────────────────────────────────

type CatalogDraft = realSupply.ProviderCatalogImportModel & {
  // Input modalities of the logical model; sent only when the binding
  // creates a new model, and stripped from the offer import payload.
  modalities: string[]
}

function sanitizeSlug(value: string): string {
  const slug = value.toLowerCase().replace(/[^a-z0-9.-]+/g, '-')
  return slug || 'model'
}

function catalogDraftValid(draft: CatalogDraft | undefined): boolean {
  // Empty price fields are allowed here: the catalog sometimes omits prices
  // (e.g. embedding models), and import falls back to 0 for blanks.
  return Boolean(
    draft &&
      draft.model_id &&
      [draft.input_price, draft.output_price, draft.cached_input_price].every(
        value => value === '' || isNonNegativeDecimal(value)
      ) &&
      Number.isSafeInteger(draft.max_input_tokens) &&
      draft.max_input_tokens > 0 &&
      Number.isSafeInteger(draft.max_output_tokens) &&
      draft.max_output_tokens > 0 &&
      Number.isSafeInteger(draft.weight) &&
      draft.weight >= 0 &&
      // New logical models must declare at least one modality so the global
      // catalog filters can match them; existing bindings keep their own.
      (!draft.model_id.startsWith('new:') || draft.modalities.length > 0)
  )
}

function CatalogImportWizard({
  open,
  providers,
  initialProviderId,
  logicalModels,
  copy,
  onClose,
  onImported
}: {
  open: boolean
  providers: Provider[]
  initialProviderId?: string
  logicalModels: Model[]
  copy: Copy
  onClose: () => void
  onImported: (modelIds: string[], providerId: string) => void
}) {
  const [step, setStep] = useState(1)
  const [providerId, setProviderId] = useState<string | null>(null)
  const [catalog, setCatalog] = useState<realSupply.ProviderCatalogModel[]>([])
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [drafts, setDrafts] = useState<Record<string, CatalogDraft>>({})
  const [search, setSearch] = useState('')
  const [batchWeight, setBatchWeight] = useState('100')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Failed catalog fetches and import submissions open the shared centered
  // error dialog; validation guidance stays inline via error.
  const [opError, setOpError] = useState<string | null>(null)
  // Step-1 source: probe the upstream catalog over the provider API, or let
  // the operator type upstream model names by hand.
  const [sourceMode, setSourceMode] = useState<'fetch' | 'manual'>('fetch')
  const [manualText, setManualText] = useState('')

  const provider = providerId ? (providers.find(item => item.id === providerId) ?? null) : null

  // Opening the wizard resets everything and preselects the provider when the
  // entry point already knows it (provider row action, filtered models page).
  useEffect(() => {
    if (!open) return
    setStep(1)
    setCatalog([])
    setSelected(new Set())
    setDrafts({})
    setSearch('')
    setSourceMode('fetch')
    setManualText('')
    setError(null)
    setOpError(null)
    setProviderId(
      initialProviderId ?? (providers.length === 1 ? (providers[0]?.id ?? null) : null)
    )
    // Runs only on the open transition; providers/initialProviderId are stable by then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  useEffect(() => {
    if (!open || !providerId) return
    let active = true
    setStep(1)
    setCatalog([])
    setSelected(new Set())
    setDrafts({})
    setError(null)
    setOpError(null)
    // Manual mode skips the upstream probe entirely; the operator types the
    // model list by hand.
    if (sourceMode === 'manual') {
      setLoading(false)
      return
    }
    setLoading(true)
    supply
      .workspaceSupplyProviderCatalog(providerId)
      .then(result => {
        if (!active) return
        setCatalog(result.models)
        setDrafts(
          Object.fromEntries(
            result.models.map(model => {
              const sameSlug = logicalModels.find(item => item.slug === model.id)
              return [
                model.id,
                {
                  model_id: sameSlug ? sameSlug.id : `new:${sanitizeSlug(model.id)}`,
                  upstream_model: model.id,
                  // Blank prices stay blank (import falls back to 0) and remain
                  // editable on this wizard; protocols are derived server-side
                  // from the provider's configured Base URLs.
                  input_price: model.input_price ?? '',
                  output_price: model.output_price ?? '',
                  cached_input_price: model.cached_input_price ?? '',
                  max_input_tokens: model.context_window ?? DEFAULT_MAX_INPUT_TOKENS,
                  max_output_tokens: model.context_window
                    ? Math.min(16384, model.context_window)
                    : DEFAULT_MAX_OUTPUT_TOKENS,
                  weight: 100,
                  enabled: true,
                  // The upstream catalog does not declare modalities; default
                  // to text and let the operator adjust before importing.
                  modalities: ['text']
                }
              ]
            })
          )
        )
      })
      .catch(cause => active && setOpError(requestError(cause, copy)))
      .finally(() => active && setLoading(false))
    return () => {
      active = false
    }
    // Drafts initialize from the models snapshot at fetch time; later edits must not reset them.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, providerId, sourceMode])

  const boundUpstream = useMemo(() => {
    if (!provider) return new Set<string>()
    return new Set(
      logicalModels.flatMap(model =>
        model.offers
          .filter(offer => offer.provider_id === provider.id)
          .map(offer => offer.upstream_model)
      )
    )
  }, [provider, logicalModels])

  const keyword = search.trim().toLowerCase()
  const visibleCatalog = keyword
    ? catalog.filter(
        model =>
          model.id.toLowerCase().includes(keyword) || model.name.toLowerCase().includes(keyword)
      )
    : catalog
  // Select-all applies to the visible (search-filtered) rows only, so a
  // filtered view never silently selects hidden models. Models without a
  // protocol declaration stay importable: their drafts carry the default
  // OpenAI protocol.
  const selectableIds = visibleCatalog
    .filter(model => !boundUpstream.has(model.id))
    .map(model => model.id)
  const selectedModels = catalog.filter(model => selected.has(model.id))
  const invalidCount = selectedModels.filter(model => !catalogDraftValid(drafts[model.id])).length

  const update = <K extends keyof CatalogDraft>(id: string, key: K, value: CatalogDraft[K]) =>
    setDrafts(previous => ({ ...previous, [id]: { ...previous[id], [key]: value } }))

  function toggleAll(checked: boolean) {
    setSelected(checked ? new Set(selectableIds) : new Set())
  }

  function applyBatchWeight() {
    const weight = Number(batchWeight)
    if (!Number.isSafeInteger(weight) || weight < 0) return
    setDrafts(previous => {
      const next = { ...previous }
      selectedModels.forEach(model => {
        next[model.id] = { ...next[model.id], weight }
      })
      return next
    })
  }

  // Manual entry: each non-empty line becomes one catalog row. Prices stay
  // blank (import floors them to 0) and protocols derive server-side from the
  // provider's Base URLs, exactly like a fetched model without declarations.
  function addManualModels() {
    const names = [...new Set(manualText.split('\n').map(line => line.trim()).filter(Boolean))]
    const fresh = names.filter(name => !catalog.some(model => model.id === name))
    if (fresh.length === 0) return
    setCatalog(previous => [
      ...previous,
      ...fresh.map(name => ({ id: name, name: '', protocols: [] }))
    ])
    setDrafts(previous => {
      const next = { ...previous }
      for (const name of fresh) {
        const sameSlug = logicalModels.find(item => item.slug === name)
        next[name] = {
          model_id: sameSlug ? sameSlug.id : `new:${sanitizeSlug(name)}`,
          upstream_model: name,
          input_price: '',
          output_price: '',
          cached_input_price: '',
          max_input_tokens: DEFAULT_MAX_INPUT_TOKENS,
          max_output_tokens: DEFAULT_MAX_OUTPUT_TOKENS,
          weight: 100,
          enabled: true,
          modalities: ['text']
        }
      }
      return next
    })
    setSelected(previous => new Set([...previous, ...fresh]))
    setManualText('')
  }

  async function importSelected() {
    if (!providerId || selectedModels.length === 0 || invalidCount > 0 || saving) return
    setSaving(true)
    setError(null)
    try {
      const items: realSupply.ProviderCatalogImportModel[] = []
      for (const model of selectedModels) {
        const draft = drafts[model.id]
        let modelId = draft.model_id
        if (modelId.startsWith('new:')) {
          // The "new logical model" binding creates the model first so the
          // flow works identically against the real API and the mock.
          const created = await supply.workspaceSupplyUpsertModel({
            slug: modelId.slice(4),
            display_name: model.name || model.id,
            employee_input_price: draft.input_price || '0',
            employee_output_price: draft.output_price || '0',
            employee_cached_input_price: draft.cached_input_price || '0',
            modalities: draft.modalities
          })
          modelId = created.id
        }
        // Blank prices stay allowed in the wizard; the import payload floors
        // them to zero so offers are created instead of rejected. Modalities
        // belong to the logical model and are not part of the offer payload.
        items.push({
          model_id: modelId,
          upstream_model: draft.upstream_model,
          input_price: draft.input_price || '0',
          output_price: draft.output_price || '0',
          cached_input_price: draft.cached_input_price || '0',
          max_input_tokens: draft.max_input_tokens,
          max_output_tokens: draft.max_output_tokens,
          weight: draft.weight,
          enabled: draft.enabled
        })
      }
      const result = await supply.workspaceSupplyImportProviderCatalog({
        provider_id: providerId,
        models: items
      })
      onImported(result.items.map(item => item.id), providerId)
    } catch (cause) {
      setOpError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  const stepTitles = [
    copy('拉取目录', 'Fetch catalog'),
    copy('绑定模型', 'Bind models'),
    copy('填写价格', 'Set prices')
  ]

  return (
    <SupplyDialog
      wide
      open={open}
      title={
        provider
          ? `${copy('导入供应商目录', 'Import provider catalog')} · ${provider.name}`
          : copy('导入供应商目录', 'Import provider catalog')
      }
      onOpenChange={nextOpen => !nextOpen && !saving && onClose()}>
      <DialogContent className="flex max-h-[70vh] flex-col gap-4 overflow-auto">
        <div className="flex items-center gap-3">
          {stepTitles.map((label, index) => (
            <div key={label} className="flex items-center gap-2">
              <span
                className={
                  'flex h-6 w-6 items-center justify-center rounded-full text-xs ' +
                  (step === index + 1
                    ? 'bg-ui-primary text-ui-primary-foreground'
                    : step > index + 1
                      ? 'bg-[var(--colorStatusSuccessBackground1)] text-[var(--colorStatusSuccessForeground1)]'
                      : 'bg-ui-muted text-ui-muted-foreground')
                }>
                {index + 1}
              </span>
              <Text size={200} weight={step === index + 1 ? 'semibold' : 'regular'}>
                {label}
              </Text>
              {index < stepTitles.length - 1 ? (
                <Text size={200} className="text-ui-muted-foreground">
                  →
                </Text>
              ) : null}
            </div>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Text size={200} className="text-ui-muted-foreground">
            {copy('供应商：', 'Provider: ')}
          </Text>
          <select
            className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
            value={providerId ?? ''}
            disabled={saving || step > 1}
            onChange={event => setProviderId(event.target.value || null)}>
            <option value="" disabled>
              {copy('选择供应商', 'Select provider')}
            </option>
            {providers.map(item => (
              <option key={item.id} value={item.id}>
                {item.name}
              </option>
            ))}
          </select>
          {step > 1 ? (
            <Text size={200} className="text-ui-muted-foreground">
              {copy(
                '进入下一步后不可更换供应商；如需更换请取消后重开向导。',
                'The provider cannot be changed past this step; cancel and reopen the wizard to switch.'
              )}
            </Text>
          ) : null}
        </div>
        <DialogError error={error} copy={copy} />
        <ErrorDialog error={opError} onClose={() => setOpError(null)} />
        {step === 1 ? (
          !providerId ? (
            <Text>
              {copy(
                '请先选择要导入的供应商，再拉取它的模型目录。',
                'Select a provider first, then fetch its model catalog.'
              )}
            </Text>
          ) : (
            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  appearance={sourceMode === 'fetch' ? 'primary' : 'secondary'}
                  size="small"
                  onClick={() => setSourceMode('fetch')}>
                  {copy('自动拉取', 'Fetch from API')}
                </Button>
                <Button
                  appearance={sourceMode === 'manual' ? 'primary' : 'secondary'}
                  size="small"
                  onClick={() => setSourceMode('manual')}>
                  {copy('手动输入', 'Manual entry')}
                </Button>
              </div>
              {sourceMode === 'manual' ? (
                <>
                  <Field
                    label={copy('上游模型名', 'Upstream model names')}
                    hint={copy(
                      '每行一个模型名，不调用供应商接口；协议按 Base URL 自动派生，价格默认 0，可在后续步骤修改。',
                      'One model name per line without calling the provider API; protocols derive from the Base URLs and prices default to 0, editable in the next steps.'
                    )}>
                    <Textarea
                      rows={3}
                      value={manualText}
                      placeholder={'deepseek-chat\ndeepseek-reasoner'}
                      onChange={(_, data) => setManualText(data.value)}
                    />
                  </Field>
                  <div>
                    <Button
                      appearance="secondary"
                      size="small"
                      disabled={!manualText.trim()}
                      onClick={addManualModels}>
                      {copy('添加模型', 'Add models')}
                    </Button>
                  </div>
                </>
              ) : null}
              {loading ? (
                <Text>{copy('正在从供应商拉取目录…', 'Fetching the provider catalog…')}</Text>
              ) : catalog.length === 0 ? (
                sourceMode === 'manual' ? (
                  <Text size={200} className="text-ui-muted-foreground">
                    {copy(
                      '还没有手动添加的模型，请在上方输入后点击「添加模型」。',
                      'No models added yet; type names above and click "Add models".'
                    )}
                  </Text>
                ) : // A failed fetch already opened the error dialog; skip the
                  // empty-catalog copy in that case.
                  error || opError ? null : (
                    <Text>
                      {copy('目录中没有可导入的模型。', 'No importable models were found in the catalog.')}
                    </Text>
                  )
              ) : (
                <>
              <div className="flex flex-wrap items-center gap-3">
                <SearchBox
                  className="w-64"
                  placeholder={copy('搜索上游模型', 'Search upstream models')}
                  value={search}
                  onChange={(_, data) => setSearch(data.value)}
                />
                <Checkbox
                  checked={
                    selectableIds.length > 0 && selectableIds.every(id => selected.has(id))
                  }
                  onCheckedChange={checked => toggleAll(checked === true)}
                  label={copy('全选可见可导入项', 'Select all visible importable')}
                />
              </div>
              <Table className="table-fixed">
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[6%]" />
                    <TableHeaderCell className="w-[40%]">{copy('上游模型名', 'Upstream model')}</TableHeaderCell>
                    <TableHeaderCell className="w-[22%]">{copy('建议价 入/出（$/M）', 'Suggested in/out ($/M)')}</TableHeaderCell>
                    <TableHeaderCell className="w-[16%]">{copy('上下文窗口', 'Context window')}</TableHeaderCell>
                    <TableHeaderCell className="w-[16%]">{copy('状态', 'Status')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {visibleCatalog.map(model => {
                    const bound = boundUpstream.has(model.id)
                    // Catalog models without declared protocols stay importable:
                    // their drafts carry the default protocol fallback.
                    const importable = !bound
                    return (
                      <TableRow key={model.id} className={importable ? '' : 'opacity-50'}>
                        <TableCell>
                          <Checkbox
                            disabled={!importable}
                            checked={selected.has(model.id)}
                            aria-label={model.id}
                            onCheckedChange={checked =>
                              setSelected(previous => {
                                const next = new Set(previous)
                                if (checked === true) next.add(model.id)
                                else next.delete(model.id)
                                return next
                              })
                            }
                          />
                        </TableCell>
                        <TableCell>
                          <Text className="font-mono" weight="semibold" size={200}>
                            {model.id}
                          </Text>
                          <Text size={200} block className="text-ui-muted-foreground">
                            {model.name}
                          </Text>
                        </TableCell>
                        <TableCell className="font-mono">
                          {model.input_price || model.output_price
                            ? `$${formatPrice(model.input_price ?? '0')} / $${formatPrice(model.output_price ?? '0')}`
                            : '—'}
                        </TableCell>
                        <TableCell className="font-mono">
                          {model.context_window ? model.context_window.toLocaleString() : '—'}
                        </TableCell>
                        <TableCell>
                          {bound ? (
                            <Badge appearance="tint" color="subtle">
                              {copy('已绑定过', 'Already bound')}
                            </Badge>
                          ) : model.protocols.length === 0 ? (
                            <Tooltip
                              content={copy(
                                '上游未声明协议能力，导入时协议将按供应商已配置的 Base URL 自动派生，价格未提供则按 0 创建，可稍后在模型管理中修改。',
                                'The upstream declares no protocols; on import the offer protocols derive from the provider\'s configured Base URLs, with prices defaulting to 0 when omitted — editable later in model management.'
                              )}>
                              <Badge appearance="tint" color="informative">
                                {copy('自动派生协议', 'Auto-derived protocols')}
                              </Badge>
                            </Tooltip>
                          ) : (
                            <Badge appearance="tint" color="informative">
                              {copy('可导入', 'Importable')}
                            </Badge>
                          )}
                        </TableCell>
                      </TableRow>
                    )
                  })}
                </TableBody>
              </Table>
                </>
              )}
            </div>
          )
        ) : null}
        {step === 2 ? (
          <div className="flex flex-col gap-3">
            <Text size={200} className="text-ui-muted-foreground">
              {copy(
                '每个上游模型要绑定到货架上的哪个模型展示名？同名展示名默认绑定已有的，其余默认新建。',
                'Which model display name does each upstream model map to? Same-name models bind to existing ones by default; the rest create new ones.'
              )}
            </Text>
            {selectedModels.map(model => {
              const draft = drafts[model.id]
              const creating = draft?.model_id.startsWith('new:')
              return (
                <div key={model.id} className="grid items-center gap-3 sm:grid-cols-2">
                  <Text className="font-mono" size={200} weight="semibold">
                    {model.id}
                  </Text>
                  <select
                    className="h-9 w-full rounded-ui-md border border-ui-input bg-transparent px-3 text-sm"
                    value={draft?.model_id ?? ''}
                    onChange={event => update(model.id, 'model_id', event.target.value)}>
                    <option value={`new:${sanitizeSlug(model.id)}`}>
                      {copy(
                        `新建模型展示名（${sanitizeSlug(model.id)}）`,
                        `Create model display name (${sanitizeSlug(model.id)})`
                      )}
                    </option>
                    {logicalModels.map(logicalModel => (
                      <option key={logicalModel.id} value={logicalModel.id}>
                        {copy('绑定已有：', 'Bind existing: ')}
                        {logicalModel.slug} · {logicalModel.display_name}
                      </option>
                    ))}
                  </select>
                  {creating ? (
                    <>
                      <Text size={200} className="text-ui-muted-foreground sm:col-span-2">
                        {copy(
                          '导入时会先用上游名创建模型展示名，调用价格默认取下方填写的采购价。',
                          'Import creates the model display name with the upstream name first; calling prices default to the procurement prices below.'
                        )}
                      </Text>
                      <div className="sm:col-span-2">
                        <Field
                          label={copy('模态', 'Modalities')}
                          required
                          hint={copy(
                            '新建模型展示名可接收的内容类型；全局模型页按它筛选。',
                            'Content types the new model display name accepts; the global model page filters by it.'
                          )}>
                          <ModalityCheckboxes
                            value={draft?.modalities ?? ['text']}
                            copy={copy}
                            onChange={value => update(model.id, 'modalities', value)}
                          />
                        </Field>
                      </div>
                    </>
                  ) : null}
                </div>
              )
            })}
          </div>
        ) : null}
        {step === 3 ? (
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-end gap-2">
              <Field label={copy('批量设置权重', 'Batch weight')}>
                <Input
                  type="number"
                  min="0"
                  style={{ width: 120 }}
                  value={batchWeight}
                  onChange={(_, data) => setBatchWeight(data.value)}
                />
              </Field>
              <Button appearance="secondary" size="small" onClick={applyBatchWeight}>
                {copy('应用到所有行', 'Apply to all rows')}
              </Button>
              {invalidCount > 0 ? (
                <Text size={200} className="text-ui-destructive" role="alert">
                  {copy(
                    `${invalidCount} 行校验未通过：价格需非负，tokens 需为正整数，新建模型至少选择一种模态。`,
                    `${invalidCount} rows invalid: prices must be non-negative, tokens positive integers, and new models need at least one modality.`
                  )}
                </Text>
              ) : null}
            </div>
            {selectedModels.map(model => {
              const draft = drafts[model.id]
              const valid = catalogDraftValid(draft)
              // Per-field markers so the operator sees exactly what to fix.
              const priceInvalid = (value: string | undefined) =>
                value === undefined || (value !== '' && !isNonNegativeDecimal(value))
              const priceMessage = copy('需为非负数字，留空按 0 处理。', 'Non-negative number; blank counts as 0.')
              const tokensInvalid = (value: number | undefined) =>
                value === undefined || !Number.isSafeInteger(value) || value <= 0
              const tokensMessage = copy('需为正整数。', 'Positive integer required.')
              const weightInvalid =
                draft === undefined || !Number.isSafeInteger(draft.weight) || draft.weight < 0
              const bindingLabel = draft?.model_id.startsWith('new:')
                ? copy(`新建 ${draft.model_id.slice(4)}`, `New ${draft.model_id.slice(4)}`)
                : (logicalModels.find(item => item.id === draft?.model_id)?.slug ?? draft?.model_id)
              return (
                <ConsolePanel
                  key={model.id}
                  style={{
                    padding: 12,
                    borderColor: valid ? undefined : 'var(--ui-destructive, #d13438)'
                  }}>
                  <Text size={200} weight="semibold" className="font-mono" block>
                    {model.id} → {bindingLabel}
                  </Text>
                  <div className="mt-2 grid gap-3 sm:grid-cols-3">
                    <Field
                      label={copy('采购输入 USD/M', 'Input USD/M')}
                      required
                      validationState={priceInvalid(draft?.input_price) ? 'error' : undefined}
                      validationMessage={priceInvalid(draft?.input_price) ? priceMessage : undefined}>
                      <Input
                        inputMode="decimal"
                        value={draft?.input_price ?? ''}
                        onChange={(_, data) => update(model.id, 'input_price', data.value)}
                      />
                    </Field>
                    <Field
                      label={copy('采购输出 USD/M', 'Output USD/M')}
                      required
                      validationState={priceInvalid(draft?.output_price) ? 'error' : undefined}
                      validationMessage={priceInvalid(draft?.output_price) ? priceMessage : undefined}>
                      <Input
                        inputMode="decimal"
                        value={draft?.output_price ?? ''}
                        onChange={(_, data) => update(model.id, 'output_price', data.value)}
                      />
                    </Field>
                    <Field
                      label={copy('采购缓存 USD/M', 'Cached USD/M')}
                      required
                      validationState={priceInvalid(draft?.cached_input_price) ? 'error' : undefined}
                      validationMessage={
                        priceInvalid(draft?.cached_input_price) ? priceMessage : undefined
                      }>
                      <Input
                        inputMode="decimal"
                        value={draft?.cached_input_price ?? ''}
                        onChange={(_, data) => update(model.id, 'cached_input_price', data.value)}
                      />
                    </Field>
                    <Field
                      label={copy('上下文窗口（最大输入 tokens）', 'Context window (max input tokens)')}
                      required
                      validationState={tokensInvalid(draft?.max_input_tokens) ? 'error' : undefined}
                      validationMessage={
                        tokensInvalid(draft?.max_input_tokens) ? tokensMessage : undefined
                      }>
                      <Input
                        type="number"
                        min="1"
                        value={draft?.max_input_tokens ? String(draft.max_input_tokens) : ''}
                        onChange={(_, data) =>
                          update(model.id, 'max_input_tokens', Number(data.value))
                        }
                      />
                    </Field>
                    <Field
                      label={copy('最大输出 tokens', 'Max output tokens')}
                      required
                      validationState={tokensInvalid(draft?.max_output_tokens) ? 'error' : undefined}
                      validationMessage={
                        tokensInvalid(draft?.max_output_tokens) ? tokensMessage : undefined
                      }>
                      <Input
                        type="number"
                        min="1"
                        value={draft?.max_output_tokens ? String(draft.max_output_tokens) : ''}
                        onChange={(_, data) =>
                          update(model.id, 'max_output_tokens', Number(data.value))
                        }
                      />
                    </Field>
                    <Field
                      label={copy('权重', 'Weight')}
                      required
                      validationState={weightInvalid ? 'error' : undefined}
                      validationMessage={
                        weightInvalid ? copy('需为非负整数。', 'Non-negative integer required.') : undefined
                      }>
                      <Input
                        type="number"
                        min="0"
                        value={String(draft?.weight ?? 100)}
                        onChange={(_, data) => update(model.id, 'weight', Number(data.value))}
                      />
                    </Field>
                  </div>
                </ConsolePanel>
              )
            })}
          </div>
        ) : null}
      </DialogContent>
      <DialogActions>
        <Button appearance="secondary" disabled={saving} onClick={onClose}>
          {copy('取消', 'Cancel')}
        </Button>
        {step > 1 ? (
          <Button appearance="secondary" disabled={saving} onClick={() => setStep(step - 1)}>
            {copy('上一步', 'Back')}
          </Button>
        ) : null}
        {step < 3 ? (
          <Button
            appearance="primary"
            disabled={loading || selected.size === 0}
            onClick={() => setStep(step + 1)}>
            {copy(`下一步（已选 ${selected.size} 项）`, `Next (${selected.size} selected)`)}
          </Button>
        ) : (
          <Button
            appearance="primary"
            disabled={saving || loading || selected.size === 0 || invalidCount > 0}
            onClick={() => void importSelected()}>
            {saving
              ? copy('导入中…', 'Importing…')
              : copy(`导入 ${selected.size} 个模型`, `Import ${selected.size} models`)}
          </Button>
        )}
      </DialogActions>
    </SupplyDialog>
  )
}

// ─── Offer form (dialog ⑤) ────────────────────────────────────────────────

function OfferForm({
  draft,
  model,
  providers,
  copy,
  error,
  saving,
  onChange,
  onCancel,
  onSubmit
}: {
  draft: OfferDraft
  model: Model | undefined
  providers: Provider[]
  copy: Copy
  error: string | null
  saving: boolean
  onChange: (draft: OfferDraft) => void
  onCancel: () => void
  onSubmit: (event: FormEvent<HTMLFormElement>) => void
}) {
  const update = <K extends keyof OfferDraft>(key: K, value: OfferDraft[K]) =>
    onChange({ ...draft, [key]: value })
  const editing = Boolean(draft.id)
  // When adding an offer, hide providers that already supply this model so
  // the same provider cannot be picked twice for one model.
  const takenProviderIds = new Set((model?.offers ?? []).map(offer => offer.provider_id))
  const selectableProviders = editing
    ? providers
    : providers.filter(provider => provider.enabled && !takenProviderIds.has(provider.id))
  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <DialogContent className="grid gap-4 sm:grid-cols-2">
        <DialogError error={error} copy={copy} />
        <Field className="sm:col-span-2" label={copy('模型展示名', 'Model display name')}>
          <Input readOnly value={model ? model.display_name : draft.model_id} />
        </Field>
        <Field
          label={copy('供应商', 'Provider')}
          required
          hint={editing ? copy('报价的供应商不可更换。', 'The offer provider cannot be changed.') : undefined}>
          <select
            required
            disabled={editing}
            className="h-9 rounded-ui-md border border-ui-input bg-transparent px-3 text-sm disabled:opacity-60"
            value={draft.provider_id}
            onChange={event => onChange({ ...draft, provider_id: event.target.value })}>
            <option value="">{copy('选择供应商', 'Select provider')}</option>
            {selectableProviders.map(provider => (
              <option key={provider.id} value={provider.id}>
                {provider.name}
              </option>
            ))}
          </select>
        </Field>
        <Field label={copy('上游模型名', 'Upstream model')} required>
          <Input
            value={draft.upstream_model}
            onChange={(_, data) => update('upstream_model', data.value)}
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
            '同模型多家时按权重比例分摊流量；0 = 暂停供货。',
            'Traffic splits by weight across suppliers of one model; 0 = pause supply.'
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
        <Field className="sm:col-span-2" label={copy('启用', 'Enabled')}>
          <Switch
            checked={draft.enabled}
            onChange={(_, data) => update('enabled', data.checked)}
          />
        </Field>
      </DialogContent>
      <DialogActions>
        <Button appearance="secondary" type="button" disabled={saving} onClick={onCancel}>
          {copy('取消', 'Cancel')}
        </Button>
        <Button appearance="primary" type="submit" disabled={saving}>
          {saving ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
        </Button>
      </DialogActions>
    </form>
  )
}
