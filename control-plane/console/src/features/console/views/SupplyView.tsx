import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Table as TDesignTable } from 'tdesign-react'
import {
  ChevronDown,
  ChevronRight,
  Copy,
  CopyPlus,
  Download,
  Eye,
  EyeOff,
  Gauge,
  History,
  Plus,
  RefreshCw,
  Replace,
  Trash2,
  Wallet,
  X
} from 'lucide-react'
import { useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { usePlatform } from '@/state/PlatformContext'

import {
  Badge,
  MessageBar,
  MessageBarBody,
  Spinner,
  Text
} from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Checkbox, Field, Input, SearchBox, Switch } from '@/components/ui/forms'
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
import { tokens } from '@/components/ui/tokens'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { Menu, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { Combobox, Dropdown, Option } from '@/components/ui/select'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset,
  type DateTimeRangeValue
} from '@/features/console/components/dateTimeRange'
import { toastDanger, toastInfo, toastSuccess } from '@/features/console/components/Toast'
import { TablePager } from '@/features/console/components/TablePager'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useConsoleState } from '@/features/console/state/platformConsoleState'
import { useI18n } from '@/i18n/I18nProvider'
import { toUserLocale } from '@/i18n/locale'
import { createRandomUUID } from '@/lib/randomUUID'
import { requestErrorCopy } from '@/api/errors'
import * as realSupply from '@/api/endpoints/workspaceSupply'
import * as mockSupply from './supplyMockData'
import { MockConflictError, USE_SUPPLY_MOCK } from './supplyMockData'
import {
  normalizeProviderBaseURLs,
  providerBaseURLs,
  providerEndpointFields
} from './providerConfiguration'
import { MODALITY_LABEL, normalizeModalities } from './modelModalities'
import ModalityCheckboxes from './ModalityCheckboxes'
import ProtocolExposureControl from './ProtocolExposureControl'
import ContextWindowBar from './ContextWindowBar'
import { decisionModelIssue, flatRetailClearIssue, flatRetailEdit, isSupplyPrice } from './decisionValidation'
import { cacheWriteTtls, ttlRetailClearUnsafe, ttlPricesValid, type TtlRetailPrices } from './cacheWriteTtl'

type Mode = 'providers' | 'models' | 'ledger'
type Copy = (zh: string, en: string) => string
type Provider = realSupply.WorkspaceSupplyProvider
type Model = realSupply.WorkspaceSupplyModel
type Offer = realSupply.WorkspaceSupplyOffer
type LedgerEntry = realSupply.WorkspaceSupplyLedgerEntry
type ProviderDraft = Parameters<typeof realSupply.workspaceSupplyUpsertProvider>[0]
type OfferDraft = Parameters<typeof realSupply.workspaceSupplyUpsertOffer>[0]
type ModelDraft = Parameters<typeof realSupply.workspaceSupplyUpsertModel>[0]

// Offer-dialog state: the upsert payload plus UI-only fields used by the
// "create a new logical model from this dialog" path. model_id holds the
// literal `new:` placeholder while that path is active; the slug resolves
// from the upstream model name at submit time.
type OfferDraftState = OfferDraft & TtlRetailPrices & {
  new_display_name?: string
  new_modalities?: string[]
  new_employee_cache_write_price?: string | null
  new_employee_cache_write_flat_price?: string | null
}

// A model staged inside the create-provider drawer: the catalog
// entry plus its editable offer draft. offer.model_id is either an existing
// logical model id or `new:<slug>` for a model created at submit time; the
// synthetic offer id marks the draft as pending so the offer dialog writes
// back into this list instead of calling the API.
type PendingOffer = {
  key: string
  displayName: string
  offer: OfferDraftState & { id: string }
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
  | 'workspaceSupplyProviderKey'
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
// creation. Operators can narrow upstream protocols explicitly.
const DEFAULT_MAX_INPUT_TOKENS = 128000
const DEFAULT_MAX_OUTPUT_TOKENS = 16384
// Cap for the offer dialog's model combobox; typing narrows beyond the cap.
const MAX_MODEL_SUGGESTIONS = 50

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
  enabled: true,
  // Empty means "serve every protocol the provider's endpoints support";
  // the offer form materializes an explicit list once the operator touches
  // a checkbox.
  protocols: []
})

// User-facing reason for a failed request: the numeric code maps to precise
// bilingual copy via the i18n copy function; the server-provided English
// message is debug information and never shown.
function requestReason(cause: unknown, copy: Copy): string {
  return requestErrorCopy(cause, copy)
}

// Wrap a caught exception with the request-failed prefix.
function requestError(cause: unknown, copy: Copy): string {
  return copy('请求失败：', 'Request failed: ') + requestReason(cause, copy)
}

function isPositiveDecimal(value: string): boolean {
  return /^\d+(\.\d+)?$/.test(value) && /[1-9]/.test(value)
}

function isNonNegativeDecimal(value: string): boolean {
  return isSupplyPrice(value)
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
  gemini: 'Gemini',
  typesafe: 'TypeSafe SystemOne'
}

// Short badges for offer table rows, where full protocol names would not fit.
const PROTOCOL_SHORT_LABEL: Record<string, string> = {
  openai_chat_completions: 'chat',
  openai_responses: 'responses',
  openai_embeddings: 'embeddings',
  anthropic_messages: 'anthropic',
  gemini_generate_content: 'gemini',
  openai_decisions: 'decisions',
  typesafe_systemone: 'systemone'
}

// Every protocol the console knows, grouped and ordered by family.
const FAMILY_PROTOCOLS: Record<realSupply.ProviderProtocolFamily, string[]> = {
  openai: ['openai_chat_completions', 'openai_responses', 'openai_embeddings'],
  anthropic: ['anthropic_messages'],
  gemini: ['gemini_generate_content'],
  typesafe: ['typesafe_systemone']
}

// Short display names for endpoint shapes, matching the API-protocol filter
// vocabulary (chat.completions / responses / embeddings / messages /
// generateContent). Bilingual pairs share the same wire identifier.
const ENDPOINT_SHAPE_NAME: Record<string, { zh: string; en: string }> = {
  openai_chat_completions: { zh: 'chat.completions', en: 'chat.completions' },
  openai_responses: { zh: 'responses', en: 'responses' },
  openai_embeddings: { zh: 'embeddings', en: 'embeddings' },
  anthropic_messages: { zh: 'messages', en: 'messages' },
  gemini_generate_content: { zh: 'generateContent', en: 'generateContent' },
  openai_decisions: { zh: 'OpenAI Decisions', en: 'OpenAI Decisions' },
  typesafe_systemone: { zh: 'TypeSafe SystemOne', en: 'TypeSafe SystemOne' }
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
    cache_write_price: offer.cache_write_price,
    cache_write_flat_price: offer.cache_write_flat_price,
    cache_write_5m_price: offer.cache_write_5m_price,
    cache_write_1h_price: offer.cache_write_1h_price,
    cache_write_30m_price: offer.cache_write_30m_price,
    cache_write_12h_price: offer.cache_write_12h_price,
    cache_write_pricing_contract: offer.cache_write_pricing_contract,
    max_billable_input_tokens: offer.max_billable_input_tokens,
    weight: offer.weight,
    max_input_tokens: offer.max_input_tokens,
    max_output_tokens: offer.max_output_tokens,
    enabled: offer.enabled,
    protocols: offer.protocols ?? []
  }
}

const LEDGER_KIND_META: Record<string, { color: 'success' | 'warning' | 'informative' | 'subtle'; zh: string; en: string }> = {
  credit: { color: 'success', zh: '充值', en: 'Credit' },
  reserve: { color: 'warning', zh: '预扣', en: 'Reserve' },
  settle: { color: 'informative', zh: '结算', en: 'Settle' },
  release: { color: 'subtle', zh: '释放', en: 'Release' },
  // The gateway could not confirm the outcome, or actual cost overran the
  // reserved amount; balance is left untouched and the row is a trace only.
  unknown: { color: 'subtle', zh: '未知', en: 'Unknown' }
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
  enabled: boolean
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
      <TDesignTable<OfferTableRow>
        rowKey="key"
        size="small"
        tableLayout="fixed"
        data={rows}
        rowAttributes={{ title: copy('点击设置', 'Click to set up') }}
        rowClassName="cursor-pointer"
        onRowClick={({ row }) => onEdit(row.key)}
        columns={[
          {
            colKey: 'displayName',
            width: '30%',
            title: copy('模型', 'Model'),
            cell: ({ row }) => (
              <>
                <Text weight="semibold" size={200}>
                  {row.displayName}
                </Text>
                {row.upstreamModel !== row.displayName ? (
                  <Text block size={200} className="font-mono text-ui-muted-foreground">
                    {row.upstreamModel}
                  </Text>
                ) : null}
              </>
            )
          },
          {
            colKey: 'protocols',
            width: '20%',
            title: copy('协议', 'Protocols'),
            cell: ({ row }) => (
              <div className="flex flex-wrap gap-1">
                {row.protocols.map(protocol => (
                  <Badge key={protocol} appearance="outline" color="informative" size="small">
                    {PROTOCOL_SHORT_LABEL[protocol] ?? protocol}
                  </Badge>
                ))}
              </div>
            )
          },
          {
            colKey: 'prices',
            width: '18%',
            title: copy('价格 入/出', 'Price in/out'),
            cell: ({ row }) => (
              <Text size={200} className="font-mono whitespace-nowrap">
                ${formatPrice(row.inputPrice)} / ${formatPrice(row.outputPrice)}
              </Text>
            )
          },
          {
            colKey: 'enabled',
            width: '12%',
            title: copy('状态', 'Status'),
            cell: ({ row }) => (
              <div className="flex flex-wrap items-center gap-1">
                <Badge appearance="tint" color={row.enabled ? 'success' : 'subtle'} size="small">
                  {row.enabled ? copy('启用', 'Enabled') : copy('停用', 'Disabled')}
                </Badge>
                {row.priceAssumed ? (
                  <Badge appearance="tint" color="warning" size="small">
                    {copy('价格未设置', 'Price not set')}
                  </Badge>
                ) : null}
              </div>
            )
          },
          {
            colKey: 'actions',
            width: '20%',
            title: copy('操作', 'Actions'),
            cell: ({ row }) => (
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
                  {copy('设置', 'Set up')}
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
            )
          }
        ]}
      />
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
  autoFocus = true,
  onOpenChange
}: {
  open: boolean
  title: string
  children: ReactNode
  wide?: boolean
  // The offer dialog opts out: auto-focusing its model combobox would expand
  // the suggestion list before the operator has typed anything.
  autoFocus?: boolean
  onOpenChange: (open: boolean) => void
}) {
  return (
    <Dialog open={open} onOpenChange={(_, data) => onOpenChange(data.open)}>
      <DialogSurface
        style={{ maxWidth: wide ? 960 : 620 }}
        onOpenAutoFocus={autoFocus ? undefined : event => event.preventDefault()}>
        <DialogBody>
          <DialogTitle>{title}</DialogTitle>
          {children}
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

// Brand background for a template/vendor icon; anything unrecognized falls
// back to the solid neutral below with the initial. The fixed dark tone
// (not a theme CSS variable) keeps the white initial readable in both themes.
const VENDOR_ICON_BACKGROUND: Record<string, string> = {
  custom: '#5b5b5b',
  openai: '#10a37f',
  anthropic: '#d97757',
  gemini: '#1a73e8',
  deepseek: '#4d6bfe',
  apigo: '#6e3fd8'
}

function VendorIcon({ vendor, label, logo }: { vendor: string; label: string; logo?: string }) {
  const initial = (label.trim() || vendor || '?')[0].toUpperCase()
  const background = VENDOR_ICON_BACKGROUND[vendor] ?? '#5b5b5b'
  const [logoFailed, setLogoFailed] = useState(false)
  if (logo && !logoFailed) {
    return (
      <img
        src={logo}
        alt=""
        className="h-8 w-8 shrink-0 object-contain dark:invert"
        draggable={false}
        onError={() => setLogoFailed(true)}
      />
    )
  }
  return (
    <span
      aria-hidden
      className="flex h-8 w-8 shrink-0 items-center justify-center rounded-ui-md text-sm font-semibold text-white"
      style={{ backgroundColor: background }}>
      {initial}
    </span>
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

  // Provider tab state.
  const [providerSearch, setProviderSearch] = useState('')
  const [protocolFilter, setProtocolFilter] = useState<'all' | realSupply.ProviderProtocolFamily>(
    'all'
  )
  const [providerDraft, setProviderDraft] = useState<ProviderDraft | null>(null)
  const [draftBalance, setDraftBalance] = useState('')
  const [balanceKey, setBalanceKey] = useState('')
  const [providerFieldErrors, setProviderFieldErrors] = useState<{
    name?: string
    slug?: string
    baseUrls?: string
    apiKey?: string
  }>({})
  const [expandedEndpoints, setExpandedEndpoints] = useState<Set<string>>(new Set())
  const [disableTarget, setDisableTarget] = useState<Provider | null>(null)
  // Credit dialog: visibility plus the selected target provider. The header
  // entry opens it without a target, so the dialog leads with a picker.
  const [creditOpen, setCreditOpen] = useState(false)
  const [creditProvider, setCreditProvider] = useState<Provider | null>(null)
  const [creditAmount, setCreditAmount] = useState('')
  const [creditKey, setCreditKey] = useState('')
  // Provider id (or 'draft') whose upstream balance probe is in flight.
  const [probingBalanceId, setProbingBalanceId] = useState('')
  // Probe result awaiting the "update to the upstream amount" confirmation.
  const [balanceSync, setBalanceSync] = useState<{
    provider: Provider
    upstream: string
    current: string
    delta: number
    note: string
    key: string
  } | null>(null)
  const [syncingBalance, setSyncingBalance] = useState(false)
  const [syncError, setSyncError] = useState<string | null>(null)
  const [ledgerProviderId, setLedgerProviderId] = useState<string | null>(null)
  // Ledger page provider filter, time range and current page (client-side).
  const [ledgerFilter, setLedgerFilter] = useState<string>('all')
  const [ledgerTimeRange, setLedgerTimeRange] = useState<DateTimeRangeValue>(() =>
    resolveDateTimeRangePreset('30d')
  )
  const [ledgerPage, setLedgerPage] = useState(1)

  // Models tab state.
  const [modelSearch, setModelSearch] = useState('')
  // Client-side pagination for the providers and models tables, styled after
  // workspace/api-keys: 20 rows per page by default.
  const [providerPage, setProviderPage] = useState(1)
  const [providerPageSize, setProviderPageSize] = useState(20)
  const [modelPage, setModelPage] = useState(1)
  const [modelPageSize, setModelPageSize] = useState(20)
  // The provider filter lives in the URL (?provider=xx, or the legacy
  // /workspace/providers/:id/models deep link) so sidebar highlighting and
  // "clear filter" behave correctly.
  const urlProviderId = providerId ?? searchParams.get('provider')
  const [providerFilter, setProviderFilter] = useState<string>(urlProviderId ?? 'all')
  useEffect(() => {
    setProviderFilter(urlProviderId ?? 'all')
  }, [urlProviderId])
  const [expandedModels, setExpandedModels] = useState<Set<string>>(new Set())
  const [highlightModels, setHighlightModels] = useState<Set<string>>(new Set())
  const [offerDraft, setOfferDraft] = useState<OfferDraftState | null>(null)
  const [modelDraft, setModelDraft] = useState<ModelDraft | null>(null)
  const [modelTtlDraft, setModelTtlDraft] = useState<TtlRetailPrices>({})
  const [modelFlatWriteTouched, setModelFlatWriteTouched] = useState(false)
  const [modelProtocolValue, setModelProtocolValue] = useState<string[] | null>(null)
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
  // Revealed key cache for the edit drawer: fetched on demand from the
  // provider-key endpoint, never shipped with the provider list.
  const [revealedKey, setRevealedKey] = useState<string | null>(null)
  const [keyRevealed, setKeyRevealed] = useState(false)
  // Edit drawer: the stored key shows masked with reveal/copy/replace
  // actions; "replace" swaps the display for an editable input.
  const [replacingKey, setReplacingKey] = useState(false)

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
    setProbingBalanceId('')
    setOfferDraft(null)
    setModelDraft(null)
    setCreditProvider(null)
    setCreditOpen(false)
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
    setReplacingKey(false)
    setDisableTarget(null)
    setLedgerProviderId(null)
    setLedgerFilter('all')
    setLedgerPage(1)
    setError(null)
    setProviderError(null)
    setDialogError(null)
    setFetchCatalogError(null)
  }, [sessionKey])

  const showToast = useCallback((message: string, tone: 'success' | 'info' | 'danger' = 'success') => {
    if (tone === 'danger') toastDanger(message)
    else if (tone === 'info') toastInfo(message)
    else toastSuccess(message)
  }, [])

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

  // Ledger page: provider + time-range filters and client-side pagination
  // over the merged, time-sorted entries of every provider.
  const [ledgerPageSize, setLedgerPageSize] = useState(20)
  const filteredLedger = useMemo(() => {
    const requestRange = resolveDateTimeRangeForRequest(ledgerTimeRange)
    const fromMs = Date.parse(requestRange.from)
    const toMs = Date.parse(requestRange.to)
    return ledger.filter(entry => {
      if (ledgerFilter !== 'all' && entry.provider_id !== ledgerFilter) return false
      const createdAt = Date.parse(entry.created_at)
      return !Number.isNaN(createdAt) && createdAt >= fromMs && createdAt <= toMs
    })
  }, [ledger, ledgerFilter, ledgerTimeRange])
  const ledgerPageCount = Math.max(1, Math.ceil(filteredLedger.length / ledgerPageSize))
  const ledgerPageSafe = Math.min(ledgerPage, ledgerPageCount)
  const pagedLedger = filteredLedger.slice(
    (ledgerPageSafe - 1) * ledgerPageSize,
    ledgerPageSafe * ledgerPageSize
  )

  // Base URL families currently filled in the provider draft.
  const createDraftFamilies = providerDraft
    ? Object.keys(normalizeProviderBaseURLs(providerDraft.base_urls))
    : []
  // The catalog preview fetches through the first filled Base URL family,
  // using that family's native contract (OpenAI → Anthropic → Gemini).
  const createDraftOpenAiUrl = providerDraft
    ? (normalizeProviderBaseURLs(providerDraft.base_urls).openai ?? '')
    : ''
  // Fetching without an API key only earns an upstream 401, so the button
  // stays disabled until both are filled; the hint names what is missing and
  // doubles as the disabled-button tooltip and the guard message.
  const createCatalogMissingUrl = createDraftFamilies.length === 0
  const createCatalogMissingKey = !(providerDraft?.api_key ?? '').trim()
  const createCatalogHint =
    createCatalogMissingUrl && createCatalogMissingKey
      ? copy(
          '请先填写 API 地址和 API Key。',
          'Fill in the API address and API key first.'
        )
      : createCatalogMissingUrl
        ? copy('先在上方填写至少一个 API 地址。', 'Fill in at least one API address above first.')
        : createCatalogMissingKey
          ? copy('请先填写 API Key。', 'Fill in the API key first.')
          : null
  const createCatalogDisabled = createCatalogHint !== null

  // First-party presets (catalog_auto_fetch) sync models and prices without a
  // click: once the drawer has an OpenAI base URL and an API key, fetch the
  // catalog once per key. Failures leave the manual fetch button in charge.
  const autoFetchedCatalogKeyRef = useRef<string | null>(null)
  useEffect(() => {
    if (!createTemplate?.catalog_auto_fetch) return
    if (!providerDraft || providerDraft.id) return
    if (createCatalogDisabled || createCatalogLoading) return
    if (createCatalog !== null || pendingOffers.length > 0) return
    const attemptKey = `${JSON.stringify(normalizeProviderBaseURLs(providerDraft.base_urls))}|${(providerDraft.api_key ?? '').trim()}`
    if (autoFetchedCatalogKeyRef.current === attemptKey) return
    autoFetchedCatalogKeyRef.current = attemptKey
    void fetchCreateCatalog()
  }, [
    createTemplate,
    providerDraft,
    createCatalogDisabled,
    createCatalogLoading,
    createCatalog,
    pendingOffers.length
  ])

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
  // A stand-in model row when the offer dialog targets a logical model that
  // only gets created at submit time (`new:<slug>`), or a staged draft.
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
        : offerDraft.model_id.startsWith('new:')
          ? {
              id: offerDraft.model_id,
              slug: offerDraft.model_id.slice(4),
              display_name: offerDraft.new_display_name?.trim() || offerDraft.model_id.slice(4),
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
    setReplacingKey(false)
    setError(null)
    resetCreateCatalogState()
    autoFetchedCatalogKeyRef.current = null
    setCreateTemplate(template)
    setProviderSnapshot(draft)
    setProviderDraft(draft)
    setDraftBalance('')
  }

  function openEditProvider(provider: Provider) {
    setProviderFieldErrors({})
    setExpandedEndpoints(new Set())
    setRevealedKey(null)
    setKeyRevealed(false)
    setReplacingKey(false)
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
    setDraftBalance(provider.available_balance)
    setBalanceKey(createRandomUUID())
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
        pendingOffers.length > 0 ||
        (providerDraft.id && draftBalance !== (providerById.get(providerDraft.id)?.available_balance ?? '')))
  )

  function requestCloseProvider() {
    if (saving || probingBalanceId) return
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
            normalizeProviderBaseURLs(providerDraft.base_urls),
            providerDraft.api_key?.trim() ?? ''
          )
      setCreateCatalog(result.models)
      // Default to importing everything the upstream offers.
      setCreateCatalogSelected(new Set(result.models.map(model => model.id)))
    } catch (cause) {
      // The code-mapped reason goes to the centered error dialog; the drawer
      // banner stays for form-level errors.
      setFetchCatalogError(requestReason(cause, copy))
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
    if (!providerDraft || saving || probingBalanceId) return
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
    if (providerDraft.id && !isNonNegativeDecimal(draftBalance)) {
      setProviderError(copy('余额必须是非负数字。', 'Balance must be a non-negative number.'))
      return
    }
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
      // Same-position slug guard: reject before the provider row is created,
      // so a bad slug can never leave a freshly created provider model-less.
      const invalidSlugs = invalidModelSlugs(
        pendingOffers.map(pending => ({ model_id: pending.offer.model_id }))
      )
      if (invalidSlugs.length > 0) {
        setProviderError(
          copy(
            `模型标识不合法：${invalidSlugs.join('、')}，仅支持小写字母、数字、点、下划线、连字符。`,
            `Invalid model slugs: ${invalidSlugs.join(', ')} — lowercase letters, digits, dots, underscores or dashes only.`
          )
        )
        return
      }
    }

    setSaving(true)
    setProviderError(null)
    const isCreate = !providerDraft.id
    try {
      const saved = await supply.workspaceSupplyUpsertProvider(
        {
          ...providerDraft,
          // Editing keeps the original slug; creating derives one from the name.
          slug: providerDraft.id
            ? providerDraft.slug
            : uniqueProviderSlug(slugifyProviderName(providerDraft.name), providers),
          base_urls: baseURLs,
          ...(providerDraft.api_key ? {} : { api_key: undefined })
        },
        // Custom success copy and the operation error dialog cover both outcomes.
        false
      )
      if (providerDraft.id && draftBalance !== providerById.get(providerDraft.id)?.available_balance) {
        try {
          await realSupply.workspaceSupplyAdjustProvider({
            provider_id: saved.id,
            target_balance: draftBalance,
            idempotency_key: balanceKey
          }, { success: false, error: false })
        } catch (cause) {
          setProviderError(copy('供应商信息已保存，但余额保存失败：', 'Provider details were saved, but the balance update failed: ') + requestReason(cause, copy))
          return
        }
      }
      if (isCreate && pendingOffers.length > 0) {
        // One batch call closes the loop: the backend reuses same-slug
        // logical models or creates the missing ones inside the import
        // transaction, so no per-model requests leave the console.
        const entries: realSupply.ProviderCatalogImportModel[] = pendingOffers.map(pending => {
          const base = {
            upstream_model: pending.offer.upstream_model,
            input_price: pending.offer.input_price || '0.0000',
            output_price: pending.offer.output_price || '0.0000',
            cached_input_price: pending.offer.cached_input_price || '0.0000',
            ...(pending.offer.cache_write_price !== undefined ? {cache_write_price: pending.offer.cache_write_price} : {}),
            ...(pending.offer.cache_write_flat_price !== undefined ? {cache_write_flat_price: pending.offer.cache_write_flat_price} : {}),
            ...Object.fromEntries(cacheWriteTtls.map(ttl => [`cache_write_${ttl}_price`, pending.offer[`cache_write_${ttl}_price`]]).filter(([, value]) => value !== undefined)),
            ...(pending.offer.cache_write_pricing_contract !== undefined ? {cache_write_pricing_contract: pending.offer.cache_write_pricing_contract} : {}),
            ...(pending.offer.max_billable_input_tokens !== undefined ? {max_billable_input_tokens: pending.offer.max_billable_input_tokens} : {}),
            ...(pending.offer.protocols !== undefined ? {protocols: pending.offer.protocols} : {}),
            weight: pending.offer.weight,
            max_input_tokens: pending.offer.max_input_tokens,
            max_output_tokens: pending.offer.max_output_tokens,
            enabled: pending.offer.enabled
          }
          const modelId = pending.offer.model_id
          if (modelId.startsWith('new:')) {
            return {
              ...base,
              model_slug: modelId.slice(4),
              model_display_name: pending.displayName,
              employee_cache_write_flat_price: pending.offer.new_employee_cache_write_flat_price ?? null,
              ...Object.fromEntries(cacheWriteTtls.map(ttl => [`employee_cache_write_${ttl}_price`, pending.offer[`employee_cache_write_${ttl}_price`] ?? null]))
            }
          }
          return { ...base, model_id: modelId }
        })
        await supply.workspaceSupplyImportProviderCatalog({ provider_id: saved.id, models: entries }, false)
        await load()
        resetCreateCatalogState()
        setProviderDraft(null)
        setProviderSnapshot(null)
        showToast(
          copy(
            `已创建供应商并导入 ${entries.length} 个模型`,
            `Created the provider and imported ${entries.length} models`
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
      await supply.workspaceSupplyUpsertProvider(
        {
          id: provider.id,
          name: provider.name,
          slug: provider.slug,
          base_urls: providerBaseURLs(provider),
          enabled
        },
        { error: false }
      )
    } catch (cause) {
      patchProvider(provider.id, { enabled: !enabled })
      setOperationError(copy('操作失败，已回滚：', 'Failed, rolled back: ') + requestReason(cause, copy))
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
  }

  async function submitCredit() {
    if (saving) return
    if (!creditProvider) {
      setDialogError(copy('请选择供应商。', 'Select a provider.'))
      return
    }
    if (!isPositiveDecimal(creditAmount) || !/^\d+(\.\d{1,2})?$/.test(creditAmount)) {
      setDialogError(copy('请输入大于零、最多两位小数的 USD 金额。', 'Enter a positive USD amount with at most 2 decimals.'))
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      await supply.workspaceSupplyCreditProvider(
        {
          provider_id: creditProvider.id,
          amount: creditAmount,
          idempotency_key: creditKey
        },
        { error: false }
      )
      await load()
      setCreditProvider(null)
      setCreditOpen(false)
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  // ─── Offer / model mutations ───────────────────────────────────────────

  async function saveOfferWeight(modelId: string, offer: Offer, weight: number) {
    if (offer.max_billable_input_tokens === undefined || offer.cache_write_pricing_contract === undefined || offer.cache_write_flat_price === undefined) {
      setOperationError(copy('未读取完整报价配置，不能安全保存权重。', 'Offer configuration was not fully loaded; weight cannot be saved safely.'))
      return
    }
    patchOffer(modelId, offer.id, { weight })
    try {
      // Weight-only saves reuse the offer upsert; silence its generic
      // "offer saved" toast and confirm the field that actually changed.
      await supply.workspaceSupplyUpsertOffer({ ...offerDraftFrom(offer), weight }, false)
      toastSuccess(copy('权重已保存', 'Weight saved'))
    } catch (cause) {
      patchOffer(modelId, offer.id, { weight: offer.weight })
      setOperationError(
        copy('权重保存失败，已回滚：', 'Weight save failed, rolled back: ') + requestReason(cause, copy)
      )
    }
  }

  async function setOfferEnabled(modelId: string, offer: Offer, enabled: boolean) {
    patchOffer(modelId, offer.id, { enabled })
    try {
      await supply.workspaceSupplySetOfferEnabled({ id: offer.id, enabled }, { error: false })
    } catch (cause) {
      patchOffer(modelId, offer.id, { enabled: !enabled })
      setOperationError(copy('操作失败，已回滚：', 'Failed, rolled back: ') + requestReason(cause, copy))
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
        await realSupply.workspaceSupplyDeleteOffer(offer.id, { error: false })
      }
      await load()
      setRemoveOfferTarget(null)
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
      await realSupply.workspaceSupplyDeleteProvider(deleteProviderTarget.id, { error: false })
      await load()
      setDeleteProviderTarget(null)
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
      await realSupply.workspaceSupplyDeleteModel(deleteModelTarget.id, { error: false })
      await load()
      setDeleteModelTarget(null)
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
          await realSupply.workspaceSupplyDeleteOffer(offer.id, false)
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

  // Reveal/copy share one fetch: the backend decrypts the stored credential
  // on demand; the console never receives it with the provider list.
  async function fetchProviderKey(): Promise<string | null> {
    if (!providerDraft?.id) return null
    try {
      const { api_key } = await supply.workspaceSupplyProviderKey({
        provider_id: providerDraft.id
      })
      setRevealedKey(api_key)
      return api_key
    } catch (cause) {
      setOperationError(requestError(cause, copy))
      return null
    }
  }

  async function toggleRevealKey() {
    if (keyRevealed) {
      setKeyRevealed(false)
      return
    }
    if (revealedKey === null) {
      const key = await fetchProviderKey()
      if (key === null) return
      if (!key) {
        showToast(copy('该供应商尚未配置密钥', 'No API key configured for this provider'), 'info')
        return
      }
    }
    setKeyRevealed(true)
  }

  async function copyCurrentKey() {
    let key = revealedKey
    if (key === null) {
      key = await fetchProviderKey()
      if (!key) return
    }
    try {
      await navigator.clipboard.writeText(key)
      showToast(copy('密钥已复制', 'Key copied'))
    } catch {
      setOperationError(copy('复制失败，请手动复制', 'Copy failed; copy it manually'))
    }
  }

  function validateOfferDraft(draft: OfferDraftState): string | null {
    if (!draft.id && !draft.model_id) return copy('请选择模型。', 'Select a model.')
    if (
      !draft.id &&
      draft.model_id === 'new:' &&
      !(draft.new_display_name && draft.new_display_name.trim())
    )
      return copy('请选择已有模型，或输入名称以新建模型。', 'Pick an existing model or type a name to create one.')
    if (!draft.provider_id) return copy('请选择供应商。', 'Select a provider.')
    // The pickers are decoupled, so a duplicate (model, provider) pair can be
    // assembled; reject it here with a named message instead of letting the
    // backend hit the UNIQUE (model_id, provider_id) constraint.
    if (!draft.id && draft.model_id && draft.model_id !== 'new:') {
      const duplicate = models.find(
        item =>
          item.id === draft.model_id &&
          item.offers?.some(offer => offer.provider_id === draft.provider_id)
      )
      if (duplicate) {
        return copy(
          `「${duplicate.display_name}」已由该供应商供应，请在列表中编辑现有报价。`,
          `"${duplicate.display_name}" is already supplied by this provider; edit the existing offer instead.`
        )
      }
    }
    if (!draft.upstream_model.trim()) return copy('请填写上游模型名。', 'Enter the upstream model.')
    if (draft.id && draft.provider_id !== PENDING_PROVIDER_ID && (draft.max_billable_input_tokens === undefined || draft.cache_write_pricing_contract === undefined || draft.cache_write_flat_price === undefined))
      return copy('未读取完整报价配置，不能安全保存。', 'Offer configuration was not fully loaded; saving is disabled.')
    if (draft.cache_write_flat_price != null && !isNonNegativeDecimal(draft.cache_write_flat_price)) return copy('文本缓存写价格式无效。', 'Invalid text cache-write price.')
    if (cacheWriteTtls.some(ttl => {
      const price = draft[`cache_write_${ttl}_price`]
      return price != null && !isNonNegativeDecimal(price)
    })) return copy('分档缓存写价格式无效。', 'Invalid tiered cache-write price.')
    if (draft.cache_write_price != null && !isNonNegativeDecimal(draft.cache_write_price))
      return copy('缓存写入价格必须为非负十进制，且不能有多余前导零。', 'Cache-write price must be a non-negative decimal without leading zeros.')
    const provider = providers.find(item => item.id === draft.provider_id)
    const inferred = draft.provider_id === PENDING_PROVIDER_ID && providerDraft
      ? derivedOfferProtocols(providerDraft.base_urls, draft.upstream_model)
      : provider ? derivedOfferProtocols(providerBaseURLs(provider), draft.upstream_model) : []
    const actualProtocols = draft.protocols?.length ? draft.protocols : inferred
    if (draft.cache_write_pricing_contract && draft.cache_write_pricing_contract !== 'flat_total_v1' && draft.cache_write_pricing_contract !== 'ttl_split_v1')
      return copy('未知的缓存写入计价合同，不能安全保存。', 'Unknown cache-write pricing contract; saving is disabled.')
    if (draft.cache_write_pricing_contract === 'ttl_split_v1') {
      const retail = draft.model_id.startsWith('new:') ? draft : models.find(item => item.id === draft.model_id)
      if (!retail || !ttlPricesValid(actualProtocols, draft, retail)) return copy('分时长计价需要实际 Anthropic 或 Responses 上游对应档位的采购和零售价，0 有效；不支持 Chat 上游。', 'Tiered pricing requires purchase and retail prices for every actual Anthropic or Responses upstream tier; 0 is valid. Chat upstream is unsupported.')
    }
    if (draft.cache_write_pricing_contract === 'flat_total_v1') {
      if (!actualProtocols.includes('openai_chat_completions')) return copy('固定总价仅支持 OpenAI Chat Completions 上游。', 'Flat pricing requires OpenAI Chat Completions upstream.')
      const model = models.find(item => item.id === draft.model_id)
      const retail = model?.employee_cache_write_flat_price ?? (draft.model_id.startsWith('new:') ? draft.new_employee_cache_write_flat_price : undefined)
      if (draft.cache_write_flat_price == null || retail == null || !isNonNegativeDecimal(retail)) return copy('统一单价需要明确的采购及零售缓存写价；0 有效，留空不可用。', 'Flat pricing requires explicit purchase and retail cache-write prices; 0 is valid, blank is not.')
    }
    if (actualProtocols.some(protocol => protocol === 'openai_decisions' || protocol === 'typesafe_systemone')) {
      const selectedModel = models.find(item => item.id === draft.model_id)
      const modalities = draft.model_id.startsWith('new:') ? draft.new_modalities : selectedModel?.modalities
      if (draft.provider_id !== PENDING_PROVIDER_ID && !normalizeModalities(modalities).includes('text'))
        return copy('决策模型必须支持文本模态。', 'Decision models must support text modality.')
      if (!Number.isSafeInteger(draft.max_billable_input_tokens) || (draft.max_billable_input_tokens ?? 0) <= 0 || !/^0+(\.0+)?$/.test(draft.output_price))
        return copy('决策协议需要正整数计费输入上限及零采购输出价。', 'Decision protocols require a positive billable input limit and zero purchase output price.')
      const model = models.find(item => item.id === draft.model_id)
      const retailOutput = model?.employee_output_price ?? (draft.model_id.startsWith('new:') ? '0' : undefined)
      if (retailOutput === undefined || !/^0+(\.0+)?$/.test(retailOutput))
        return copy('决策模型的零售输出价必须为零。', 'Decision models require zero retail output price.')
      if (actualProtocols.includes('openai_decisions')) {
        const retailWrite = model?.employee_cache_write_price ?? (draft.model_id.startsWith('new:') ? (draft.provider_id === PENDING_PROVIDER_ID ? draft.cache_write_price : draft.new_employee_cache_write_price) : undefined)
        if (draft.cache_write_price == null || retailWrite == null || !isNonNegativeDecimal(retailWrite))
          return copy('OpenAI Decisions 需要明确的采购和零售 30 分钟缓存写入价。', 'OpenAI Decisions requires explicit purchase and retail 30-minute cache-write prices.')
      }
    }

    if (
      !draft.id &&
      draft.model_id === 'new:' &&
      !(draft.new_modalities && draft.new_modalities.length > 0)
    )
      return copy('请至少选择一种模态。', 'Select at least one modality.')
    if (![draft.input_price, draft.output_price, draft.cached_input_price].every(isNonNegativeDecimal))
      return copy('采购价必须为非负十进制，且不能有多余前导零。', 'Procurement prices must be non-negative decimals without leading zeros.')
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
      let modelId = offerDraft.model_id
      // The manual-add path resolves the `new:` placeholder into a fresh
      // logical model; its slug derives from the typed name, falling back to
      // the upstream model name.
      if (modelId === 'new:') {
        const displayName = offerDraft.new_display_name?.trim() || offerDraft.upstream_model.trim()
        const slug = sanitizeSlug(displayName)
        if (models.some(model => model.slug === slug)) {
          setDialogError(copy(`模型标识 ${slug} 已存在，请在「模型」中搜索并选择该模型。`, `Model slug ${slug} already exists; search for it in "Model" and pick it instead.`))
          return
        }
        const {new_display_name:_name, new_modalities, new_employee_cache_write_price, new_employee_cache_write_flat_price, employee_cache_write_5m_price, employee_cache_write_1h_price, employee_cache_write_30m_price, employee_cache_write_12h_price, model_id:_id, provider_id, id:_offerId, ...offer} = offerDraft
        await supply.workspaceSupplyImportProviderCatalog({provider_id, models:[{
          ...offer, model_slug:slug, model_display_name:displayName,
          model_modalities:new_modalities?.length ? new_modalities : ['text'],
          employee_input_price:'0', employee_output_price:'0', employee_cached_input_price:'0',
          employee_cache_write_price:new_employee_cache_write_price ?? null,
          employee_cache_write_flat_price:new_employee_cache_write_flat_price ?? null,
          employee_cache_write_5m_price:employee_cache_write_5m_price ?? null,
          employee_cache_write_1h_price:employee_cache_write_1h_price ?? null,
          employee_cache_write_30m_price:employee_cache_write_30m_price ?? null,
          employee_cache_write_12h_price:employee_cache_write_12h_price ?? null
        }]}, {error:false})
        await load()
        setOfferDraft(null)
        return
      }
      // UI-only fields never reach the offer payload.
      const { new_display_name: _newName, new_modalities: _newModalities, new_employee_cache_write_price: _newWrite, new_employee_cache_write_flat_price: _newFlat, employee_cache_write_5m_price: _r5, employee_cache_write_1h_price: _r1, employee_cache_write_30m_price: _r30, employee_cache_write_12h_price: _r12, ...payload } = offerDraft
      await supply.workspaceSupplyUpsertOffer({ ...payload, model_id: modelId }, { error: false })
      await load()
      setOfferDraft(null)
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  // The standalone model dialog is edit-only now: creation goes through the
  // shared offer dialog (openCreateModel), which can also add first supply.
  async function submitModel() {
    if (!modelDraft || saving) return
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
      setDialogError(copy('调用价格必须为非负十进制，且不能有多余前导零。', 'Calling prices must be non-negative decimals without leading zeros.'))
      return
    }
    if (modelDraft.employee_cache_write_flat_price != null && !isNonNegativeDecimal(modelDraft.employee_cache_write_flat_price)) { setDialogError(copy('文本缓存写价格式无效。', 'Invalid text cache-write price.')); return }
    if (modelDraft.employee_cache_write_price != null && !isNonNegativeDecimal(modelDraft.employee_cache_write_price)) {
      setDialogError(copy('缓存写入价格必须为非负十进制，且不能有多余前导零。', 'Cache-write price must be a non-negative decimal without leading zeros.'))
      return
    }
    const storedModel = models.find(item => item.id === modelDraft.id)
    if (!storedModel || !Array.isArray(storedModel.offers)) {
      setDialogError(copy('未读取模型报价，无法安全校验。', 'Model offers were not loaded; validation cannot be completed.'))
      return
    }
    for (const ttl of cacheWriteTtls) {
      const price = modelTtlDraft[`employee_cache_write_${ttl}_price`]
      if (price != null && !isNonNegativeDecimal(price)) { setDialogError(copy('分档缓存写价格式无效。', 'Invalid tiered cache-write price.')); return }
      if (price === null && ttlRetailClearUnsafe(storedModel.offers, ttl)) { setDialogError(copy('已有分档报价或报价合同未知，无法清空该零售价。', 'An active tiered offer or unknown contract prevents clearing this retail price.')); return }
    }
    const flatWriteEdit = flatRetailEdit(modelDraft.employee_cache_write_flat_price, modelFlatWriteTouched)
    const flatClearIssue = flatRetailClearIssue(storedModel.offers, flatWriteEdit)
    if (flatClearIssue) {
      setDialogError(flatClearIssue === 'required' ? copy('已有统一单价报价，不能清空文本缓存写入零售价；0 有效。请先关闭相关报价的统一单价。', 'A flat-priced offer requires a text cache-write retail price; 0 is valid. Disable flat pricing on the affected offers before clearing it.') : copy('报价计价合同未加载，无法安全清空文本缓存写入零售价。', 'Offer pricing contracts were not loaded; the text cache-write retail price cannot be cleared safely.'))
      return
    }
    const issue = decisionModelIssue({ offers: storedModel.offers, modalities: modelDraft.modalities ?? [], outputPrice: modelDraft.employee_output_price, cacheWritePrice: modelDraft.employee_cache_write_price === undefined ? storedModel.employee_cache_write_price : modelDraft.employee_cache_write_price })
    if (issue) {
      setDialogError(issue === 'text' ? copy('已有决策报价的模型必须支持文本。', 'Models with decision offers must support text.') : issue === 'output' ? copy('已有决策报价的模型零售输出价必须为零。', 'Models with decision offers require zero retail output price.') : copy('已有 OpenAI Decisions 报价，必须设置零售缓存写入价。', 'OpenAI Decisions offers require a retail cache-write price.'))
      return
    }
    if (!modelDraft.modalities || modelDraft.modalities.length === 0) {
      setDialogError(copy('请至少选择一种模态。', 'Select at least one modality.'))
      return
    }
    setSaving(true)
    setDialogError(null)
    try {
      const { employee_cache_write_flat_price: _flatPrice, ...otherFields } = modelDraft
      await supply.workspaceSupplyUpsertModel({ ...otherFields, ...modelTtlDraft, ...(flatWriteEdit !== undefined ? { employee_cache_write_flat_price: flatWriteEdit } : {}) }, { error: false })
      await load()
      setModelDraft(null)
    } catch (cause) {
      setOperationError(requestError(cause, copy))
    } finally {
      setSaving(false)
    }
  }

  // The supply-models "New model" entry opens the exact same offer dialog as
  // the provider drawer's manual add — just without a pre-picked provider.
  function openCreateModel() {
    setDialogError(null)
    setPendingEditKey(null)
    setOfferDraft({ ...emptyOffer('') })
  }

  // A row action passes its provider so the dialog opens preselected; the
  // header entry opens it with the picker (auto-selecting a lone provider).
  function openCreditDialog(provider?: Provider) {
    setCreditProvider(provider ?? (providers.length === 1 ? providers[0] : null))
    setCreditAmount('')
    setCreditKey(createRandomUUID())
    setDialogError(null)
    setCreditOpen(true)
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
      setOperationError(copy('刷新失败：', 'Refresh failed: ') + requestReason(cause, copy))
    }
  }

  const templateSupportsBalance = useCallback(
    (vendor?: string) => templates.some(template => template.key === vendor && template.balance_query),
    [templates]
  )

  // Probes the template-declared upstream balance; when the upstream reports
  // more than the recorded balance, the top-up dialog opens prefilled with the
  // exact gap so confirming completes the sync through the audited ledger.
  async function probeUpstreamBalance(provider: Provider) {
    if (probingBalanceId) return
    setProbingBalanceId(provider.id)
    try {
      const probed = await realSupply.workspaceSupplyBalanceProbe({
        provider_id: provider.id
      })
      const total = Number(probed.total)
      if (!Number.isFinite(total)) throw new Error('invalid amount')
      if (probed.currency !== 'USD') {
        showToast(
          copy(
            `上游余额为 ${probed.total} ${probed.currency}，请折算成 USD 后充值同步。`,
            `Upstream balance is ${probed.total} ${probed.currency}; convert it to USD before syncing.`
          )
        )
        return
      }
      const current = Number(provider.available_balance)
      const delta = Math.round((total - current) * 100) / 100
      // Multi-currency accounts (DeepSeek CNY + USD) surface the other
      // currencies so a zero chosen entry does not hide live funds.
      const alternativeNote = probed.alternatives
        .map(entry => `${entry.total} ${entry.currency}`)
        .join(' / ')
      if (delta === 0) {
        showToast(
          copy(
            `上游余额 $${formatPrice(probed.total)}，与登记余额一致，无需更新。`,
            `Upstream balance $${formatPrice(probed.total)} matches the recorded balance; nothing to update.`
          )
        )
        return
      }
      // Any mismatch (either direction) asks before syncing, so the user sees
      // the exact upstream amount, the recorded one and the signed delta.
      setBalanceSync({
        provider,
        upstream: probed.total,
        current: provider.available_balance,
        delta,
        note: alternativeNote,
        key: createRandomUUID()
      })
    } catch (cause) {
      setOperationError(copy('余额查询失败：', 'Balance query failed: ') + requestReason(cause, copy))
    } finally {
      setProbingBalanceId('')
    }
  }

  async function fillDraftBalance(provider: Provider) {
    if (probingBalanceId) return
    const generation = requestGeneration.current
    setProbingBalanceId(provider.id)
    try {
      const probed = await realSupply.workspaceSupplyBalanceProbe({ provider_id: provider.id })
      if (!mounted.current || requestGeneration.current !== generation) return
      if (probed.currency !== 'USD') {
        setProviderError(copy(`上游余额为 ${probed.total} ${probed.currency}，请折算为 USD 后填写。`, `Upstream balance is ${probed.total} ${probed.currency}; convert it to USD before entering it.`))
        return
      }
      if (!isNonNegativeDecimal(probed.total)) throw new Error('invalid amount')
      setDraftBalance(probed.total)
      setBalanceKey(createRandomUUID())
      setProviderError(null)
      if (probed.alternatives.length > 0) {
        const others = probed.alternatives.map(entry => `${entry.total} ${entry.currency}`).join(' / ')
        showToast(copy(`已填入 USD 余额；其他币种：${others}。`, `USD balance filled; other currencies: ${others}.`), 'info')
      }
    } catch (cause) {
      if (!mounted.current || requestGeneration.current !== generation) return
      setProviderError(copy('余额查询失败：', 'Balance query failed: ') + requestReason(cause, copy))
    } finally {
      if (mounted.current && requestGeneration.current === generation) setProbingBalanceId('')
    }
  }

  // Fills the top-up amount with the exact gap to the upstream balance, so a
  // manual credit only needs one confirm after the query.
  async function autoFillCreditAmount() {
    if (!creditProvider || probingBalanceId) return
    setProbingBalanceId(`credit-${creditProvider.id}`)
    try {
      const probed = await realSupply.workspaceSupplyBalanceProbe({
        provider_id: creditProvider.id
      })
      const total = Number(probed.total)
      if (!Number.isFinite(total)) throw new Error('invalid amount')
      if (probed.currency !== 'USD') {
        showToast(
          copy(
            `上游余额为 ${probed.total} ${probed.currency}，请折算成 USD 后填写。`,
            `Upstream balance is ${probed.total} ${probed.currency}; convert it to USD first.`
          )
        )
        return
      }
      const delta = Math.round((total - Number(creditProvider.available_balance)) * 100) / 100
      if (delta <= 0) {
        showToast(
          copy(
            `上游余额 $${formatPrice(probed.total)}，不高于登记余额，无需充值。`,
            `Upstream balance $${formatPrice(probed.total)} is not above the recorded balance; no top-up needed.`
          )
        )
        return
      }
      setCreditAmount(delta.toFixed(2))
      showToast(
        copy(
          `已填入差额 $${delta.toFixed(2)}（上游余额 $${formatPrice(probed.total)}）。`,
          `Filled the $${delta.toFixed(2)} gap (upstream $${formatPrice(probed.total)}).`
        )
      )
    } catch (cause) {
      setOperationError(copy('余额查询失败：', 'Balance query failed: ') + requestReason(cause, copy))
    } finally {
      setProbingBalanceId('')
    }
  }

  // Confirms the balance sync: the signed delta lands as an 'adjustment'
  // ledger entry, so the recorded balance ends exactly at the upstream amount.
  async function confirmBalanceSync() {
    if (!balanceSync || syncingBalance) return
    setSyncingBalance(true)
    setSyncError(null)
    try {
      await realSupply.workspaceSupplyAdjustProvider(
        {
          provider_id: balanceSync.provider.id,
          // The exact decimal string from the probe; the server derives the
          // signed delta atomically, so no client-side rounding can overshoot.
          target_balance: balanceSync.upstream,
          idempotency_key: balanceSync.key
        },
        { success: false, error: false }
      )
      await load()
      setBalanceSync(null)
      showToast(
        copy(
          `余额已同步为 $${formatPrice(balanceSync.upstream)}`,
          `Balance synced to $${formatPrice(balanceSync.upstream)}`
        )
      )
    } catch (cause) {
      setSyncError(requestError(cause, copy))
    } finally {
      setSyncingBalance(false)
    }
  }

  // Draft-mode probe for the create drawer: nothing is persisted yet, so the
  // draft credentials are sent directly and only reported back as a toast.
  async function probeDraftBalance(vendor: string, baseURL: string, apiKey: string) {
    if (probingBalanceId) return
    setProbingBalanceId('draft')
    try {
      const probed = await realSupply.workspaceSupplyBalanceProbe({
        vendor,
        base_url: baseURL,
        api_key: apiKey
      })
      const total = Number(probed.total)
      if (!Number.isFinite(total)) throw new Error('invalid amount')
      if (probed.currency !== 'USD') {
        showToast(
          copy(
            `上游余额为 ${probed.total} ${probed.currency}，请折算成 USD 后在创建完成时登记。`,
            `Upstream balance is ${probed.total} ${probed.currency}; convert it to USD after creating.`
          )
        )
        return
      }
      showToast(
        copy(
          `上游余额 $${formatPrice(probed.total)}（USD）。创建供应商后可通过“充值”把登记余额同步到该值。`,
          `Upstream balance $${formatPrice(probed.total)} USD. After creating, top up to sync the recorded balance.`
        )
      )
    } catch (cause) {
      setOperationError(copy('余额查询失败：', 'Balance query failed: ') + requestReason(cause, copy))
    } finally {
      setProbingBalanceId('')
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
    const setKey = matched
      .map(model => model.id)
      .sort()
      .join('|')
    if (modelOrderCache.current.key !== setKey) {
      const enabledCount = (model: Model) => model.offers.filter(offer => offer.enabled).length
      modelOrderCache.current = {
        key: setKey,
        ids: [...matched]
          .sort(
            (left, right) =>
              enabledCount(right) - enabledCount(left) || left.slug.localeCompare(right.slug)
          )
          .map(model => model.id)
      }
    }
    const byId = new Map(matched.map(model => [model.id, model]))
    return modelOrderCache.current.ids
      .map(id => byId.get(id))
      .filter((model): model is Model => Boolean(model))
  }, [models, modelSearch, providerFilter])

  // Filter changes restart both pagers from the first page.
  useEffect(() => {
    setProviderPage(1)
  }, [providerSearch, protocolFilter])
  useEffect(() => {
    setModelPage(1)
  }, [modelSearch, providerFilter])

  // Clamp to the last page when the filtered set shrinks.
  const providerPageCount = Math.max(1, Math.ceil(filteredProviders.length / providerPageSize))
  const activeProviderPage = Math.min(providerPage, providerPageCount)
  const pagedProviders = filteredProviders.slice(
    (activeProviderPage - 1) * providerPageSize,
    activeProviderPage * providerPageSize
  )
  const modelPageCount = Math.max(1, Math.ceil(filteredModels.length / modelPageSize))
  const activeModelPage = Math.min(modelPage, modelPageCount)
  const pagedModels = filteredModels.slice(
    (activeModelPage - 1) * modelPageSize,
    activeModelPage * modelPageSize
  )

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
            <>
              {/* Frequent supply actions live outside the table so they stay
                  reachable without opening a row's "More" menu; both target a
                  provider chosen inside their dialogs. */}
              <Tooltip
                content={
                  providers.length === 0
                    ? copy('先创建一个供应商。', 'Create a provider first.')
                    : copy('为供应商登记充值余额。', 'Record a balance top-up for a provider.')
                }>
                <span>
                  <Button
                    appearance="secondary"
                    icon={<Wallet />}
                    disabled={providers.length === 0}
                    onClick={() => openCreditDialog()}>
                    {copy('充值', 'Top up')}
                  </Button>
                </span>
              </Tooltip>
              <Tooltip
                content={
                  providers.length === 0
                    ? copy('先创建并启用一个供应商。', 'Create and enable a provider first.')
                    : copy('从供应商目录导入模型。', 'Import models from a provider catalog.')
                }>
                <span>
                  <Button
                    appearance="secondary"
                    icon={<Download />}
                    disabled={providers.length === 0}
                    onClick={() => setCatalogWizard({ open: true })}>
                    {copy('导入模型', 'Import models')}
                  </Button>
                </span>
              </Tooltip>
              <Button appearance="primary" icon={<Plus />} onClick={openCreateProvider}>
                {copy('新建供应商', 'Add provider')}
              </Button>
            </>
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
                    {copy('从上游获取', 'Fetch from upstream')}
                  </Button>
                </span>
              </Tooltip>
            </>
          ) : null
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-6">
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
              <ConsolePanel>
                <div className="flex flex-wrap items-center gap-3">
                <Dropdown
                  aria-label={copy('供应商', 'Provider')}
                  className="h-9"
                  selectedOptions={[ledgerFilter]}
                  value={
                    ledgerFilter === 'all'
                      ? copy('全部供应商', 'All providers')
                      : (providerById.get(ledgerFilter)?.name ?? ledgerFilter)
                  }
                  onOptionSelect={(_, data) => {
                    setLedgerFilter(data.optionValue ?? 'all')
                    setLedgerPage(1)
                  }}>
                  <Option value="all">{copy('全部供应商', 'All providers')}</Option>
                  {providers.map(provider => (
                    <Option key={provider.id} value={provider.id}>
                      {provider.name}
                    </Option>
                  ))}
                </Dropdown>
                <DateTimeRangePicker
                  presets={['1h', '1d', '7d', '30d']}
                  value={ledgerTimeRange}
                  onChange={value => {
                    setLedgerTimeRange(value)
                    setLedgerPage(1)
                  }}
                />
                <Text size={200} className="text-ui-muted-foreground">
                  {copy(`共 ${filteredLedger.length} 条流水`, `${filteredLedger.length} entries`)}
                </Text>
                </div>
              </ConsolePanel>
              <ConsolePanel style={panelStyle}>
                <LedgerTable
                  entries={pagedLedger}
                  providers={providerById}
                  loading={loading}
                  copy={copy}
                  emptyLabel={
                    ledger.length === 0
                      ? copy('暂无余额流水。', 'No balance entries.')
                      : copy(
                          '当前筛选范围内没有流水。',
                          'No ledger entries match these filters.'
                        )
                  }
                />
                <TablePager
                  page={ledgerPageSafe}
                  pageSize={ledgerPageSize}
                  pageSizeOptions={[10, 20]}
                  total={filteredLedger.length}
                  unitLabel={{ zh: '条流水', en: 'entries' }}
                  onPage={setLedgerPage}
                  onPageSize={setLedgerPageSize}
                  onRefresh={() => void load()}
                  isRefreshing={loading}
                />
              </ConsolePanel>
            </>
          ) : mode === 'providers' ? (
            <>
              <ConsolePanel>
                <div className="flex flex-wrap items-center gap-3">
                <SearchBox
                  className="w-64"
                  placeholder={copy('搜索名称或标识', 'Search name or slug')}
                  value={providerSearch}
                  onChange={(_, data) => setProviderSearch(data.value)}
                />
                <Dropdown
                  aria-label={copy('协议', 'Protocol')}
                  className="h-9"
                  selectedOptions={[protocolFilter]}
                  value={
                    protocolFilter === 'all'
                      ? copy('全部协议', 'All protocols')
                      : PROTOCOL_FAMILY_LABEL[protocolFilter]
                  }
                  onOptionSelect={(_, data) =>
                    setProtocolFilter(
                      (data.optionValue ?? 'all') as 'all' | realSupply.ProviderProtocolFamily
                    )
                  }>
                  <Option value="all">{copy('全部协议', 'All protocols')}</Option>
                  {providerEndpointFields.map(({ key }) => (
                    <Option key={key} value={key}>
                      {PROTOCOL_FAMILY_LABEL[key]}
                    </Option>
                  ))}
                </Dropdown>
                </div>
              </ConsolePanel>
              <ConsolePanel style={panelStyle}>
                <ProvidersTable
                  providers={pagedProviders}
                  offerCounts={offerCounts}
                  loading={loading}
                  searching={providerSearch.trim() !== '' || protocolFilter !== 'all'}
                  canManage={canManage}
                  copy={copy}
                  onEdit={openEditProvider}
                  onCredit={provider => openCreditDialog(provider)}
                  onCatalog={provider =>
                    setCatalogWizard({ open: true, providerId: provider.id })
                  }
                  onLedger={provider => setLedgerProviderId(provider.id)}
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
                  onProbeBalance={provider => void probeUpstreamBalance(provider)}
                  canProbeBalance={provider =>
                    !USE_SUPPLY_MOCK && templateSupportsBalance(provider.vendor)
                  }
                  probingBalanceId={probingBalanceId}
                  onCreate={openCreateProvider}
                />
                <TablePager
                  page={activeProviderPage}
                  pageSize={providerPageSize}
                  pageSizeOptions={[10, 20]}
                  total={filteredProviders.length}
                  unitLabel={{ zh: '家供应商', en: 'providers' }}
                  onPage={setProviderPage}
                  onPageSize={setProviderPageSize}
                />
              </ConsolePanel>
            </>
          ) : (
            <>
              <ConsolePanel>
                <div className="flex flex-wrap items-center gap-3">
                <SearchBox
                  className="w-64"
                  placeholder={copy('搜索模型', 'Search models')}
                  value={modelSearch}
                  onChange={(_, data) => setModelSearch(data.value)}
                />
                <Dropdown
                  aria-label={copy('供应商', 'Provider')}
                  className="h-9"
                  selectedOptions={[providerFilter]}
                  value={
                    providerFilter === 'all'
                      ? copy('全部供应商', 'All providers')
                      : (providerById.get(providerFilter)?.name ?? providerFilter)
                  }
                  onOptionSelect={(_, data) => {
                    const next = data.optionValue ?? 'all'
                    // Keep the URL in sync so sidebar highlighting stays on
                    // "Supply models" and the filter survives a reload.
                    navigate(
                      next === 'all'
                        ? '/workspace/supply-models'
                        : `/workspace/supply-models?provider=${encodeURIComponent(next)}`
                    )
                  }}>
                  <Option value="all">{copy('全部供应商', 'All providers')}</Option>
                  {providers.map(provider => (
                    <Option key={provider.id} value={provider.id}>
                      {provider.name}
                    </Option>
                  ))}
                </Dropdown>
                {providerFilter !== 'all' ? (
                  <Button
                    appearance="subtle"
                    size="small"
                    onClick={() => navigate('/workspace/supply-models')}>
                    {copy('清除筛选', 'Clear filter')}
                  </Button>
                ) : null}
                </div>
              </ConsolePanel>
              <ConsolePanel style={panelStyle}>
                <ModelsTable
                  models={pagedModels}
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
                    setModelTtlDraft({})
                    setModelFlatWriteTouched(false)
                    setModelProtocolValue(model.exposed_protocols ?? null)
                    setModelDraft({
                      id: model.id,
                      slug: model.slug,
                      display_name: model.display_name,
                      context_window: model.context_window ?? 0,
                      employee_input_price: model.employee_input_price,
                      employee_output_price: model.employee_output_price,
                      employee_cached_input_price: model.employee_cached_input_price,
                      ...(model.employee_cache_write_price !== undefined ? { employee_cache_write_price: model.employee_cache_write_price } : {}),
                      ...(model.employee_cache_write_flat_price !== undefined ? { employee_cache_write_flat_price: model.employee_cache_write_flat_price } : {}),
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
                <TablePager
                  page={activeModelPage}
                  pageSize={modelPageSize}
                  pageSizeOptions={[10, 20]}
                  total={filteredModels.length}
                  unitLabel={{ zh: '个模型', en: 'models' }}
                  onPage={setModelPage}
                  onPageSize={setModelPageSize}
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
            </DrawerHeader>
            <DrawerBody>
              <div className="flex flex-col gap-6">
                <DialogError error={providerError} copy={copy} />

                {/* Basics: name and enable switch. */}
                <section className="flex flex-col gap-3">
                  <Text weight="semibold">{copy('基本信息', 'Basics')}</Text>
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
                    <Field label={copy('余额（USD）', 'Balance (USD)')}>
                      <div className="flex items-center gap-2">
                        <Input
                          className="min-w-0 flex-1"
                          inputMode="decimal"
                          disabled={probingBalanceId !== '' || saving}
                          value={draftBalance}
                          onChange={(_, data) => {
                            setDraftBalance(data.value)
                            setBalanceKey(createRandomUUID())
                          }}
                        />
                        {templateSupportsBalance(
                          providerById.get(providerDraft.id)?.vendor
                        ) ? (
                          <Button
                            appearance="secondary"
                            disabled={probingBalanceId !== '' || saving}
                            icon={
                              <RefreshCw
                                className={
                                  probingBalanceId === providerDraft.id ? 'animate-spin' : undefined
                                }
                              />
                            }
                            onClick={() => {
                              const provider = providerDraft.id
                                ? providerById.get(providerDraft.id)
                                : undefined
                              if (provider) void fillDraftBalance(provider)
                            }}>
                            {copy('查询上游余额', 'Query upstream')}
                          </Button>
                        ) : null}
                      </div>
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
                      label={copy('ApiKey', 'ApiKey')}
                      validationState={providerFieldErrors.apiKey ? 'error' : undefined}
                      validationMessage={providerFieldErrors.apiKey}>
                      {replacingKey || !providerById.get(providerDraft.id)?.api_key_configured ? (
                        <div className="flex items-center gap-1.5">
                          <Input
                            type="password"
                            autoComplete="new-password"
                            className="flex-1"
                            placeholder={
                              providerById.get(providerDraft.id)?.api_key_configured
                                ? copy('输入新的 ApiKey', 'Enter the new ApiKey')
                                : copy('输入 ApiKey', 'Enter the ApiKey')
                            }
                            value={providerDraft.api_key ?? ''}
                            onChange={(_, data) =>
                              setProviderDraft({ ...providerDraft, api_key: data.value })
                            }
                          />
                          {replacingKey ? (
                            <Tooltip
                              content={copy('取消更换', 'Cancel replacing')}
                              relationship="label">
                              <Button
                                type="button"
                                appearance="subtle"
                                size="small"
                                aria-label={copy('取消更换', 'Cancel replacing')}
                                icon={<X />}
                                onClick={() => {
                                  setReplacingKey(false)
                                  setProviderDraft({ ...providerDraft, api_key: '' })
                                }}
                              />
                            </Tooltip>
                          ) : null}
                        </div>
                      ) : (
                        <div className="flex items-center gap-1.5">
                          <div className="relative flex-1">
                            <Input
                              readOnly
                              className="pr-10 font-mono"
                              value={
                                keyRevealed && revealedKey
                                  ? revealedKey
                                  : '••••••••••••••••••••'
                              }
                            />
                            <Tooltip
                              content={
                                keyRevealed
                                  ? copy('隐藏密钥', 'Hide key')
                                  : copy('显示密钥', 'Show key')
                              }
                              relationship="label">
                              <button
                                type="button"
                                aria-label={
                                  keyRevealed
                                    ? copy('隐藏密钥', 'Hide key')
                                    : copy('显示密钥', 'Show key')
                                }
                                className="absolute inset-y-0 right-0 flex w-10 cursor-pointer items-center justify-center text-ui-muted-foreground transition-colors hover:text-ui-foreground"
                                onClick={() => void toggleRevealKey()}>
                                {keyRevealed ? (
                                  <EyeOff className="h-4 w-4" />
                                ) : (
                                  <Eye className="h-4 w-4" />
                                )}
                              </button>
                            </Tooltip>
                          </div>
                          <Tooltip content={copy('复制密钥', 'Copy key')} relationship="label">
                            <Button
                              type="button"
                              appearance="subtle"
                              size="small"
                              aria-label={copy('复制密钥', 'Copy key')}
                              icon={<Copy />}
                              onClick={() => void copyCurrentKey()}
                            />
                          </Tooltip>
                          <Tooltip content={copy('更换密钥', 'Replace key')} relationship="label">
                            <Button
                              type="button"
                              appearance="subtle"
                              size="small"
                              aria-label={copy('更换密钥', 'Replace key')}
                              icon={<Replace />}
                              onClick={() => {
                                setKeyRevealed(false)
                                setReplacingKey(true)
                              }}
                            />
                          </Tooltip>
                        </div>
                      )}
                    </Field>
                  ) : (
                    <Field
                      label={copy('ApiKey', 'ApiKey')}
                      required
                      validationState={providerFieldErrors.apiKey ? 'error' : undefined}
                      validationMessage={providerFieldErrors.apiKey}>
                      <div className="flex items-center gap-2">
                        <Input
                          type="password"
                          autoComplete="new-password"
                          className="min-w-0 flex-1"
                          placeholder={createTemplate?.key_hint ?? undefined}
                          value={providerDraft.api_key ?? ''}
                          onChange={(_, data) =>
                            setProviderDraft({ ...providerDraft, api_key: data.value })
                          }
                        />
                        {templateSupportsBalance(
                          providerDraft.vendor ?? createTemplate?.key
                        ) ? (
                          <Button
                            type="button"
                            appearance="secondary"
                            disabled={
                              probingBalanceId !== '' ||
                              !(providerDraft.api_key ?? '').trim() ||
                              !createDraftOpenAiUrl.trim()
                            }
                            icon={
                              <RefreshCw
                                className={
                                  probingBalanceId === 'draft' ? 'animate-spin' : undefined
                                }
                              />
                            }
                            onClick={() =>
                              void probeDraftBalance(
                                providerDraft.vendor ?? createTemplate?.key ?? '',
                                createDraftOpenAiUrl,
                                (providerDraft.api_key ?? '').trim()
                              )
                            }>
                            {copy('查询余额', 'Query balance')}
                          </Button>
                        ) : null}
                      </div>
                    </Field>
                  )}
                  {!providerDraft.id && createTemplate?.docs_url ? (
                    <a
                      href={createTemplate.docs_url}
                      target="_blank"
                      rel="noreferrer"
                      className="self-start text-sm text-ui-primary-text underline">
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
                        <Button
                          type="button"
                          appearance="subtle"
                          size="small"
                          icon={<Plus />}
                          onClick={() => {
                            setDialogError(null)
                            setOfferDraft({
                              ...emptyOffer(''),
                              provider_id: providerDraft.id ?? ''
                            })
                          }}>
                          {copy('手动添加', 'Add manually')}
                        </Button>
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
                        enabled: offer.enabled,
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
                          protocols:
                            pending.offer.protocols && pending.offer.protocols.length > 0
                              ? pending.offer.protocols
                              : derivedOfferProtocols(
                                  providerDraft?.base_urls ?? {},
                                  pending.offer.upstream_model
                                ),
                          inputPrice: pending.offer.input_price,
                          outputPrice: pending.offer.output_price,
                          enabled: pending.offer.enabled,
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
                disabled={saving || probingBalanceId !== ''}
                onClick={requestCloseProvider}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" type="submit" disabled={saving || probingBalanceId !== ''}>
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
                <VendorIcon vendor={template.key} label={template.name} logo={template.logo} />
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
        open={creditOpen}
        title={copy('充值', 'Top up balance')}
        onOpenChange={open => {
          if (open || saving) return
          setCreditProvider(null)
          setCreditOpen(false)
        }}>
        <form
          className="flex flex-col gap-4"
          onSubmit={event => {
            event.preventDefault()
            void submitCredit()
          }}>
          <DialogContent className="grid gap-4">
            <DialogError error={dialogError} copy={copy} />
            <Field label={copy('供应商', 'Provider')} required>
              <Dropdown
                selectedOptions={[creditProvider?.id ?? '']}
                value={
                  creditProvider
                    ? creditProvider.name
                    : ''
                }
                placeholder={copy('选择供应商', 'Select provider')}
                onOptionSelect={(_, data) =>
                  setCreditProvider(
                    providers.find(provider => provider.id === data.optionValue) ?? null
                  )
                }>
                {providers.map(provider => (
                  <Option key={provider.id} value={provider.id}>
                    {provider.name}
                  </Option>
                ))}
              </Dropdown>
            </Field>
            {creditProvider ? (
              <Text size={200} className="text-ui-muted-foreground">
                {copy(
                  `当前余额 $${formatPrice(creditProvider.available_balance)}`,
                  `Current balance $${formatPrice(creditProvider.available_balance)}`
                )}
              </Text>
            ) : null}
            <Field
              label={copy('充值金额（USD）', 'Top-up amount (USD)')}
              required
              hint={copy(
                '仅登记余额，不产生真实付款；充值后该供应商的报价立即恢复选路资格。',
                'Records balance only — no real payment; the provider’s offers rejoin routing right after top-up.'
              )}>
              <div className="flex items-center gap-2">
                <Input
                  inputMode="decimal"
                  className="min-w-0 flex-1"
                  value={creditAmount}
                  onChange={(_, data) => setCreditAmount(data.value)}
                />
                {creditProvider && templateSupportsBalance(creditProvider.vendor) ? (
                  <Button
                    type="button"
                    appearance="secondary"
                    disabled={probingBalanceId !== ''}
                    icon={
                      <RefreshCw
                        className={
                          probingBalanceId === `credit-${creditProvider.id}`
                            ? 'animate-spin'
                            : undefined
                        }
                      />
                    }
                    onClick={() => void autoFillCreditAmount()}>
                    {copy('自动获取', 'Auto-fill')}
                  </Button>
                ) : null}
              </div>
            </Field>
          </DialogContent>
          <DialogActions>
            <Button
              appearance="secondary"
              type="button"
              disabled={saving}
              onClick={() => {
                setCreditProvider(null)
                setCreditOpen(false)
              }}>
              {copy('取消', 'Cancel')}
            </Button>
            <Button appearance="primary" type="submit" disabled={saving}>
              {saving ? copy('充值中…', 'Crediting…') : copy('充值', 'Top up')}
            </Button>
          </DialogActions>
        </form>
      </SupplyDialog>

      {/* Upstream balance sync confirmation: any mismatch asks before applying
          the signed delta as an audited adjustment entry. */}
      <SupplyDialog
        open={balanceSync !== null}
        title={copy('同步上游余额', 'Sync upstream balance')}
        onOpenChange={open => {
          if (open || syncingBalance) return
          setBalanceSync(null)
          setSyncError(null)
        }}>
        <DialogContent className="grid gap-3">
          <DialogError error={syncError} copy={copy} />
          {balanceSync ? (
            <>
              <Text size={300}>
                {copy(
                  '查询到的上游余额与当前登记余额不一致：',
                  'The upstream balance differs from the recorded balance:'
                )}
              </Text>
              <div className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 font-mono text-sm tabular-nums">
                <Text size={300} className="text-ui-muted-foreground">
                  {copy('上游余额', 'Upstream')}
                </Text>
                <Text size={300} weight="semibold">
                  ${formatPrice(balanceSync.upstream)}
                  {balanceSync.note ? (
                    <span className="text-ui-muted-foreground">{` （另有 ${balanceSync.note}）`}</span>
                  ) : null}
                </Text>
                <Text size={300} className="text-ui-muted-foreground">
                  {copy('当前登记', 'Recorded')}
                </Text>
                <Text size={300}>${formatPrice(balanceSync.current)}</Text>
                <Text size={300} className="text-ui-muted-foreground">
                  {copy('差额', 'Delta')}
                </Text>
                <Text
                  size={300}
                  weight="semibold"
                  style={{
                    color:
                      balanceSync.delta > 0
                        ? tokens.colorPaletteGreenForeground2
                        : undefined
                  }}
                  className={balanceSync.delta > 0 ? undefined : 'text-ui-destructive'}>
                  {balanceSync.delta > 0 ? '+' : '-'}${Math.abs(balanceSync.delta).toFixed(2)}
                </Text>
              </div>
              <Text size={300}>
                {copy(
                  '是否将登记余额更新为上游金额？差额会以调账流水记录。',
                  'Update the recorded balance to the upstream amount? The delta is recorded as an adjustment entry.'
                )}
              </Text>
            </>
          ) : null}
        </DialogContent>
        <DialogActions>
          <Button
            appearance="secondary"
            type="button"
            disabled={syncingBalance}
            onClick={() => {
              setBalanceSync(null)
              setSyncError(null)
            }}>
            {copy('取消', 'Cancel')}
          </Button>
          <Button
            appearance="primary"
            type="button"
            disabled={syncingBalance}
            onClick={() => void confirmBalanceSync()}>
            {syncingBalance ? copy('同步中…', 'Syncing…') : copy('更新为上游金额', 'Update to upstream')}
          </Button>
        </DialogActions>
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
                        label={`${model.name}（${model.id}）${model.manufacturer ? ` · ${model.manufacturer}` : ''}`}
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
        autoFocus={false}
        title={
          pendingEdit
            ? copy('编辑待导入报价', 'Edit staged offer')
            : offerDraft?.id
              ? copy('编辑供应商报价', 'Edit provider offer')
              : copy('添加模型', 'Add model')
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
            models={models}
            modelChoice={!pendingEdit}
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

      {/* Model edit dialog (model attributes; creation goes through the
          shared offer dialog so first supply can be added in one pass) */}
      <SupplyDialog
        open={modelDraft !== null}
        title={copy('编辑模型', 'Edit model')}
        onOpenChange={open => !open && !saving && setModelDraft(null)}>
        {modelDraft ? (
          <form
            className="flex flex-col gap-4"
            onSubmit={event => {
              event.preventDefault()
              void submitModel()
            }}>
            <DialogContent className="grid gap-5 sm:grid-cols-3">
              <DialogError error={dialogError} copy={copy} />
              <Field className="sm:col-span-3" label={copy('模型标识（只读）', 'Model slug (read-only)')}>
                <Input readOnly value={modelDraft.slug} />
              </Field>
              <Field className="sm:col-span-3" label={copy('展示名', 'Display name')} required>
                <Input
                  required
                  value={modelDraft.display_name}
                  onChange={(_, data) =>
                    setModelDraft({ ...modelDraft, display_name: data.value })
                  }
                />
              </Field>
              <Field className="sm:col-span-3" label={copy('模态', 'Modalities')} required>
                <ModalityCheckboxes
                  value={modelDraft.modalities ?? []}
                  copy={copy}
                  onChange={modalities => setModelDraft({ ...modelDraft, modalities })}
                />
              </Field>
              <div className="sm:col-span-3">
                <ProtocolExposureControl value={modelDraft.exposed_protocols === undefined ? modelProtocolValue : modelDraft.exposed_protocols} disabled={saving} copy={copy} onChange={exposed_protocols => setModelDraft({ ...modelDraft, exposed_protocols })} />
              </div>
              <Field className="sm:col-span-3" label={copy('上下文窗口', 'Context window')} required>
                <ContextWindowBar
                  value={modelDraft.context_window ?? 0}
                  disabled={saving}
                  copy={copy}
                  onChange={context_window => setModelDraft({ ...modelDraft, context_window })}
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
              <Field label={copy('30 分钟缓存写入零售价 USD/M', '30-minute cache-write retail price USD/M')} hint={modelDraft.employee_cache_write_price === undefined ? copy('当前价格未加载；不修改时保持原值。', 'Current price was not loaded; leaving it unchanged preserves it.') : copy('留空表示未设置，0 表示免费。', 'Blank means unset; 0 means free.')}>
                <Input inputMode="decimal" value={modelDraft.employee_cache_write_price ?? ''} onChange={(_, data) => setModelDraft({ ...modelDraft, employee_cache_write_price: data.value === '' ? null : data.value })} />
              </Field>
              <Field label={copy('文本缓存写入零售价 USD/M', 'Text cache-write retail price USD/M')} hint={modelDraft.employee_cache_write_flat_price === undefined ? copy('未加载；不修改时保持原值。', 'Not loaded; leaving unchanged preserves it.') : copy('留空未配置，0 免费；所有写入不区分 TTL 使用同一单价。', 'Blank is unset, 0 is free; all writes use the same price regardless of TTL.')}><Input inputMode="decimal" disabled={modelDraft.employee_cache_write_flat_price === undefined} value={modelDraft.employee_cache_write_flat_price ?? ''} onChange={(_, data) => { setModelFlatWriteTouched(true); setModelDraft({...modelDraft,employee_cache_write_flat_price:data.value === '' ? null : data.value}) }} /></Field>
              {cacheWriteTtls.map(ttl => {
                const key = `employee_cache_write_${ttl}_price` as const
                const stored = models.find(item => item.id === modelDraft.id)
                const available = stored !== undefined && key in stored
                return <Field key={ttl} label={copy(`缓存写入 ${ttl} 零售价 USD/M`, `Cache-write ${ttl} retail price USD/M`)} hint={available ? copy('留空未配置；0 有效。', 'Blank is unset; 0 is valid.') : copy('未加载；不修改时保持原值。', 'Not loaded; leaving unchanged preserves it.')}><Input inputMode="decimal" disabled={!available} value={modelTtlDraft[key] !== undefined ? modelTtlDraft[key] ?? '' : stored?.[key] ?? ''} onChange={(_, data) => setModelTtlDraft(previous => ({ ...previous, [key]: data.value === '' ? null : data.value }))} /></Field>
              })}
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
                {saving ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </form>
        ) : null}
      </SupplyDialog>

      <ErrorDialog error={operationError} onClose={() => setOperationError(null)} />
    </>
  )
}

// ─── Tab1: providers table ────────────────────────────────────────────────

function ProvidersTable({
  providers,
  offerCounts,
  loading,
  searching,
  canManage,
  copy,
  onEdit,
  onCredit,
  onCatalog,
  onLedger,
  onViewOffers,
  onToggle,
  onTest,
  onDuplicate,
  onRefreshBalance,
  onProbeBalance,
  canProbeBalance,
  probingBalanceId,
  onCreate,
  onDelete
}: {
  providers: Provider[]
  offerCounts: Map<string, number>
  loading: boolean
  searching: boolean
  canManage: boolean
  copy: Copy
  onEdit: (provider: Provider) => void
  onCredit: (provider: Provider) => void
  onCatalog: (provider: Provider) => void
  onLedger: (provider: Provider) => void
  onViewOffers: (provider: Provider) => void
  onToggle: (provider: Provider, enabled: boolean) => void
  onTest: (provider: Provider) => void
  onDuplicate: (provider: Provider) => void
  onRefreshBalance: (provider: Provider) => void
  onProbeBalance: (provider: Provider) => void
  canProbeBalance: (provider: Provider) => boolean
  probingBalanceId: string
  onCreate: () => void
  onDelete: (provider: Provider) => void
}) {
  return (
    <TDesignTable<Provider>
      rowKey="id"
      tableLayout="fixed"
      data={loading ? [] : providers}
      rowClassName={({ row }) => (row.enabled ? '' : 'opacity-60')}
      empty={
        loading ? (
          <Text>{copy('正在加载…', 'Loading…')}</Text>
        ) : searching ? (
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
        )
      }
      columns={[
        {
          colKey: 'name',
          width: '20%',
          title: copy('名称', 'Name'),
          cell: ({ row: provider }) => {
            return (
              <>
                <Text weight="semibold" className="truncate">
                  {provider.name}
                </Text>
              </>
            )
          }
        },
        {
          colKey: 'protocols',
          width: '14%',
          title: copy('协议', 'Protocols'),
          cell: ({ row: provider }) => {
            return (
              <>
                <div className="flex flex-wrap gap-1">
                  {providerFamilies(provider).map(family => (
                    <Tooltip
                      key={family}
                      content={copy(
                        '已配置该协议的 API 地址',
                        'The API address for this protocol is configured'
                      )}
                      relationship="label">
                      <Badge appearance="outline" color="informative" size="small">
                        {PROTOCOL_FAMILY_LABEL[family]}
                      </Badge>
                    </Tooltip>
                  ))}
                </div>
              </>
            )
          }
        },
        {
          colKey: 'models',
          width: '8%',
          title: copy('模型', 'Models'),
          cell: ({ row: provider }) => {
            return (
              <>
                <Button
                  variant="link"
                  size="small"
                  className="h-auto px-0 font-mono tabular-nums hover:no-underline hover:opacity-80"
                  onClick={() => onViewOffers(provider)}>
                  {offerCounts.get(provider.id) ?? 0}
                </Button>
              </>
            )
          }
        },
        {
          colKey: 'balance',
          width: '16%',
          title: copy('余额（USD）', 'Balance (USD)'),
          cell: ({ row: provider }) => {
            return (
              <>
                <div className="flex items-center gap-2">
                  <Tooltip
                    content={`$${formatPrice(provider.available_balance)}${
                      USE_SUPPLY_MOCK ? copy(' · 点击刷新', ' · Click to refresh') : ''
                    }`}>
                    {USE_SUPPLY_MOCK ? (
                      <button
                        type="button"
                        className="cursor-pointer rounded-ui-sm px-1 text-left font-mono text-sm tabular-nums hover:bg-ui-muted"
                        aria-label={copy('刷新余额', 'Refresh balance')}
                        onClick={() => onRefreshBalance(provider)}>
                        ${Number(provider.available_balance).toFixed(2)}
                      </button>
                    ) : (
                      <Text className="inline-block text-left font-mono tabular-nums">
                        ${Number(provider.available_balance).toFixed(2)}
                      </Text>
                    )}
                  </Tooltip>
                  {canProbeBalance(provider) ? (
                    <Tooltip
                      content={copy(
                        '查询上游余额并同步差额',
                        'Query upstream balance and sync the gap'
                      )}
                      relationship="label">
                      <Button
                        appearance="subtle"
                        size="small"
                        className="h-6 w-6 px-0"
                        aria-label={copy('查询上游余额', 'Query upstream balance')}
                        disabled={probingBalanceId !== ''}
                        icon={
                          <RefreshCw
                            className={
                              probingBalanceId === provider.id ? 'animate-spin' : undefined
                            }
                          />
                        }
                        onClick={() => onProbeBalance(provider)}
                      />
                    </Tooltip>
                  ) : null}
                  {Number(provider.available_balance) < LOW_BALANCE_THRESHOLD ? (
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
              </>
            )
          }
        },
        {
          colKey: 'enabled',
          width: '16%',
          title: copy('状态', 'Status'),
          cell: ({ row: provider }) => {
            return (
              <>
                <div className="flex items-center gap-2">
                  <Switch
                    checked={provider.enabled}
                    disabled={!canManage}
                    aria-label={copy('启用供应商', 'Enable provider')}
                    onChange={(_, data) => onToggle(provider, data.checked)}
                  />
                  {!provider.api_key_configured ? (
                    <Tooltip
                      content={copy(
                        '尚未配置 API Key，该供应商无法正常采购。',
                        'No API key configured; this provider cannot serve traffic.'
                      )}>
                      <Badge appearance="tint" color="warning">
                        {copy('未配置密钥', 'No key')}
                      </Badge>
                    </Tooltip>
                  ) : null}
                </div>
              </>
            )
          }
        },
        {
          colKey: 'actions',
          width: '26%',
          title: copy('操作', 'Actions'),
          cell: ({ row: provider }) => {
            return (
              <>
                <div className="flex items-center gap-3 whitespace-nowrap">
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
                    onClick={() => onCredit(provider)}>
                    {copy('充值', 'Top up')}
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
                        <MenuItem icon={<History />} onSelect={() => onLedger(provider)}>
                          {copy('流水', 'Ledger')}
                        </MenuItem>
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
              </>
            )
          }
        }
      ]}
    />
  )
}

// ─── Tab2: models & offers master-detail table ────────────────────────────

// Share of one offer's weight among the routing-eligible offers of its model:
// offers that are disabled, zero-weight, or under a disabled provider never
// join supplier selection, so they are excluded from both numerator and
// denominator. Returns null when no percentage can be derived.
function offerWeightShare(
  offer: Offer,
  offers: Offer[],
  enabledProviderIds: Set<string>
): number | null {
  const eligible = (item: Offer) =>
    item.enabled && item.weight > 0 && enabledProviderIds.has(item.provider_id)
  if (!eligible(offer)) return null
  const total = offers.reduce((sum, item) => sum + (eligible(item) ? item.weight : 0), 0)
  return total > 0 ? offer.weight / total : null
}

function WeightEditor({
  value,
  share,
  disabled,
  copy,
  onSave
}: {
  value: number
  share: number | null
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
          '点击直接编辑权重；0 等同于停用，但报价仍保留在列表里。括号内为该报价占当前参与路由报价总权重的比例',
          'Click to edit the weight inline; 0 works like disabling but keeps the offer listed. The parenthesis shows this offer\'s share of the total weight of routing-eligible offers'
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
          {share === null ? '' : ` (${(share * 100).toFixed(1)}%)`}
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
  const enabledProviderIds = new Set(enabledProviders.map(provider => provider.id))
  const filteredProvider = filteredProviderId
    ? providers.find(provider => provider.id === filteredProviderId)
    : undefined
  type ModelTableRow = { key: string; kind: 'model' | 'offers'; model: Model }
  const tableRows: ModelTableRow[] = models.flatMap(model => [
    { key: model.id, kind: 'model' as const, model },
    ...(expanded.has(model.id)
      ? [{ key: `${model.id}-offers`, kind: 'offers' as const, model }]
      : [])
  ])
  return (
    <TDesignTable<ModelTableRow>
      rowKey="key"
      tableLayout="fixed"
      data={loading ? [] : tableRows}
      rowClassName={({ row }) =>
        row.kind === 'offers'
          ? 'bg-ui-muted'
          : `${highlighted.has(row.model.id) ? 'bg-ui-primary/10 ' : ''}${row.model.offers.some(offer => offer.enabled) ? '' : 'opacity-60 '}cursor-pointer`
      }
      onRowClick={({ row }) => {
        if (row.kind === 'model') onToggleExpand(row.model.id)
      }}
      rowspanAndColspan={tableRows.some(row => row.kind === 'offers') ? ({ row, colIndex }) =>
        row.kind === 'offers' && colIndex === 0 ? { colspan: 5 } : {} : undefined}
      empty={
        loading ? (
          <Text>{copy('正在加载…', 'Loading…')}</Text>
        ) : searching ? (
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
        )
      }
      columns={[
        {
          colKey: 'model',
          width: '30%',
          title: copy('模型', 'Model'),
          cell: ({ row }) => {
            const model = row.model
            if (row.kind === 'offers')
              return (
                <div className="flex flex-col gap-1 px-2 py-1">
                  <div className="grid grid-cols-[11fr_14fr_22fr_19fr_8fr_6fr_6fr_14fr] items-center gap-3 px-1 py-1 text-xs text-ui-muted-foreground">
                    <span>{copy('供应商', 'Provider')}</span>
                    <span>{copy('上游模型名', 'Upstream model')}</span>
                    <span>{copy('协议', 'Protocols')}</span>
                    <span>
                      {copy('采购价 入/出/缓存（$/M）', 'Procurement in/out/cache ($/M)')}
                    </span>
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
                        className={`grid grid-cols-[11fr_14fr_22fr_19fr_8fr_6fr_6fr_14fr] items-center gap-3 border-t border-ui-border/60 px-1 py-1.5 text-left hover:bg-ui-muted/60${offer.enabled ? '' : ' opacity-60'}`}>
                        <Text size={200} className="min-w-0 truncate">
                          {offer.provider_name}
                        </Text>
                        <Text size={200} className="min-w-0 truncate font-mono">
                          {offer.upstream_model}
                        </Text>
                        <div className="flex min-w-0 flex-wrap gap-1">
                          {offer.protocols.map(protocol => (
                            <Badge
                              key={protocol}
                              appearance="outline"
                              color="informative"
                              size="small">
                              {PROTOCOL_SHORT_LABEL[protocol] ?? protocol}
                            </Badge>
                          ))}
                        </div>
                        <Text size={200} className="min-w-0 truncate font-mono">
                          ${formatPrice(offer.input_price)} / ${formatPrice(offer.output_price)} / $
                          {formatPrice(offer.cached_input_price)}
                          {offer.cache_write_price != null ? ` / ${copy('30m 写入', '30m write')} $${offer.cache_write_price}` : ''}
                          {offer.cache_write_pricing_contract === 'flat_total_v1' ? ` / ${copy('文本写入', 'text write')} ${offer.cache_write_flat_price == null ? copy('未配置', 'unset') : `$${offer.cache_write_flat_price}`}` : ''}
                          {offer.cache_write_pricing_contract === 'ttl_split_v1' ? cacheWriteTtls.map(ttl => ` / ${ttl} ${copy('写入', 'write')} ${offer[`cache_write_${ttl}_price`] == null ? copy('未配置', 'unset') : `$${offer[`cache_write_${ttl}_price`]}`}`).join('') : ''}
                        </Text>
                        <Text size={200} className="min-w-0 font-mono whitespace-nowrap">
                          {formatTokenLimit(offer.max_input_tokens)}/
                          {formatTokenLimit(offer.max_output_tokens)}
                          {offer.max_billable_input_tokens != null ? ` / ${copy('计费', 'billable')} ${offer.max_billable_input_tokens}` : ''}
                        </Text>
                        <div className="min-w-0">
                          <WeightEditor
                            key={`${offer.id}:${offer.weight}`}
                            value={offer.weight}
                            share={offerWeightShare(offer, model.offers, enabledProviderIds)}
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
                            appearance="secondary"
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
                        appearance="secondary"
                        size="small"
                        icon={<Plus />}
                        onClick={() => onAddOffer(model)}>
                        {copy('添加供应商报价', 'Add provider offer')}
                      </Button>
                    )}
                  </div>
                </div>
              )
            const isOpen = expanded.has(model.id)
            return (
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
            )
          }
        },
        {
          colKey: 'price',
          width: '26%',
          title: (
            <>
              {copy('调用价格（$/M）', 'Calling price ($/M)')}
              <Text size={100} className="text-ui-muted-foreground" block>
                {copy('对内统一结算价', 'Internal settlement rate')}
              </Text>
            </>
          ),
          cell: ({ row }) => (
            <Text size={200} className="font-mono whitespace-nowrap">
              {copy('输入', 'in')} ${formatPrice(row.model.employee_input_price)} /{' '}
              {copy('输出', 'out')} ${formatPrice(row.model.employee_output_price)} /{' '}
              {copy('缓存', 'cache')} ${formatPrice(row.model.employee_cached_input_price)}
              {row.model.employee_cache_write_price != null ? ` / ${copy('30m 写入', '30m write')} $${row.model.employee_cache_write_price}` : ''}
              {row.model.employee_cache_write_flat_price != null ? ` / ${copy('文本写入', 'text write')} $${row.model.employee_cache_write_flat_price}` : ''}
              {cacheWriteTtls.map(ttl => row.model[`employee_cache_write_${ttl}_price`] != null ? ` / ${ttl} ${copy('写入', 'write')} $${row.model[`employee_cache_write_${ttl}_price`]}` : '').join('')}
            </Text>
          )
        },
        {
          colKey: 'modalities',
          width: '14%',
          title: copy('模态', 'Modalities'),
          cell: ({ row }) => (
            <div className="flex flex-wrap gap-1">
              {normalizeModalities(row.model.modalities).map(modality => (
                <Badge key={modality} appearance="outline" color="informative" size="small">
                  {copy(...MODALITY_LABEL[modality])}
                </Badge>
              ))}
            </div>
          )
        },
        {
          colKey: 'supply',
          width: '10%',
          title: copy('供货数', 'Supply'),
          cell: ({ row }) => {
            const count = row.model.offers.filter(offer => offer.enabled).length
            return (
              <Badge appearance="tint" color={count > 0 ? 'informative' : 'subtle'}>
                {count > 0
                  ? copy(`${count} 家供货`, `${count} suppliers`)
                  : copy('无供货', 'No supply')}
              </Badge>
            )
          }
        },
        {
          colKey: 'actions',
          width: '20%',
          title: copy('操作', 'Actions'),
          cell: ({ row }) => (
            <div className="flex gap-3">
              <Button
                variant="link"
                size="small"
                className="h-auto px-0 hover:no-underline hover:opacity-80"
                disabled={!canManage}
                onClick={event => {
                  event.stopPropagation()
                  onEditModel(row.model)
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
                  onDeleteModel(row.model)
                }}>
                {copy('删除', 'Delete')}
              </Button>
            </div>
          )
        }
      ]}
    />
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
        <TDesignTable<LedgerEntry>
          rowKey="id"
          tableLayout="fixed"
          data={loading ? [] : visible}
          empty={
            <Text>
              {loading
                ? copy('正在加载…', 'Loading…')
                : copy('暂无余额流水。', 'No balance entries.')}
            </Text>
          }
          columns={[
            {
              colKey: 'created_at',
              width: '24%',
              title: copy('时间', 'Time'),
              cell: ({ row }) => (
                <span className="whitespace-nowrap">
                  {new Date(row.created_at).toLocaleString()}
                </span>
              )
            },
            {
              colKey: 'kind',
              width: '16%',
              title: copy('类型', 'Type'),
              cell: ({ row }) => <LedgerKindBadge kind={row.kind} copy={copy} />
            },
            // Settle entries show the settled cost as the balance delta.
            {
              colKey: 'amount',
              width: '20%',
              title: copy('金额', 'Amount'),
              cell: ({ row }) => (
                <LedgerAmount
                  amount={
                    row.kind === 'settle' && row.settled_cost ? `-${row.settled_cost}` : row.amount
                  }
                />
              )
            },
            {
              colKey: 'settled_cost',
              width: '20%',
              title: copy('结算实际费', 'Settled cost'),
              cell: ({ row }) => (
                <span className="font-mono">
                  {row.settled_cost ? formatPrice(row.settled_cost) : '—'}
                </span>
              )
            },
            {
              colKey: 'balance_after',
              width: '20%',
              title: copy('结算后余额', 'Balance after'),
              cell: ({ row }) => <span className="font-mono">{formatPrice(row.balance_after)}</span>
            }
          ]}
        />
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
        <TDesignTable<(typeof rows)[number] & { rowKey: string }>
          rowKey="rowKey"
          tableLayout="fixed"
          data={rows.map(row => ({ ...row, rowKey: row.offer.id }))}
          empty={<Text>{copy('该供应商还没有任何报价，先导入模型。', 'This provider has no offers yet; import models first.')}</Text>}
          columns={[
            { colKey: 'model', width: '26%', title: copy('模型展示名', 'Model display name'), cell: ({ row }) => <Text weight="semibold">{row.model.slug}</Text> },
            { colKey: 'upstream', width: '30%', title: copy('上游模型名', 'Upstream model'), cell: ({ row }) => <span className="font-mono">{row.offer.upstream_model}</span> },
            { colKey: 'status', width: '26%', title: copy('状态', 'Status'), cell: ({ row }) => {
              const state = states[row.offer.id]
              return state?.status === 'testing' ? <span className="flex items-center gap-2"><Spinner size="tiny" /><Text size={200}>{copy('测试中…', 'Testing…')}</Text></span> : state?.status === 'ok' ? <Badge color="success" appearance="tint">{copy(`成功 · ${state.latency_ms} ms`, `OK · ${state.latency_ms} ms`)}</Badge> : state?.status === 'fail' ? <div className="flex flex-col items-start gap-1"><Badge color="danger" appearance="tint">{errorLabel(state.error)}</Badge>{expandedErrors.has(row.offer.id) && state.error_detail ? <Text size={200} className="whitespace-pre-wrap text-ui-muted-foreground">{state.error_detail}</Text> : null}</div> : <Text size={200} className="text-ui-muted-foreground">{copy('未测试', 'Not tested')}</Text>
            } },
            { colKey: 'actions', width: '18%', title: copy('操作', 'Actions'), cell: ({ row }) => {
              const { model, offer } = row
              const state = states[offer.id]
              const failed = state?.status === 'fail'
              const expanded = expandedErrors.has(offer.id)
              return <div className="flex items-center gap-3 whitespace-nowrap"><Button variant="link" size="small" className="h-auto px-0 hover:no-underline hover:opacity-80" disabled={running || state?.status === 'testing'} onClick={() => void runOne(offer)}>{copy('测试', 'Test')}</Button>{failed && state.error_detail ? <Button variant="link" size="small" className="h-auto px-0 hover:no-underline hover:opacity-80" onClick={() => setExpandedErrors(current => { const next = new Set(current); if (next.has(offer.id)) next.delete(offer.id); else next.add(offer.id); return next })}>{expanded ? copy('收起', 'Collapse') : copy('详情', 'Details')}</Button> : null}{failed ? <Button variant="link" size="small" className="h-auto px-0 hover:no-underline hover:opacity-80" onClick={() => onRemoveOffer(model, offer)}>{copy('移除该报价', 'Remove offer')}</Button> : null}</div>
            } }
          ]}
        />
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
  copy,
  emptyLabel
}: {
  entries: LedgerEntry[]
  providers: Map<string, Provider>
  loading: boolean
  copy: Copy
  emptyLabel?: string
}) {
  return (
    <TDesignTable<LedgerEntry & { rowKey: string }>
      rowKey="rowKey"
      tableLayout="fixed"
      data={loading ? [] : entries.map(entry => ({ ...entry, rowKey: `${entry.provider_id}:${entry.id}` }))}
      empty={<Text>{loading ? copy('正在加载…', 'Loading…') : (emptyLabel ?? copy('暂无余额流水。', 'No balance entries.'))}</Text>}
      columns={[
        { colKey: 'created_at', width: '20%', title: copy('时间', 'Time'), cell: ({ row }) => <span className="whitespace-nowrap">{new Date(row.created_at).toLocaleString()}</span> },
        { colKey: 'provider_id', width: '22%', title: copy('供应商', 'Provider'), cell: ({ row }) => providers.get(row.provider_id)?.name ?? row.provider_id },
        { colKey: 'kind', width: '14%', title: copy('类型', 'Type'), cell: ({ row }) => <LedgerKindBadge kind={row.kind} copy={copy} /> },
        { colKey: 'amount', width: '16%', title: copy('变动', 'Delta'), cell: ({ row }) => <LedgerAmount amount={row.kind === 'settle' && row.settled_cost ? `-${row.settled_cost}` : row.amount} /> },
        { colKey: 'settled_cost', width: '14%', title: copy('结算实际费', 'Settled cost'), cell: ({ row }) => <span className="font-mono">{row.settled_cost ? formatPrice(row.settled_cost) : '—'}</span> },
        { colKey: 'balance_after', width: '14%', title: copy('余额', 'Balance'), cell: ({ row }) => <span className="font-mono">{formatPrice(row.balance_after)}</span> }
      ]}
    />
  )
}

// ─── Catalog import three-step wizard ─────────────────────────────────────

type CatalogDraft = realSupply.ProviderCatalogImportModel & {
  // Wizard drafts always resolve a binding before import: either an existing
  // logical model id or a new:slug placeholder for an auto-created model.
  model_id: string
  // Input modalities of the logical model; sent only when the binding
  // creates a new model, and stripped from the offer import payload.
  modalities: string[]
  // Explicit protocol selection for this offer, prefilled with the set derived
  // from the provider's base URLs; the operator may narrow it before import.
  protocols: string[]
}

// Mirrors the backend model-slug rule (lowercase, digits, dots, underscores,
// dashes) so invalid drafts are blocked before submission, with the offending
// slugs named in the message instead of a backend 422 after the fact.
const modelSlugPattern = /^[a-z0-9][a-z0-9._-]{0,63}$/

function sanitizeSlug(value: string): string {
  const slug = value.toLowerCase().replace(/[^a-z0-9._-]+/g, '-')
  return slug || 'model'
}

function invalidModelSlugs(entries: { model_id?: string; model_slug?: string }[]): string[] {
  return entries
    .map(item => (item.model_slug !== undefined ? item.model_slug : item.model_id?.startsWith('new:') === true ? item.model_id.slice(4) : undefined))
    .filter((slug): slug is string => slug !== undefined && !modelSlugPattern.test(slug))
}

// Model picker label: "slug · display name" collapses to a single copy when
// the two are effectively the same string (manual add derives the slug from
// the typed name, so they differ only in separators).
function modelOptionLabel(model: { slug: string; display_name: string }): string {
  const normalize = (value: string) => value.toLowerCase().replace(/[^a-z0-9]+/g, '')
  return normalize(model.slug) === normalize(model.display_name)
    ? model.display_name
    : `${model.slug} · ${model.display_name}`
}

function catalogDraftValid(draft: CatalogDraft | undefined, logicalModels: Model[]): boolean {
  if (!draft) return false
  const decision = draft.protocols.some(protocol => protocol === 'openai_decisions' || protocol === 'typesafe_systemone')
  const model = logicalModels.find(item => item.id === draft.model_id)
  if (decision) {
    if (!Number.isSafeInteger(draft.max_billable_input_tokens) || (draft.max_billable_input_tokens ?? 0) <= 0 || !/^0+(\.0+)?$/.test(draft.output_price || '0')) return false
    if (draft.model_id.startsWith('new:')) { if (!draft.modalities.includes('text')) return false }
    else if (!model || !/^0+(\.0+)?$/.test(model.employee_output_price)) return false
    if (draft.protocols.includes('openai_decisions') && (draft.cache_write_price == null || !isNonNegativeDecimal(draft.cache_write_price) || (!draft.model_id.startsWith('new:') && model?.employee_cache_write_price == null))) return false
  }
  if (draft.cache_write_price != null && !isNonNegativeDecimal(draft.cache_write_price)) return false
  if (draft.cache_write_flat_price != null && !isNonNegativeDecimal(draft.cache_write_flat_price)) return false
  if (cacheWriteTtls.some(ttl => {
    const purchase = draft[`cache_write_${ttl}_price`]
    const retail = draft[`employee_cache_write_${ttl}_price`]
    return (purchase != null && !isNonNegativeDecimal(purchase)) || (retail != null && !isNonNegativeDecimal(retail))
  })) return false
  if (draft.cache_write_pricing_contract && draft.cache_write_pricing_contract !== 'flat_total_v1' && draft.cache_write_pricing_contract !== 'ttl_split_v1') return false
  if (draft.cache_write_pricing_contract === 'ttl_split_v1' && !ttlPricesValid(draft.protocols, draft, draft.model_id.startsWith('new:') ? draft : model ?? {})) return false
  if (draft.cache_write_pricing_contract === 'flat_total_v1') {
    const retail = draft.model_id.startsWith('new:') ? draft.employee_cache_write_flat_price : model?.employee_cache_write_flat_price
    if (!draft.protocols.includes('openai_chat_completions') || draft.cache_write_flat_price == null || retail == null || !isNonNegativeDecimal(retail)) return false
  }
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

  const provider = providerId ? (providers.find(item => item.id === providerId) ?? null) : null

  // Opening the wizard resets everything and preselects the provider when the
  // entry point already knows it (provider row action, filtered models page);
  // otherwise the first provider is the sensible default.
  useEffect(() => {
    if (!open) return
    setStep(1)
    setCatalog([])
    setSelected(new Set())
    setDrafts({})
    setSearch('')
    setError(null)
    setOpError(null)
    setProviderId(initialProviderId ?? (providers[0]?.id ?? null))
    // Runs only on the open transition; providers/initialProviderId are stable by then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])

  // Providers may still be loading when the wizard opens; fall back to the
  // first provider once the list arrives so the catalog is one click away.
  useEffect(() => {
    if (open && !providerId && !initialProviderId && providers.length > 0) {
      setProviderId(providers[0].id)
    }
  }, [open, providerId, initialProviderId, providers])

  useEffect(() => {
    if (!open || !providerId) return
    let active = true
    setStep(1)
    setCatalog([])
    setSelected(new Set())
    setDrafts({})
    setError(null)
    setOpError(null)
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
                  // editable on this wizard. Protocols default to the full set
                  // derived from the provider's configured Base URLs; the
                  // operator can narrow them per model on the next step.
                  input_price: model.input_price ?? '',
                  output_price: model.output_price ?? '',
                  cached_input_price: model.cached_input_price ?? '',
                  max_input_tokens: model.context_window ?? DEFAULT_MAX_INPUT_TOKENS,
                  max_output_tokens: model.context_window
                    ? Math.min(16384, model.context_window)
                    : DEFAULT_MAX_OUTPUT_TOKENS,
                  weight: 100,
                  enabled: true,
                  protocols: provider
                    ? derivedOfferProtocols(providerBaseURLs(provider), model.id)
                    : [],
                  // The upstream catalog does not declare modalities; new
                  // logical models are auto-created as text models.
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
  }, [open, providerId])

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
  // Importable rows surface first so operators do not scroll past already
  // bound entries to find what they can still import; the catalog order is
  // preserved within each group (Array#sort is stable).
  const sortedCatalog = [...visibleCatalog].sort(
    (a, b) => Number(boundUpstream.has(a.id)) - Number(boundUpstream.has(b.id))
  )
  // Select-all applies to the visible (search-filtered) rows only, so a
  // filtered view never silently selects hidden models. Models without a
  // protocol declaration stay importable: their drafts carry the default
  // OpenAI protocol.
  const selectableIds = visibleCatalog
    .filter(model => !boundUpstream.has(model.id))
    .map(model => model.id)
  const selectedModels = catalog.filter(model => selected.has(model.id))
  const invalidCount = selectedModels.filter(model => !catalogDraftValid(drafts[model.id], logicalModels)).length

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

  async function importSelected() {
    if (!providerId || selectedModels.length === 0 || invalidCount > 0 || saving) return
    setSaving(true)
    setError(null)
    try {
      const items: realSupply.ProviderCatalogImportModel[] = []
      for (const model of selectedModels) {
        const draft = drafts[model.id]
        // Catalog rows auto-bind: same-slug models reuse the existing logical
        // model, everything else creates one at import with upstream defaults.
        let modelId = draft.model_id ?? ''
        const decision = draft.protocols.some(protocol => protocol === 'openai_decisions' || protocol === 'typesafe_systemone')
        // Blank prices stay allowed in the wizard; the import payload floors
        // them to zero so offers are created instead of rejected. Modalities
        // belong to the logical model and are not part of the offer payload.
        items.push({
          ...(modelId.startsWith('new:') ? {
            model_slug:modelId.slice(4), model_display_name:model.name || model.id, model_modalities:draft.modalities,
            employee_input_price:draft.input_price || '0', employee_output_price:draft.output_price || '0',
            employee_cached_input_price:draft.cached_input_price || '0',
            employee_cache_write_price: decision ? draft.cache_write_price ?? null : null,
            employee_cache_write_flat_price: draft.employee_cache_write_flat_price ?? null,
            ...Object.fromEntries(cacheWriteTtls.map(ttl => [`employee_cache_write_${ttl}_price`, draft[`employee_cache_write_${ttl}_price`] ?? null]))
          } : {model_id:modelId}),
          upstream_model: draft.upstream_model,
          // Explicit (possibly narrowed) protocol selection; the backend
          // re-derives the provider set and intersects it with this list.
          protocols: draft.protocols,
          input_price: draft.input_price || '0',
          output_price: draft.output_price || '0',
          cached_input_price: draft.cached_input_price || '0',
          ...(draft.cache_write_price !== undefined ? {cache_write_price:draft.cache_write_price} : {}),
          ...(draft.cache_write_flat_price !== undefined ? {cache_write_flat_price:draft.cache_write_flat_price} : {}),
          ...Object.fromEntries(cacheWriteTtls.map(ttl => [`cache_write_${ttl}_price`, draft[`cache_write_${ttl}_price`]]).filter(([, value]) => value !== undefined)),
          ...(draft.cache_write_pricing_contract !== undefined ? {cache_write_pricing_contract:draft.cache_write_pricing_contract} : {}),
          ...(draft.max_billable_input_tokens !== undefined ? {max_billable_input_tokens:draft.max_billable_input_tokens} : {}),
          max_input_tokens: draft.max_input_tokens,
          max_output_tokens: draft.max_output_tokens,
          weight: draft.weight,
          enabled: draft.enabled
        })
      }
      const invalidSlugs = invalidModelSlugs(items)
      if (invalidSlugs.length > 0) {
        setOpError(
          copy(
            `模型标识不合法：${invalidSlugs.join('、')}，仅支持小写字母、数字、点、下划线、连字符。`,
            `Invalid model slugs: ${invalidSlugs.join(', ')} — lowercase letters, digits, dots, underscores or dashes only.`
          )
        )
        return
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
    copy('价格与参数', 'Prices & parameters')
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
          <Text size={200}>{copy('供应商：', 'Provider: ')}</Text>
          <Dropdown
            className="h-9 w-64"
            disabled={saving || step > 1}
            selectedOptions={[providerId ?? '']}
            value={providerId ? (providers.find(item => item.id === providerId)?.name ?? providerId) : ''}
            placeholder={copy('选择供应商', 'Select provider')}
            onOptionSelect={(_, data) => setProviderId(data.optionValue || null)}>
            {providers.map(item => (
              <Option key={item.id} value={item.id}>
                {item.name}
              </Option>
            ))}
          </Dropdown>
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
              {loading ? (
                <Text>{copy('正在从供应商拉取目录…', 'Fetching the provider catalog…')}</Text>
              ) : catalog.length === 0 ? (
                // A failed fetch already opened the error dialog; skip the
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
              <TDesignTable<realSupply.ProviderCatalogModel>
                rowKey="id"
                tableLayout="fixed"
                data={sortedCatalog}
                rowClassName={({ row }) => boundUpstream.has(row.id) ? 'opacity-50' : ''}
                columns={[
                  { colKey: 'selection', width: '6%', title: '', cell: ({ row }) => (
                    <Checkbox disabled={boundUpstream.has(row.id)} checked={selected.has(row.id)} aria-label={row.id}
                      onCheckedChange={checked => setSelected(previous => {
                        const next = new Set(previous)
                        if (checked === true) next.add(row.id)
                        else next.delete(row.id)
                        return next
                      })} />
                  ) },
                  { colKey: 'id', width: '40%', title: copy('上游模型名', 'Upstream model'), cell: ({ row }) => <><Text className="font-mono" weight="semibold" size={200}>{row.id}</Text><Text size={200} block className="text-ui-muted-foreground">{row.name}</Text></> },
                  { colKey: 'price', width: '22%', title: copy('建议价 入/出（$/M）', 'Suggested in/out ($/M)'), cell: ({ row }) => <span className="font-mono">{row.input_price || row.output_price ? `$${formatPrice(row.input_price ?? '0')} / $${formatPrice(row.output_price ?? '0')}` : '—'}</span> },
                  { colKey: 'context_window', width: '16%', title: copy('上下文窗口', 'Context window'), cell: ({ row }) => <span className="font-mono">{row.context_window ? row.context_window.toLocaleString() : '—'}</span> },
                  { colKey: 'status', width: '16%', title: copy('状态', 'Status'), cell: ({ row }) => boundUpstream.has(row.id) ? <Badge appearance="tint" color="subtle">{copy('已绑定过', 'Already bound')}</Badge> : row.protocols.length === 0 ? <Tooltip content={copy(
                    '上游未声明协议能力，导入时协议将按供应商已配置的 Base URL 自动派生，价格未提供则按 0 创建，可稍后在模型管理中修改。',
                    "The upstream declares no protocols; on import the offer protocols derive from the provider's configured Base URLs, with prices defaulting to 0 when omitted — editable later in model management."
                  )}><Badge appearance="tint" color="informative">{copy('自动派生协议', 'Auto-derived protocols')}</Badge></Tooltip> : <Badge appearance="tint" color="informative">{copy('可导入', 'Importable')}</Badge> }
                ]}
              />
                </>
              )}
            </div>
          )
        ) : null}
        {step === 2 ? (
          <div className="flex flex-col gap-3">
            <Text size={200} className="text-ui-muted-foreground">
              {copy(
                '同名模型自动绑定已有模型，其余将按上游名称自动新建；价格与参数可在导入后调整。',
                'Same-name models auto-bind to existing ones; the rest are created from the upstream name. Prices and parameters stay editable after import.'
              )}
            </Text>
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
                    `${invalidCount} 行校验未通过：请检查价格、tokens、决策协议及缓存写入合同；分档须配置实际上游每档采购和零售价（0 有效，留空不可用）。`,
                    `${invalidCount} rows invalid: check prices, tokens, decision requirements and cache-write contracts. Every actual upstream tier needs purchase and retail prices (0 is valid, blank is not).`
                  )}
                </Text>
              ) : null}
            </div>
            {selectedModels.map(model => {
              const draft = drafts[model.id]
              const valid = catalogDraftValid(draft, logicalModels)
              // Per-field markers so the operator sees exactly what to fix.
              const priceInvalid = (value: string | undefined) =>
                value === undefined || (value !== '' && !isNonNegativeDecimal(value))
              const priceMessage = copy('需为非负数字，留空按 0 处理。', 'Non-negative number; blank counts as 0.')
              const tokensInvalid = (value: number | undefined) =>
                value === undefined || !Number.isSafeInteger(value) || value <= 0
              const tokensMessage = copy('需为正整数。', 'Positive integer required.')
              const weightInvalid =
                draft === undefined || !Number.isSafeInteger(draft.weight) || draft.weight < 0
              const bindingLabel = draft?.model_id?.startsWith('new:')
                ? copy(`新建 ${draft.model_id.slice(4)}`, `New ${draft.model_id.slice(4)}`)
                : (logicalModels.find(item => item.id === draft?.model_id)?.slug ?? draft?.model_id)
              // Same derivation as the manual offer form: the provider's base
              // URLs define the available set, the model name may narrow it.
              const inheritedProtocols = provider ? derivedOfferProtocols(providerBaseURLs(provider), model.id) : []
              const availableProtocols = provider && providerBaseURLs(provider).openai ? [...inheritedProtocols, 'openai_decisions'] : inheritedProtocols
              const selectedProtocols = (draft?.protocols ?? []).filter(protocol =>
                availableProtocols.includes(protocol)
              )
              // An empty selection falls back to "serve all available" so a
              // stale draft can never silently drop every protocol.
              const effectiveProtocols =
                selectedProtocols.length > 0 ? selectedProtocols : inheritedProtocols
              const toggleProtocol = (protocol: string) => {
                const next = effectiveProtocols.includes(protocol)
                  ? effectiveProtocols.filter(item => item !== protocol)
                  : [...effectiveProtocols, protocol]
                update(model.id, 'protocols', next)
              }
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
                      label={copy('Input Token (USD/M)', 'Input Token (USD/M)')}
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
                      label={copy('Output Token (USD/M)', 'Output Token (USD/M)')}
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
                      label={copy('Cache Input Token (USD/M)', 'Cache Input Token (USD/M)')}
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
                    <Field className="sm:col-span-3" label={copy('文本缓存写入计价', 'Text cache-write pricing')} hint={copy('启用表示管理员保证所有写入不区分 TTL 使用同一单价；仅 OpenAI Chat Completions 上游支持。', 'Enabling confirms all cache writes use one price regardless of TTL; only OpenAI Chat Completions upstream is supported.')}><Checkbox checked={draft?.cache_write_pricing_contract === 'flat_total_v1'} label={copy('启用统一单价', 'Enable flat pricing')} onChange={(_,data)=>update(model.id,'cache_write_pricing_contract',data.checked === true ? 'flat_total_v1' : '')} /></Field>
                    <Field label={copy('按时长分档计价', 'Price by TTL')} hint={copy('仅按实际上游配置；采购价和零售价均须明确，0 有效。', 'Uses actual upstream; purchase and retail prices must both be explicit, 0 is valid.')}><Checkbox checked={draft?.cache_write_pricing_contract === 'ttl_split_v1'} label={copy('启用时长分档', 'Enable TTL pricing')} onChange={(_,data)=>update(model.id,'cache_write_pricing_contract',data.checked === true ? 'ttl_split_v1' : '')} /></Field>
                    {draft?.cache_write_pricing_contract === 'ttl_split_v1' && cacheWriteTtls.map(ttl => {
                      const purchaseKey = `cache_write_${ttl}_price` as const
                      const retailKey = `employee_cache_write_${ttl}_price` as const
                      return <Fragment key={ttl}><Field label={copy(`缓存写入 ${ttl} 采购价 USD/M`, `Cache-write ${ttl} purchase price USD/M`)}><Input inputMode="decimal" value={draft[purchaseKey] ?? ''} onChange={(_,data)=>update(model.id,purchaseKey,data.value === '' ? null : data.value)} /></Field>{draft.model_id.startsWith('new:') ? <Field label={copy(`缓存写入 ${ttl} 零售价 USD/M`, `Cache-write ${ttl} retail price USD/M`)}><Input inputMode="decimal" value={draft[retailKey] ?? ''} onChange={(_,data)=>update(model.id,retailKey,data.value === '' ? null : data.value)} /></Field> : null}</Fragment>
                    })}
                    <Field label={copy('文本缓存写入采购价 USD/M', 'Text cache-write purchase price USD/M')} hint={copy('留空未配置，0 免费。', 'Blank is unset; 0 is free.')}><Input inputMode="decimal" value={draft?.cache_write_flat_price ?? ''} onChange={(_,data)=>update(model.id,'cache_write_flat_price',data.value === '' ? null : data.value)} /></Field>
                    {draft?.model_id.startsWith('new:') ? <Field label={copy('文本缓存写入零售价 USD/M', 'Text cache-write retail price USD/M')} hint={copy('留空未配置，0 免费。', 'Blank is unset; 0 is free.')}><Input inputMode="decimal" value={draft.employee_cache_write_flat_price ?? ''} onChange={(_,data)=>update(model.id,'employee_cache_write_flat_price',data.value === '' ? null : data.value)} /></Field> : null}
                    <Field label={copy('30 分钟缓存写入采购价 USD/M', '30-minute cache-write purchase price USD/M')} hint={copy('留空未设置，0 免费；新建模型零售价初始相同。', 'Blank means unset, 0 means free; new models start at the same retail price.')}><Input inputMode="decimal" value={draft?.cache_write_price ?? ''} onChange={(_,data)=>update(model.id,'cache_write_price',data.value === '' ? null : data.value)} /></Field>
                    <Field label={copy('最大计费输入 tokens', 'Max billable input tokens')} hint={copy('决策协议必填。', 'Required for decision protocols.')}><Input type="number" min="1" value={draft?.max_billable_input_tokens == null ? '' : String(draft.max_billable_input_tokens)} onChange={(_,data)=>update(model.id,'max_billable_input_tokens',data.value === '' ? null : Number(data.value))} /></Field>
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
                  <Field
                    className="mt-3"
                    label={copy('Endpoint Shape（协议）', 'Endpoint shapes (protocols)')}
                    required>
                    {availableProtocols.length === 0 ? (
                      <p className="text-sm text-ui-muted-foreground">
                        {copy(
                          '供应商未配置任何协议地址，导入将被拒绝。',
                          'The provider has no protocol base URL configured; import will be rejected.'
                        )}
                      </p>
                    ) : (
                      <div className="flex flex-wrap gap-x-4 gap-y-2">
                        {availableProtocols.map(protocol => {
                          const checked = effectiveProtocols.includes(protocol)
                          return (
                            <Checkbox
                              key={protocol}
                              checked={checked}
                              disabled={checked && effectiveProtocols.length === 1}
                              label={ENDPOINT_SHAPE_NAME[protocol] ? copy(ENDPOINT_SHAPE_NAME[protocol].zh, ENDPOINT_SHAPE_NAME[protocol].en) : protocol}
                              onChange={() => toggleProtocol(protocol)}
                            />
                          )
                        })}
                      </div>
                    )}
                  </Field>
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
        {step < 2 ? (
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
  models,
  modelChoice,
  providers,
  copy,
  error,
  saving,
  onChange,
  onCancel,
  onSubmit
}: {
  draft: OfferDraftState
  model: Model | undefined
  models: Model[]
  modelChoice: boolean
  providers: Provider[]
  copy: Copy
  error: string | null
  saving: boolean
  onChange: (draft: OfferDraftState) => void
  onCancel: () => void
  onSubmit: (event: FormEvent<HTMLFormElement>) => void
}) {
  const update = <K extends keyof OfferDraftState>(key: K, value: OfferDraftState[K]) =>
    onChange({ ...draft, [key]: value })
  const editing = Boolean(draft.id)
  // Manual add lets the operator pick the logical model (or create one);
  // other entry points fix it, so they only see the display name.
  const choosingModel = modelChoice && !editing
  const creatingModel = choosingModel && draft.model_id === 'new:'
  // Model and provider choices stay independent: both pickers always show the
  // full lists, and a duplicate (model, provider) pair is rejected at submit
  // time with a named validation error instead of being silently hidden.
  const selectableModels = models
  const chosenModel = models.find(item => item.id === draft.model_id)
  // The model combobox doubles as free-text entry: typing detaches from any
  // bound model, so the text itself names the model to be created.
  const boundModel = !creatingModel && chosenModel
  const modelInput = boundModel
    ? modelOptionLabel(chosenModel)
    : (draft.new_display_name ?? '')
  const modelKeyword = modelInput.trim().toLowerCase()
  const modelSuggestions = (
    creatingModel
      ? selectableModels.filter(
          item =>
            item.slug.toLowerCase().includes(modelKeyword) ||
            item.display_name.toLowerCase().includes(modelKeyword)
        )
      : selectableModels
  ).slice(0, MAX_MODEL_SUGGESTIONS)
  // Providers stay listable regardless of the chosen model; disabled ones are
  // excluded because they cannot serve traffic at all.
  const selectableProviders = editing ? providers : providers.filter(provider => provider.enabled)
  // The provider's configured base URLs define which endpoint shapes this
  // offer can serve; the model name may narrow it further (embeddings).
  const offerProvider = providers.find(provider => provider.id === draft.provider_id)
  const inheritedProtocols = offerProvider ? derivedOfferProtocols(providerBaseURLs(offerProvider), draft.upstream_model) : []
  const availableProtocols = offerProvider && providerBaseURLs(offerProvider).openai
    ? [...inheritedProtocols, 'openai_decisions'] : inheritedProtocols
  // An empty draft list means "auto": the backend stores every available
  // protocol. Once the operator touches a checkbox the list becomes explicit.
  const selectedProtocols =
    draft.protocols && draft.protocols.length > 0
      ? draft.protocols.filter(protocol => availableProtocols.includes(protocol))
      : inheritedProtocols
  const toggleProtocol = (protocol: string) => {
    const next = selectedProtocols.includes(protocol)
      ? selectedProtocols.filter(item => item !== protocol)
      : [...selectedProtocols, protocol]
    onChange({ ...draft, protocols: next })
  }
  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <DialogContent className="grid gap-4 sm:grid-cols-2">
        <DialogError error={error} copy={copy} />
        {choosingModel ? (
          <Field
            className="sm:col-span-2"
            label={copy('展示模型名', 'Model display name')}
            required>
            <Combobox
              className="h-9"
              autoComplete="off"
              selectedOptions={boundModel ? [boundModel.id] : []}
              value={modelInput}
              placeholder={copy('搜索已有模型，或输入新名称', 'Search models, or type a new name')}
              onChange={event =>
                onChange({
                  ...draft,
                  model_id: 'new:',
                  new_display_name: event.currentTarget.value,
                  new_modalities: draft.new_modalities ?? ['text']
                })
              }
              onOptionSelect={(_, data) => {
                if (!data.optionValue) return
                onChange({ ...draft, model_id: data.optionValue, new_display_name: undefined })
              }}>
              {modelSuggestions.map(item => (
                <Option key={item.id} value={item.id}>
                  {modelOptionLabel(item)}
                </Option>
              ))}
            </Combobox>
          </Field>
        ) : (
          <Field className="sm:col-span-2" label={copy('展示模型名', 'Model display name')}>
            <Input readOnly value={model ? model.display_name : draft.model_id} />
          </Field>
        )}
        <Field label={copy('供应商', 'Provider')} required>
          <Dropdown
            className="w-full"
            disabled={editing}
            selectedOptions={[draft.provider_id]}
            value={
              draft.provider_id
                ? (selectableProviders.find(provider => provider.id === draft.provider_id)?.name ??
                  draft.provider_id)
                : ''
            }
            placeholder={copy('选择供应商', 'Select provider')}
            onOptionSelect={(_, data) =>
              // The available protocol set follows the provider's base URLs,
              // so switching providers drops any explicit narrowing.
              onChange({ ...draft, provider_id: data.optionValue ?? '', protocols: [] })
            }>
            {selectableProviders.map(provider => (
              <Option key={provider.id} value={provider.id}>
                {provider.name}
              </Option>
            ))}
          </Dropdown>
        </Field>
        <Field label={copy('上游模型名', 'Upstream model')} required>
          <Input
            value={draft.upstream_model}
            onChange={(_, data) => update('upstream_model', data.value)}
          />
        </Field>
        <Field
          className="sm:col-span-2"
          label={copy('Endpoint Shape（协议）', 'Endpoint shapes (protocols)')}
          required>
          {availableProtocols.length === 0 ? (
            <p className="text-sm text-ui-muted-foreground">
              {copy('请先选择供应商。', 'Select a provider first.')}
            </p>
          ) : (
            <div className="flex flex-wrap gap-x-4 gap-y-2">
              {availableProtocols.map(protocol => {
                const checked = selectedProtocols.includes(protocol)
                return (
                  <Checkbox
                    key={protocol}
                    checked={checked}
                    disabled={checked && selectedProtocols.length === 1}
                    label={ENDPOINT_SHAPE_NAME[protocol] ? copy(ENDPOINT_SHAPE_NAME[protocol].zh, ENDPOINT_SHAPE_NAME[protocol].en) : protocol}
                    onChange={() => toggleProtocol(protocol)}
                  />
                )
              })}
            </div>
          )}
        </Field>
        {creatingModel ? (
          <Field className="sm:col-span-2" label={copy('模态', 'Modalities')} required>
            <ModalityCheckboxes
              value={draft.new_modalities ?? ['text']}
              copy={copy}
              onChange={value => update('new_modalities', value)}
            />
          </Field>
        ) : null}
        <Field label="Input Token (USD/M)" required>
          <Input
            inputMode="decimal"
            value={draft.input_price}
            onChange={(_, data) => update('input_price', data.value)}
          />
        </Field>
        <Field label="Output Token (USD/M)" required>
          <Input
            inputMode="decimal"
            value={draft.output_price}
            onChange={(_, data) => update('output_price', data.value)}
          />
        </Field>
        <Field
          label="Cache Input Token (USD/M)"
          required>
          <Input
            inputMode="decimal"
            value={draft.cached_input_price}
            onChange={(_, data) => update('cached_input_price', data.value)}
          />
        </Field>
        <Field className="sm:col-span-2" label={copy('文本缓存写入计价', 'Text cache-write pricing')} hint={copy('启用表示管理员保证该报价的所有缓存写入不区分 TTL 使用同一单价；仅 OpenAI Chat Completions 上游支持。', 'Enabling confirms that all cache writes on this offer use the same price regardless of TTL; only OpenAI Chat Completions upstream is supported.')}>
          <Checkbox checked={draft.cache_write_pricing_contract === 'flat_total_v1'} disabled={Boolean(draft.id && draft.provider_id !== PENDING_PROVIDER_ID && draft.cache_write_pricing_contract === undefined)} label={copy('启用统一单价', 'Enable flat pricing')} onChange={(_,data)=>update('cache_write_pricing_contract', data.checked === true ? 'flat_total_v1' : '')} />
          <Checkbox checked={draft.cache_write_pricing_contract === 'ttl_split_v1'} disabled={Boolean(draft.id && draft.provider_id !== PENDING_PROVIDER_ID && cacheWriteTtls.some(ttl => draft[`cache_write_${ttl}_price`] === undefined))} label={copy('按时长分档', 'Price by TTL')} onChange={(_,data)=>update('cache_write_pricing_contract', data.checked === true ? 'ttl_split_v1' : '')} />
        </Field>
        {draft.cache_write_pricing_contract === 'ttl_split_v1' && cacheWriteTtls.map(ttl => {
          const purchaseKey = `cache_write_${ttl}_price` as const
          const retailKey = `employee_cache_write_${ttl}_price` as const
          return <Fragment key={ttl}><Field label={copy(`缓存写入 ${ttl} 采购价 USD/M`, `Cache-write ${ttl} purchase price USD/M`)}><Input inputMode="decimal" value={draft[purchaseKey] ?? ''} onChange={(_, data) => update(purchaseKey, data.value === '' ? null : data.value)} /></Field>{creatingModel || (draft.provider_id === PENDING_PROVIDER_ID && draft.model_id.startsWith('new:')) ? <Field label={copy(`缓存写入 ${ttl} 零售价 USD/M`, `Cache-write ${ttl} retail price USD/M`)}><Input inputMode="decimal" value={draft[retailKey] ?? ''} onChange={(_, data) => update(retailKey, data.value === '' ? null : data.value)} /></Field> : null}</Fragment>
        })}
        <Field label={copy('文本缓存写入采购价 USD/M', 'Text cache-write purchase price USD/M')} hint={copy('留空未配置，0 免费。', 'Blank is unset; 0 is free.')}><Input inputMode="decimal" value={draft.cache_write_flat_price ?? ''} disabled={Boolean(draft.id && draft.provider_id !== PENDING_PROVIDER_ID && draft.cache_write_flat_price === undefined)} onChange={(_,data)=>update('cache_write_flat_price', data.value === '' ? null : data.value)} /></Field>
        {creatingModel || (draft.provider_id === PENDING_PROVIDER_ID && draft.model_id.startsWith('new:')) ? <Field label={copy('文本缓存写入零售价 USD/M', 'Text cache-write retail price USD/M')} hint={copy('留空未配置，0 免费。', 'Blank is unset; 0 is free.')}><Input inputMode="decimal" value={draft.new_employee_cache_write_flat_price ?? ''} onChange={(_,data)=>update('new_employee_cache_write_flat_price', data.value === '' ? null : data.value)} /></Field> : null}
        <Field label={copy('30 分钟缓存写入采购价 (USD/M)', '30-minute cache-write purchase price (USD/M)')} hint={draft.provider_id === PENDING_PROVIDER_ID && draft.model_id.startsWith('new:') ? copy('留空表示未设置，0 表示免费；新模型导入时零售价初始等于采购价。', 'Blank means unset; 0 means free. A newly imported model starts with the same retail price.') : copy('留空表示未设置，0 表示免费。', 'Blank means unset; 0 means free.')} >
          <Input inputMode="decimal" value={draft.cache_write_price ?? ''} onChange={(_, data) => update('cache_write_price', data.value === '' ? null : data.value)} />
        </Field>
        <Field label={copy('最大计费输入 tokens', 'Max billable input tokens')} hint={copy('决策协议必填；留空表示未设置。', 'Required for decision protocols; blank means unset.')}>
          <Input type="number" min="1" value={draft.max_billable_input_tokens == null ? '' : String(draft.max_billable_input_tokens)} onChange={(_, data) => update('max_billable_input_tokens', data.value === '' ? null : Number(data.value))} />
        </Field>
        {creatingModel ? <Field label={copy('30 分钟缓存写入零售价 (USD/M)', '30-minute cache-write retail price (USD/M)')} hint={copy('留空表示未设置，0 表示免费。', 'Blank means unset; 0 means free.')}><Input inputMode="decimal" value={draft.new_employee_cache_write_price ?? ''} onChange={(_,data)=>update('new_employee_cache_write_price', data.value === '' ? null : data.value)} /></Field> : null}
        <Field label={copy('权重', 'Weight')} required>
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
